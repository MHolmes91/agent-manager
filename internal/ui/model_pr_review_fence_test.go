package ui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
)

// prLeaveAndEnter is the user leaving the PR view and coming back, which
// moves gen on while an earlier ctrl+r's command is still unresolved.
func prLeaveAndEnter(r *prWorktreeRig) {
	r.m.prLeave()
	r.m.prEnter()
}

// prMark puts a file in the tree, which a prepare that removed and made the
// tree again would lose.
func prMark(t *testing.T, tree string) string {
	t.Helper()
	marker := filepath.Join(tree, "marker.txt")
	if err := os.WriteFile(marker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return marker
}

func prExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("%s is gone: %v", path, err)
	}
}

func TestAStaleSessionlessPrepareLeavesTheOpenReviewAlone(t *testing.T) {
	r := prSessionlessSetup(t)
	_, old := r.m.handleKey(prCtrlR)
	if old == nil {
		t.Fatalf("ctrl+r returned no prepare; status %q", prStatus(r.m))
	}
	prLeaveAndEnter(r)
	r.opened(t)
	marker := prMark(t, r.worktree())
	fetches, calls := r.fetches, r.git.count()
	want := r.storedFor(t, prSyntheticID)
	status, base := r.m.errBar.text, r.m.base

	msg := old().(prSessionlessMsg)
	if !errors.Is(msg.err, errPRSuperseded) || msg.target.path != "" {
		t.Fatalf("the old prepare answered err %v, path %q, want superseded and nothing made", msg.err, msg.target.path)
	}
	if r.fetches != fetches {
		t.Fatalf("the old prepare fetched: %d, was %d", r.fetches, fetches)
	}
	for _, call := range r.git.calls[calls:] {
		if strings.Contains(call, "worktree") || strings.Contains(call, "update-ref") {
			t.Fatalf("the old prepare ran git %s", call)
		}
	}
	prExists(t, marker)
	if n := prWorktreeCount(t, r.repo); n != 2 {
		t.Fatalf("the clone has %d worktrees, want the main one and the review's", n)
	}
	if got := r.storedFor(t, prSyntheticID); got != want {
		t.Fatalf("the old prepare changed the rows: %+v, want %+v", got, want)
	}

	_, cmd := r.m.handleMsg(msg)
	if cmd != nil || r.m.errBar.text != status || r.m.base != base || r.m.review.SessionID() != prSyntheticID {
		t.Fatalf("the dropped answer changed things: cmd %v, notice %q, base %v", cmd != nil, r.m.errBar.text, r.m.base)
	}
	if len(r.m.workspace.pr.reviewDone) != 0 || !r.m.workspace.pr.review.open {
		t.Fatalf("the dropped answer queued a clear or closed the review: %+v", r.m.workspace.pr.reviewDone)
	}
	prExists(t, marker)
}

func TestAStaleLinkedSessionPrepareLeavesTheOpenReviewAlone(t *testing.T) {
	r := prWorktreeSetup(t)
	old := r.prepare(t)
	prLeaveAndEnter(r)
	msg := r.diffMsg(t, r.prepare(t))
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	r.m.handleMsg(msg)
	if r.m.base != baseReview || r.m.review.SessionID() != prLinkedID {
		t.Fatalf("the diff did not open: base %v", r.m.base)
	}
	marker := prMark(t, r.worktree())
	fetches := r.fetches
	want := r.stored(t)
	status := r.m.errBar.text

	stale := r.diffMsg(t, old)
	if !errors.Is(stale.err, errPRSuperseded) || stale.worktree != "" {
		t.Fatalf("the old prepare answered err %v, worktree %q", stale.err, stale.worktree)
	}
	if r.fetches != fetches {
		t.Fatalf("the old prepare fetched: %d, was %d", r.fetches, fetches)
	}
	prExists(t, marker)
	if got := r.stored(t); got != want {
		t.Fatalf("the old prepare changed the rows: %+v, want %+v", got, want)
	}
	_, cmd := r.m.handleMsg(stale)
	if cmd != nil || r.m.errBar.text != status || r.m.base != baseReview || r.m.review.SessionID() != prLinkedID {
		t.Fatalf("the dropped answer changed things: cmd %v, notice %q, base %v", cmd != nil, r.m.errBar.text, r.m.base)
	}
	prExists(t, marker)
}

