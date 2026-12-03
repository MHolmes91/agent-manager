package ui

import (
	"context"
	"errors"
	"fmt"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	tea "github.com/charmbracelet/bubbletea"
	osexec "os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCtrlCQuitsFromTheOpenPopup(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()))
	rig.open()
	rig.send(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !rig.m.effects.Quitting {
		t.Error("ctrl+c under the popup did not take the upstream quit route")
	}
}

func TestEnterRerunsTheJobThroughTheCard(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.moveTo("lint")
	rig.key("enter")
	card := prCard(t, rig.m)
	if card.c.Kind != ConfirmY {
		t.Fatalf("the card is not a y card")
	}
	if want := "Re-run CI (job): lint on acme/web#101 at abcdef0? Jobs that depend on it re-run too."; card.c.Text != want {
		t.Fatalf("card %q, want %q", card.c.Text, want)
	}
	if rig.send(chKey("enter")); len(rig.calls()) != 0 || len(rig.m.surfaces) != 2 {
		t.Fatalf("enter confirmed or closed the card: calls %v, stack %d", rig.calls(), len(rig.m.surfaces))
	}
	cmd := rig.send(chKey("y"))
	if want := "re-running lint on acme/web#101..."; prStatus(rig.m) != want {
		t.Errorf("busy status %q, want %q", prStatus(rig.m), want)
	}
	if !rig.popupOpen() || len(rig.m.surfaces) != 1 {
		t.Fatalf("after y the popup should be on top alone: %d surfaces", len(rig.m.surfaces))
	}
	if len(rig.calls()) != 0 {
		t.Fatalf("a call ran before its command did: %v", rig.calls())
	}
	rig.run(cmd)
	want := fmt.Sprintf("gh run rerun --job %d --repo acme/web", chJobID(101, "lint"))
	if got := rig.calls(); len(got) != 1 || got[0] != want {
		t.Fatalf("calls %v, want [%s]", got, want)
	}
	if got := prStatus(rig.m); got != "re-running lint on acme/web#101" {
		t.Errorf("done status %q", got)
	}
	if len(rig.m.workspace.pr.busy) != 0 {
		t.Errorf("the row is still busy: %v", rig.m.workspace.pr.busy)
	}
	if got := len(rig.heldOf("ui.prChecksRereadMsg")); got != 1 || rig.heldOf("ui.prChecksRereadMsg")[0].d != 3*time.Second {
		t.Errorf("held %v, want one checks re-read in 3s", rig.held)
	}
	if got := rig.heldOf("ui.prRereadTickMsg"); len(got) != 1 || got[0].d != 3*time.Second {
		t.Errorf("held %v, want one re-read of the list in 3s", rig.held)
	}
	if got := len(rig.rd.reads()); got != 1 {
		t.Errorf("the list was read %d times right after the write, want 1", got)
	}
	before := rig.reads()
	rig.fire("ui.prChecksRereadMsg")
	if rig.reads() != before+1 {
		t.Errorf("the 3s re-read did not read the checks again")
	}
}

func TestEnterRefusals(t *testing.T) {
	for _, c := range []struct {
		name, on, want string
		set            github.CheckSet
	}{
		{"status context", "ci/legacy", "not re-runnable: ci/legacy", chMixed()},
		{"no workflow run", "Wiz IaC", "not re-runnable: Wiz IaC", chMixed()},
		{"running job", "e2e", "job is still running", chMixed()},
		{"run still running", "unit (1)", "run still has jobs running: wait for it to finish", github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
			chCR("unit (1)", "COMPLETED", "FAILURE", 104, 10*time.Minute, time.Minute), chCR("unit (2)", "IN_PROGRESS", "", 104, 5*time.Minute, 0)}}},
	} {
		rig := newChRig(t, chOK(c.set))
		rig.open()
		rig.moveTo(c.on)
		rig.key("enter")
		if len(rig.m.surfaces) != 1 || rig.say() != c.want || len(rig.calls()) != 0 {
			t.Errorf("%s: stack %d, said %q, calls %v; want %q", c.name, len(rig.m.surfaces), rig.say(), rig.calls(), c.want)
		}
	}
	rig := newChRig(t, chOK(github.CheckSet{Head: prChecksHead}))
	rig.open()
	rig.key("enter", "f", "r")
	if rig.say() != "no completed runs to re-run" || len(rig.m.surfaces) != 1 {
		t.Errorf("empty set: said %q", rig.say())
	}
	rig.key("enter")
	if rig.say() != "no checks on this commit" {
		t.Errorf("enter on no checks said %q", rig.say())
	}
}

