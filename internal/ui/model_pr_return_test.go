package ui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// prViewSnap is everything of the PR view a diff opened from it must leave
// exactly as it was.
type prViewSnap struct {
	on        bool
	gen       uint64
	selected  int
	view      list.View
	query     string
	searching bool
	hidden    bool
	status    string
	visible   int
}

func prSnapOf(m *Model) prViewSnap {
	pr := &m.workspace.pr
	snap := prViewSnap{
		on: pr.on, gen: pr.gen, view: pr.list.View(), query: pr.list.Query(), searching: pr.list.Searching(),
		hidden: pr.list.ShowHidden(), status: pr.list.Status(), visible: pr.list.Visible(),
	}
	if item, _, ok := pr.list.Selected(); ok {
		snap.selected = item.PR.Number
	}
	return snap
}

// prReviewOpen presses ctrl+r on the linked #101 and delivers the diff, so
// the review is the base screen and the PR view is on beneath it.
func prReviewOpen(t *testing.T) *Model {
	t.Helper()
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	m.handleMsg(prMsgOf[prDiffMsg](t, cmd))
	if m.base != baseReview || !m.workspace.pr.on {
		t.Fatalf("test setup: base %v, PR view %t", m.base, m.workspace.pr.on)
	}
	return m
}

func TestCtrlRKeepsPRModeOnAndEscReturnsToThePRView(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	before := prSnapOf(m)
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	m.handleMsg(prMsgOf[prDiffMsg](t, cmd))
	if m.base != baseReview || !m.workspace.pr.on || m.prActive() {
		t.Fatalf("with the diff open: base %v, PR view on %t, active %t", m.base, m.workspace.pr.on, m.prActive())
	}
	m.handleKey(key("esc"))
	if m.base != baseList || !m.prActive() {
		t.Fatalf("esc in the review: base %v, PR view active %t", m.base, m.prActive())
	}
	if after := prSnapOf(m); !reflect.DeepEqual(after, before) {
		t.Fatalf("the view after the diff:\n%+v\nwant it as left:\n%+v", after, before)
	}
	for _, row := range []string{"#101", "#102", "#103"} {
		prRowY(t, m, row)
	}
	if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "Fix the flaky login test") {
		t.Fatalf("the PR rows are not painted:\n%s", frame)
	}
	m.handleKey(key("esc"))
	if m.workspace.pr.on || m.base != baseList {
		t.Fatalf("esc in the PR view: on %t, base %v", m.workspace.pr.on, m.base)
	}
}

func TestQInTheReviewReturnsToThePRViewToo(t *testing.T) {
	m := prReviewOpen(t)
	m.handleKey(runeKey("q"))
	if m.base != baseList || !m.prActive() || m.effects.Quitting {
		t.Fatalf("q in the review: base %v, active %t, quitting %t", m.base, m.prActive(), m.effects.Quitting)
	}
}

func TestRowsKeepCursorTabAndQueryAcrossTheReview(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	m.handleKey(runeKey("/"))
	prSearchType(m, "e")
	m.handleKey(key("enter"))
	m.handleKey(runeKey("H"))
	m.handleKey(runeKey("j"))
	m.handleKey(runeKey("k"))
	before := prSnapOf(m)
	if before.query != "e" || before.searching || before.selected != 101 || before.view != list.Others {
		t.Fatalf("test setup: %+v", before)
	}
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	m.handleMsg(prMsgOf[prDiffMsg](t, cmd))
	if m.base != baseReview {
		t.Fatal("the diff did not open")
	}
	m.handleKey(key("esc"))
	after := prSnapOf(m)
	before.status = ""
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("after the diff:\n%+v\nwant:\n%+v", after, before)
	}
}

func TestOwnTabAndCursorSurviveAReviewOpenedFromTheOthersTab(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	msg := prMsgOf[prDiffMsg](t, cmd)
	m.handleKey(runeKey("j"))
	if prSelected(t, m) != 102 {
		t.Fatal("test setup: the cursor did not move")
	}
	m.handleMsg(msg)
	m.handleKey(key("esc"))
	if got := prSelected(t, m); got != 102 || !m.prActive() {
		t.Fatalf("selected #%d, active %t; want the row the user left on #102", got, m.prActive())
	}
}

func TestAStatusLineOfTheReviewStartDoesNotOutliveIt(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	m.workspace.pr.list.SetStatus("checking add-rate-limiting for #101...")
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	m.handleMsg(prMsgOf[prDiffMsg](t, cmd))
	m.handleKey(key("esc"))
	if got := prStatus(m); got != "" {
		t.Fatalf("status %q after returning, want none", got)
	}
}

