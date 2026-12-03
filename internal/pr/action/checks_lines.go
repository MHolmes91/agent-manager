package action

import (
	"fmt"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/list"
)

// RerunJobLine is the checks popup's confirm line for one job.
func RerunJobLine(pr domain.PR, name string) string {
	return fmt.Sprintf("Re-run CI (job): %s on %s at %s? Jobs that depend on it re-run too.", list.OneLine(name), prRef(pr), sha7(pr.HeadOID))
}

// RerunChecksLine is the checks popup's confirm line for f (all false, the plan of
// domain.PlanRerunFailedDone) and r (all true, domain.PlanRerunAll), where RerunLine is the list's f.
func RerunChecksLine(pr domain.PR, plan domain.RerunPlan, all bool) string {
	at := fmt.Sprintf(" on %s at %s?", prRef(pr), sha7(pr.HeadOID))
	var line string
	if all {
		line = fmt.Sprintf("Re-run CI (all): %d workflow runs%s", len(plan.Runs), at)
	} else {
		line = fmt.Sprintf("Re-run CI (failed): %d workflow runs (%d failed or cancelled checks)%s", len(plan.Runs), plan.Failed, at)
	}
	if plan.Running > 0 {
		line += fmt.Sprintf(" %d still running are skipped", plan.Running)
	}
	if len(plan.NotRerunnable) > 0 {
		names := make([]string, len(plan.NotRerunnable))
		for i, n := range plan.NotRerunnable {
			names[i] = list.OneLine(n)
		}
		line += "; not re-runnable: " + strings.Join(names, ", ")
	}
	return line
}
