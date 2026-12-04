package ui

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	tea "github.com/charmbracelet/bubbletea"
)

// prPendingRig is the live PR view with a review and a write both in flight:
// ctrl+r on #101, linked and checked out, and an approve on #102. Both
// results are held, not yet delivered.
type prPendingRig struct {
	m     *Model
	diff  prDiffMsg
	write prTrackedMsg
	gen   uint64
}

func newPrPendingRig(t *testing.T, approveErr error) *prPendingRig {
	t.Helper()
	fake := &exec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		if line := name + " " + strings.Join(args, " "); !strings.HasPrefix(line, "gh api --method POST repos/acme/web/pulls/102/reviews") {
			t.Errorf("unscripted runner call: %s", line)
		}
		return nil, approveErr
	}}
	old := prNewRunner
	prNewRunner = func() exec.Runner { return fake }
	t.Cleanup(func() { prNewRunner = old })
	m := prLive(t, &prStubReader{res: prStubResult()}, fake, prTestConfig)
	data := prTestData()
	for i := range data.Others {
		data.Others[i].PR.HeadOID = prTestSHA
	}
	pr := &m.workspace.pr
	m.handleMsg(prFetchMsg{gen: pr.gen, poller: pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	m.handleMsg(prHeadsMsg{gen: pr.gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}})
	preparedView(m)
	prWireReview(t, m, &prFakeReview{})
	if got := prSelected(t, m); got != 101 {
		t.Fatalf("test setup: selected #%d, want #101", got)
	}
	_, review := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	rig := &prPendingRig{m: m, gen: pr.gen}
	rig.diff = prMsgOf[prDiffMsg](t, review)
	m.handleKey(runeKey("j"))
	m.handleKey(runeKey("a"))
	_, write := m.handleKey(runeKey("y"))
	if got := prSelected(t, m); got != 102 || write == nil {
		t.Fatalf("test setup: selected #%d, write cmd %t", got, write != nil)
	}
	rig.write = prMsgOf[prTrackedMsg](t, write)
	return rig
}

func TestRDoesNotDropAPendingReviewOrWriteResult(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"done text", nil, "approved acme/web#102"},
		{"error text", exec.Failure("HTTP 422: nope"), "error: approve: HTTP 422: nope"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rig := newPrPendingRig(t, c.err)
			m := rig.m
			_, cmd := m.handleKey(runeKey("r"))
			if cmd == nil {
				t.Fatal("r started nothing")
			}
			_, read := m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
			if m.workspace.pr.gen != rig.gen {
				t.Fatalf("r or its reload moved the generation from %d to %d", rig.gen, m.workspace.pr.gen)
			}
			if n := prTicks(prRunAll(read)); n != 0 {
				t.Fatalf("the reload started a second tick chain (%d ticks)", n)
			}
			m.handleMsg(rig.write)
			if got := prStatus(m); got != c.want {
				t.Fatalf("status %q after r, want %q", got, c.want)
			}
			m.handleMsg(rig.diff)
			if !m.workspace.pr.on || m.base != baseReview || m.review.SessionID() != prLinkedID {
				t.Fatalf("the review did not open after r: PR view %t, base %v, review %q", m.workspace.pr.on, m.base, m.review.SessionID())
			}
		})
	}
}

func TestACurrentGenTickStillRearmsAfterR(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, &exec.Fake{}, prTestConfig)
	gen := m.workspace.pr.gen
	_, cmd := m.handleKey(runeKey("r"))
	if cmd == nil {
		t.Fatal("r started nothing")
	}
	m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	_, cmd = m.handleMsg(prTickMsg{gen: gen})
	if cmd == nil || prTicks(prRunAll(cmd)) != 1 {
		t.Fatalf("a tick of the visit's generation after r did not read and re-arm (cmd %t)", cmd != nil)
	}
}
