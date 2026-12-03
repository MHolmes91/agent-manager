package ui

import (
	"context"
	"errors"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/prstate"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const prMarksSHA = "fedcba9876543210fedcba9876543210fedcba98"

// prMarksReader is a stub read of #101, #102 and #103, each with a head.
func prMarksReader() *prStubReader {
	var prs []domain.PR
	for _, p := range []domain.PR{prTestPR(101, "Fix the flaky login test"), prTestPR(102, "Add rate limiting"), prTestPR(103, "Bump the toolchain")} {
		p.HeadOID = prMarksSHA
		prs = append(prs, p)
	}
	return &prStubReader{res: github.Result{PRs: prs}}
}

// prMarksModel is the PR view over the real state store under dir, read
// once by a poller that classifies with the store's handled marks.
func prMarksModel(t *testing.T, dir string, rd *prStubReader) *Model {
	t.Helper()
	prWire(t, prWriteConfig(t, prTestConfig), rd, &exec.Fake{})
	prNewPoller = func(cfg prconfig.Config, h func(domain.PR) classify.Mark) *refresh.Poller {
		return refresh.NewPoller(rd, &exec.Fake{}, cfg, refresh.WithHandled(h))
	}
	oldHeads := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { return nil }
	t.Cleanup(func() { prReadHeads = oldHeads })
	m := shotModel()
	m.services.configDir = dir
	m.prefs.glyphMode = presentation.GlyphModeBasic
	m.selectSessionRow(t, "notes")
	preparedView(m)
	_, cmd := m.handleKey(prToggleKey(m))
	_, cmd = m.handleMsg(prMsgOf[prConfigMsg](t, cmd))
	m.handleMsg(prMsgOf[prFetchMsg](t, cmd))
	if rows := len(m.workspace.pr.others) + len(m.workspace.pr.own); m.workspace.pr.store == nil || rows == 0 {
		t.Fatalf("test setup: store %t, %d rows", m.workspace.pr.store != nil, rows)
	}
	return m
}

func prOpenState(t *testing.T, dir string) *prstate.Store {
	t.Helper()
	st, err := prstate.Open(filepath.Join(dir, "pr"))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func prSelectNumber(t *testing.T, m *Model, n int) {
	t.Helper()
	l := m.workspace.pr.list
	for i := 0; i < l.Visible(); i++ {
		if item, _, ok := l.Selected(); ok && item.PR.Number == n {
			return
		}
		l.Key("j")
	}
	t.Fatalf("#%d is not shown:\n%s", n, prFrameText(m))
}

// prDeliver runs cmd and hands every message it yields back to the model.
func prDeliver(t *testing.T, m *Model, cmd tea.Cmd) []tea.Msg {
	t.Helper()
	msgs := prRunAll(cmd)
	for _, msg := range msgs {
		if msg != nil {
			m.handleMsg(msg)
		}
	}
	return msgs
}

func prShown(m *Model, n int) bool {
	l := m.workspace.pr.list
	saved := *l
	defer func() { *l = saved }()
	for i := 0; i < l.Visible(); i++ {
		if item, _, ok := l.Selected(); ok && item.PR.Number == n {
			return true
		}
		l.Key("j")
	}
	return false
}

func prStateOf(m *Model, n int) classify.State {
	for _, items := range [][]classify.Item{m.workspace.pr.others, m.workspace.pr.own} {
		for _, it := range items {
			if it.PR.Number == n {
				return it.State
			}
		}
	}
	return ""
}

func prFooterText(m *Model) string { return ansi.Strip(m.footer().Text) }

func prWithRunner(t *testing.T, run exec.Runner) {
	t.Helper()
	old := prNewRunner
	prNewRunner = func() exec.Runner { return run }
	t.Cleanup(func() { prNewRunner = old })
}

func prOneRow(t *testing.T, n int) *Model {
	t.Helper()
	m := prModel(t)
	m.workspace.pr.list.SetData(list.Data{Others: []classify.Item{{PR: prTestPR(n, "Open me"), State: classify.NewDirect}}})
	return m
}

func TestOOpensTheBrowserWithArgvOnly(t *testing.T) {
	fake := &exec.Fake{Script: []exec.Result{{}}}
	prWithRunner(t, fake)
	m := prOneRow(t, 12)
	if !strings.Contains(prFooterText(m), "o open") {
		t.Fatalf("no o hint:\n%s", prFooterText(m))
	}
	m.workspace.pr.list.SetStatus("kept")
	_, cmd := m.handleKey(runeKey("o"))
	if cmd == nil || len(fake.Calls) != 0 {
		t.Fatalf("o: cmd %t, calls on Update %d", cmd != nil, len(fake.Calls))
	}
	prDeliver(t, m, cmd)
	if len(fake.Calls) != 1 || fake.Calls[0].Name != "gh" || !reflect.DeepEqual(fake.Calls[0].Args, []string{"pr", "view", "12", "--repo", "acme/web", "--web"}) {
		t.Fatalf("calls %+v", fake.Calls)
	}
	if got := m.workspace.pr.list.Status(); got != "" {
		t.Fatalf("a successful open says %q", got)
	}
}

func TestOErrorSaysErrorOpen(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{exec.Failure("GraphQL: Could not resolve to a PullRequest\nsecond line"), "error: open: GraphQL: Could not resolve to a PullRequest"},
		{&exec.Error{Name: "gh", Args: []string{"pr", "view"}, Err: osexec.ErrNotFound}, "error: open: gh is not installed"},
	} {
		prWithRunner(t, &exec.Fake{Script: []exec.Result{{Err: tc.err}}})
		m := prOneRow(t, 12)
		_, cmd := m.handleKey(runeKey("o"))
		prDeliver(t, m, cmd)
		if got := m.workspace.pr.list.Status(); got != tc.want {
			t.Errorf("status %q, want %q", got, tc.want)
		}
	}
}

func TestDMarksHandledAndMovesTheRowAndSaysSo(t *testing.T) {
	dir := t.TempDir()
	rd := prMarksReader()
	m := prMarksModel(t, dir, rd)
	prSelectNumber(t, m, 102)
	if !strings.Contains(prFooterText(m), "d handled") {
		t.Fatalf("no d hint:\n%s", prFooterText(m))
	}
	fetches, updates := rd.counts()
	_, cmd := m.handleKey(runeKey("d"))
	if got := m.workspace.pr.list.Status(); got != "handled: behind h until something new happens" {
		t.Fatalf("d says %q", got)
	}
	msgs := prDeliver(t, m, cmd)
	if n := prFetches(msgs); n != 0 {
		t.Fatalf("d started %d fetches", n)
	}
	if f, u := rd.counts(); f != fetches || u != updates {
		t.Fatalf("d read GitHub: %d/%d -> %d/%d", fetches, updates, f, u)
	}
	if got := prStateOf(m, 102); got != classify.Handled {
		t.Fatalf("#102 is %q, want handled", got)
	}
	if prShown(m, 102) {
		t.Fatalf("#102 still shows without h:\n%s", prFrameText(m))
	}
	if got := m.workspace.pr.list.Status(); got != "handled: behind h until something new happens" {
		t.Fatalf("after the write the status is %q", got)
	}
	m.handleKey(runeKey("h"))
	prSelectNumber(t, m, 102)
	if !strings.Contains(prFrameText(m), "HANDLED") {
		t.Fatalf("no HANDLED group:\n%s", prFrameText(m))
	}
	mark, ok := prOpenState(t, dir).Handled()["acme/web#102"]
	if !ok || mark.Head != prMarksSHA || mark.At.IsZero() {
		t.Fatalf("saved mark %+v %t", mark, ok)
	}
}

func TestDAgainClearsTheMark(t *testing.T) {
	dir := t.TempDir()
	m := prMarksModel(t, dir, prMarksReader())
	before := prStateOf(m, 102)
	prSelectNumber(t, m, 102)
	_, cmd := m.handleKey(runeKey("d"))
	prDeliver(t, m, cmd)
	m.handleKey(runeKey("h"))
	prSelectNumber(t, m, 102)
	if !strings.Contains(prFooterText(m), "d unhandle") {
		t.Fatalf("a handled row does not offer unhandle:\n%s", prFooterText(m))
	}
	_, cmd = m.handleKey(runeKey("d"))
	if got := m.workspace.pr.list.Status(); got != "handled mark cleared" {
		t.Fatalf("d again says %q", got)
	}
	prDeliver(t, m, cmd)
	if got := prStateOf(m, 102); got != before {
		t.Fatalf("#102 is %q, want %q again", got, before)
	}
	if _, ok := prOpenState(t, dir).Handled()["acme/web#102"]; ok {
		t.Fatal("the mark is still saved")
	}
}

func TestHHidesAndHShowsHiddenWithBadge(t *testing.T) {
	dir := t.TempDir()
	m := prMarksModel(t, dir, prMarksReader())
	prSelectNumber(t, m, 102)
	if !strings.Contains(prFooterText(m), "H hide") {
		t.Fatalf("no H hint:\n%s", prFooterText(m))
	}
	_, cmd := m.handleKey(runeKey("H"))
	if cmd == nil {
		t.Fatal("H returned no write")
	}
	prDeliver(t, m, cmd)
	if got := m.workspace.pr.list.Status(); got != "" {
		t.Fatalf("H says %q, want nothing", got)
	}
	if prShown(m, 102) {
		t.Fatalf("#102 shows after H:\n%s", prFrameText(m))
	}
	if !prOpenState(t, dir).Hidden()["acme/web#102"] {
		t.Fatal("the hidden flag is not saved")
	}
	m.handleKey(runeKey("h"))
	prSelectNumber(t, m, 102)
	if line := strings.TrimSpace(prRowLine(t, m, "#102")); !strings.HasSuffix(line, "H") {
		t.Fatalf("the shown hidden row has no badge: %q", line)
	}
	if !strings.Contains(prFooterText(m), "H unhide") {
		t.Fatalf("a hidden row does not offer unhide:\n%s", prFooterText(m))
	}
	_, cmd = m.handleKey(runeKey("H"))
	prDeliver(t, m, cmd)
	m.handleKey(runeKey("h"))
	if !prShown(m, 102) || len(prOpenState(t, dir).Hidden()) != 0 {
		t.Fatalf("unhide: shown %t, saved %v", prShown(m, 102), prOpenState(t, dir).Hidden())
	}
}

func TestUUnlinksOnlyThisPRAndLeavesATombstone(t *testing.T) {
	dir := t.TempDir()
	st := prOpenState(t, dir)
	for _, key := range []string{"acme/web#101", "acme/web#102"} {
		if err := st.SetLink(key, "notes"); err != nil {
			t.Fatal(err)
		}
	}
	m := prMarksModel(t, dir, prMarksReader())
	prSelectNumber(t, m, 101)
	if !strings.Contains(prFooterText(m), "u unlink") {
		t.Fatalf("no u hint on a linked row:\n%s", prFooterText(m))
	}
	_, cmd := m.handleKey(runeKey("u"))
	if got := m.workspace.pr.list.Status(); got != "unlinked" {
		t.Fatalf("u says %q", got)
	}
	prDeliver(t, m, cmd)
	if got := m.workspace.pr.list.Status(); got != "unlinked" {
		t.Fatalf("after the write the status is %q", got)
	}
	links := prOpenState(t, dir).Links()
	if id, ok := links["acme/web#101"]; !ok || id != "" || links["acme/web#102"] != "notes" {
		t.Fatalf("links %v", links)
	}
	prSelectNumber(t, m, 101)
	if _, sess, _ := m.workspace.pr.list.Selected(); sess != list.SessionNone {
		t.Fatalf("#101 still shows session %d", sess)
	}
	prSelectNumber(t, m, 102)
	if _, sess, _ := m.workspace.pr.list.Selected(); sess == list.SessionNone {
		t.Fatal("#102 lost its session")
	}
}

func TestUWithoutASessionSaysNoSessionLinked(t *testing.T) {
	dir := t.TempDir()
	m := prMarksModel(t, dir, prMarksReader())
	prSelectNumber(t, m, 103)
	if strings.Contains(prFooterText(m), "u unlink") {
		t.Fatalf("u is hinted without a session:\n%s", prFooterText(m))
	}
	if _, cmd := m.handleKey(runeKey("u")); cmd != nil {
		t.Fatal("u without a session returned work")
	}
	if got := m.workspace.pr.list.Status(); got != "no session linked" {
		t.Fatalf("u says %q", got)
	}
	if links := prOpenState(t, dir).Links(); len(links) != 0 {
		t.Fatalf("links %v", links)
	}
}

func TestMarksSurviveARestart(t *testing.T) {
	dir := t.TempDir()
	m := prMarksModel(t, dir, prMarksReader())
	prSelectNumber(t, m, 101)
	_, cmd := m.handleKey(runeKey("d"))
	prDeliver(t, m, cmd)
	prSelectNumber(t, m, 102)
	_, cmd = m.handleKey(runeKey("H"))
	prDeliver(t, m, cmd)
	prSelectNumber(t, m, 103)
	m.handleKey(runeKey("l"))
	for _, r := range "notes" {
		m.handleKey(runeKey(string(r)))
	}
	_, cmd = m.handleKey(key("enter"))
	prDeliver(t, m, cmd)

	again := prMarksModel(t, dir, prMarksReader())
	if got := prStateOf(again, 101); got != classify.Handled {
		t.Fatalf("#101 is %q after a restart, want handled", got)
	}
	if prShown(again, 101) || prShown(again, 102) {
		t.Fatalf("a mark did not survive:\n%s", prFrameText(again))
	}
	prSelectNumber(t, again, 103)
	if _, sess, _ := again.workspace.pr.list.Selected(); sess == list.SessionNone {
		t.Fatal("the link did not survive")
	}
	if r := again.workspace.pr.resolved["acme/web#103"]; r.SessionID != "notes" || r.Source != link.SourceExplicit {
		t.Fatalf("resolution %+v", r)
	}
}

// Every key that changes the state hands the write to a cmd: on Update the
// store is not called at all, not even to read it.
func TestNoStateWriteOnTheUpdatePath(t *testing.T) {
	for _, tc := range []struct {
		name  string
		keys  []tea.KeyMsg
		wrote func(f *prFakeStore) bool
	}{
		{"d", []tea.KeyMsg{runeKey("d")}, func(f *prFakeStore) bool { return len(f.handledSets()) == 1 }},
		{"H", []tea.KeyMsg{runeKey("H")}, func(f *prFakeStore) bool { return len(f.hiddenSets()) == 1 }},
		{"u", []tea.KeyMsg{runeKey("u")}, func(f *prFakeStore) bool {
			sets, _ := f.writes()
			return reflect.DeepEqual(sets, [][2]string{{"acme/web#101", ""}})
		}},
		{"l", []tea.KeyMsg{runeKey("l"), runeKey("d"), runeKey("b"), key("enter"), runeKey("y")}, func(f *prFakeStore) bool {
			sets, _ := f.writes()
			return reflect.DeepEqual(sets, [][2]string{{"acme/web#101", "db-migrations"}})
		}},
	} {
		m := prModel(t)
		fake := &prFakeStore{links: map[string]string{"acme/web#101": "notes"}}
		m.workspace.pr.store, m.workspace.pr.links = fake, fake.Links()
		prFetchWith(t, m)
		prSelectNumber(t, m, 101)
		fake.resetCalls()
		var cmds []tea.Cmd
		for _, k := range tc.keys {
			_, cmd := m.handleKey(k)
			cmds = append(cmds, cmd)
		}
		if n := fake.callCount(); n != 0 {
			t.Errorf("%s: Update called the store %d times", tc.name, n)
		}
		prDeliver(t, m, tea.Batch(cmds...))
		if !tc.wrote(fake) {
			t.Errorf("%s: the cmd did not write as asked", tc.name)
		}
	}
}

// A result for an earlier visit or another store changes no row.
func TestMarkResultOfAnEarlierVisitIsDropped(t *testing.T) {
	dir := t.TempDir()
	m := prMarksModel(t, dir, prMarksReader())
	prSelectNumber(t, m, 102)
	_, cmd := m.handleKey(runeKey("H"))
	msgs := prRunAll(cmd)
	m.workspace.pr.gen++
	for _, msg := range msgs {
		m.handleMsg(msg)
	}
	if !prShown(m, 102) {
		t.Fatal("an earlier visit's hide applied")
	}
}

func TestMarkWriteFailureSaysTheError(t *testing.T) {
	m := prModel(t)
	fake := &prFakeStore{err: errors.New("disk full")}
	m.workspace.pr.store = fake
	prFetchWith(t, m)
	prSelectNumber(t, m, 101)
	_, cmd := m.handleKey(runeKey("d"))
	prDeliver(t, m, cmd)
	if got := m.workspace.pr.list.Status(); got != "error: disk full" {
		t.Fatalf("status %q", got)
	}
}

var (
	prMarkedAt = time.Date(2026, 1, 5, 9, 30, 0, 0, time.UTC)
	prLateAt   = time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)
	prPressAt  = time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)
)