func TestFRerunsFailedAndRefusesWhileRunning(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	card := prCard(t, rig.m)
	want := "Re-run CI (failed): 2 workflow runs (4 failed or cancelled checks) on acme/web#101 at abcdef0?; not re-runnable: Wiz IaC, ci/legacy"
	if card.c.Text != want {
		t.Fatalf("card %q\nwant %q", card.c.Text, want)
	}
	cmd := rig.send(chKey("y"))
	if got := prStatus(rig.m); got != "re-running 2 runs on acme/web#101..." {
		t.Errorf("busy status %q", got)
	}
	rig.run(cmd)
	wantCalls := []string{"gh run rerun 101 --failed --repo acme/web", "gh run rerun 106 --failed --repo acme/web"}
	if got := rig.calls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("calls %v, want %v", got, wantCalls)
	}
	if got := prStatus(rig.m); got != "re-running 2 runs on acme/web#101" {
		t.Errorf("done status %q", got)
	}

	running := github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{
		chCR("unit (1)", "COMPLETED", "FAILURE", 104, 10*time.Minute, time.Minute), chCR("unit (2)", "IN_PROGRESS", "", 104, 5*time.Minute, 0)}}
	rig = newChRig(t, chOK(running))
	rig.open()
	rig.key("f")
	if got := rig.say(); got != "failed checks are still running; nothing to re-run yet" || len(rig.m.surfaces) != 1 {
		t.Errorf("failed run still running: said %q, stack %d", got, len(rig.m.surfaces))
	}
	rig = newChRig(t, chOK(github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{chCR("ok", "COMPLETED", "SUCCESS", 1, time.Minute, time.Second)}}))
	rig.open()
	rig.key("f")
	if got := rig.say(); got != "no failed checks" {
		t.Errorf("nothing failed: said %q", got)
	}
	rig = newChRig(t, chOK(github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{chSC("ci/legacy", "FAILURE")}}))
	rig.open()
	rig.key("f")
	if got := rig.say(); got != "no re-runnable failed checks" {
		t.Errorf("only a status context failed: said %q", got)
	}
}

func TestRRerunsAllCompletedRuns(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("r")
	want := "Re-run CI (all): 4 workflow runs on acme/web#101 at abcdef0? 2 still running are skipped; not re-runnable: Wiz IaC, ci/legacy"
	if got := prCard(t, rig.m).c.Text; got != want {
		t.Fatalf("card %q\nwant %q", got, want)
	}
	cmd := rig.send(chKey("y"))
	if got := prStatus(rig.m); got != "re-running 4 runs on acme/web#101..." {
		t.Errorf("busy status %q", got)
	}
	rig.run(cmd)
	var wantCalls []string
	for _, id := range []int{101, 104, 105, 106} {
		wantCalls = append(wantCalls, fmt.Sprintf("gh run rerun %d --repo acme/web", id))
	}
	if got := rig.calls(); !slices.Equal(got, wantCalls) {
		t.Fatalf("calls %v, want %v", got, wantCalls)
	}
	for _, c := range rig.calls() {
		if strings.Contains(c, "--failed") || strings.Contains(c, "--admin") {
			t.Errorf("r sent %q", c)
		}
	}
	rig = newChRig(t, chOK(github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{chCR("e2e", "IN_PROGRESS", "", 102, time.Minute, 0)}}))
	rig.open()
	rig.key("r")
	if got := rig.say(); got != "no completed runs to re-run" || len(rig.m.surfaces) != 1 {
		t.Errorf("everything running: said %q", got)
	}
}

func TestTheCardIsConfirmedByYAloneAndCancelledByNOrEsc(t *testing.T) {
	for _, k := range []string{"n", "esc"} {
		rig := newChRig(t, chOK(chMixed()))
		rig.open()
		rig.key("f")
		rig.key(k)
		if len(rig.m.surfaces) != 1 || rig.say() != "cancelled" || len(rig.calls()) != 0 || !rig.popupOpen() {
			t.Errorf("%s: stack %d, said %q, calls %v", k, len(rig.m.surfaces), rig.say(), rig.calls())
		}
	}
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	for _, k := range []string{"enter", "Y", "space", "f", "r", "x", "o", "j"} {
		rig.key(k)
	}
	if len(rig.m.surfaces) != 2 || len(rig.calls()) != 0 {
		t.Errorf("a key but y confirmed or closed the card: stack %d, calls %v", len(rig.m.surfaces), rig.calls())
	}
}

func TestTheCardActsOnTheJobAndHeadCapturedWhenItOpened(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.moveTo("lint")
	rig.key("enter")
	reordered := chMixed()
	slices.Reverse(reordered.Checks)
	rig.answers = []chAnswer{chOK(reordered)}
	rig.fire("ui.prChecksPollMsg")
	if len(rig.m.surfaces) != 2 {
		t.Fatalf("a read that changes nothing for the job closed the card")
	}
	rig.run(rig.send(chKey("y")))
	want := fmt.Sprintf("gh run rerun --job %d --repo acme/web", chJobID(101, "lint"))
	if got := rig.calls(); len(got) != 1 || got[0] != want {
		t.Fatalf("calls %v, want [%s]", got, want)
	}
}