func TestAnswersLandingDuringTheReviewApplyOnce(t *testing.T) {
	rig := newPrPendingRig(t, nil)
	m, pr := rig.m, &rig.m.workspace.pr
	m.handleMsg(rig.diff)
	if m.base != baseReview || !pr.on || pr.gen != rig.gen {
		t.Fatalf("test setup: base %v, on %t, gen %d want %d", m.base, pr.on, pr.gen, rig.gen)
	}
	if prSelected(t, m) != 102 || len(pr.busy) == 0 {
		t.Fatalf("test setup: selected #%d, busy %v", prSelected(t, m), pr.busy)
	}
	data := prTestData()
	data.Others[1].PR.Title = "Add rate limiting v2"
	data.Others = append(data.Others, classify.Item{PR: prTestPR(104, "Fresh arrival"), State: classify.NewDirect})
	m.handleMsg(prFetchMsg{gen: pr.gen, poller: pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	m.handleMsg(rig.write)
	if m.base != baseReview || pr.gen != rig.gen || !pr.on {
		t.Fatalf("an answer disturbed the screen: base %v, gen %d want %d, on %t", m.base, pr.gen, rig.gen, pr.on)
	}
	if len(pr.busy) != 0 {
		t.Fatalf("the write's row is still busy: %v", pr.busy)
	}
	m.handleKey(key("esc"))
	if got := prSelected(t, m); got != 102 || !m.prActive() {
		t.Fatalf("selected #%d, active %t; want the cursor row unchanged", got, m.prActive())
	}
	text := prFrameText(m)
	if strings.Count(text, "Fresh arrival") != 1 || strings.Count(text, "Add rate limiting") != 1 || strings.Count(text, "v2") != 1 {
		t.Fatalf("the fetch was not applied exactly once:\n%s", text)
	}
	if got := prStatus(m); got != "approved acme/web#102" {
		t.Fatalf("status %q, want the write's answer once", got)
	}
}

func TestNoReadStartsWhileTheReviewIsOpen(t *testing.T) {
	rd := &prStubReader{res: prStubResult()}
	m := prLive(t, rd, &exec.Fake{}, prTestConfig)
	data := prTestData()
	data.Others[0].PR.HeadOID = prTestSHA
	pr := &m.workspace.pr
	m.handleMsg(prFetchMsg{gen: pr.gen, poller: pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	m.handleMsg(prHeadsMsg{gen: pr.gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}})
	preparedView(m)
	prWireReview(t, m, &prFakeReview{})
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	m.handleMsg(prMsgOf[prDiffMsg](t, cmd))
	if m.base != baseReview || !pr.on {
		t.Fatalf("test setup: base %v, on %t", m.base, pr.on)
	}
	fetches, updates := rd.counts()
	_, cmd = m.handleMsg(prTickMsg{gen: pr.gen})
	msgs := prRunAll(cmd)
	if prTicks(msgs) != 1 || prFetches(msgs) != 0 {
		t.Fatalf("a tick under the review: %d ticks, %d fetches; want 1 and 0", prTicks(msgs), prFetches(msgs))
	}
	if f, u := rd.counts(); f != fetches || u != updates {
		t.Fatalf("a read reached GitHub under the review: fetches %d->%d, updates %d->%d", fetches, f, updates, u)
	}
	m.handleKey(key("esc"))
	_, cmd = m.handleMsg(prTickMsg{gen: pr.gen})
	msgs = prRunAll(cmd)
	if prTicks(msgs) != 1 || prFetches(msgs) != 1 {
		t.Fatalf("a tick back in the view: %d ticks, %d fetches; want 1 and 1", prTicks(msgs), prFetches(msgs))
	}
}

func TestEnterStillLeavesThePRViewAndShiftPComesBack(t *testing.T) {
	m := prLinkedModel(t)
	m.handleKey(key("enter"))
	if m.workspace.pr.on || m.prActive() {
		t.Fatalf("enter stayed in the PR view: on %t", m.workspace.pr.on)
	}
	m.handleKey(prToggleKey(m))
	if !m.prActive() {
		t.Fatal("shift+p did not bring the PR view back")
	}
}

func TestKeysAreNotRoutedToThePRListWhileTheReviewIsOpen(t *testing.T) {
	for _, msg := range prSweepKeys() {
		name := keybind.Normalize(msg.String())
		m := prReviewOpen(t)
		before := prSnapOf(m)
		m.handleKey(msg)
		if m.base == baseList && !m.prActive() && !m.focused() && !m.effects.Quitting {
			t.Errorf("%q (alt %t) closed the review onto the plain rail", name, msg.Alt)
		}
		if after := prSnapOf(m); !reflect.DeepEqual(after, before) {
			t.Errorf("%q (alt %t) reached the PR list:\n%+v\nwant\n%+v", name, msg.Alt, after, before)
		}
	}
}
