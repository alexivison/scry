// Package notes stores private source notes for one local worktree or one
// pull request.
package notes

import "time"

type Author string

const (
	AuthorUser  Author = "user"
	AuthorAgent Author = "agent"
)

type State string

const (
	StateOpen     State = "open"
	StateResolved State = "resolved"
	StateStale    State = "stale"
)

type Note struct {
	ID              string    `json:"id"`
	File            string    `json:"file"`
	Line            int       `json:"line"`
	LineFingerprint string    `json:"lineFingerprint"`
	Body            string    `json:"body"`
	Author          Author    `json:"author"`
	State           State     `json:"state"`
	CreatedAt       time.Time `json:"createdAt"`
	UpdatedAt       time.Time `json:"updatedAt"`
}

type AddInput struct {
	File   string
	Line   int
	Body   string
	Author Author
}

type EditInput struct {
	Body  *string
	File  *string
	Line  *int
	State *State
}

type SyncResult struct {
	Checked int
	Staled  []Note
}

// PullRequest identifies the pull request a ledger belongs to. Host, owner and
// repository compare case-insensitively, as they do on GitHub.
type PullRequest struct {
	Host   string
	Owner  string
	Repo   string
	Number int
}

// LineLookup returns the text of a 1-based line of file and whether that line
// exists. A pull request has no working tree, so its notes anchor to the lines
// of the diff the caller is showing. Only lines visible in that diff can be
// looked up, which limits what a note can be verified against.
//
// The text is the line alone and is hashed as given: it must not contain "\n",
// leading and trailing whitespace count, and one trailing "\r" is dropped as
// the CR of a CRLF terminator, as for a line read from disk. Any other "\r" is
// part of the line.
//
// ok=false means the line is not there: Add rejects the anchor and Sync stales
// the note. A non-nil err means the lines could not be read, so nothing is
// known about the line: Add and Sync fail with it.
type LineLookup func(file string, line int) (text string, ok bool, err error)

type Store struct {
	worktree    string // set for a worktree store
	pullRequest string // canonical identity, set for a pull request store
	ledgerPath  string
	lockPath    string
	lines       LineLookup // anchors to these lines instead of worktree files
}

func (s *Store) Worktree() string { return s.worktree }

// PullRequest returns the canonical pull request identity, or "" for a
// worktree store.
func (s *Store) PullRequest() string { return s.pullRequest }

// SameScope reports whether both stores keep the notes of one worktree or one
// pull request.
func (s *Store) SameScope(other *Store) bool {
	return s != nil && other != nil && s.worktree == other.worktree && s.pullRequest == other.pullRequest
}

// WithLines returns a store over the same ledger that anchors notes to the
// lines lookup reports instead of reading worktree files. A pull request
// store needs one for every call that adds, moves or verifies an anchor.
func (s *Store) WithLines(lines LineLookup) *Store {
	anchored := *s
	anchored.lines = lines
	return &anchored
}

type ledger struct {
	Version     int    `json:"version"`
	Worktree    string `json:"worktree,omitempty"`
	PullRequest string `json:"pullRequest,omitempty"`
	Notes       []Note `json:"notes"`
}

// Error reports a stable failure code for the command boundary.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func noteError(code, message string) error {
	return &Error{Code: code, Message: message}
}
