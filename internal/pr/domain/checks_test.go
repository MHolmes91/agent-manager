package domain_test

import (
	"slices"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

func run(name, status, conclusion string, id int64) domain.CheckDetail {
	return domain.CheckDetail{Check: domain.Check{Name: name, Kind: domain.CheckRun, Conclusion: conclusion, RunID: id}, Status: status}
}

func ctxCheck(name, state string) domain.CheckDetail {
	return domain.CheckDetail{Check: domain.Check{Name: name, Kind: domain.StatusContext, Conclusion: state}}
}

func TestChecksPlan_AllSkipsRunningRuns(t *testing.T) {
	checks := []domain.CheckDetail{
		run("build", "COMPLETED", "SUCCESS", 101),
		run("lint", "COMPLETED", "FAILURE", 102),
		run("test (1)", "COMPLETED", "SUCCESS", 103),
		run("test (2)", "IN_PROGRESS", "", 103),
		run("e2e", "QUEUED", "", 104),
		run("lint again", "COMPLETED", "FAILURE", 102),
	}
	p := domain.PlanRerunAll(checks)
	if !slices.Equal(p.Runs, []int64{101, 102}) {
		t.Errorf("runs %v, want [101 102]: completed runs only, distinct, in order", p.Runs)
	}
	if p.Running != 2 {
		t.Errorf("running %d, want 2 (runs 103 and 104 are not completed)", p.Running)
	}
	if len(p.NotRerunnable) != 0 {
		t.Errorf("not re-runnable %v, want none", p.NotRerunnable)
	}
}

func TestChecksPlan_FailedSharesListFPlan(t *testing.T) {
	details := []domain.CheckDetail{
		run("build", "COMPLETED", "SUCCESS", 101),
		run("lint", "COMPLETED", "FAILURE", 102),
		run("types", "COMPLETED", "TIMED_OUT", 102),
		run("boot", "COMPLETED", "STARTUP_FAILURE", 105),
		run("wiz", "COMPLETED", "FAILURE", 0),
		ctxCheck("ci/legacy", "ERROR"),
		run("e2e", "IN_PROGRESS", "", 106),
	}
	pr := domain.PR{Checks: domain.Checks(details)}
	popup := domain.PlanRerunFailed(domain.Checks(details))
	list := domain.PlanRerunFailed(pr.Checks)
	if !slices.Equal(popup.Runs, list.Runs) || popup.Failed != list.Failed || !slices.Equal(popup.NotRerunnable, list.NotRerunnable) {
		t.Fatalf("popup plan %+v differs from the list f plan %+v", popup, list)
	}
	if want := domain.RerunRunIDs(domain.FailedChecks(pr)); !slices.Equal(list.Runs, want) {
		t.Errorf("plan runs %v, want the list f runs %v", list.Runs, want)
	}
	if !slices.Equal(list.Runs, []int64{102, 105}) || list.Failed != 5 {
		t.Errorf("plan %+v, want runs [102 105] and 5 failed checks", list)
	}
}

func TestChecksPlan_NotRerunnableListed(t *testing.T) {
	details := []domain.CheckDetail{
		run("Wiz IaC", "COMPLETED", "FAILURE", 0),
		run("Wiz IaC", "COMPLETED", "FAILURE", 0),
		run("Wiz Secrets", "COMPLETED", "SUCCESS", 0),
		ctxCheck("ci/legacy", "FAILURE"),
		run("lint", "COMPLETED", "FAILURE", 7),
	}
	failed := domain.PlanRerunFailed(domain.Checks(details))
	if want := []string{"Wiz IaC", "ci/legacy"}; !slices.Equal(failed.NotRerunnable, want) {
		t.Errorf("failed plan not re-runnable %v, want %v", failed.NotRerunnable, want)
	}
	all := domain.PlanRerunAll(details)
	if want := []string{"Wiz IaC", "Wiz Secrets", "ci/legacy"}; !slices.Equal(all.NotRerunnable, want) {
		t.Errorf("all plan not re-runnable %v, want %v", all.NotRerunnable, want)
	}
	if !slices.Equal(all.Runs, []int64{7}) {
		t.Errorf("all plan runs %v, want [7]", all.Runs)
	}
}

func TestCheckDetail_Groups(t *testing.T) {
	cases := []struct {
		c    domain.CheckDetail
		want domain.CheckGroup
	}{
		{run("a", "COMPLETED", "SUCCESS", 1), domain.CheckPassed},
		{run("a", "COMPLETED", "FAILURE", 1), domain.CheckFailed},
		{run("a", "COMPLETED", "TIMED_OUT", 1), domain.CheckFailed},
		{run("a", "COMPLETED", "STARTUP_FAILURE", 1), domain.CheckFailed},
		{run("a", "COMPLETED", "SKIPPED", 1), domain.CheckSkipped},
		{run("a", "COMPLETED", "NEUTRAL", 1), domain.CheckSkipped},
		{run("a", "COMPLETED", "CANCELLED", 1), domain.CheckCancelled},
		{run("a", "COMPLETED", "STALE", 1), domain.CheckSkipped},
		{run("a", "QUEUED", "", 1), domain.CheckRunning},
		{run("a", "IN_PROGRESS", "", 1), domain.CheckRunning},
		{run("a", "PENDING", "", 1), domain.CheckRunning},
		{run("a", "WAITING", "", 1), domain.CheckRunning},
		{run("a", "", "", 1), domain.CheckRunning},
		{run("a", "", "SUCCESS", 1), domain.CheckPassed},
		{ctxCheck("c", "SUCCESS"), domain.CheckPassed},
		{ctxCheck("c", "FAILURE"), domain.CheckFailed},
		{ctxCheck("c", "ERROR"), domain.CheckFailed},
		{ctxCheck("c", "PENDING"), domain.CheckRunning},
		{ctxCheck("c", "EXPECTED"), domain.CheckRunning},
	}
	for _, c := range cases {
		if got := c.c.Group(); got != c.want {
			t.Errorf("%s %q %q: group %v, want %v", c.c.Kind, c.c.Status, c.c.Conclusion, got, c.want)
		}
	}
}

func TestFailedSet_IncludesCancelled(t *testing.T) {
	pr := domain.PR{Checks: []domain.Check{
		{Name: "a", Kind: domain.CheckRun, Conclusion: "CANCELLED", RunID: 1},
		{Name: "b", Kind: domain.CheckRun, Conclusion: "FAILURE", RunID: 2},
		{Name: "c", Kind: domain.CheckRun, Conclusion: "SUCCESS", RunID: 3},
		{Name: "d", Kind: domain.StatusContext, Conclusion: "CANCELLED"},
	}}
	got := domain.FailedChecks(pr)
	if len(got) != 2 || got[0].Name != "a" || got[1].Name != "b" {
		t.Errorf("failed %+v, want the cancelled and the failed check run, no status context", got)
	}
}

func TestPlanRerunFailed_CancelledRunIncluded(t *testing.T) {
	details := []domain.CheckDetail{
		run("e2e", "COMPLETED", "CANCELLED", 201),
		run("lint", "COMPLETED", "FAILURE", 202),
		run("build", "COMPLETED", "SUCCESS", 203),
	}
	p := domain.PlanRerunFailed(domain.Checks(details))
	if !slices.Equal(p.Runs, []int64{201, 202}) || p.Failed != 2 {
		t.Errorf("plan %+v, want the cancelled run 201 with the failed run 202", p)
	}
	if d := domain.PlanRerunFailedDone(details); !slices.Equal(d.Runs, p.Runs) {
		t.Errorf("popup plan %+v, want the same runs", d)
	}
}

func TestFailedSet_CancelledSupersededByNewerRunNotFailed(t *testing.T) {
	pr := domain.PR{Checks: []domain.Check{
		{Name: "deploy", Kind: domain.CheckRun, Conclusion: "CANCELLED", RunID: 10},
		{Name: "deploy", Kind: domain.CheckRun, Conclusion: "SUCCESS", RunID: 11},
		{Name: "lint", Kind: domain.CheckRun, Conclusion: "FAILURE", RunID: 11},
	}}
	if got := domain.FailedChecks(pr); len(got) != 1 || got[0].Name != "lint" {
		t.Errorf("failed %+v, want only lint: the cancelled deploy of run 10 was superseded by run 11", got)
	}
	if !domain.Superseded(pr.Checks[0], pr.Checks) || domain.Superseded(pr.Checks[2], pr.Checks) {
		t.Error("Superseded is wrong")
	}
}

func TestFailedSet_CancelledWithoutNewerRunStillFailed(t *testing.T) {
	pr := domain.PR{Checks: []domain.Check{
		{Name: "deploy", Kind: domain.CheckRun, Conclusion: "SUCCESS", RunID: 9},
		{Name: "deploy", Kind: domain.CheckRun, Conclusion: "CANCELLED", RunID: 10},
		{Name: "other", Kind: domain.CheckRun, Conclusion: "SUCCESS", RunID: 12},
		{Name: "deploy", Kind: domain.StatusContext, Conclusion: "SUCCESS"},
	}}
	if got := domain.FailedChecks(pr); len(got) != 1 || got[0].RunID != 10 {
		t.Errorf("failed %+v, want the cancelled deploy of run 10: no newer run has a deploy", got)
	}
}

func TestFailedSet_CancelledNewerSameNameInProgressStillSuperseded(t *testing.T) {
	details := []domain.CheckDetail{
		run("deploy", "COMPLETED", "CANCELLED", 10),
		run("deploy", "IN_PROGRESS", "", 11),
	}
	if got := domain.FailedChecks(domain.PR{Checks: domain.Checks(details)}); len(got) != 0 {
		t.Errorf("failed %+v, want none: the newer deploy is still running", got)
	}
	if g := domain.Groups(details); g[0] != domain.CheckSuperseded || g[1] != domain.CheckRunning {
		t.Errorf("groups %v, want superseded and running", g)
	}
	if g := domain.Groups(details[:1]); g[0] != domain.CheckCancelled {
		t.Errorf("alone: group %v, want cancelled", g)
	}
}

func TestPlanRerunFailed_ExcludesSupersededCancelled(t *testing.T) {
	details := []domain.CheckDetail{
		run("deploy", "COMPLETED", "CANCELLED", 10),
		run("deploy", "COMPLETED", "FAILURE", 11),
		run("e2e", "COMPLETED", "CANCELLED", 12),
	}
	p := domain.PlanRerunFailed(domain.Checks(details))
	if !slices.Equal(p.Runs, []int64{11, 12}) || p.Failed != 2 {
		t.Errorf("plan %+v, want runs 11 and 12, never the superseded run 10", p)
	}
	if d := domain.PlanRerunFailedDone(details); !slices.Equal(d.Runs, []int64{11, 12}) {
		t.Errorf("popup plan %+v", d)
	}
}