func TestTheLatestRequestStillPreparesAfterASupersededOne(t *testing.T) {
	r := prSessionlessSetup(t)
	_, old := r.m.handleKey(prCtrlR)
	prLeaveAndEnter(r)
	r.opened(t)
	if msg := old().(prSessionlessMsg); !errors.Is(msg.err, errPRSuperseded) {
		t.Fatalf("err %v", msg.err)
	}
	if r.m.errBar.text == "" || !strings.Contains(r.m.errBar.text, "PR 101") {
		t.Fatalf("notice %q", r.m.errBar.text)
	}
	if got := r.closeAndClear(t); got.err != nil || prDirEntries(t, r.dir()) != nil {
		t.Fatalf("clear err %v, worktrees %v", got.err, prDirEntries(t, r.dir()))
	}
}

func prSweepRig(t *testing.T) *prWorktreeRig {
	t.Helper()
	r := prSessionlessSetup(t)
	prWire(t, prWriteConfig(t, ""), &prStubReader{}, &exec.Fake{})
	return r
}

func TestEnteringThePRViewSweepsALeakedWorktree(t *testing.T) {
	r := prSweepRig(t)
	leaked := r.worktree()
	prGitRun(t, r.repo, "worktree", "add", "--detach", leaked, "HEAD")
	other := filepath.Join(r.dir(), "keepme")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	r.m.prLeave()
	cmd := r.m.prEnter()
	msg := prMsgOf[prSweepMsg](t, cmd)
	if msg.err != nil || msg.gen != r.m.workspace.pr.gen {
		t.Fatalf("sweep err %v, gen %d (now %d)", msg.err, msg.gen, r.m.workspace.pr.gen)
	}
	if got := prDirEntries(t, r.dir()); len(got) != 1 || got[0] != "keepme" {
		t.Fatalf("worktrees %v, want only the directory not named by us", got)
	}
	if n := prWorktreeCount(t, r.repo); n != 1 {
		t.Fatalf("the clone has %d worktrees, want the registration pruned", n)
	}
}

func TestEnteringWithAConfigDirThatIsNotAbsoluteSweepsNothing(t *testing.T) {
	r := prSweepRig(t)
	r.m.services.configDir = ""
	if cmd := r.m.prSweepCmd(); cmd != nil {
		t.Fatal("a sweep was started with no config directory")
	}
}

func TestNoSweepWhileAPRReviewIsOpenOrPreparing(t *testing.T) {
	r := prSweepRig(t)
	if r.m.prSweepCmd() == nil {
		t.Fatal("test setup: an idle view starts no sweep")
	}
	r.m.workspace.pr.reviewing = r.m.workspace.pr.gen
	if r.m.prSweepCmd() != nil {
		t.Fatal("a sweep was started while a diff was being prepared")
	}
	r.m.workspace.pr.reviewing = 0
	r.m.workspace.pr.review.open = true
	if r.m.prSweepCmd() != nil {
		t.Fatal("a sweep was started while a PR review was open")
	}
}

func TestADelayedSweepNeverRemovesTheTreeOfAReviewOpenedMeanwhile(t *testing.T) {
	r := prSweepRig(t)
	sweep := r.m.prSweepCmd()
	if sweep == nil {
		t.Fatal("no sweep started")
	}
	r.opened(t)
	marker := prMark(t, r.worktree())
	want := r.storedFor(t, prSyntheticID)
	msg := sweep().(prSweepMsg)
	if !errors.Is(msg.err, errPRSuperseded) {
		t.Fatalf("the delayed sweep answered %v, want superseded", msg.err)
	}
	prExists(t, marker)
	if got := r.storedFor(t, prSyntheticID); got != want {
		t.Fatalf("rows %+v, want %+v", got, want)
	}
	if _, cmd := r.m.handleMsg(msg); cmd != nil || r.m.base != baseReview || !strings.Contains(r.m.errBar.text, "PR 101") {
		t.Fatalf("the dropped sweep changed things: notice %q, base %v", r.m.errBar.text, r.m.base)
	}
}

