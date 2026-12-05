package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/git"
	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/store"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uireview "github.com/YoanWai/agent-manager/internal/ui/review"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const prSyntheticID = "pr:acme/web#101"

// prSessionlessSetup is the worktree rig with #101 linked to no session and
// the temp repo configured as the clone of acme/web.
func prSessionlessSetup(t *testing.T) *prWorktreeRig {
	t.Helper()
	r := prWorktreeSetup(t)
	r.m.workspace.pr.links = nil
	r.m.prSetData()
	r.m.workspace.pr.cfg.Repos[0].Path = r.repo
	if _, sess, ok := r.m.workspace.pr.list.Selected(); !ok || sess != list.SessionNone {
		t.Fatalf("test setup: #101 has session state %v", sess)
	}
	return r
}

// wtKey is the worktree's resolved path, which keys its review rows. It is
// resolved through the config dir, which outlives the worktree, so it reads
// the same after a sweep.
func (r *prWorktreeRig) wtKey() string {
	return filepath.Join(uireviewsource.Canonical(r.config), "pr", "worktrees", "acme-web-101")
}

func prHintsReview(m *Model) bool {
	return strings.Contains(ansi.Strip(m.footer().Text), "ctrl+r review")
}

// open presses ctrl+r and runs the prepare, returning its answer.
func (r *prWorktreeRig) openSessionless(t *testing.T) prSessionlessMsg {
	t.Helper()
	_, cmd := r.m.handleKey(prCtrlR)
	if cmd == nil {
		t.Fatalf("ctrl+r returned no prepare; status %q, notice %q", prStatus(r.m), r.m.errBar.text)
	}
	msg, ok := cmd().(prSessionlessMsg)
	if !ok {
		t.Fatal("the prepare answered no prSessionlessMsg")
	}
	return msg
}

// opened delivers the prepare's answer and returns the review's command.
func (r *prWorktreeRig) opened(t *testing.T) tea.Cmd {
	t.Helper()
	msg := r.openSessionless(t)
	if msg.err != nil {
		t.Fatalf("the prepare failed: %v", msg.err)
	}
	_, cmd := r.m.handleMsg(msg)
	if r.m.base != baseReview || r.m.review.SessionID() != prSyntheticID {
		t.Fatalf("the diff did not open on the PR target: base %v, review %q, notice %q", r.m.base, r.m.review.SessionID(), r.m.errBar.text)
	}
	return cmd
}

func (r *prWorktreeRig) storedFor(t *testing.T, id string) prStoredReview {
	t.Helper()
	repo, err := r.st.ReviewRepo(id)
	if err != nil {
		t.Fatal(err)
	}
	base, err := r.st.ReviewBase(id, r.wtKey())
	if err != nil {
		t.Fatal(err)
	}
	scope, err := r.st.ReviewScope(id)
	if err != nil {
		t.Fatal(err)
	}
	return prStoredReview{repo, base, scope}
}

func (r *prWorktreeRig) state(t *testing.T, id string) store.ReviewState {
	t.Helper()
	state, err := r.st.ReviewState(id, r.wtKey())
	if err != nil {
		t.Fatal(err)
	}
	return state
}

// pressAfter is a key pressed in the PR view the way handleMsg delivers
// it: the routes first, then the key itself.
func pressAfter(m *Model, k tea.KeyMsg) tea.Cmd {
	_, routed, _ := m.routePRMsg(k)
	_, cmd := m.handleKey(k)
	return tea.Batch(routed, cmd)
}

// closeAndClear presses esc in the review, then a key in the PR view, and
// returns the clear that key started; the cursor ends where it was.
func (r *prWorktreeRig) closeAndClear(t *testing.T) prSessionlessClearedMsg {
	t.Helper()
	r.m.handleKey(key("esc"))
	if !r.m.prActive() || r.m.base != baseList {
		t.Fatalf("esc did not return to the PR view: active %t, base %v", r.m.prActive(), r.m.base)
	}
	cmd := pressAfter(r.m, key("down"))
	if cmd == nil {
		t.Fatal("the first key after the review started no clear")
	}
	pressAfter(r.m, key("up"))
	return prMsgOf[prSessionlessClearedMsg](t, cmd)
}

func prWorktreeCount(t *testing.T, repo string) int {
	t.Helper()
	return strings.Count(prGitRun(t, repo, "worktree", "list", "--porcelain"), "worktree ")
}