func TestAReadThatLeavesNothingToRerunCancelsTheCard(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	rig.answers = []chAnswer{chOK(chRunningOnly())}
	rig.fire("ui.prChecksPollMsg")
	if len(rig.m.surfaces) != 1 || rig.say() != "confirm cancelled: PR changed" {
		t.Errorf("stack %d, said %q, want the card cancelled", len(rig.m.surfaces), rig.say())
	}
	rig.key("y")
	if len(rig.calls()) != 0 {
		t.Errorf("calls %v after the card was cancelled", rig.calls())
	}
}

func chRunningOnly() github.CheckSet {
	return github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{chCR("e2e", "IN_PROGRESS", "", 102, time.Minute, 0)}}
}

func TestAReadThatChangesThePlanRebuildsTheLineAndYSendsWhatItShows(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("r")
	finished := chMixed()
	finished.Checks[4] = chCR("e2e", "COMPLETED", "SUCCESS", 102, 3*time.Minute, time.Minute)
	rig.answers = []chAnswer{chOK(finished)}
	rig.fire("ui.prChecksPollMsg")
	line := prCard(t, rig.m).c.Text
	if !strings.Contains(line, "5 workflow runs") || !strings.Contains(line, "1 still running") {
		t.Fatalf("the line was not rebuilt: %q", line)
	}
	rig.run(rig.send(chKey("y")))
	if got := rig.calls(); len(got) != 5 || got[1] != "gh run rerun 102 --repo acme/web" {
		t.Errorf("calls %v, want the five runs the line showed", got)
	}
}

func TestStaleDataBlocksTheRerunKeysAndCancelsTheCard(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.m.workspace.pr.banner.Stale = true
	rig.key("enter", "f", "r")
	if rig.say() != "data is stale: wait for a refresh" || len(rig.m.surfaces) != 1 {
		t.Fatalf("said %q, stack %d", rig.say(), len(rig.m.surfaces))
	}
	rig.m.workspace.pr.banner.Stale = false
	rig.key("f")
	prCard(t, rig.m)
	rig.m.workspace.pr.banner.Stale = true
	rig.m.prSetData()
	if len(rig.m.surfaces) != 1 || rig.say() != "confirm cancelled: data is stale" {
		t.Errorf("stack %d, said %q, want the card cancelled by the stale banner", len(rig.m.surfaces), rig.say())
	}
	rig.key("y")
	if len(rig.calls()) != 0 {
		t.Errorf("calls %v", rig.calls())
	}
}

func TestAnUnreadablePRBlocksTheRerunKeys(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.m.workspace.pr.unreadable = map[string]bool{"acme/web#101": true}
	rig.key("f")
	if want := "could not re-read acme/web#101: writes on it wait for a read"; rig.say() != want || len(rig.m.surfaces) != 1 {
		t.Errorf("said %q, stack %d, want %q", rig.say(), len(rig.m.surfaces), want)
	}
}

func TestABusyRowRefusesASecondWriteAndHidesItsHints(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	cmd := rig.send(chKey("y"))
	if !strings.Contains(chText(rig.m), "o job") || strings.Contains(chText(rig.m), "Re-run job") {
		t.Errorf("the busy popup's footer:\n%s", chText(rig.m))
	}
	rig.key("enter", "f", "r")
	if len(rig.m.surfaces) != 1 {
		t.Fatalf("a second card opened on a busy row")
	}
	rig.run(cmd)
	if got := rig.calls(); len(got) != 2 {
		t.Errorf("calls %v, want only the first write's two", got)
	}
	if !strings.Contains(chText(rig.m), "enter Re-run job") {
		t.Errorf("the hints did not come back after the write:\n%s", chText(rig.m))
	}
	rig.key("f")
	prCard(t, rig.m)
	rig.m.workspace.pr.busy = map[string]string{"acme/web#101": "re-running"}
	rig.run(rig.send(chKey("y")))
	if len(rig.calls()) != 2 {
		t.Errorf("a write started on a row that turned busy while the card was open: %v", rig.calls())
	}
}

func TestReadOnlyHidesTheRerunKeysAndFooter(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.m.workspace.pr.cfg.ReadOnly = true
	rig.open()
	text := chText(rig.m)
	if !strings.Contains(text, "x close  o job  O run  j/k move") {
		t.Errorf("read_only footer:\n%s", text)
	}
	for _, bad := range []string{"Re-run", "enter"} {
		if strings.Contains(text, bad) {
			t.Errorf("read_only footer shows %q:\n%s", bad, text)
		}
	}
	reads := rig.reads()
	rig.key("enter", "f", "r")
	if len(rig.m.surfaces) != 1 || len(rig.calls()) != 0 || rig.say() != "" || rig.reads() != reads {
		t.Errorf("a re-run key under read_only did something: stack %d, calls %v, said %q", len(rig.m.surfaces), rig.calls(), rig.say())
	}
	rig.moveTo("lint")
	rig.key("o")
	if len(rig.calls()) != 1 {
		t.Errorf("o is a read and should work under read_only: %v", rig.calls())
	}
}

