package forge

// Merge left to GitHub and discussion threads of a pull request, both through « gh api graphql ».

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Thread is a discussion thread of a pull request, or a text answered like one: the summary of a review or a general
// comment.
type Thread struct {
	ID       string
	Resolved bool
	Path     string
	Line     int // 0 when GitHub gives none
	Omitted  int // older messages not read
	Messages []Message
	// ReviewedAt is set for the summary of a review only: it is the date of that review. Such a thread has no file,
	// and its first message is the summary, under the identifier of the review.
	ReviewedAt time.Time
	// CommentedAt is set for a general comment only: it is the date of that comment. Such a thread has no file either,
	// and its first message is the comment, under its identifier.
	CommentedAt time.Time
}

// Message is one message of a thread.
type Message struct {
	ID, Author, Text string
	// Answers is, for a reply posted by Newton, the message it answers; empty for any other message.
	Answers string
}

// replyMark is the invisible end of a reply of Newton.
var replyMark = regexp.MustCompile(`\s*<!-- newton:([^\s>]+) -->\s*$`)

// ReplyMark is what ends the reply of Newton to the message lastID: it is how that reply is recognized later.
func ReplyMark(lastID string) string { return "<!-- newton:" + lastID + " -->" }

// maxRefusal bounds the message of a refused merge, in characters.
const maxRefusal = 300

type graphqlError struct {
	Message string `json:"message"`
}

func graphqlMessage(errs []graphqlError) string {
	var out []string
	for _, e := range errs {
		out = append(out, e.Message)
	}
	return strings.Join(strings.Fields(strings.Join(out, " ; ")), " ")
}

// graphqlArgs builds a « gh api graphql » call. Every variable is passed with -f, as a raw string: -F would read a
// value starting with « @ » as a file name.
func graphqlArgs(query string, variables ...[2]string) []string {
	args := []string{"api", "graphql", "-f", "query=" + query}
	for _, v := range variables {
		args = append(args, "-f", v[0]+"="+v[1])
	}
	return args
}

// graphql runs a query and decodes its data into out.
func (g GitHub) graphql(ctx context.Context, repoDir string, out any, query string, variables ...[2]string) error {
	answer, err := g.call(ctx, repoDir, "", graphqlArgs(query, variables...)...)
	if err != nil {
		return err
	}
	var v struct {
		Data   json.RawMessage
		Errors []graphqlError
	}
	if err := json.Unmarshal([]byte(answer), &v); err != nil {
		return fmt.Errorf("gh api graphql : réponse illisible : %w", err)
	}
	if len(v.Errors) > 0 {
		return errors.New("gh api graphql : " + graphqlMessage(v.Errors))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(v.Data, out); err != nil {
		return fmt.Errorf("gh api graphql : réponse illisible : %w", err)
	}
	return nil
}

// view reads one field of a pull request.
func (g GitHub) view(ctx context.Context, repoDir string, pr PR, field string, out any) error {
	answer, err := g.call(ctx, repoDir, "", "pr", "view", strconv.Itoa(pr.Number), "--json", field)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(answer), out); err != nil {
		return fmt.Errorf("gh pr view : réponse illisible : %w", err)
	}
	return nil
}

func (g GitHub) nodeID(ctx context.Context, repoDir string, pr PR) (string, error) {
	var v struct{ ID string }
	err := g.view(ctx, repoDir, pr, "id", &v)
	return v.ID, err
}

const autoMergeMutation = `mutation($id:ID!,$method:PullRequestMergeMethod!,$title:String){` +
	`enablePullRequestAutoMerge(input:{pullRequestId:$id,mergeMethod:$method,commitHeadline:$title}){clientMutationId}}`