func TestCtrlROnARowWithNoSessionOpensTheDiffFromTheClone(t *testing.T) {
	r := prSessionlessSetup(t)
	if !prHintsReview(r.m) {
		t.Fatalf("a row with a configured clone does not hint ctrl+r:\n%s", ansi.Strip(r.m.footer().Text))
	}
	before := railSelectedSession(r.m)
	_, cmd := r.m.handleKey(prCtrlR)
	if cmd == nil {
		t.Fatalf("ctrl+r returned no prepare; status %q", prStatus(r.m))
	}
	if r.git.count() != 0 || r.storedFor(t, prSyntheticID) != (prStoredReview{}) || prDirEntries(t, r.dir()) != nil {
		t.Fatal("the update path ran git or wrote the store")
	}
	msg, ok := cmd().(prSessionlessMsg)
	if !ok || msg.err != nil {
		t.Fatalf("the prepare answered %T, err %v", msg, msg.err)
	}
	if msg.target.id != prSyntheticID || msg.target.path != r.wtKey() || msg.target.n != 101 || msg.target.repo != "acme/web" {
		t.Fatalf("target %+v", msg.target)
	}
	want := prStoredReview{repo: r.wtKey(), base: "refs/am-pr/101/base", scope: "branch"}
	if got := r.storedFor(t, prSyntheticID); got != want {
		t.Fatalf("stored %+v, want %+v", got, want)
	}
	if got := prGitRun(t, r.worktree(), "rev-parse", "HEAD"); got != r.head {
		t.Fatalf("the worktree is at %s, want the PR head %s", got, r.head)
	}
	if got := prGitRun(t, r.repo, "rev-parse", "HEAD"); got != r.base {
		t.Fatalf("the clone's own checkout moved to %s", got)
	}
	if r.mailboxUsed() {
		t.Fatal("the session-less path wrote the mailbox")
	}
	_, open := r.m.handleMsg(msg)
	if !r.m.workspace.pr.on || r.m.base != baseReview || r.m.review.SessionID() != prSyntheticID {
		t.Fatalf("PR view %t, base %v, review %q, notice %q", r.m.workspace.pr.on, r.m.base, r.m.review.SessionID(), r.m.errBar.text)
	}
	if got := railSelectedSession(r.m); got.ID != before.ID {
		t.Fatalf("the rail moved to %q", got.ID)
	}
	sess, ok := r.m.diffSession()
	if !ok || sess.ID != prSyntheticID || sess.Cwd != r.wtKey() || sess.Name != "acme/web#101" || sess.Tool != "" {
		t.Fatalf("diffSession %+v, %t", sess, ok)
	}
	prefs := prMsgOf[uireviewsource.PreferencesMsg](t, open)
	if prefs.Preferred != r.wtKey() || prefs.Scope != git.ScopeBranch || prefs.Session.ID != prSyntheticID {
		t.Fatalf("the review opens on %q in scope %v for %q", prefs.Preferred, prefs.Scope, prefs.Session.ID)
	}
	if !strings.Contains(r.m.errBar.text, "PR 101") || !r.m.errBar.worked() {
		t.Fatalf("notice %q (worked %t)", r.m.errBar.text, r.m.errBar.worked())
	}
}

func TestNoCloneRefusesWithTheConfigHint(t *testing.T) {
	want := `no local clone: set repos."acme/web".path`
	t.Run("no path", func(t *testing.T) {
		r := prSessionlessSetup(t)
		r.m.workspace.pr.cfg.Repos[0].Path = ""
		if prHintsReview(r.m) {
			t.Fatal("a row with no session and no clone hints ctrl+r")
		}
		if _, cmd := r.m.handleKey(prCtrlR); cmd != nil || prStatus(r.m) != want {
			t.Fatalf("cmd %t, status %q, want %q", cmd != nil, prStatus(r.m), want)
		}
		if r.git.count() != 0 || r.m.workspace.pr.reviewing != 0 {
			t.Fatal("a refused ctrl+r ran git or held the review")
		}
	})
	t.Run("not a directory", func(t *testing.T) {
		r := prSessionlessSetup(t)
		file := filepath.Join(t.TempDir(), "clone")
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		r.git.allow(filepath.Dir(file))
		r.m.workspace.pr.cfg.Repos[0].Path = file
		msg := r.openSessionless(t)
		r.m.handleMsg(msg)
		if r.m.errBar.text != want || !r.m.prActive() || r.m.review.Active() {
			t.Fatalf("notice %q, want %q; active %t", r.m.errBar.text, want, r.m.prActive())
		}
		if r.git.count() != 0 || r.fetches != 0 || r.infos != 0 || prDirEntries(t, r.dir()) != nil {
			t.Fatal("a clone that is not a directory reached git, gh or the fetch")
		}
		if r.m.workspace.pr.reviewing != 0 {
			t.Fatal("the refusal left the review pending")
		}
	})
}