func TestAReadOnlyReloadWhileTheCardIsOpenSendsNothing(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	rig.m.workspace.pr.cfg.ReadOnly = true
	rig.run(rig.send(chKey("y")))
	if len(rig.calls()) != 0 {
		t.Errorf("a write went out under read_only: %v", rig.calls())
	}
	rig = newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	rig.m.workspace.pr.cfg.ReadOnly = true
	rig.m.prSetData()
	if len(rig.m.surfaces) != 1 {
		t.Errorf("the card survived read_only turning on")
	}
}

func TestOAndOOpenHttpsPagesOnly(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.moveTo("lint")
	rig.key("o")
	if got := rig.say(); got != "opened lint job" {
		t.Errorf("status %q", got)
	}
	url := fmt.Sprintf("https://github.com/acme/web/actions/runs/101/job/%d", chJobID(101, "lint"))
	c := rig.fake.Calls
	if len(c) != 1 || (c[0].Name != "open" && c[0].Name != "xdg-open") || len(c[0].Args) != 1 || c[0].Args[0] != url {
		t.Fatalf("calls %+v, want the opener with the job URL alone", c)
	}
	rig.key("O")
	if got := rig.say(); got != "opened Workflow 101 run" {
		t.Errorf("status %q", got)
	}
	if c := rig.fake.Calls; len(c) != 2 || c[1].Args[0] != "https://github.com/acme/web/actions/runs/101" {
		t.Fatalf("calls %+v", c)
	}
	rig.moveTo("Wiz IaC")
	rig.key("O")
	if got := rig.say(); got != "no workflow run for this check: Wiz IaC" || len(rig.fake.Calls) != 2 {
		t.Errorf("O without a run: said %q, calls %d", got, len(rig.fake.Calls))
	}
	rig.key("o")
	if got := rig.say(); got != "no page for this check: Wiz IaC" || len(rig.fake.Calls) != 2 {
		t.Errorf("o without a URL: said %q, calls %d", got, len(rig.fake.Calls))
	}
	rig.moveTo("ci/legacy")
	rig.key("O")
	if got := rig.say(); got != "no workflow run for this check: ci/legacy" {
		t.Errorf("status context O: %q", got)
	}
}

func TestOAndORefuseEveryURLThatIsNotHTTPS(t *testing.T) {
	for _, u := range []string{
		"file:///etc/passwd", "javascript:alert(1)", "http://github.com/x", "ftp://github.com/x", "data:text/html,x", "-https://github.com/x",
		"--help", "https://github.com/x\x1b[31m", "https://github.com/x\r\nfoo", "https://github.com/x y", "https:github.com", "//github.com/x", "https://",
	} {
		for _, key := range []string{"o", "O"} {
			set := github.CheckSet{Head: prChecksHead, Checks: []domain.CheckDetail{chCR("lint", "COMPLETED", "FAILURE", 101, time.Minute, time.Second)}}
			set.Checks[0].URL, set.Checks[0].RunURL = u, u
			rig := newChRig(t, chOK(set))
			rig.open()
			rig.key(key)
			if got := rig.say(); got != "error: not an https URL" {
				t.Errorf("%s %q: said %q", key, u, got)
			}
			if len(rig.fake.Calls) != 0 {
				t.Errorf("%s %q: the runner was called: %+v", key, u, rig.fake.Calls)
			}
		}
	}
}

func TestOOpenerFailureShowsItsErrorWithoutTheURL(t *testing.T) {
	rig := newChRig(t, chOK(chDone()))
	rig.fail["https://"] = &exec.Error{Name: "open", Args: []string{"https://x"}, Stderr: "no browser\nsecond", Err: errors.New("exit status 1")}
	rig.open()
	rig.run(rig.send(chKey("o")))
	if got := rig.say(); got != "error: open: no browser" {
		t.Errorf("status %q", got)
	}
}

func TestOAndOBeforeTheFirstReadOrWithNoChecks(t *testing.T) {
	rig := newChRig(t, chAnswer{err: errors.New("offline")})
	rig.open()
	rig.key("o")
	if got := rig.say(); got != "checks not read yet" || len(rig.fake.Calls) != 0 {
		t.Errorf("before the first read: %q", got)
	}
	rig = newChRig(t, chOK(github.CheckSet{Head: prChecksHead}))
	rig.open()
	rig.key("O")
	if got := rig.say(); got != "no checks on this commit" || len(rig.fake.Calls) != 0 {
		t.Errorf("no checks: %q", got)
	}
}

