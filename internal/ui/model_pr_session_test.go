package ui

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/git"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
	focusruntime "github.com/YoanWai/agent-manager/internal/ui/focus/runtime"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	uilifecycle "github.com/YoanWai/agent-manager/internal/ui/session/lifecycle"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const prTestSHA = "0123456789abcdef0123456789abcdef01234567"

const prLinkedID = "add-rate-limiting"

// prLinkedModel is prModel with #101 at prTestSHA, fed through a fetch, and
// add-rate-limiting reported as having it checked out.
func prLinkedModel(t *testing.T) *Model {
	t.Helper()
	m := prModel(t)
	data := prTestData()
	data.Others[0].PR.HeadOID = prTestSHA
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}})
	preparedView(m)
	if got := prSelected(t, m); got != 101 {
		t.Fatalf("test setup: selected #%d, want #101", got)
	}
	return m
}

func prSessionIndex(t *testing.T, m *Model, id string) int {
	t.Helper()
	i := slices.IndexFunc(m.workspace.sessions, func(s store.Session) bool { return s.ID == id })
	if i < 0 {
		t.Fatalf("no session %q", id)
	}
	return i
}

func prProbeFor(m *Model) (string, bool) {
	if job := m.effects.Main.Active; job != nil {
		if req, ok := job.Request.(focusruntime.ProbeRequest); ok {
			return req.SessionID, true
		}
	}
	for _, job := range m.effects.Main.Pending {
		if req, ok := job.Request.(focusruntime.ProbeRequest); ok {
			return req.SessionID, true
		}
	}
	return "", false
}

func prRowLine(t *testing.T, m *Model, number string) string {
	t.Helper()
	for _, line := range strings.Split(prFrameText(m), "\n") {
		if strings.Contains(line, number) {
			return line
		}
	}
	t.Fatalf("no row for %s:\n%s", number, prFrameText(m))
	return ""
}

func TestPROpenFocusesTheMatchedSession(t *testing.T) {
	m := prLinkedModel(t)
	_, cmd := m.handleKey(key("enter"))
	if m.workspace.pr.on {
		t.Fatal("enter on a linked PR stayed in the PR view")
	}
	if got := railSelectedSession(m).ID; got != prLinkedID {
		t.Fatalf("the rail selects %q, want %q", got, prLinkedID)
	}
	if id, ok := prProbeFor(m); !ok || id != prLinkedID || cmd == nil {
		t.Fatalf("no focus probe for the session: %q %t, cmd %t", id, ok, cmd != nil)
	}
}

func TestPROpenRevealsASessionAFoldHides(t *testing.T) {
	m := shotModel()
	m.selectSessionRow(t, "notes")
	m.rail.SetCollapsed("backend", true)
	if m.focusSession(prLinkedID) {
		t.Fatal("test setup: the fold does not hide the session")
	}
	preparedView(m)
	m.handleKey(prToggleKey(m))
	data := prTestData()
	data.Others[0].PR.HeadOID = prTestSHA
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}})
	m.handleKey(key("enter"))
	if got := railSelectedSession(m).ID; got != prLinkedID || m.workspace.pr.on {
		t.Fatalf("the rail selects %q, PR view %t; want the revealed session", got, m.workspace.pr.on)
	}
	if m.rail.IsCollapsed("backend") {
		t.Fatal("the session's group is still folded")
	}
	if id, ok := prProbeFor(m); !ok || id != prLinkedID {
		t.Fatalf("no focus probe for the revealed session: %q %t", id, ok)
	}
}

func TestPROpenThatCannotShowTheSessionStaysInPRMode(t *testing.T) {
	m := prLinkedModel(t)
	// A record the rail has not listed yet cannot be revealed.
	i := prSessionIndex(t, m, prLinkedID)
	m.workspace.sessions[i].ID = "unlisted"
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen, heads: []link.Head{{SessionID: "unlisted", Repo: "acme/web", SHA: prTestSHA}}})
	before, _ := m.rail.Selected()
	m.handleKey(key("enter"))
	if !m.prActive() {
		t.Fatal("a failed open left the PR view")
	}
	if after, _ := m.rail.Selected(); after != before {
		t.Fatalf("the rail selection moved from %+v to %+v", before, after)
	}
	if _, ok := prProbeFor(m); ok || m.focused() {
		t.Fatal("a failed open focused a session")
	}
	if !strings.Contains(m.errBar.text, prLinkedID) {
		t.Fatalf("the notice does not name the session: %q", m.errBar.text)
	}
}