func TestArchivedLinkedRowUsesTheClonePath(t *testing.T) {
	r := prWorktreeSetup(t)
	prLinkedSession(t, r.m).Archived = true
	r.m.prSetData()
	if _, sess, _ := r.m.workspace.pr.list.Selected(); sess != list.SessionArchived {
		t.Fatalf("test setup: session state %v", sess)
	}
	if prHintsReview(r.m) {
		t.Fatal("an archived row with no clone hints ctrl+r")
	}
	if _, cmd := r.m.handleKey(prCtrlR); cmd != nil || prStatus(r.m) != `no local clone: set repos."acme/web".path` {
		t.Fatalf("cmd %t, status %q", cmd != nil, prStatus(r.m))
	}
	r.m.workspace.pr.cfg.Repos[0].Path = r.repo
	if !prHintsReview(r.m) {
		t.Fatal("an archived row with a clone does not hint ctrl+r")
	}
	r.opened(t)
	if got := r.stored(t); got != (prStoredReview{}) || r.mailboxUsed() {
		t.Fatalf("the archived session's rows were written: %+v, mailbox %t", got, r.mailboxUsed())
	}
	if sess, ok := r.m.diffSession(); !ok || sess.ID != prSyntheticID || sess.Cwd != r.wtKey() {
		t.Fatalf("diffSession %+v, %t", sess, ok)
	}
}

func TestSyntheticTargetLoadsPreferencesAndTheDiff(t *testing.T) {
	r := prSessionlessSetup(t)
	prefs := prMsgOf[uireviewsource.PreferencesMsg](t, r.opened(t))
	_, load := r.m.handleMsg(prefs)
	if load == nil {
		t.Fatal("the preferences answer was dropped: the synthetic session failed the identity check")
	}
	loaded := prMsgOf[uireviewsource.LoadMsg](t, load)
	r.m.handleMsg(loaded)
	snap := r.m.review.Snapshot()
	if snap.Error != "" || snap.RepoSelected != r.wtKey() || snap.Scope != git.ScopeBranch {
		t.Fatalf("error %q, repo %q, scope %v", snap.Error, snap.RepoSelected, snap.Scope)
	}
	var files []string
	for _, f := range snap.Set.Files {
		files = append(files, f.File.Path)
	}
	if !reflect.DeepEqual(files, []string{"main.go"}) || snap.Set.BaseOverride != "refs/am-pr/101/base" {
		t.Fatalf("files %v, base %q", files, snap.Set.BaseOverride)
	}
	if !strings.Contains(ansi.Strip(preparedView(r.m)), "review · acme/web#101") {
		t.Fatal("the review header does not name the PR")
	}
}

func TestEscReturnsToThePRViewAndSweepsTheWorktree(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	r.m.handleKey(key("esc"))
	if !r.m.prActive() || prSelected(t, r.m) != 101 {
		t.Fatalf("esc: active %t", r.m.prActive())
	}
	if prDirEntries(t, r.dir()) == nil {
		t.Fatal("the worktree went on the update path")
	}
	cmd := pressAfter(r.m, key("down"))
	if prDirEntries(t, r.dir()) == nil {
		t.Fatal("the worktree went on the update path")
	}
	msg := prMsgOf[prSessionlessClearedMsg](t, cmd)
	if msg.err != nil {
		t.Fatalf("the clear failed: %v", msg.err)
	}
	if got := prDirEntries(t, r.dir()); got != nil || prWorktreeCount(t, r.repo) != 1 {
		t.Fatalf("worktrees left: %v, %d registered", got, prWorktreeCount(t, r.repo))
	}
	r.m.handleMsg(msg)
	if r.m.workspace.pr.review != (prSessionless{}) || len(r.m.workspace.pr.reviewDone) != 0 {
		t.Fatalf("the PR review was not cleared: %+v, %d to clear", r.m.workspace.pr.review, len(r.m.workspace.pr.reviewDone))
	}
	if _, ok := r.m.diffSession(); ok {
		t.Fatal("diffSession still finds the PR target")
	}
}

