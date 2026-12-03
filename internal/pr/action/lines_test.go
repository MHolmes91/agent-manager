package action

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/github"
)

func linePR(opts ...domaintest.Opt) domain.PR {
	return domaintest.PR("acme/web", 42, append([]domaintest.Opt{domaintest.Head("abc1234def5678")}, opts...)...)
}

func TestApproveLineMatchesPrr(t *testing.T) {
	it := classify.Item{PR: linePR(), NewCommits: 2}
	if got, want := ApproveLine(it), "approve acme/web#42 at abc1234? (2 new commits since your review)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	it = classify.Item{PR: domaintest.PR("acme/web", 42)}
	if got, want := ApproveLine(it), "approve acme/web#42 at unknown head? (0 new commits since your review)"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRequestChangesLineMatchesPrr(t *testing.T) {
	if got, want := RequestChangesLine(linePR()), "request changes on acme/web#42?"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestReRequestLineMatchesPrr(t *testing.T) {
	both := []classify.Reviewer{{Login: "alice"}, {Login: "copilot", Bot: true}, {Login: "x[bot]", Bot: true}}
	cases := []struct {
		name    string
		targets []classify.Reviewer
		mode    classify.ReReviewMode
		want    string
	}{
		{"humans", both[:1], classify.ReReviewHumans, "re-request review (humans) from: alice on acme/web#42"},
		{"both, bot suffix once", both, classify.ReReviewHumansAndBots, "re-request review (humans+bots) from: alice, copilot[bot], x[bot] on acme/web#42"},
		{"bots only", both[1:], classify.ReReviewBots, "re-request review (bots only) from: copilot[bot], x[bot] on acme/web#42"},
		{"no humans", nil, classify.ReReviewHumans, "no humans to re-request (b changes mode)"},
		{"no bots", nil, classify.ReReviewBots, "no bots to re-request (b changes mode)"},
		{"nobody", nil, classify.ReReviewHumansAndBots, "no reviewers to re-request"},
	}
	for _, c := range cases {
		if got := ReRequestLine(linePR(), c.targets, c.mode); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestMergeLineMatchesPrr(t *testing.T) {
	green := func(opts ...domaintest.Opt) domain.PR {
		return linePR(append([]domaintest.Opt{func(p *domain.PR) {
			p.BaseRef, p.ChecksState, p.ReviewDecision, p.MergeStateStatus = "main", "SUCCESS", "APPROVED", "CLEAN"
		}}, opts...)...)
	}
	failing := func(p *domain.PR) {
		p.Checks = []domain.Check{
			{Name: "build", Kind: domain.CheckRun, Conclusion: "FAILURE", RunID: 7},
			{Name: "lint", Kind: domain.CheckRun, Conclusion: "TIMED_OUT", RunID: 8},
			{Name: "ext", Kind: domain.StatusContext, Conclusion: "ERROR"},
		}
	}
	squash, queue := github.MergePlan{Method: "squash"}, github.MergePlan{Queue: true}
	cases := []struct {
		name string
		pr   domain.PR
		plan github.MergePlan
		mine bool
		want string
	}{
		{"method", green(), squash, true, "merge acme/web#42 at abc1234 into main: squash, mode default? checks success, review approved, clean"},
		{"others' PR names its author", green(), squash, false, "merge acme/web#42 at abc1234 by author into main: squash, mode default? checks success, review approved, clean"},
		{"auto", green(), github.MergePlan{Method: "rebase", Auto: true}, true, "merge acme/web#42 at abc1234 into main: enable auto-merge, rebase, mode auto? checks success, review approved, clean"},
		{"queue", green(), queue, true, "merge acme/web#42 at abc1234 into main: add to merge queue, mode default? checks success, review approved, clean"},
		{"queue auto", green(), github.MergePlan{Queue: true, Auto: true}, true, "merge acme/web#42 at abc1234 into main: enable auto-merge via the merge queue, mode auto? checks success, review approved, clean"},
		{"no checks, no review", linePR(func(p *domain.PR) { p.BaseRef, p.MergeStateStatus = "main", "CLEAN" }), squash, true, "merge acme/web#42 at abc1234 into main: squash, mode default? no checks, review none, clean"},
		{"review required, merge state unknown", green(func(p *domain.PR) { p.ReviewDecision, p.MergeStateStatus = "REVIEW_REQUIRED", "UNKNOWN" }), squash, true, "merge acme/web#42 at abc1234 into main: squash, mode default? checks success, review required, checking"},
		{"changes requested, blocked", green(func(p *domain.PR) { p.ReviewDecision, p.MergeStateStatus = "CHANGES_REQUESTED", "BLOCKED" }), squash, true, "merge acme/web#42 at abc1234 into main: squash, mode default? checks success, review changes requested, warning: blocked"},
		{"checks waiting", green(func(p *domain.PR) { p.MergeStateStatus = "BLOCKED" }), squash, true, "merge acme/web#42 at abc1234 into main: squash, mode default? checks success but blocked, review approved, warning: blocked"},
		{"behind", green(func(p *domain.PR) { p.MergeStateStatus = "BEHIND" }), squash, true, "merge acme/web#42 at abc1234 into main: squash, mode default? checks success, review approved, warning: behind"},
		{"has hooks", green(func(p *domain.PR) { p.MergeStateStatus = "HAS_HOOKS" }), squash, true, "merge acme/web#42 at abc1234 into main: squash, mode default? checks success, review approved, has hooks"},
		{"failed checks", green(failing, func(p *domain.PR) { p.ChecksState = "FAILURE" }), squash, true, "merge acme/web#42 at abc1234 into main: squash, mode default? checks failure, review approved, clean, 3 checks failed or cancelled (2 re-runnable)"},
		{"queued", green(failing, func(p *domain.PR) { p.InMergeQueue, p.QueueChecks = true, "SUCCESS" }), queue, true, "merge acme/web#42 at abc1234 into main: add to merge queue, mode default? queue checks success, review approved, clean, 3 head checks failed or cancelled (2 re-runnable)"},
	}
	for _, c := range cases {
		if got := MergeLine(c.pr, c.plan, c.mine); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestRerunLineMatchesPrr(t *testing.T) {
	pr := linePR(func(p *domain.PR) {
		p.Checks = []domain.Check{
			{Name: "build", Kind: domain.CheckRun, Conclusion: "FAILURE", RunID: 7},
			{Name: "test", Kind: domain.CheckRun, Conclusion: "CANCELLED", RunID: 7},
			{Name: "lint", Kind: domain.CheckRun, Conclusion: "TIMED_OUT", RunID: 8},
		}
	})
	if got, want := RerunLine(pr), "Re-run CI: 2 workflow runs (3 failed or cancelled checks) on acme/web#42 at abc1234?"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	pr.Checks = append(pr.Checks,
		domain.Check{Name: "ext", Kind: domain.StatusContext, Conclusion: "FAILURE"},
		domain.Check{Name: "other", Kind: domain.StatusContext, Conclusion: "ERROR"})
	want := "Re-run CI: 2 workflow runs (5 failed or cancelled checks) on acme/web#42 at abc1234?; not re-runnable: ext, other"
	if got := RerunLine(pr); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCloseLineMatchesPrr(t *testing.T) {
	pr := linePR(domaintest.Author("alice", "User"), func(p *domain.PR) { p.Title = "Fix the thing" })
	if got, want := CloseLine(pr), `close acme/web#42 "Fix the thing" by alice? It can be reopened.`; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLinesNeverCarryTextFromGitHubRaw(t *testing.T) {
	evil := "x\x1b[31m\ny\u202e"
	pr := linePR(domaintest.Author(evil, "User"), func(p *domain.PR) {
		p.Title, p.BaseRef = evil, evil
		p.Checks = []domain.Check{{Name: evil, Kind: domain.StatusContext, Conclusion: "FAILURE"}}
	})
	lines := []string{
		CloseLine(pr), RerunLine(pr), MergeLine(pr, github.MergePlan{Method: "merge"}, false),
		ReRequestLine(pr, []classify.Reviewer{{Login: evil}}, classify.ReReviewHumans),
	}
	for _, line := range lines {
		for _, r := range line {
			if r < 0x20 || r == 0x7f || r == 0x202e {
				t.Errorf("%q carries %U", line, r)
			}
		}
	}
}
