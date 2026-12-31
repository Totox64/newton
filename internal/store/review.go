package store

import "encoding/json"

// ReviewMessage is one message of a discussion thread of a pull request.
type ReviewMessage struct {
	Author string `json:"author"`
	Text   string `json:"text"`
}

// ReviewThread is a discussion thread given to the Developer.
type ReviewThread struct {
	ID       string          `json:"id"`
	LastID   string          `json:"last_id"`           // last message given: the reply of Newton answers it
	Where    string          `json:"where"`             // file:line
	Omitted  int             `json:"omitted,omitempty"` // older messages not read
	Messages []ReviewMessage `json:"messages"`
	Review   bool            `json:"review,omitempty"`   // the summary of a review, answered by a general comment
	Comment  bool            `json:"comment,omitempty"`  // a general comment, answered by a general comment
	Reply    string          `json:"reply,omitempty"`    // written by the Developer
	Answered bool            `json:"answered,omitempty"` // the reply has been posted
}

// ReviewThreads is a list of ReviewThread in its stored JSON form, empty for none. A string keeps Ticket comparable.
type ReviewThreads string

// NewReviewThreads encodes a list of threads.
func NewReviewThreads(threads []ReviewThread) ReviewThreads {
	if len(threads) == 0 {
		return ""
	}
	b, _ := json.Marshal(threads) // strings and booleans only: cannot fail
	return ReviewThreads(b)
}

// List decodes the threads. The value only comes from NewReviewThreads: an unreadable one counts as none.
func (r ReviewThreads) List() []ReviewThread {
	var out []ReviewThread
	if json.Unmarshal([]byte(r), &out) != nil {
		return nil
	}
	return out
}