func TestTheClearAlsoRunsOnAPRAnswer(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	r.m.handleKey(key("esc"))
	_, cmd := r.m.handleMsg(prTickMsg{gen: r.m.workspace.pr.gen - 1})
	if msg := prMsgOf[prSessionlessClearedMsg](t, cmd); msg.err != nil || prDirEntries(t, r.dir()) != nil {
		t.Fatalf("err %v, worktrees %v", msg.err, prDirEntries(t, r.dir()))
	}
}

func TestRowsWithoutDraftsAreDeletedOnClose(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	sent := store.ReviewState{
		Reviewed: map[string]uint64{"main.go": 7},
		Comments: []store.ReviewComment{{ID: "c1", File: "main.go", Line: 3, Text: "sent", Round: 1}},
		Round:    store.ReviewRound{Number: 1},
	}
	if err := r.st.SetReviewState(prSyntheticID, r.wtKey(), sent); err != nil {
		t.Fatal(err)
	}
	if msg := r.closeAndClear(t); msg.err != nil {
		t.Fatal(msg.err)
	}
	if got := r.storedFor(t, prSyntheticID); got != (prStoredReview{}) {
		t.Fatalf("rows left: %+v", got)
	}
	if got := r.state(t, prSyntheticID); !reflect.DeepEqual(got, store.ReviewState{}) {
		t.Fatalf("state left: %+v", got)
	}
	if _, ok := r.m.ledger.lifecycle.PickedRepos[prSyntheticID]; ok {
		t.Fatal("the PR target's pick outlived its review")
	}
}

func TestRowsWithDraftsSurviveClose(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	drafts := store.ReviewState{Comments: []store.ReviewComment{
		{ID: "c1", File: "main.go", Line: 3, Text: "sent", Round: 1},
		{ID: "c2", File: "main.go", Line: 3, Text: "a draft"},
	}, Round: store.ReviewRound{Number: 1}}
	if err := r.st.SetReviewState(prSyntheticID, r.wtKey(), drafts); err != nil {
		t.Fatal(err)
	}
	if msg := r.closeAndClear(t); msg.err != nil {
		t.Fatal(msg.err)
	}
	if got := r.state(t, prSyntheticID); !reflect.DeepEqual(got, drafts) {
		t.Fatalf("the drafts did not survive: %+v", got)
	}
	if got := r.storedFor(t, prSyntheticID); got != (prStoredReview{}) {
		t.Fatalf("rows with no drafts survived: %+v", got)
	}
	if prDirEntries(t, r.dir()) != nil {
		t.Fatal("the worktree survived")
	}
	r.opened(t)
	if got := r.state(t, prSyntheticID); !reflect.DeepEqual(got, drafts) {
		t.Fatalf("reopening lost the drafts: %+v", got)
	}
}