func TestAPrepareDelayedPastANewerSweepIsSuperseded(t *testing.T) {
	r := prSweepRig(t)
	_, open := r.m.handleKey(prCtrlR)
	prLeaveAndEnter(r)
	sweep := r.m.prSweepCmd()
	if msg := sweep().(prSweepMsg); msg.err != nil {
		t.Fatal(msg.err)
	}
	if msg := open().(prSessionlessMsg); !errors.Is(msg.err, errPRSuperseded) || msg.target.path != "" {
		t.Fatalf("the old prepare answered err %v, path %q", msg.err, msg.target.path)
	}
	if prDirEntries(t, r.dir()) != nil {
		t.Fatalf("worktrees %v", prDirEntries(t, r.dir()))
	}
}

func TestASweepFailureShowsAndASupersededOrStaleOneDoesNot(t *testing.T) {
	r := prSweepRig(t)
	done := r.m.prSweepCmd()().(prSweepMsg)
	failed := func(err error) prSweepMsg { m := done; m.err = err; return m }
	stale := failed(errors.New("stale failure"))
	stale.gen--
	r.m.handleMsg(failed(errPRSuperseded))
	r.m.handleMsg(stale)
	r.m.handleMsg(done)
	if r.m.errBar.text != "" {
		t.Fatalf("notice %q", r.m.errBar.text)
	}
	r.m.handleMsg(failed(errors.New("clear /x: remove failed\nsecond line")))
	if !strings.Contains(r.m.errBar.text, "remove failed") || strings.Contains(r.m.errBar.text, "second line") {
		t.Fatalf("notice %q", r.m.errBar.text)
	}
}

func TestACompletedSweepFailureDoesNotReplaceANewerRequestsStatus(t *testing.T) {
	r := prSweepRig(t)
	failed := r.m.prSweepCmd()().(prSweepMsg)
	failed.err = errors.New("clear /x: remove failed")
	if _, cmd := r.m.handleKey(prCtrlR); cmd == nil {
		t.Fatalf("ctrl+r started no prepare; status %q", prStatus(r.m))
	}
	status := r.m.errBar.text
	if !strings.Contains(status, "preparing a worktree") {
		t.Fatalf("test setup: notice %q", status)
	}
	r.m.handleMsg(failed)
	if r.m.errBar.text != status {
		t.Fatalf("the old sweep's failure replaced the notice: %q", r.m.errBar.text)
	}
}