func TestPROpenWithoutASessionSaysSpaceStartsOne(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	if _, cmd := m.handleKey(key("enter")); cmd != nil {
		t.Fatal("enter without a session started work")
	}
	if got := m.workspace.pr.list.Status(); got != "no session: space starts one" {
		t.Fatalf("status %q", got)
	}
	if !m.prActive() || !reflect.DeepEqual(realRailOf(m), before) || m.errBar.text != "" {
		t.Fatalf("enter without a session left the PR view, moved the rail or raised %q", m.errBar.text)
	}
}

func TestPROpenAttachesASessionArchivedAfterTheScan(t *testing.T) {
	m := prLinkedModel(t)
	m.workspace.sessions[prSessionIndex(t, m, prLinkedID)].Archived = true
	_, cmd := m.handleKey(key("enter"))
	if m.workspace.pr.on || cmd == nil || !prHasEffect[uilifecycle.AttachRequest](m) {
		t.Fatalf("an archived match: PR view %t, attach queued %t", m.workspace.pr.on, prHasEffect[uilifecycle.AttachRequest](m))
	}
}

func TestPRReviewOnAnArchivedSessionUsesTheCloneOrSaysToSetOne(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Archived = true })
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR}); cmd == nil || m.workspace.pr.reviewing != m.workspace.pr.gen {
		t.Fatalf("ctrl+r on an archived session with a clone started no prepare; status %q", prStatus(m))
	}
	m = prSpaceModel(t, func(s *store.Session) { s.Archived = true })
	m.workspace.pr.cfg.Repos[0].Path = ""
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR}); cmd != nil {
		t.Fatal("ctrl+r on an archived session with no clone started work")
	}
	if want := prNoClone("acme/web"); prStatus(m) != want {
		t.Fatalf("ctrl+r on an archived session says %q, want %q", prStatus(m), want)
	}
	m.prefs.fullLayout = false
	if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "is archived: space restores it; u unlinks") || strings.Contains(frame, "none checked out") {
		t.Fatalf("the detail pane of an archived session:\n%s", frame)
	}
}

func TestTheArchivedTextNamesTheWayToThePRsOwnDrafts(t *testing.T) {
	p := domain.PR{Repo: "acme/web", Number: 101}
	res := link.Resolution{Name: "add-rate-limiting"}
	got := prArchivedText(res, p, true)
	want := "add-rate-limiting is archived: space restores it; u unlinks acme/web#101, then ctrl+r reopens this PR's own drafts (this changes the link)"
	if got != want {
		t.Fatalf("text %q, want %q", got, want)
	}
	got = prArchivedText(res, p, false)
	want = `add-rate-limiting is archived: space restores it; u unlinks acme/web#101, then set repos."acme/web".path or run agent-manager pr repo add acme/web --path <dir> to reopen this PR's own drafts (this changes the link)`
	if got != want || strings.Contains(got, "ctrl+r") {
		t.Fatalf("text %q, want %q", got, want)
	}
}

type prFakeMailbox struct {
	mu                  sync.Mutex
	sessionID, cwd, ref string
	err                 error
}

func (f *prFakeMailbox) ReviewRepo(id, target string) (string, error) {
	return "review repo set to " + target, f.err
}
func (f *prFakeMailbox) ReviewBase(id, cwd, ref string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessionID, f.cwd, f.ref = id, cwd, ref
	return "review base set to " + ref, nil
}
func (f *prFakeMailbox) ReviewScope(string, string) (string, error) {
	return "review scope set to branch", nil
}

// prRemoteRunner answers the remote lookup of the PR's repository and
// refuses every other git call.
type prRemoteRunner struct{}

func (prRemoteRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if slices.Contains(args, "--get-regexp") {
		return []byte("remote.origin.url https://github.com/acme/web.git\n"), nil
	}
	return failingRunner{}.Run(ctx, name, args...)
}

type prFakeReview struct {
	mu      sync.Mutex
	numbers []int
	infoErr error
	box     prFakeMailbox
}

func (f *prFakeReview) calls() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.numbers)
}