func TestPollingEvery15sWhileRunningAndBackoffOnFailure(t *testing.T) {
	boom := chAnswer{err: errors.New("boom\nsecond line")}
	rig := newChRig(t, chOK(chRunning()), chOK(chRunning()), boom, boom, boom, boom, chOK(chDone()))
	rig.open()
	if got := rig.polls(); !slices.Equal(got, []time.Duration{15 * time.Second}) {
		t.Fatalf("after the first read: ticks %v, want one 15s poll", got)
	}
	want := []time.Duration{15, 15, 30, 60, 60}
	for i := range want {
		rig.fire("ui.prChecksPollMsg")
		if i >= 1 && !strings.Contains(chText(rig.m), "could not read checks: boom; retrying") {
			t.Errorf("read %d: no retry message:\n%s", i+2, chText(rig.m))
		}
		if i >= 1 && strings.Contains(chText(rig.m), "second line") {
			t.Errorf("the message shows more than the first line")
		}
		if i >= 1 && !strings.Contains(chText(rig.m), "e2e") {
			t.Errorf("a failed read dropped the last checks:\n%s", chText(rig.m))
		}
		got := rig.polls()
		if len(got) != 1 || got[0] != want[i]*time.Second {
			t.Fatalf("after read %d: ticks %v, want one %v", i+2, got, want[i]*time.Second)
		}
	}
	rig.fire("ui.prChecksPollMsg")
	if got := rig.polls(); len(got) != 0 {
		t.Errorf("polling went on with nothing running: %v", got)
	}
	if strings.Contains(chText(rig.m), "could not read") || rig.reads() != 7 {
		t.Errorf("a good read did not clear the error (reads %d):\n%s", rig.reads(), chText(rig.m))
	}
}

func TestAFirstReadFailureRetriesAndShowsTheError(t *testing.T) {
	rig := newChRig(t, chAnswer{err: errors.New("offline")}, chOK(chDone()))
	rig.open()
	text := chText(rig.m)
	if !strings.Contains(text, "could not read checks: offline; retrying") {
		t.Errorf("first failure:\n%s", text)
	}
	if got := rig.polls(); !slices.Equal(got, []time.Duration{15 * time.Second}) {
		t.Fatalf("ticks %v", got)
	}
	rig.fire("ui.prChecksPollMsg")
	if !strings.Contains(chText(rig.m), "1 failed, 1 passed") {
		t.Errorf("the retry did not land:\n%s", chText(rig.m))
	}
}

func TestThePollStretchesFiveTimesUnderTheThrottle(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()))
	rig.rd.spent = 1251
	rig.open()
	if got := rig.polls(); !slices.Equal(got, []time.Duration{75 * time.Second}) {
		t.Errorf("ticks %v, want 75s", got)
	}
	rig.rd.spent = 1250
	rig.fire("ui.prChecksPollMsg")
	if got := rig.polls(); !slices.Equal(got, []time.Duration{15 * time.Second}) {
		t.Errorf("at the budget: ticks %v, want 15s", got)
	}
}

func TestRateLimitPausesUntilResetAt(t *testing.T) {
	limited := chAnswer{err: fmt.Errorf("%w: slow down", github.ErrRateLimited)}
	first := chRunning()
	first.ResetAt = chNow.Add(2 * time.Minute)
	rig := newChRig(t, chOK(first), limited, chOK(chDone()))
	rig.rd.spent = 5000
	rig.open()
	rig.fire("ui.prChecksPollMsg")
	if !strings.Contains(chText(rig.m), "rate limited, polling paused") {
		t.Errorf("no pause message:\n%s", chText(rig.m))
	}
	if got := rig.polls(); !slices.Equal(got, []time.Duration{2*time.Minute + time.Second}) {
		t.Errorf("ticks %v, want resetAt + 1s, unstretched", got)
	}
	rig.fire("ui.prChecksPollMsg")
	if strings.Contains(chText(rig.m), "rate limited") || len(rig.polls()) != 0 {
		t.Errorf("a good read did not end the pause:\n%s", chText(rig.m))
	}

	rig = newChRig(t, chOK(chRunning()), limited)
	rig.open()
	rig.fire("ui.prChecksPollMsg")
	if got := rig.polls(); !slices.Equal(got, []time.Duration{5 * time.Minute}) {
		t.Errorf("with no resetAt: ticks %v, want 5 minutes", got)
	}
	late := chRunning()
	late.ResetAt = chNow.Add(-time.Minute)
	rig = newChRig(t, chOK(late), limited)
	rig.open()
	rig.fire("ui.prChecksPollMsg")
	if got := rig.polls(); !slices.Equal(got, []time.Duration{5 * time.Minute}) {
		t.Errorf("with a resetAt in the past: ticks %v, want 5 minutes", got)
	}
}

func TestTheClockRunsWhileAChecksReadIsInFlightAndPollsAreNotRefreshes(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()))
	prGoTo(t, rig.m, "1", 101)
	cmd := rig.send(chKey("c"))
	pr := &rig.m.workspace.pr
	if pr.inflight != 1 {
		t.Fatalf("inflight %d while the read runs, want the clock on", pr.inflight)
	}
	rig.run(cmd)
	if pr.inflight != 0 || pr.reading != 0 {
		t.Errorf("inflight %d, reading %d after the answer", pr.inflight, pr.reading)
	}
	rig.fire("ui.prChecksPollMsg")
	if got := rig.say(); got != "" || pr.reading != 0 {
		t.Errorf("a poll said %q, reading %d: it must not count as a refresh", got, pr.reading)
	}
}