// AutoMerge asks GitHub to merge the pull request once its conditions are met. It uses the mutation and never
// « gh pr merge --auto », which merges at once a pull request that is already mergeable, even with a CI running.
// refusal is GitHub's answer when it declines, on one line; err reports a request that got no answer.
func (g GitHub) AutoMerge(ctx context.Context, repoDir string, pr PR, method, title string) (string, error) {
	switch method {
	case "squash", "merge", "rebase":
	default:
		return "", fmt.Errorf("méthode de fusion %q inconnue", method)
	}
	id, err := g.nodeID(ctx, repoDir, pr)
	if err != nil {
		return "", err
	}
	variables := [][2]string{{"id", id}, {"method", strings.ToUpper(method)}}
	if method != "rebase" {
		variables = append(variables, [2]string{"title", title}) // a rebase merge creates no merge commit
	}
	// gh exits with 1 on a refusal, whose text is in the JSON answer.
	out, errOut, code, err := g.run(ctx, repoDir, "", graphqlArgs(autoMergeMutation, variables...)...)
	if err != nil {
		return "", err
	}
	var v struct{ Errors []graphqlError }
	unreadable := json.Unmarshal([]byte(out), &v) != nil
	if !unreadable && len(v.Errors) > 0 {
		var now struct{ AutoMergeRequest *struct{} }
		if err := g.view(ctx, repoDir, pr, "autoMergeRequest", &now); err != nil {
			return "", err
		}
		if now.AutoMergeRequest != nil {
			return "", nil
		}
		refusal := []rune(graphqlMessage(v.Errors))
		if len(refusal) > maxRefusal {
			refusal = append(refusal[:maxRefusal-1], '…')
		}
		return string(refusal), nil
	}
	if code != 0 || unreadable {
		return "", fmt.Errorf("gh api graphql : %s", strings.TrimSpace(errOut))
	}
	return "", nil
}

const threadsQuery = `query($id:ID!,$after:String){node(id:$id){...on PullRequest{reviewThreads(first:100,after:$after){` +
	`pageInfo{hasNextPage endCursor} nodes{id isResolved path line originalLine ` +
	`comments(last:100){totalCount nodes{id body state viewerDidAuthor author{login}}}}}}}}`

// Threads reads every discussion thread of the pull request, with its last 100 messages. A draft of a review being
// written is left out, unless it is a reply of Newton; a thread made of drafts only is left out too.
func (g GitHub) Threads(ctx context.Context, repoDir string, pr PR) ([]Thread, error) {
	id, err := g.nodeID(ctx, repoDir, pr)
	if err != nil {
		return nil, err
	}
	var out []Thread
	variables := [][2]string{{"id", id}}
	for {
		var v struct {
			Node *struct {
				ReviewThreads struct {
					PageInfo struct {
						HasNextPage bool
						EndCursor   string
					}
					Nodes []struct {
						ID                 string
						IsResolved         bool
						Path               string
						Line, OriginalLine int
						Comments           struct {
							TotalCount int
							Nodes      []struct {
								ID, Body, State string
								ViewerDidAuthor bool
								Author          *struct{ Login string }
							}
						}
					}
				}
			}
		}
		if err := g.graphql(ctx, repoDir, &v, threadsQuery, variables...); err != nil {
			return nil, err
		}
		if v.Node == nil {
			return nil, fmt.Errorf("PR #%d introuvable sur GitHub", pr.Number)
		}
		page := v.Node.ReviewThreads
		for _, n := range page.Nodes {
			t := Thread{ID: n.ID, Resolved: n.IsResolved, Path: n.Path, Line: n.Line, Omitted: n.Comments.TotalCount - len(n.Comments.Nodes)}
			if t.Line == 0 {
				t.Line = n.OriginalLine
			}
			for _, c := range n.Comments.Nodes {
				m := Message{ID: c.ID, Author: "ghost", Text: c.Body} // GitHub's name for a deleted account
				if c.Author != nil && c.Author.Login != "" {
					m.Author = c.Author.Login
				}
				if mark := replyMark.FindStringSubmatchIndex(c.Body); mark != nil && c.ViewerDidAuthor {
					m.Text, m.Answers = c.Body[:mark[0]], c.Body[mark[2]:mark[3]]
				}
				if c.State != "PENDING" || m.Answers != "" {
					t.Messages = append(t.Messages, m)
				}
			}
			if len(t.Messages) > 0 {
				out = append(out, t)
			}
		}
		if !page.PageInfo.HasNextPage {
			return out, nil
		}
		variables = [][2]string{{"id", id}, {"after", page.PageInfo.EndCursor}}
	}
}

const replyMutation = `mutation($thread:ID!,$body:String!){` +
	`addPullRequestReviewThreadReply(input:{pullRequestReviewThreadId:$thread,body:$body}){comment{id}}}`

