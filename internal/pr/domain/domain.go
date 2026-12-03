package domain

import "time"

type Author struct {
	Login string
	Type  string
}

var Ghost = Author{Login: "ghost"}

type Request struct {
	User              string
	TeamOrg, TeamSlug string
}

type Review struct {
	Author         Author
	State          string
	At             time.Time
	CommitOID      string
	Body           string
	InlineComments int
}

type Comment struct {
	Author Author
	At     time.Time
}

type Thread struct {
	Resolved, Outdated bool
	Comments           []Comment
}

type Commit struct {
	OID     string
	At      time.Time
	Parents int
}

type PR struct {
	Repo             string
	Number           int
	Title, URL       string
	IsDraft          bool
	State            string // OPEN, CLOSED or MERGED: the open search can lag behind a close
	Author           Author
	CreatedAt        time.Time
	UpdatedAt        time.Time
	Additions        int // lines added and removed; 0 when the source did not say
	Deletions        int
	ID               string
	HeadOID          string
	BaseRef          string
	ReviewDecision   string
	MergeStateStatus string
	ChecksState      string
	InMergeQueue     bool
	AutoMerge        bool // auto-merge is enabled: GitHub merges once the PR can be merged
	Requests         []Request
	Reviews          []Review
	Comments         []Comment
	Threads          []Thread
	Commits          []Commit
	ForcePushes      []time.Time
	Checks           []Check

	// QueueState, QueuePosition and QueueChecks come from the merge queue entry: its
	// MergeQueueEntryState, its position and the rollup state of the entry's head commit (the
	// merge group's own checks, not the PR head's). All zero when the PR is not queued.
	QueueState    string
	QueuePosition int
	QueueChecks   string
}

type CheckKind string

const (
	CheckRun      CheckKind = "CheckRun"
	StatusContext CheckKind = "StatusContext"
)

// Check is one check on the head commit. Conclusion holds a check run's conclusion or a status
// context's state; RunID is the Actions workflow run id, 0 when the check has none.
type Check struct {
	Name       string
	Kind       CheckKind
	Conclusion string
	RunID      int64
}

// A cancelled job shows with the failures.
var failedRun = map[string]bool{"FAILURE": true, "TIMED_OUT": true, "STARTUP_FAILURE": true, "CANCELLED": true}

// QueueCI is the one reading of a queued PR's CI, shared by the row badge and the merge line:
// "success", "failure", "error", "unmergeable" or "pending". An UNMERGEABLE entry wins over its
// rollup, and any other or unknown value is pending.
func QueueCI(p PR) string {
	switch {
	case p.QueueState == "UNMERGEABLE":
		return "unmergeable"
	case p.QueueChecks == "SUCCESS":
		return "success"
	case p.QueueChecks == "FAILURE":
		return "failure"
	case p.QueueChecks == "ERROR":
		return "error"
	}
	return "pending"
}

// ChecksWaiting reports a green head rollup on a PR that GitHub still blocks although its review
// is not the blocker: a required check has probably not registered yet, and the rollup only
// counts checks that have. REVIEW_REQUIRED and CHANGES_REQUESTED mean the review is the blocker,
// so those stay green. A draft is never waiting: GitHub reports BLOCKED for every draft and there
// is nothing unreported to wait on. The one reading shared by the row badge and the merge line.
func (p PR) ChecksWaiting() bool {
	return !p.IsDraft && p.ChecksState == "SUCCESS" && p.MergeStateStatus == "BLOCKED" &&
		(p.ReviewDecision == "APPROVED" || p.ReviewDecision == "")
}

var failedContext = map[string]bool{"FAILURE": true, "ERROR": true}

func FailedChecks(pr PR) []Check { return failedOf(pr.Checks) }

func failed(c Check) bool {
	return (c.Kind == CheckRun && failedRun[c.Conclusion]) || (c.Kind == StatusContext && failedContext[c.Conclusion])
}

// failedOf is the one failed set: a failed check, but not a cancelled check run that a newer run
// on the same head superseded.
func failedOf(checks []Check) []Check {
	var out []Check
	for _, c := range checks {
		if failed(c) && !Superseded(c, checks) {
			out = append(out, c)
		}
	}
	return out
}

// Superseded is a cancelled check run with a check run of the same name in a newer workflow run
// (a larger run id) on the same head, whatever that one's state: concurrency's cancel-in-progress
// cancels the older run, and re-running it would cancel the newer one.
func Superseded(c Check, all []Check) bool {
	if c.Kind != CheckRun || c.Conclusion != "CANCELLED" {
		return false
	}
	for _, o := range all {
		if o.Kind == CheckRun && o.Name == c.Name && o.RunID > c.RunID {
			return true
		}
	}
	return false
}

func (c Check) Rerunnable() bool { return c.Kind == CheckRun && c.RunID > 0 }

func RerunRunIDs(failed []Check) []int64 {
	var out []int64
	seen := map[int64]bool{}
	for _, c := range failed {
		if c.Rerunnable() && !seen[c.RunID] {
			seen[c.RunID] = true
			out = append(out, c.RunID)
		}
	}
	return out
}
