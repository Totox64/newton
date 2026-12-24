package forge

import (
	"context"
	"encoding/json"
	"fmt"
)

// CommitChecks holds the CI checks of one commit.
type CommitChecks struct {
	SHA    string
	Checks []Check
	// Truncated says the commit has more checks than one answer holds: the list is incomplete.
	Truncated bool
}

// historyQuery reads the last 50 commits reachable from a commit, each with up to 100 checks.
const historyQuery = `query($owner: String!, $name: String!, $oid: GitObjectID!) {
  repository(owner: $owner, name: $name) {
    object(oid: $oid) {
      ... on Commit {
        history(first: 50) {
          nodes {
            oid
            parents(first: 1) { nodes { oid } }
            statusCheckRollup {
              contexts(first: 100) {
                pageInfo { hasNextPage }
                nodes {
                  __typename
                  ... on CheckRun {
                    databaseId name status conclusion detailsUrl
                    checkSuite { status app { slug } workflowRun { event workflow { name } } }
                  }
                  ... on StatusContext { context state targetUrl }
                }
              }
            }
          }
        }
      }
    }
  }
}`

type historyNode struct {
	Oid     string
	Parents struct {
		Nodes []struct{ Oid string }
	}
	StatusCheckRollup *struct {
		Contexts struct {
			PageInfo struct{ HasNextPage bool }
			Nodes    []contextNode
		}
	}
}

// contextNode is either a CheckRun or a StatusContext.
type contextNode struct {
	Typename   string `json:"__typename"`
	DatabaseID int64  `json:"databaseId"`
	Name       string
	Status     string
	Conclusion string
	DetailsURL string `json:"detailsUrl"`
	CheckSuite struct {
		Status string
		App    struct{ Slug string }
		// WorkflowRun is absent for checks that do not come from GitHub Actions.
		WorkflowRun struct {
			Event    string
			Workflow struct{ Name string }
		}
	}
	Context   string
	State     string
	TargetURL string `json:"targetUrl"`
}

// History returns sha and its ancestors along first parents, newest first, with their checks. It reads 50 commits
// at most. Nothing is fetched into repoDir: it only tells gh which repository to ask about.
func (g GitHub) History(ctx context.Context, repoDir, sha string) ([]CommitChecks, error) {
	out, err := g.call(ctx, repoDir, "", "api", "graphql", "-f", "query="+historyQuery,
		"-F", "owner={owner}", "-F", "name={repo}", "-f", "oid="+sha)
	if err != nil {
		return nil, err
	}
	var v struct {
		Data struct {
			Repository struct {
				Object struct {
					History struct{ Nodes []historyNode }
				}
			}
		}
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		return nil, fmt.Errorf("gh api graphql : réponse illisible : %w", err)
	}
	nodes := map[string]historyNode{}
	for _, n := range v.Data.Repository.Object.History.Nodes {
		nodes[n.Oid] = n
	}
	var commits []CommitChecks
	for next := sha; ; {
		n, ok := nodes[next]
		if !ok {
			break
		}
		delete(nodes, next)
		c := CommitChecks{SHA: n.Oid}
		if r := n.StatusCheckRollup; r != nil {
			c.Checks, c.Truncated = latestChecks(r.Contexts.Nodes), r.Contexts.PageInfo.HasNextPage
		}
		commits = append(commits, c)
		if len(n.Parents.Nodes) == 0 {
			break
		}
		next = n.Parents.Nodes[0].Oid
	}
	if len(commits) == 0 {
		return nil, fmt.Errorf("gh api graphql : commit %s absent de la réponse", sha)
	}
	return commits, nil
}

// latestChecks translates the checks of a commit. Of a check run started again (same name, workflow and event),
// only the most recent one counts.
func latestChecks(nodes []contextNode) []Check {
	var checks []Check
	type kept struct {
		index int
		id    int64
	}
	seen := map[[4]string]kept{}
	for _, n := range nodes {
		if n.Typename == "StatusContext" {
			checks = append(checks, Check{Name: n.Context, Bucket: stateBucket(n.State), Link: n.TargetURL})
			continue
		}
		c := Check{Name: n.Name, Bucket: runBucket(n), Link: n.DetailsURL}
		run := n.CheckSuite.WorkflowRun
		key := [4]string{n.CheckSuite.App.Slug, run.Workflow.Name, run.Event, n.Name}
		if k, ok := seen[key]; ok {
			if n.DatabaseID > k.id {
				checks[k.index], seen[key] = c, kept{k.index, n.DatabaseID}
			}
			continue
		}
		seen[key] = kept{len(checks), n.DatabaseID}
		checks = append(checks, c)
	}
	return checks
}

// runBucket waits for the whole suite: later jobs of a workflow appear only once earlier ones are done.
func runBucket(n contextNode) string {
	if n.Status != "COMPLETED" || n.CheckSuite.Status != "COMPLETED" {
		return "pending"
	}
	switch n.Conclusion {
	case "SUCCESS":
		return "pass"
	case "SKIPPED", "NEUTRAL":
		return "skipping"
	case "CANCELLED":
		return "cancel"
	}
	return "fail"
}

func stateBucket(state string) string {
	switch state {
	case "SUCCESS":
		return "pass"
	case "PENDING", "EXPECTED":
		return "pending"
	}
	return "fail"
}