// prWireReview points the review at a real repo checked out at head, with
// gh and the PR fetch faked.
func prWireReview(t *testing.T, m *Model, f *prFakeReview) string {
	t.Helper()
	dir := gitTestRepo(t)
	out, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	head := strings.TrimSpace(string(out))
	drv, err := git.New()
	if err != nil {
		t.Skip("git not installed")
	}
	m.services.gitDrv = drv
	if m.services.store == nil {
		st := openTestStore(t, filepath.Join(t.TempDir(), "state.db"))
		t.Cleanup(func() { st.Close() })
		m.services.store = st
	}
	m.workspace.sessions[prSessionIndex(t, m, prLinkedID)].Cwd = dir
	old := prReviewDeps
	prReviewDeps = func(string) prdiff.Deps {
		return prdiff.Deps{
			Info: func(_ context.Context, _, _ string, number int) (prdiff.Info, error) {
				f.mu.Lock()
				defer f.mu.Unlock()
				f.numbers = append(f.numbers, number)
				return prdiff.Info{BaseBranch: "main", HeadSHA: head}, f.infoErr
			},
			Fetch: func(context.Context, string, string, int, string) (prdiff.Refs, error) {
				return prdiff.Refs{Head: "HEAD", Base: "HEAD"}, nil
			},
			Mailbox: &f.box,
			Git:     prRemoteRunner{},
		}
	}
	t.Cleanup(func() { prReviewDeps = old })
	return dir
}

func TestPRReviewKeyRunsPrdiffReviewForTheMatchedSession(t *testing.T) {
	m := prLinkedModel(t)
	f := &prFakeReview{}
	dir := prWireReview(t, m, f)
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	if cmd == nil {
		t.Fatal("ctrl+r on a linked PR returned no command")
	}
	if len(f.calls()) != 0 || !m.prActive() {
		t.Fatalf("the review ran on the update path or left early: calls %v, active %t", f.calls(), m.prActive())
	}
	msg := prMsgOf[prDiffMsg](t, cmd)
	if msg.err != nil {
		t.Fatalf("the review failed: %v", msg.err)
	}
	if got := f.calls(); !reflect.DeepEqual(got, []int{101}) {
		t.Fatalf("reviewed PRs %v, want [101]", got)
	}
	if f.box.sessionID != "" {
		t.Fatalf("mailbox got session %q cwd %q ref %q, want nothing: the view stores the base itself", f.box.sessionID, f.box.cwd, f.box.ref)
	}
	if base, err := m.services.store.ReviewBase(prLinkedID, uireviewsource.Canonical(dir)); err != nil || base != prGitRun(t, dir, "rev-parse", "HEAD") {
		t.Fatalf("the stored base is %q (%v), want the checkout's head", base, err)
	}
	m.handleMsg(msg)
	if !m.workspace.pr.on || m.base != baseReview || m.review.SessionID() != prLinkedID {
		t.Fatalf("the diff did not open over the PR view: PR view %t, base %v, review %q", m.workspace.pr.on, m.base, m.review.SessionID())
	}
	if m.errBar.text != "PR 101: showing the full PR diff" || !m.errBar.worked() {
		t.Fatalf("notice %q (worked %t)", m.errBar.text, m.errBar.worked())
	}
}

func TestPRReviewFailureShowsTheErrorAndStaysInPRMode(t *testing.T) {
	m := prLinkedModel(t)
	f := &prFakeReview{infoErr: errors.New("gh pr view 101: \x1b]52;c;aGk=\x07exploded\nsecond line")}
	prWireReview(t, m, f)
	before := realRailOf(m)
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	m.handleMsg(prMsgOf[prDiffMsg](t, cmd))
	if !m.prActive() || m.base != baseList {
		t.Fatalf("a failed review left the PR view: active %t, base %v", m.prActive(), m.base)
	}
	if m.errBar.text != "gh pr view 101: exploded" {
		t.Fatalf("notice %q, want the first line, inert", m.errBar.text)
	}
	if !reflect.DeepEqual(realRailOf(m), before) {
		t.Fatal("a failed review moved the real rail")
	}
}

func TestPRReviewResultAfterTheViewChangedDoesNotOpenTheDiff(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	msg := prMsgOf[prDiffMsg](t, cmd)
	m.handleKey(key("esc"))
	m.selectSessionRow(t, "notes")
	m.handleMsg(msg)
	if m.base != baseList || railSelectedSession(m).Name != "notes" {
		t.Fatalf("a late review opened anyway: base %v, selected %q", m.base, railSelectedSession(m).Name)
	}
	if !strings.Contains(m.errBar.text, "PR 101") || !m.errBar.warned() {
		t.Fatalf("notice %q (warned %t)", m.errBar.text, m.errBar.warned())
	}
}

