package domain

import (
	"slices"
	"time"
)

// CheckDetail is one check as the checks popup reads it: the Check with its status and timings.
// Status is a check run's status (QUEUED, IN_PROGRESS, COMPLETED, ...) and empty for a status
// context, whose state is its Conclusion; a status context has only CreatedAt.
type CheckDetail struct {
	Check
	// JobID is the check run's databaseId, which is the Actions job id `gh run rerun --job` takes.
	JobID       int64
	Status      string
	StartedAt   time.Time
	CompletedAt time.Time
	CreatedAt   time.Time
	// URL is the page of the check: a check run's details page (the job, for an Actions job) or a
	// status context's target. RunURL and Workflow are the Actions run the check run belongs to,
	// empty for a status context and for a check run of a third-party app.
	URL      string
	RunURL   string
	Workflow string
}

type CheckGroup int

const (
	CheckFailed CheckGroup = iota
	CheckCancelled
	CheckRunning
	CheckPassed
	CheckSkipped
	CheckSuperseded
)

// Group is cancelled for a cancelled check run, failed for the rest of the FailedChecks rule,
// running while a check run is not completed or a status context is pending, passed on success,
// and skipped otherwise (skipped, neutral, stale and any value GitHub adds later).
func (c CheckDetail) Group() CheckGroup {
	switch {
	case c.Kind == CheckRun && c.Conclusion == "CANCELLED":
		return CheckCancelled
	case failed(c.Check):
		return CheckFailed
	case c.Running():
		return CheckRunning
	case c.Conclusion == "SUCCESS":
		return CheckPassed
	}
	return CheckSkipped
}

// Groups is the group of each check among all of them: a cancelled check run that a newer run of
// the same name superseded is CheckSuperseded, not CheckCancelled.
func Groups(checks []CheckDetail) []CheckGroup {
	plain := Checks(checks)
	out := make([]CheckGroup, len(checks))
	for i, c := range checks {
		out[i] = c.Group()
		if out[i] == CheckCancelled && Superseded(c.Check, plain) {
			out[i] = CheckSuperseded
		}
	}
	return out
}

// Running is a check run that is not completed (one without a status counts as completed once it
// has a conclusion) or a pending status context.
func (c CheckDetail) Running() bool {
	if c.Kind == StatusContext {
		return c.Conclusion == "PENDING" || c.Conclusion == "EXPECTED"
	}
	if c.Status == "" {
		return c.Conclusion == ""
	}
	return c.Status != "COMPLETED"
}

// Checks drops the details, for the plans and rules that take the rollup's checks.
func Checks(in []CheckDetail) []Check {
	out := make([]Check, 0, len(in))
	for _, c := range in {
		out = append(out, c.Check)
	}
	return out
}

// RerunPlan is what a re-run sends: the distinct workflow runs in order, the failed checks counted
// (failed plan), the runs left out because they are still running (all plan), and the names of the
// counted checks that have no workflow run.
type RerunPlan struct {
	Runs          []int64
	Failed        int
	Running       int
	NotRerunnable []string
}

// PlanRerunFailed is the plan of Re-run CI on the failed checks, the list f and the popup f alike.
func PlanRerunFailed(checks []Check) RerunPlan {
	failed := failedOf(checks)
	p := RerunPlan{Runs: RerunRunIDs(failed), Failed: len(failed)}
	for _, c := range failed {
		if !c.Rerunnable() {
			p.NotRerunnable = addName(p.NotRerunnable, c.Name)
		}
	}
	return p
}

// PlanRerunFailedDone is PlanRerunFailed for checks with their status, the popup's f: the runs
// still in progress are left out and counted in Running, since GitHub refuses them and the
// re-run stops at the first refusal.
func PlanRerunFailedDone(checks []CheckDetail) RerunPlan {
	p := PlanRerunFailed(Checks(checks))
	running := runningRuns(checks)
	var runs []int64
	for _, id := range p.Runs {
		if running[id] {
			p.Running++
		} else {
			runs = append(runs, id)
		}
	}
	p.Runs = runs
	return p
}

// RunningRuns is the workflow runs with a check run that is not completed.
func RunningRuns(checks []CheckDetail) map[int64]bool { return runningRuns(checks) }

func runningRuns(checks []CheckDetail) map[int64]bool {
	running := map[int64]bool{}
	for _, c := range checks {
		if c.Rerunnable() && c.Running() {
			running[c.RunID] = true
		}
	}
	return running
}

// PlanRerunAll re-runs every workflow run of the checks whose jobs have all completed: GitHub
// refuses to re-run a run that is still in progress, so those are counted in Running instead.
func PlanRerunAll(checks []CheckDetail) RerunPlan {
	running := runningRuns(checks)
	var p RerunPlan
	seen := map[int64]bool{}
	for _, c := range checks {
		switch {
		case !c.Rerunnable():
			p.NotRerunnable = addName(p.NotRerunnable, c.Name)
		case seen[c.RunID]:
		case running[c.RunID]:
			seen[c.RunID] = true
			p.Running++
		default:
			seen[c.RunID] = true
			p.Runs = append(p.Runs, c.RunID)
		}
	}
	return p
}

func addName(names []string, n string) []string {
	if slices.Contains(names, n) {
		return names
	}
	return append(names, n)
}