func TestPollChainLapsesOnClose(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()))
	rig.open()
	if len(rig.polls()) != 1 {
		t.Fatalf("no poll armed: %v", rig.held)
	}
	rig.key("x")
	reads := rig.reads()
	rig.fire("ui.prChecksPollMsg")
	if rig.reads() != reads || len(rig.held) != 0 {
		t.Errorf("a poll of a closed popup read (%d reads) or armed another (%v)", rig.reads()-reads, rig.held)
	}
	rig.key("c")
	rig.key("esc")
	rig.key("c")
	if len(rig.polls()) != 2 {
		t.Fatalf("held %v, want the polls of the second popup, closed, and the third, open", rig.held)
	}
	before := rig.reads()
	rig.fire("ui.prChecksPollMsg")
	if rig.reads() != before {
		t.Errorf("a poll of an earlier popup read for the open one")
	}
	rig.fire("ui.prChecksPollMsg")
	if rig.reads() != before+1 {
		t.Errorf("the open popup's own poll did not read")
	}
}

func TestAReadInFlightWhenThePopupClosesChangesNothingAndStopsTheClock(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()))
	prGoTo(t, rig.m, "1", 101)
	cmd := rig.send(chKey("c"))
	rig.send(chKey("x"))
	rig.run(cmd)
	if len(rig.held) != 0 || rig.m.workspace.pr.inflight != 0 || rig.popupOpen() {
		t.Errorf("held %v, inflight %d, open %t", rig.held, rig.m.workspace.pr.inflight, rig.popupOpen())
	}
}

func TestQuittingWhileAPollIsInFlight(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()))
	rig.open()
	rig.held = nil
	_, cmd := rig.m.handleMsg(rig.heldPoll())
	rig.m.effects.Quitting = true
	for _, msg := range prRunAll(cmd) {
		if _, next := rig.m.handleMsg(msg); next != nil {
			t.Errorf("the answer to a poll while quitting returned %T", next)
		}
	}
	if len(rig.held) != 0 || rig.m.workspace.pr.inflight != 0 {
		t.Errorf("held %v, inflight %d after quitting", rig.held, rig.m.workspace.pr.inflight)
	}
	_, cmd = rig.m.handleMsg(prChecksPollMsg{popup: rig.popup().id, gen: rig.m.workspace.pr.gen, poll: rig.popup().pollGen})
	if cmd != nil {
		t.Errorf("a poll tick while quitting started a read")
	}
}

func (r *chRig) heldPoll() tea.Msg {
	s := r.popup()
	return prChecksPollMsg{popup: s.id, gen: r.m.workspace.pr.gen, poll: s.pollGen}
}

func TestLeavingThePRViewDropsThePopupAndItsCard(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	rig.m.prLeave()
	if len(rig.m.surfaces) != 0 {
		t.Fatalf("%d surfaces left after leaving the view", len(rig.m.surfaces))
	}
	reads := rig.reads()
	rig.fire("ui.prChecksPollMsg")
	if rig.reads() != reads {
		t.Errorf("a poll read after the view was left")
	}
	rig.key("y")
	if len(rig.calls()) != 0 {
		t.Errorf("calls %v", rig.calls())
	}
}

func TestHeadMoveReopens(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()))
	rig.open()
	moved := prWriteResult()
	const newHead = "fedcba9876543210"
	for i := range moved.Others {
		if moved.Others[i].PR.Number == 101 {
			moved.Others[i].PR.HeadOID = newHead
		}
	}
	rig.answers = []chAnswer{chOK(github.CheckSet{Head: newHead, Checks: chDone().Checks})}
	reads := rig.reads()
	_, cmd := rig.m.handleMsg(prFetchMsg{gen: rig.m.workspace.pr.gen, poller: rig.m.workspace.pr.poller, res: moved})
	if text := chText(rig.m); !strings.Contains(text, "head moved: reopening") || strings.Contains(text, "e2e") || !strings.Contains(text, "at fedcba9") {
		t.Errorf("after the list moved the head:\n%s", text)
	}
	rig.run(cmd)
	if rig.reads() != reads+1 {
		t.Errorf("the reopen read %d times", rig.reads()-reads)
	}
	if text := chText(rig.m); strings.Contains(text, "head moved") || !strings.Contains(text, "1 failed, 1 passed") {
		t.Errorf("after the reopen:\n%s", text)
	}
}

func TestHeadMoveSeenByTheChecksReadAsksTheListAndRetries(t *testing.T) {
	ahead := github.CheckSet{Head: "ffff000011112222", Checks: chDone().Checks}
	rig := newChRig(t, chOK(ahead))
	prGoTo(t, rig.m, "1", 101)
	listReads := len(rig.rd.reads())
	rig.key("c")
	text := chText(rig.m)
	if !strings.Contains(text, "head moved: reopening") || strings.Contains(text, "lint") {
		t.Errorf("GitHub is ahead of the list:\n%s", text)
	}
	if got := rig.polls(); !slices.Equal(got, []time.Duration{15 * time.Second}) {
		t.Errorf("ticks %v, want a retry in 15s", got)
	}
	if got := len(rig.rd.reads()); got != listReads+1 {
		t.Errorf("the PR was read %d times, want the list asked once", got-listReads)
	}
}