func TestPRReviewResultForAnUnlistedSessionStaysInPRMode(t *testing.T) {
	m := prLinkedModel(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	drv, err := git.New()
	if err != nil {
		t.Skip("git not installed")
	}
	m.services.gitDrv = drv
	// A record the rail has not listed yet cannot be revealed, so openDiff,
	// which opens the rail's selection, must not run.
	i := prSessionIndex(t, m, prLinkedID)
	m.workspace.sessions[i].ID = "unlisted"
	m.workspace.sessions[i].Name = "un\x1b]52;c;aGk=\x07listed\u009b"
	before, beforeOK := m.rail.Selected()
	gen := m.workspace.pr.gen
	m.handleMsg(prDiffMsg{gen: m.workspace.pr.gen, sessionID: "unlisted", number: 101, notice: "PR 101: showing the full PR diff", who: m.prIdentityOf(m.prAllPRs()[0])})
	if m.base != baseList || m.review.Active() || !m.prActive() {
		t.Fatalf("a review for an unlisted session: base %v, review %t, PR view %t", m.base, m.review.Active(), m.prActive())
	}
	if after, ok := m.rail.Selected(); after != before || ok != beforeOK {
		t.Fatalf("the rail selection moved from %+v to %+v", before, after)
	}
	if m.workspace.pr.gen != gen {
		t.Fatalf("the refused review re-entered the view: gen %d, was %d", m.workspace.pr.gen, gen)
	}
	if m.errBar.text != "unlisted is not listed in the sidebar" {
		t.Fatalf("notice %q, want the session named inert", m.errBar.text)
	}
}

func TestPRReviewResultOpensItsOwnSessionNotTheRailSelection(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	msg := prMsgOf[prDiffMsg](t, cmd)
	m.selectSessionRow(t, "ui-polish")
	m.handleMsg(msg)
	if m.base != baseReview || m.review.SessionID() != prLinkedID || railSelectedSession(m).ID != prLinkedID {
		t.Fatalf("base %v, review %q, selected %q; want the diff of %s", m.base, m.review.SessionID(), railSelectedSession(m).ID, prLinkedID)
	}
}

func TestPRReviewWhileOneRunsIsRefused(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	_, first := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	if _, second := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR}); second != nil {
		t.Fatal("a second ctrl+r started another review")
	}
	if !strings.Contains(m.errBar.text, "already") {
		t.Fatalf("notice %q", m.errBar.text)
	}
	m.handleMsg(prMsgOf[prDiffMsg](t, first))
	if m.base != baseReview {
		t.Fatal("the first review did not open")
	}
}

func TestPRSessionStateShowsInTheRow(t *testing.T) {
	m := prModel(t)
	m.prefs.glyphMode = presentation.GlyphModeBasic
	data := prTestData()
	data.Others[0].PR.HeadOID = prTestSHA
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	if line := prRowLine(t, m, "#101"); !strings.Contains(line, "someone [+]") {
		t.Fatalf("an unlinked row: %q", line)
	}
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}})
	if line := prRowLine(t, m, "#101"); !strings.Contains(line, "someone w") {
		t.Fatalf("a working session adds no w: %q", line)
	}
	// A fetch recomputes the states from the cached heads.
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	if line := prRowLine(t, m, "#101"); !strings.Contains(line, "someone w") {
		t.Fatalf("a fetch dropped the session state: %q", line)
	}
}

func TestPRSessionStateFollowsTheStoreStatus(t *testing.T) {
	for st, want := range map[string]list.SessionState{
		status.Working: list.SessionWorking, status.Waiting: list.SessionWaiting, status.Errored: list.SessionWaiting,
		status.Idle: list.SessionIdle, status.Finished: list.SessionIdle, status.Dead: list.SessionDead,
		status.Starting: list.SessionWorking,
	} {
		got := link.StateOf(prLinkSessionOf(store.Session{ID: "s", Status: st}))
		if got != want {
			t.Errorf("%s maps to %v, want %v", st, got, want)
		}
	}
}

func TestPRHeadsCmdSkipsArchivedSessions(t *testing.T) {
	m := prModel(t)
	m.workspace.sessions[prSessionIndex(t, m, "notes")].Archived = true
	m.workspace.panes = map[string]tmux.Pane{prLinkedID: {Path: "/pane/path"}}
	var got []link.Dir
	old := prReadHeads
	prReadHeads = func(_ context.Context, dirs []link.Dir) []link.Head { got = dirs; return nil }
	t.Cleanup(func() { prReadHeads = old })
	cmd := m.prHeadsCmd()
	m.workspace.sessions = nil
	if cmd == nil {
		t.Fatal("no heads command")
	}
	cmd()
	var ids []string
	for _, d := range got {
		ids = append(ids, d.SessionID)
		if d.SessionID == prLinkedID && d.Dir != "/pane/path" {
			t.Errorf("%s scanned %q, want its pane path", d.SessionID, d.Dir)
		}
	}
	if slices.Contains(ids, "notes") || len(ids) != 5 {
		t.Fatalf("scanned %v, want the five live sessions", ids)
	}
}