func TestAStaleDirectReviewLeavesTheOpenReviewAlone(t *testing.T) {
	m := prLinkedModel(t)
	f := &prFakeReview{}
	prWireReview(t, m, f)
	m.services.configDir = t.TempDir()
	_, old := m.handleKey(prCtrlR)
	if old == nil {
		t.Fatalf("ctrl+r returned no review; status %q", prStatus(m))
	}
	m.prLeave()
	m.prEnter()
	_, fresh := m.handleKey(prCtrlR)
	if fresh == nil {
		t.Fatalf("the second ctrl+r returned no review; status %q", prStatus(m))
	}
	msg := fresh().(prDiffMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	m.handleMsg(msg)
	if m.base != baseReview || m.review.SessionID() != prLinkedID {
		t.Fatalf("the diff did not open: base %v", m.base)
	}
	calls, box, status := f.calls(), f.box.sessionID, m.errBar.text
	f.box.sessionID = ""

	stale := old().(prDiffMsg)
	if !errors.Is(stale.err, errPRSuperseded) {
		t.Fatalf("the old review answered err %v, notice %q", stale.err, stale.notice)
	}
	if got := f.calls(); len(got) != len(calls) {
		t.Fatalf("the old review asked gh and fetched: %v, was %v", got, calls)
	}
	if f.box.sessionID != "" || box == "" {
		t.Fatalf("the old review wrote the mailbox for %q (the new one wrote for %q)", f.box.sessionID, box)
	}
	_, cmd := m.handleMsg(stale)
	if cmd != nil || m.errBar.text != status || m.base != baseReview {
		t.Fatalf("the dropped answer changed things: cmd %v, notice %q, base %v", cmd != nil, m.errBar.text, m.base)
	}
}

func TestADirectReviewThatFallsBackStillChecksItsRequestAgain(t *testing.T) {
	r := prWorktreeSetup(t)
	old := r.prepare(t)
	prLeaveAndEnter(r)
	fresh := r.prepare(t)
	r.m.handleMsg(r.diffMsg(t, fresh))
	marker := prMark(t, r.worktree())
	fetches := r.fetches
	if stale := r.diffMsg(t, old); !errors.Is(stale.err, errPRSuperseded) || r.fetches != fetches {
		t.Fatalf("err %v, fetches %d (was %d)", stale.err, r.fetches, fetches)
	}
	prExists(t, marker)
}

func TestAStaleRequestWhoseCloneIsGoneIsStillSuperseded(t *testing.T) {
	t.Run("session-less", func(t *testing.T) {
		r := prSessionlessSetup(t)
		gone := t.TempDir()
		r.git.allow(gone)
		r.m.workspace.pr.cfg.Repos[0].Path = gone
		_, old := r.m.handleKey(prCtrlR)
		if old == nil {
			t.Fatalf("ctrl+r returned no prepare; status %q", prStatus(r.m))
		}
		prLeaveAndEnter(r)
		r.m.workspace.pr.cfg.Repos[0].Path = r.repo
		r.opened(t)
		status := r.m.errBar.text
		msg := old().(prSessionlessMsg)
		if !errors.Is(msg.err, errPRSuperseded) {
			t.Fatalf("the old prepare answered err %v", msg.err)
		}
		if _, cmd := r.m.handleMsg(msg); cmd != nil || r.m.errBar.text != status || r.m.base != baseReview {
			t.Fatalf("the dropped answer changed things: notice %q, base %v", r.m.errBar.text, r.m.base)
		}
	})
	t.Run("linked session", func(t *testing.T) {
		r := prWorktreeSetup(t)
		gone := t.TempDir()
		r.git.allow(gone)
		prLinkedSession(t, r.m).Cwd = gone
		old := r.prepare(t)
		prLinkedSession(t, r.m).Cwd = r.repo
		prLeaveAndEnter(r)
		r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
		status := r.m.errBar.text
		stale := r.diffMsg(t, old)
		if !errors.Is(stale.err, errPRSuperseded) {
			t.Fatalf("the old prepare answered err %v", stale.err)
		}
		if _, cmd := r.m.handleMsg(stale); cmd != nil || r.m.errBar.text != status || r.m.base != baseReview {
			t.Fatalf("the dropped answer changed things: notice %q, base %v", r.m.errBar.text, r.m.base)
		}
	})
}

// prHoldFetch makes the first PR fetch wait for release, answering fail
// when it is not nil, so a review can be held while it holds the ledger.
func prHoldFetch(t *testing.T, fail error) (started <-chan struct{}, release func()) {
	t.Helper()
	begun, free := make(chan struct{}), make(chan struct{})
	var once sync.Once
	base := prReviewDeps
	prReviewDeps = func(dir string) prdiff.Deps {
		d := base(dir)
		inner := d.Fetch
		d.Fetch = func(ctx context.Context, root, repo string, n int, remote string) (prdiff.Refs, error) {
			once.Do(func() { close(begun) })
			<-free
			if fail != nil {
				return prdiff.Refs{}, fail
			}
			return inner(ctx, root, repo, n, remote)
		}
		return d
	}
	t.Cleanup(func() { prReviewDeps = base })
	var freed sync.Once
	return begun, func() { freed.Do(func() { close(free) }) }
}

func prDirectModel(t *testing.T) (*Model, *prFakeReview) {
	t.Helper()
	m := prLinkedModel(t)
	f := &prFakeReview{}
	prWireReview(t, m, f)
	m.services.configDir = t.TempDir()
	return m, f
}

func prReissue(t *testing.T, m *Model) {
	t.Helper()
	m.prLeave()
	m.prEnter()
	if _, cmd := m.handleKey(prCtrlR); cmd == nil {
		t.Fatalf("the newer ctrl+r returned no command; status %q", prStatus(m))
	}
}

func TestAReviewHeldInItsFetchAnswersNothingOverANewerRequest(t *testing.T) {
	for name, fail := range map[string]error{"failure": errors.New("fetch PR 101: git exited 128: fatal: boom"), "success": nil} {
		t.Run(name, func(t *testing.T) {
			m, _ := prDirectModel(t)
			started, release := prHoldFetch(t, fail)
			_, old := m.handleKey(prCtrlR)
			if old == nil {
				t.Fatalf("ctrl+r returned no review; status %q", prStatus(m))
			}
			answer := make(chan prDiffMsg, 1)
			go func() { answer <- old().(prDiffMsg) }()
			<-started
			prReissue(t, m)
			status := m.errBar.text
			release()
			msg := <-answer
			if errors.Is(msg.err, errPRSuperseded) {
				t.Fatal("test setup: the held review was already refused")
			}
			if _, cmd := m.handleMsg(msg); cmd != nil || m.errBar.text != status || m.base != baseList {
				t.Fatalf("the overtaken answer changed things: notice %q (was %q), base %v", m.errBar.text, status, m.base)
			}
		})
	}
}

func TestAReviewThatFinishedBeforeANewerRequestAnswersNothingAfterIt(t *testing.T) {
	m, _ := prDirectModel(t)
	_, old := m.handleKey(prCtrlR)
	msg := old().(prDiffMsg)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	prReissue(t, m)
	status := m.errBar.text
	if _, cmd := m.handleMsg(msg); cmd != nil || m.errBar.text != status || m.base != baseList {
		t.Fatalf("the overtaken answer changed things: notice %q (was %q), base %v", m.errBar.text, status, m.base)
	}
}

func TestAnErrorOfARequestOvertakenBeforeItsDeliveryIsNotReported(t *testing.T) {
	t.Run("session-less", func(t *testing.T) {
		r := prSessionlessSetup(t)
		gone := t.TempDir()
		r.git.allow(gone)
		r.m.workspace.pr.cfg.Repos[0].Path = gone
		_, old := r.m.handleKey(prCtrlR)
		msg := old().(prSessionlessMsg)
		if msg.err == nil || errors.Is(msg.err, errPRSuperseded) {
			t.Fatalf("test setup: the request answered %v", msg.err)
		}
		prLeaveAndEnter(r)
		r.m.workspace.pr.cfg.Repos[0].Path = r.repo
		if _, cmd := r.m.handleKey(prCtrlR); cmd == nil {
			t.Fatalf("the newer ctrl+r returned no prepare; status %q", prStatus(r.m))
		}
		status := r.m.errBar.text
		if _, cmd := r.m.handleMsg(msg); cmd != nil || r.m.errBar.text != status {
			t.Fatalf("the overtaken error was reported: %q (was %q)", r.m.errBar.text, status)
		}
	})
	t.Run("linked session", func(t *testing.T) {
		r := prWorktreeSetup(t)
		gone := t.TempDir()
		r.git.allow(gone)
		prLinkedSession(t, r.m).Cwd = gone
		stale := r.diffMsg(t, r.prepare(t))
		if stale.err == nil || errors.Is(stale.err, errPRSuperseded) {
			t.Fatalf("test setup: the request answered %v", stale.err)
		}
		prLinkedSession(t, r.m).Cwd = r.repo
		prLeaveAndEnter(r)
		r.prepare(t)
		status := r.m.errBar.text
		if _, cmd := r.m.handleMsg(stale); cmd != nil || r.m.errBar.text != status {
			t.Fatalf("the overtaken error was reported: %q (was %q)", r.m.errBar.text, status)
		}
	})
}

func TestASessionlessPrepareOvertakenAtDeliveryStillClearsWhatItMade(t *testing.T) {
	r := prSessionlessSetup(t)
	_, old := r.m.handleKey(prCtrlR)
	msg := old().(prSessionlessMsg)
	prLeaveAndEnter(r)
	r.m.handleKey(prCtrlR)
	status := r.m.errBar.text
	_, cmd := r.m.handleMsg(msg)
	if r.m.base != baseList || r.m.errBar.text != status {
		t.Fatalf("the overtaken answer opened or spoke: base %v, notice %q", r.m.base, r.m.errBar.text)
	}
	if cleared := prMsgOf[prSessionlessClearedMsg](t, cmd); cleared.err != nil {
		t.Fatal(cleared.err)
	}
	if got := r.storedFor(t, prSyntheticID); got != (prStoredReview{}) || prDirEntries(t, r.dir()) != nil {
		t.Fatalf("the overtaken prepare left %+v and %v", got, prDirEntries(t, r.dir()))
	}
}

func TestTheFallbackChecksItsRequestAgainAfterARealNotAtHead(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.handleMsg(prHeadsMsg{gen: r.m.workspace.pr.gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}})
	var mu sync.Mutex
	fetched, fired := false, false
	base := prReviewDeps
	prReviewDeps = func(dir string) prdiff.Deps {
		d := base(dir)
		fetch, inner := d.Fetch, d.Git
		d.Fetch = func(ctx context.Context, root, repo string, n int, remote string) (prdiff.Refs, error) {
			refs, err := fetch(ctx, root, repo, n, remote)
			mu.Lock()
			fetched = true
			mu.Unlock()
			return refs, err
		}
		d.Git = prGitHook{inner: inner, before: func() {
			mu.Lock()
			defer mu.Unlock()
			if fetched && !fired {
				fired = true
				prWorktreeLedger.request(prWorktreesDir(r.config))
			}
		}}
		return d
	}
	t.Cleanup(func() { prReviewDeps = base })
	_, cmd := r.m.handleKey(prCtrlR)
	if cmd == nil {
		t.Fatalf("ctrl+r returned no review; status %q", prStatus(r.m))
	}
	msg := r.diffMsg(t, cmd)
	if !fired {
		t.Fatal("test setup: the direct review never reached the fallback")
	}
	if !errors.Is(msg.err, errPRSuperseded) || msg.worktree != "" {
		t.Fatalf("the fallback answered err %v, worktree %q", msg.err, msg.worktree)
	}
	if r.fetches != 1 || prDirEntries(t, r.dir()) != nil || prWorktreeCount(t, r.repo) != 1 {
		t.Fatalf("the fallback prepared: fetches %d, trees %v", r.fetches, prDirEntries(t, r.dir()))
	}
	if got := r.stored(t); got != (prStoredReview{}) || r.mailboxUsed() {
		t.Fatalf("the fallback wrote rows %+v or the mailbox", got)
	}
	status := r.m.errBar.text
	if _, next := r.m.handleMsg(msg); next != nil || r.m.errBar.text != status {
		t.Fatalf("the dropped answer changed things: notice %q (was %q)", r.m.errBar.text, status)
	}
}

type prGitHook struct {
	inner  exec.Runner
	before func()
}

func (g prGitHook) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	g.before()
	return g.inner.Run(ctx, name, args...)
}