func TestAMovedHeadCancelsTheCardAndNothingIsSent(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	moved := prWriteResult()
	for i := range moved.Others {
		if moved.Others[i].PR.Number == 101 {
			moved.Others[i].PR.HeadOID = "fedcba9876543210"
		}
	}
	_, cmd := rig.m.handleMsg(prFetchMsg{gen: rig.m.workspace.pr.gen, poller: rig.m.workspace.pr.poller, res: moved})
	if len(rig.m.surfaces) != 1 || rig.say() != "confirm cancelled: PR changed" {
		t.Fatalf("stack %d, said %q", len(rig.m.surfaces), rig.say())
	}
	rig.run(cmd)
	rig.key("y")
	if len(rig.calls()) != 0 {
		t.Errorf("calls %v", rig.calls())
	}
}

func TestAHeadMovedByTheChecksReadCancelsTheCard(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	rig.answers = []chAnswer{chOK(github.CheckSet{Head: "ffff000011112222", Checks: chMixed().Checks})}
	rig.fire("ui.prChecksPollMsg")
	if len(rig.m.surfaces) != 1 || rig.say() != "confirm cancelled: PR changed" {
		t.Errorf("stack %d, said %q", len(rig.m.surfaces), rig.say())
	}
}

func chWithout(res refresh.Result, n int) refresh.Result {
	var kept []classify.Item
	for _, it := range res.Others {
		if it.PR.Number != n {
			kept = append(kept, it)
		}
	}
	res.Others = kept
	return res
}

func TestPRLeavingTheListStopsPollingAndRefusesWrites(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()), chOK(chDone()))
	rig.open()
	_, cmd := rig.m.handleMsg(prFetchMsg{gen: rig.m.workspace.pr.gen, poller: rig.m.workspace.pr.poller, res: chWithout(prWriteResult(), 101)})
	rig.run(cmd)
	if !strings.Contains(chText(rig.m), "PR left the list") {
		t.Fatalf("no notice:\n%s", chText(rig.m))
	}
	reads := rig.reads()
	rig.fire("ui.prChecksPollMsg")
	if rig.reads() != reads || len(rig.polls()) != 0 {
		t.Errorf("polling went on after the PR left: %d reads, %v", rig.reads()-reads, rig.polls())
	}
	rig.key("enter", "f", "r")
	if rig.say() != "PR left the list" || len(rig.m.surfaces) != 1 || len(rig.calls()) != 0 {
		t.Errorf("a write key after the PR left: said %q, stack %d, calls %v", rig.say(), len(rig.m.surfaces), rig.calls())
	}
	rig.key("o")
	if len(rig.fake.Calls) != 1 {
		t.Errorf("o is a read and should still open the page: %v", rig.fake.Calls)
	}
	_, cmd = rig.m.handleMsg(prFetchMsg{gen: rig.m.workspace.pr.gen, poller: rig.m.workspace.pr.poller, res: prWriteResult()})
	rig.run(cmd)
	if strings.Contains(chText(rig.m), "PR left the list") || rig.reads() != reads+1 {
		t.Errorf("the PR came back: reads %d\n%s", rig.reads()-reads, chText(rig.m))
	}
}

func TestPRLeavingTheListCancelsAnOpenCard(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	_, cmd := rig.m.handleMsg(prFetchMsg{gen: rig.m.workspace.pr.gen, poller: rig.m.workspace.pr.poller, res: chWithout(prWriteResult(), 101)})
	rig.run(cmd)
	if len(rig.m.surfaces) != 1 || rig.say() != "confirm cancelled: PR changed" {
		t.Errorf("stack %d, said %q", len(rig.m.surfaces), rig.say())
	}
	rig.key("y")
	if len(rig.calls()) != 0 {
		t.Errorf("calls %v", rig.calls())
	}
}

func TestAFailedRerunIsReportedAndReadsOnce(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.fail["rerun 101"] = exec.Failure("HTTP 403: nope\nsecond")
	rig.open()
	rig.key("f")
	rig.run(rig.send(chKey("y")))
	if got := rig.say(); got != "error: re-run: run 101: HTTP 403: nope" {
		t.Errorf("status %q", got)
	}
	if len(rig.heldOf("ui.prChecksRereadMsg")) != 0 || len(rig.heldOf("ui.prRereadTickMsg")) != 0 {
		t.Errorf("a failed write scheduled a later read: %v", rig.held)
	}
	if len(rig.m.workspace.pr.busy) != 0 {
		t.Errorf("the row stayed busy")
	}
}