func TestPRHeadsCmdDiscardsAPartialListOnCancel(t *testing.T) {
	m := prModel(t)
	oldRead, oldTimeout := prReadHeads, prHeadsTimeout
	prHeadsTimeout = 10 * time.Millisecond
	prReadHeads = func(ctx context.Context, _ []link.Dir) []link.Head {
		<-ctx.Done()
		return []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}
	}
	t.Cleanup(func() { prReadHeads, prHeadsTimeout = oldRead, oldTimeout })
	if msg := m.prHeadsCmd()(); msg != nil {
		t.Fatalf("a cancelled scan answered %#v", msg)
	}
}

func TestPRHeadsResultForAStaleGenerationIsDropped(t *testing.T) {
	m := prModel(t)
	data := prTestData()
	data.Others[0].PR.HeadOID = prTestSHA
	old := m.workspace.pr.gen
	m.handleKey(key("esc"))
	m.handleKey(prToggleKey(m))
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	stale := prHeadsMsg{gen: old, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}}
	if _, cmd := m.handleMsg(stale); cmd != nil {
		t.Fatal("a stale heads result started work")
	}
	if m.workspace.pr.heads != nil || strings.Contains(prRowLine(t, m, "#101"), "someone w") {
		t.Fatal("a stale heads result linked a session")
	}
}

func TestPRHeadsFollowEnteringAndEveryAppliedFetch(t *testing.T) {
	old := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { return nil }
	t.Cleanup(func() { prReadHeads = old })
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	_, cmd := m.handleKey(prToggleKey(m))
	if msg := prMsgOf[prHeadsMsg](t, cmd); msg.gen != m.workspace.pr.gen {
		t.Fatalf("entering scanned for generation %d, want %d", msg.gen, m.workspace.pr.gen)
	}
	for name, msg := range map[string]prFetchMsg{
		"result": {gen: m.workspace.pr.gen},
		"error":  {gen: m.workspace.pr.gen, err: errors.New("down")},
	} {
		_, cmd := m.handleMsg(msg)
		if cmd == nil {
			t.Fatalf("an applied fetch %s scanned no heads", name)
		}
		prMsgOf[prHeadsMsg](t, cmd)
	}
	if _, cmd := m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen - 1}); cmd != nil {
		t.Fatal("a dropped fetch scanned heads")
	}
}

func TestPRReviewResultUnderACardDoesNotCloseIt(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	msg := prMsgOf[prDiffMsg](t, cmd)
	m.handleKey(runeKey("?"))
	if _, ok := surfaceOf[*prHelpSurface](m); !ok {
		t.Fatal("test setup: ? opened no key map")
	}
	m.handleMsg(msg)
	if _, ok := surfaceOf[*prHelpSurface](m); !ok || m.base != baseList || m.review.Active() {
		t.Fatalf("a review under a card: help %t, base %v, review %t", ok, m.base, m.review.Active())
	}
	if !strings.Contains(m.errBar.text, "PR 101") || !m.errBar.warned() {
		t.Fatalf("notice %q (warned %t)", m.errBar.text, m.errBar.warned())
	}
}

func TestPRSessionForPrefersTheAgentOverItsTerminal(t *testing.T) {
	m := prLinkedModel(t)
	item, _, _ := m.workspace.pr.list.Selected()
	heads := []link.Head{{SessionID: "notes", Repo: "acme/web", SHA: prTestSHA}, {SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen, heads: heads})
	if sess, ok := m.prSessionFor(item.PR); !ok || sess.ID != "notes" {
		t.Fatalf("two agents on one head chose %q %t, want the first, notes", sess.ID, ok)
	}
	m.workspace.sessions[prSessionIndex(t, m, "notes")].ParentID = prLinkedID
	m.prRailFrame(40, 10)
	if sess, ok := m.prSessionFor(item.PR); !ok || sess.ID != prLinkedID {
		t.Fatalf("a terminal sorted before its agent chose %q %t, want the agent %s", sess.ID, ok, prLinkedID)
	}
}