// prActiveReader reads #101..#103 with a comment on #102 at prMarkedAt.
func prActiveReader() *prStubReader {
	rd := prMarksReader()
	rd.res.PRs[1].Comments = []domain.Comment{dt.CommentBy("reviewer", "User", prMarkedAt)}
	return rd
}

func TestDMarksAtTheLatestActivityAndTheHead(t *testing.T) {
	prAt(t, prPressAt)
	dir := t.TempDir()
	rd := prActiveReader()
	m := prMarksModel(t, dir, rd)
	prSelectNumber(t, m, 102)
	_, cmd := m.handleKey(runeKey("d"))
	prDeliver(t, m, cmd)
	want := classify.Mark{At: classify.LatestActivity(rd.res.PRs[1]), Head: rd.res.PRs[1].HeadOID}
	if want.At != prMarkedAt {
		t.Fatalf("test setup: the latest activity is %v", want.At)
	}
	got := prOpenState(t, dir).Handled()["acme/web#102"]
	if !got.At.Equal(want.At) || got.Head != want.Head {
		t.Fatalf("saved mark %+v, want %+v", got, want)
	}
}

// A comment newer than the mark but older than the press is new: a mark
// at the press time would hide it.
func TestDActivityAfterTheMarkBringsThePRBack(t *testing.T) {
	prAt(t, prPressAt)
	rd := prActiveReader()
	m := prMarksModel(t, t.TempDir(), rd)
	prSelectNumber(t, m, 102)
	_, cmd := m.handleKey(runeKey("d"))
	prDeliver(t, m, cmd)
	if got := prStateOf(m, 102); got != classify.Handled {
		t.Fatalf("test setup: #102 is %q", got)
	}
	rd.mu.Lock()
	rd.res.PRs[1].Comments = append(rd.res.PRs[1].Comments, dt.CommentBy("reviewer", "User", prLateAt))
	rd.mu.Unlock()
	prDeliver(t, m, m.prFetchCmd(true, prQuiet))
	if got := prStateOf(m, 102); got == classify.Handled {
		t.Fatal("a comment after the mark left #102 handled")
	}
	if !prShown(m, 102) {
		t.Fatalf("#102 is still concealed:\n%s", prFrameText(m))
	}
}