func TestPopupWritesNeverSendAdminOrBranchFlags(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.moveTo("lint")
	rig.key("enter")
	rig.run(rig.send(chKey("y")))
	rig.key("f")
	rig.m.workspace.pr.busy = nil
	rig.run(rig.send(chKey("y")))
	for _, c := range rig.calls() {
		if !strings.HasPrefix(c, "gh run rerun ") || strings.Contains(c, "--admin") || strings.Contains(c, "delete") {
			t.Errorf("unexpected call %q", c)
		}
	}
}

func TestThePopupRowsAreInertToTheListWhileOpen(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	before := prObserve(rig.m)
	for _, k := range []string{"tab", "1", "2", "j", "k", "n", "N", "a", "C", "R", "m", "x"} {
		if k == "x" {
			continue
		}
		rig.key(k)
	}
	after := prObserve(rig.m)
	if after.selected != before.selected || after.view != before.view || len(rig.calls()) != 0 {
		t.Errorf("the PR list moved under the popup: %+v -> %+v", before, after)
	}
}

func TestEveryPopupMessageOfALapsedVisitIsDropped(t *testing.T) {
	rig := newChRig(t, chOK(chRunning()))
	rig.open()
	s := rig.popup()
	read := prChecksReadMsg{popup: s.id, gen: rig.m.workspace.pr.gen - 1, seq: s.readSeq, set: chDone()}
	if _, cmd := rig.m.handleMsg(read); cmd != nil || s.set == nil || len(s.set.Checks) != 2 || strings.Contains(chText(rig.m), "1 failed, 1 passed") {
		t.Errorf("a read of an earlier visit was applied")
	}
	stale := prChecksReadMsg{popup: s.id + 1, gen: rig.m.workspace.pr.gen, seq: s.readSeq, set: chDone()}
	rig.m.handleMsg(stale)
	if strings.Contains(chText(rig.m), "1 failed, 1 passed") {
		t.Errorf("a read of another popup was applied")
	}
	old := prChecksReadMsg{popup: s.id, gen: rig.m.workspace.pr.gen, seq: s.readSeq - 1, set: chDone()}
	rig.m.handleMsg(old)
	if strings.Contains(chText(rig.m), "1 failed, 1 passed") {
		t.Errorf("an older read of this popup was applied")
	}
}

func TestPopupKeyIsListedInTheFooterOfAnyRow(t *testing.T) {
	m := prWriteModel(t)
	prGoTo(t, m, "1", 103)
	if !strings.Contains(prFooterText(m), "c checks") {
		t.Errorf("no c hint:\n%s", prFooterText(m))
	}
}

func TestOpenerArgvPerPlatform(t *testing.T) {
	const u = "https://github.com/acme/web/actions/runs/7"
	for _, c := range []struct {
		goos, browser string
		want          [][]string
	}{
		{"darwin", "", [][]string{{"open", u}}},
		{"darwin", "firefox", [][]string{{"open", u}}},
		{"windows", "", [][]string{{"rundll32", "url.dll,FileProtocolHandler", u}}},
		{"linux", "", [][]string{{"xdg-open", u}}},
		{"linux", "firefox %s:lynx", [][]string{{"firefox", u}, {"lynx", u}, {"xdg-open", u}}},
	} {
		if got := prOpenerArgv(c.goos, c.browser, u); fmt.Sprint(got) != fmt.Sprint(c.want) {
			t.Errorf("%s %q: argv %v, want %v", c.goos, c.browser, got, c.want)
		}
	}
}

func TestOpenURLTriesEachCandidateAndNeverBlamesGh(t *testing.T) {
	const u = "https://github.com/acme/web"
	notFound := &exec.Error{Name: "x", Err: osexec.ErrNotFound}
	var calls []string
	run := func(fail map[string]error) exec.Runner {
		calls = nil
		return &exec.Fake{Handler: func(name string, args []string) ([]byte, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return nil, fail[name]
		}}
	}
	if err := prOpenURL(context.Background(), run(map[string]error{"lynx": notFound}), "linux", "lynx %s", u); err != nil || len(calls) != 2 || calls[1] != "xdg-open "+u {
		t.Errorf("err %v calls %v, want lynx then xdg-open", err, calls)
	}
	err := prOpenURL(context.Background(), run(map[string]error{"xdg-open": notFound}), "linux", "", u)
	if err == nil || err.Error() != "no browser opener found" || strings.Contains(err.Error(), "gh") {
		t.Errorf("missing opener: %v", err)
	}
	err = prOpenURL(context.Background(), run(map[string]error{"rundll32": exec.Failure("denied\nmore")}), "windows", "", u)
	if err == nil || err.Error() != "denied" || calls[0] != "rundll32 url.dll,FileProtocolHandler "+u {
		t.Errorf("failing opener: %v %v", err, calls)
	}
	for _, bad := range []string{"http://x", "file:///etc/passwd", "-https://x", "https://x/\x1b"} {
		if err := prOpenURL(context.Background(), run(nil), "linux", "", bad); !errors.Is(err, github.ErrNotHTTPS) || len(calls) != 0 {
			t.Errorf("%q: err %v calls %v, want a refusal before any call", bad, err, calls)
		}
	}
}