func TestTwoReposWithTheSameNumberHaveDifferentTargetIds(t *testing.T) {
	web, err := prReviewID("acme/web", 101)
	if err != nil {
		t.Fatal(err)
	}
	api, err := prReviewID("acme/api", 101)
	if err != nil {
		t.Fatal(err)
	}
	if web != prSyntheticID || api == web {
		t.Fatalf("ids %q and %q", web, api)
	}
	for _, bad := range []struct {
		repo string
		n    int
	}{{"", 1}, {"acme", 1}, {"../web", 1}, {"acme/..", 1}, {"acme/web#1", 1}, {"a b/c", 1}, {"acme/web", 0}} {
		if id, err := prReviewID(bad.repo, bad.n); err == nil {
			t.Errorf("%q #%d made the id %q", bad.repo, bad.n, id)
		}
	}
	r := prSessionlessSetup(t)
	for _, write := range []func() error{
		func() error { return r.st.SetReviewRepo(api, r.wtKey()) },
		func() error { return r.st.SetReviewBase(api, r.wtKey(), "refs/am-pr/101/base") },
		func() error { return r.st.SetReviewScope(api, "branch") },
		func() error {
			return r.st.SetReviewState(api, r.wtKey(), store.ReviewState{Reviewed: map[string]uint64{"main.go": 1}})
		},
	} {
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	r.opened(t)
	if msg := r.closeAndClear(t); msg.err != nil {
		t.Fatal(msg.err)
	}
	want := prStoredReview{repo: r.wtKey(), base: "refs/am-pr/101/base", scope: "branch"}
	if got := r.storedFor(t, api); got != want || len(r.state(t, api).Reviewed) != 1 {
		t.Fatalf("closing acme/web#101 touched acme/api#101: %+v", got)
	}
}

func TestRealSessionReviewIsUntouched(t *testing.T) {
	m := prLinkedModel(t)
	prWireReview(t, m, &prFakeReview{})
	st := openTestStore(t, filepath.Join(t.TempDir(), "state.db"))
	t.Cleanup(func() { st.Close() })
	m.services.store = st
	_, cmd := m.handleKey(prCtrlR)
	_, open := m.handleMsg(prMsgOf[prDiffMsg](t, cmd))
	if m.base != baseReview || m.review.SessionID() != prLinkedID {
		t.Fatalf("base %v, review %q", m.base, m.review.SessionID())
	}
	if m.workspace.pr.review != (prSessionless{}) {
		t.Fatalf("a session's review set the PR target %+v", m.workspace.pr.review)
	}
	if sess, ok := m.diffSession(); !ok || sess.ID != prLinkedID || sess.CreatedAt.IsZero() {
		t.Fatalf("diffSession %+v, %t", sess, ok)
	}
	prefs := prMsgOf[uireviewsource.PreferencesMsg](t, open)
	if _, load := m.handleMsg(prefs); load == nil {
		t.Fatal("the session's preferences were dropped")
	}
	if _, ok := m.prReviewSession(); ok {
		t.Fatal("prReviewSession answers with no PR target open")
	}
	m.workspace.pr.review = prSessionless{id: prSyntheticID, repo: "acme/web", n: 101, path: "/elsewhere", open: true}
	if sess, ok := m.diffSession(); !ok || sess.ID != prLinkedID {
		t.Fatalf("an open PR target for another id changed diffSession: %+v", sess)
	}
	m.workspace.pr.review = prSessionless{}
	m.workspace.sessions[prSessionIndex(t, m, prLinkedID)].ID = "gone"
	if _, ok := m.diffSession(); ok {
		t.Fatal("diffSession found a session that is gone")
	}
	m.workspace.sessions[prSessionIndex(t, m, "gone")].ID = prLinkedID
	m.handleKey(key("esc"))
	if cmd := pressAfter(m, key("down")); cmd != nil {
		t.Fatal("closing a session's review started a clear")
	}
}

func TestClearWaitsForTheReviewsPendingWrites(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	r.m.handleKey(key("esc"))
	job := &uieffects.Job{ID: 999, Request: uireviewsource.Change{Request: uireviewsource.Request{Op: uireviewsource.Save, TargetID: prSyntheticID, RepoRoot: r.wtKey()}}}
	r.m.effects.Main.Pending = append(r.m.effects.Main.Pending, job)
	if cmd := pressAfter(r.m, key("down")); cmd != nil {
		t.Fatal("the clear started before the review's own save ran")
	}
	if len(r.m.workspace.pr.reviewDone) != 1 {
		t.Fatal("the closed review was forgotten")
	}
	r.m.effects.Main.Pending = nil
	cmd := pressAfter(r.m, key("up"))
	if msg := prMsgOf[prSessionlessClearedMsg](t, cmd); msg.err != nil || prDirEntries(t, r.dir()) != nil {
		t.Fatalf("err %v, worktrees %v", msg.err, prDirEntries(t, r.dir()))
	}
}

func TestDroppedAnswerClearsWhatItMade(t *testing.T) {
	r := prSessionlessSetup(t)
	msg := r.openSessionless(t)
	r.m.handleKey(runeKey("?"))
	if _, ok := surfaceOf[*prHelpSurface](r.m); !ok {
		t.Fatal("test setup: ? opened no key map")
	}
	_, cmd := r.m.handleMsg(msg)
	if r.m.base != baseList || r.m.review.Active() {
		t.Fatal("a dropped answer opened the diff")
	}
	if !strings.Contains(r.m.errBar.text, "not opened") || r.m.workspace.pr.reviewing != 0 {
		t.Fatalf("notice %q, reviewing %d", r.m.errBar.text, r.m.workspace.pr.reviewing)
	}
	if cleared := prMsgOf[prSessionlessClearedMsg](t, cmd); cleared.err != nil {
		t.Fatal(cleared.err)
	}
	if got := r.storedFor(t, prSyntheticID); got != (prStoredReview{}) || prDirEntries(t, r.dir()) != nil {
		t.Fatalf("a dropped answer left %+v and %v", got, prDirEntries(t, r.dir()))
	}
}

func TestAClearQueuedBeforeAReopenLeavesTheNewWorktree(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	r.m.handleKey(key("esc"))
	r.m.prReviewFollow()
	stale := r.m.prReviewClear()
	if stale == nil {
		t.Fatal("test setup: no clear queued")
	}
	r.opened(t)
	if msg := prMsgOf[prSessionlessClearedMsg](t, stale); msg.err != nil {
		t.Fatal(msg.err)
	}
	if prDirEntries(t, r.dir()) == nil {
		t.Fatal("the old clear swept the reopened worktree")
	}
	want := prStoredReview{repo: r.wtKey(), base: "refs/am-pr/101/base", scope: "branch"}
	if got := r.storedFor(t, prSyntheticID); got != want {
		t.Fatalf("the old clear deleted the reopened rows: %+v", got)
	}
}

// A send for the PR's target that reaches the lane after its review closed
// is still refused by the worker, which finds no session.
func TestALateSendToThePRTargetIsRefusedAndKeepsTheDrafts(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	r.m.workspace.pr.review.open = false
	drafts := store.ReviewState{Comments: []store.ReviewComment{{ID: "c1", File: "main.go", Line: 3, Text: "a draft"}}}
	if err := r.st.SetReviewState(prSyntheticID, r.wtKey(), drafts); err != nil {
		t.Fatal(err)
	}
	target := uireview.Target{ID: prSyntheticID, Name: "acme/web#101", Cwd: r.wtKey()}
	r.m.reviewSendCmd(uireview.SendRequest{Target: target, RepoRoot: r.wtKey(), Prompt: "review", CommentIDs: []string{"c1"}, Round: 1, Count: 1})
	jobs := prEffectsOf[uireviewsource.Change](r.m)
	if len(jobs) == 0 {
		t.Fatal("the send was not queued")
	}
	change := jobs[len(jobs)-1]
	result, err := uireviewsource.Run(change.Request, r.st, nil)
	if err != nil || result.Send.Outcome != uireview.SendRefused || result.Send.Err == nil {
		t.Fatalf("send outcome %v, err %v / %v", result.Send.Outcome, result.Send.Err, err)
	}
	if got := r.state(t, prSyntheticID); !reflect.DeepEqual(got, drafts) {
		t.Fatalf("the refused send changed the drafts: %+v", got)
	}
}

func TestSessionlessCtrlRWhilePreparingIsRefused(t *testing.T) {
	r := prSessionlessSetup(t)
	first := r.openSessionless(t)
	if _, second := r.m.handleKey(prCtrlR); second != nil {
		t.Fatal("a second ctrl+r started another prepare")
	}
	if r.m.errBar.text != "a PR diff is already being prepared" {
		t.Fatalf("notice %q", r.m.errBar.text)
	}
	r.m.handleMsg(first)
	if r.m.base != baseReview {
		t.Fatalf("the first prepare did not open: %q", r.m.errBar.text)
	}
}

func TestSessionlessPrepareFailureLeadsWithGitsOwnWords(t *testing.T) {
	r := prSessionlessSetup(t)
	r.fetchErr = errors.New("fetch PR 101: git exited 128: fatal: couldn't find remote ref\nsecond line")
	r.m.handleMsg(r.openSessionless(t))
	if want := "fetch PR 101: git exited 128: fatal: couldn't find remote ref"; r.m.errBar.text != want || !r.m.prActive() {
		t.Fatalf("notice %q, want %q", r.m.errBar.text, want)
	}
	wrapped := fmt.Errorf("add a worktree for PR 101: %w", &prexec.Error{Name: "git", Args: []string{"-C", "/x", "worktree", "add"}, Stderr: "fatal: bad ref\nmore", Err: errors.New("exit status 128")})
	if got := prErrText(wrapped); got != "fatal: bad ref" {
		t.Fatalf("an exec error reads %q, want git's stderr first", got)
	}
}
