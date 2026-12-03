package action

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
)

func TestChecksLinesMatchPrr(t *testing.T) {
	pr := dt.PR("calm/evexia-web", 3631, dt.Head("abcdef1234567890"))
	if got, want := RerunJobLine(pr, "lint"), "Re-run CI (job): lint on calm/evexia-web#3631 at abcdef1? Jobs that depend on it re-run too."; got != want {
		t.Errorf("job line %q, want %q", got, want)
	}
	all := domain.RerunPlan{Runs: []int64{1, 2, 3, 4}, Running: 2, NotRerunnable: []string{"Wiz IaC", "ci/legacy"}}
	if got, want := RerunChecksLine(pr, all, true), "Re-run CI (all): 4 workflow runs on calm/evexia-web#3631 at abcdef1? 2 still running are skipped; not re-runnable: Wiz IaC, ci/legacy"; got != want {
		t.Errorf("all line %q, want %q", got, want)
	}
	failed := domain.RerunPlan{Runs: []int64{1, 2}, Failed: 4, NotRerunnable: []string{"Wiz IaC", "ci/legacy"}}
	if got, want := RerunChecksLine(pr, failed, false), "Re-run CI (failed): 2 workflow runs (4 failed or cancelled checks) on calm/evexia-web#3631 at abcdef1?; not re-runnable: Wiz IaC, ci/legacy"; got != want {
		t.Errorf("failed line %q, want %q", got, want)
	}
}

func TestChecksLinesStripControlCharacters(t *testing.T) {
	pr := dt.PR("acme/web", 1, dt.Head("abc"))
	plan := domain.RerunPlan{Runs: []int64{1}, Failed: 1, NotRerunnable: []string{"bad\x1b]52;c;aGk=\x07name\r\nnext"}}
	for _, line := range []string{RerunJobLine(pr, "a\x1b[31m\nb"), RerunChecksLine(pr, plan, false), RerunChecksLine(pr, plan, true)} {
		for _, r := range line {
			if r < 0x20 || r == 0x7f {
				t.Errorf("line %q holds control character %q", line, r)
			}
		}
	}
}
