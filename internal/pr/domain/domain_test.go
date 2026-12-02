package domain_test

import (
	"slices"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

func names(cs []domain.Check) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name)
	}
	return out
}

func TestFailedChecks_Conclusions(t *testing.T) {
	var pr domain.PR
	for _, c := range []string{"FAILURE", "TIMED_OUT", "STARTUP_FAILURE", "SUCCESS", "NEUTRAL", "SKIPPED", "CANCELLED", "ACTION_REQUIRED", "STALE", ""} {
		pr.Checks = append(pr.Checks, domain.Check{Name: c, Kind: domain.CheckRun, Conclusion: c, RunID: 1})
	}
	if got := names(domain.FailedChecks(pr)); !slices.Equal(got, []string{"FAILURE", "TIMED_OUT", "STARTUP_FAILURE", "CANCELLED"}) {
		t.Errorf("failed = %v", got)
	}
}

func TestFailedChecks_StatusContextFailureAndError(t *testing.T) {
	var pr domain.PR
	for _, s := range []string{"FAILURE", "ERROR", "PENDING", "SUCCESS", "EXPECTED"} {
		pr.Checks = append(pr.Checks, domain.Check{Name: s, Kind: domain.StatusContext, Conclusion: s})
	}
	if got := names(domain.FailedChecks(pr)); !slices.Equal(got, []string{"FAILURE", "ERROR"}) {
		t.Errorf("failed = %v", got)
	}
}

func TestQueueCI(t *testing.T) {
	for _, c := range []struct{ state, checks, want string }{
		{"AWAITING_CHECKS", "SUCCESS", "success"},
		{"AWAITING_CHECKS", "FAILURE", "failure"},
		{"AWAITING_CHECKS", "ERROR", "error"},
		{"AWAITING_CHECKS", "PENDING", "pending"},
		{"AWAITING_CHECKS", "EXPECTED", "pending"},
		{"", "", "pending"},
		{"UNMERGEABLE", "SUCCESS", "unmergeable"},
		{"UNMERGEABLE", "FAILURE", "unmergeable"},
		{"QUEUED", "SOMETHING_NEW", "pending"},
	} {
		if got := domain.QueueCI(domain.PR{QueueState: c.state, QueueChecks: c.checks}); got != c.want {
			t.Errorf("%q %q: %q, want %q", c.state, c.checks, got, c.want)
		}
	}
}

func TestPR_ChecksWaiting_Matrix(t *testing.T) {
	for _, c := range []struct {
		checks, merge, review string
		draft                 bool
		want                  bool
	}{
		{"SUCCESS", "BLOCKED", "APPROVED", false, true},
		{"SUCCESS", "BLOCKED", "", false, true},
		{"SUCCESS", "BLOCKED", "REVIEW_REQUIRED", false, false},
		{"SUCCESS", "BLOCKED", "CHANGES_REQUESTED", false, false},
		{"SUCCESS", "DIRTY", "APPROVED", false, false},
		{"SUCCESS", "BEHIND", "APPROVED", false, false},
		{"SUCCESS", "UNSTABLE", "APPROVED", false, false},
		{"SUCCESS", "HAS_HOOKS", "APPROVED", false, false},
		{"SUCCESS", "CLEAN", "APPROVED", false, false},
		{"SUCCESS", "UNKNOWN", "APPROVED", false, false},
		{"SUCCESS", "", "", false, false},
		{"FAILURE", "BLOCKED", "APPROVED", false, false},
		{"ERROR", "BLOCKED", "", false, false},
		{"PENDING", "BLOCKED", "APPROVED", false, false},
		{"EXPECTED", "BLOCKED", "", false, false},
		{"", "BLOCKED", "APPROVED", false, false},
		{"SUCCESS", "BLOCKED", "APPROVED", true, false},
		{"SUCCESS", "BLOCKED", "", true, false},
	} {
		p := domain.PR{ChecksState: c.checks, MergeStateStatus: c.merge, ReviewDecision: c.review, IsDraft: c.draft}
		if got := p.ChecksWaiting(); got != c.want {
			t.Errorf("checks %q merge %q review %q draft %v: %v, want %v", c.checks, c.merge, c.review, c.draft, got, c.want)
		}
	}
}