// prOwnReader reads my #201 and #202.
func prOwnReader() *prStubReader {
	var prs []domain.PR
	for _, n := range []int{201, 202} {
		p := dt.PR("acme/web", n, dt.Author("me-login", "User"))
		p.HeadOID = prMarksSHA
		prs = append(prs, p)
	}
	return &prStubReader{res: github.Result{PRs: prs}}
}

func TestDOnMyPRMovesTheRowAtOnceAndDAgainClearsIt(t *testing.T) {
	dir := t.TempDir()
	rd := prOwnReader()
	m := prMarksModel(t, dir, rd)
	m.handleKey(runeKey("2"))
	before := prStateOf(m, 201)
	prSelectNumber(t, m, 201)
	fetches, updates := rd.counts()
	_, cmd := m.handleKey(runeKey("d"))
	if n := prFetches(prDeliver(t, m, cmd)); n != 0 {
		t.Fatalf("d started %d fetches", n)
	}
	if f, u := rd.counts(); f != fetches || u != updates {
		t.Fatalf("d read GitHub: %d/%d -> %d/%d", fetches, updates, f, u)
	}
	if got := prStateOf(m, 201); got != classify.Handled || prShown(m, 201) {
		t.Fatalf("my #201 is %q, shown %t, want handled and concealed", got, prShown(m, 201))
	}
	m.handleKey(runeKey("h"))
	prSelectNumber(t, m, 201)
	_, cmd = m.handleKey(runeKey("d"))
	prDeliver(t, m, cmd)
	if got := prStateOf(m, 201); got != before {
		t.Fatalf("my #201 is %q after d again, want %q", got, before)
	}
}

// A poller that has not read yet has nothing to classify again: the rows
// the view shows stay as they are until its first read.
func TestDBeforeThePollersFirstReadKeepsTheRows(t *testing.T) {
	m := prModel(t)
	m.workspace.pr.store = &prFakeStore{}
	prFetchWith(t, m)
	m.workspace.pr.poller = refresh.NewPoller(&prStubReader{}, &exec.Fake{}, prconfig.Config{Login: "me-login", RefreshMinutes: 1})
	others := slices.Clone(m.workspace.pr.others)
	prSelectNumber(t, m, 101)
	_, cmd := m.handleKey(runeKey("d"))
	prDeliver(t, m, cmd)
	if !reflect.DeepEqual(m.workspace.pr.others, others) || !prShown(m, 102) {
		t.Fatalf("the rows changed before the first read:\n%s", prFrameText(m))
	}
}