// Reply posts body in the thread. It does not resolve it.
func (g GitHub) Reply(ctx context.Context, repoDir, threadID, body string) error {
	return g.graphql(ctx, repoDir, nil, replyMutation, [2]string{"thread", threadID}, [2]string{"body", body})
}

// actionsLogin is the robot of GitHub Actions, whose general comments only announce what a workflow did.
const actionsLogin = "github-actions"

type viewAuthor struct{ Login string }

type viewComment struct {
	ID, Body        string
	Author          viewAuthor
	ViewerDidAuthor bool
	CreatedAt       time.Time
}

// answered gives the identifier a general comment answers when it is a reply of Newton, and its text without the mark.
// Anyone else copying the mark writes an ordinary comment.
func (c viewComment) answered() (id, text string) {
	mark := replyMark.FindStringSubmatchIndex(c.Body)
	if mark == nil || !c.ViewerDidAuthor {
		return "", c.Body
	}
	return c.Body[mark[2]:mark[3]], c.Body[:mark[0]]
}

// addAnswers appends to t the replies of Newton to the review or the general comment it stands for.
func addAnswers(t *Thread, comments []viewComment) {
	for _, c := range comments {
		if id, text := c.answered(); id == t.ID {
			t.Messages = append(t.Messages, Message{ID: c.ID, Author: c.Author.Login, Text: text, Answers: id})
		}
	}
}

// Reviews reads what a pull request says outside the threads on the code: the summaries of the reviews that ask for
// something (commented or requesting changes, with a text), then the general comments, in the order of GitHub. A
// general comment is left out when it is empty, comes from GitHub Actions or is a reply of Newton. The summary of a
// dismissed review, and a summary or comment whose author approved afterwards, are returned as resolved: a reply
// already written for them can still be posted. A general comment of Newton carrying the reply mark of a review or of
// a comment ends the thread of that one.
func (g GitHub) Reviews(ctx context.Context, repoDir string, pr PR) ([]Thread, error) {
	var v struct {
		Reviews []struct {
			ID, State, Body string
			Author          viewAuthor
			SubmittedAt     time.Time
		}
		Comments []viewComment
	}
	if err := g.view(ctx, repoDir, pr, "reviews,comments", &v); err != nil {
		return nil, err
	}
	approved := map[string]time.Time{} // latest approval of each author
	for _, r := range v.Reviews {
		if r.State == "APPROVED" && r.Author.Login != "" && r.SubmittedAt.After(approved[r.Author.Login]) {
			approved[r.Author.Login] = r.SubmittedAt
		}
	}
	// thread makes the thread of one text written at a date, under its identifier.
	thread := func(id, author, text string, date time.Time) Thread {
		resolved := approved[author].After(date)
		if author == "" {
			author = "ghost"
		}
		return Thread{ID: id, Resolved: resolved, Messages: []Message{{ID: id, Author: author, Text: text}}}
	}
	var out []Thread
	for _, r := range v.Reviews {
		switch r.State {
		case "COMMENTED", "CHANGES_REQUESTED", "DISMISSED":
		default:
			continue
		}
		if strings.TrimSpace(r.Body) == "" {
			continue
		}
		t := thread(r.ID, r.Author.Login, r.Body, r.SubmittedAt)
		t.ReviewedAt, t.Resolved = r.SubmittedAt, t.Resolved || r.State == "DISMISSED"
		addAnswers(&t, v.Comments)
		out = append(out, t)
	}
	for _, c := range v.Comments {
		if id, _ := c.answered(); id != "" || c.Author.Login == actionsLogin || strings.TrimSpace(c.Body) == "" {
			continue
		}
		t := thread(c.ID, c.Author.Login, c.Body, c.CreatedAt)
		t.CommentedAt = c.CreatedAt
		addAnswers(&t, v.Comments)
		out = append(out, t)
	}
	return out, nil
}

// Comment posts body as a general comment of the pull request. It goes through the standard input, as it is.
func (g GitHub) Comment(ctx context.Context, repoDir string, pr PR, body string) error {
	_, err := g.call(ctx, repoDir, body, "pr", "comment", strconv.Itoa(pr.Number), "--body-file", "-")
	return err
}
