package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/git"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	uireview "github.com/YoanWai/agent-manager/internal/ui/review"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	uisettings "github.com/YoanWai/agent-manager/internal/ui/settings"
	tea "github.com/charmbracelet/bubbletea"
)

// prAtHeadRig is the worktree rig with the linked session's checkout at the
// PR head and origin a fork of acme/web, so only the upstream remote can
// answer for the PR.
func prAtHeadRig(t *testing.T) *prWorktreeRig {
	t.Helper()
	r := prWorktreeSetup(t)
	prGitRun(t, r.repo, "checkout", "feature")
	prGitRun(t, r.repo, "remote", "set-url", "origin", "git@github.com:me/web.git")
	prGitRun(t, r.repo, "remote", "add", "upstream", "https://github.com/acme/web.git")
	r.m.workspace.pr.heads = []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}
	r.m.prSetData()
	return r
}

func (r *prWorktreeRig) atHead(t *testing.T) prDiffMsg {
	t.Helper()
	_, cmd := r.m.handleKey(prCtrlR)
	if cmd == nil {
		t.Fatalf("ctrl+r returned no review; status %q", prStatus(r.m))
	}
	msg, ok := cmd().(prDiffMsg)
	if !ok || msg.err != nil || msg.worktree != "" {
		t.Fatalf("the at-head review answered %+v", msg)
	}
	return msg
}

func TestTheAtHeadReviewAsksForTheRowsRepoAndFetchesFromItsRemote(t *testing.T) {
	r := prAtHeadRig(t)
	r.atHead(t)
	if strings.Join(r.repos, " ") != "acme/web" || strings.Join(r.remotes, " ") != "upstream" {
		t.Fatalf("gh was asked about %q and the fetch used remotes %q, want acme/web from upstream", r.repos, r.remotes)
	}
}

func TestTheAtHeadReviewQueuesNoMailboxLineSoAMovedRefCannotChangeTheBase(t *testing.T) {
	r := prAtHeadRig(t)
	r.atHead(t)
	root := uireviewsource.Canonical(r.repo)
	if r.box.sessionID != "" || r.box.cwd != "" || r.box.ref != "" {
		t.Fatalf("the review wrote to the mailbox: %+v", r.box)
	}
	prGitRun(t, r.repo, "update-ref", "refs/am-pr/101/base", prGitRun(t, r.repo, "rev-parse", "HEAD"))
	if base, err := r.st.ReviewBase(prLinkedID, root); err != nil || base != r.base {
		t.Fatalf("the stored base is %q (%v) after the cached ref moved, want %s", base, err, r.base)
	}
}

func prSeedStale(t *testing.T, r *prWorktreeRig, key string) {
	t.Helper()
	for _, err := range []error{
		r.st.SetReviewScope(prLinkedID, "uncommitted"),
		r.st.SetReviewBase(prLinkedID, key, "stale-base"),
		r.st.SetReviewRepo(prLinkedID, "/stale/repo"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	r.m.ledger.lifecycle.PickedRepos = map[string]string{prLinkedID: "/prior/pick"}
}

func TestAStaleStoredScopeBaseAndPickDoNotChangeTheAtHeadDiff(t *testing.T) {
	r := prAtHeadRig(t)
	root := uireviewsource.Canonical(r.repo)
	prSeedStale(t, r, root)

	msg := r.atHead(t)
	_, cmd := r.m.handleMsg(msg)
	if r.m.base != baseReview {
		t.Fatalf("the diff did not open: %q", r.m.errBar.text)
	}
	prefs := prMsgOf[uireviewsource.PreferencesMsg](t, cmd)
	if prefs.Preferred != root || prefs.Scope != git.ScopeBranch {
		t.Fatalf("the diff opens on %q in scope %v, want %q in branch scope", prefs.Preferred, prefs.Scope, root)
	}
	if base, err := r.st.ReviewBase(prLinkedID, root); err != nil || base != r.base {
		t.Fatalf("the stored base is %q (%v), want the PR base commit %s", base, err, r.base)
	}
	r.m.handleKey(key("esc"))
	r.m.handleMsg(prOtherMsg{})
	if got := r.m.ledger.lifecycle.PickedRepos[prLinkedID]; got != "/prior/pick" {
		t.Fatalf("the prior pick is %q after the review closed", got)
	}
}

func TestAStaleStoredScopeBaseAndPickDoNotChangeTheWorktreeDiff(t *testing.T) {
	r := prWorktreeSetup(t)
	prSeedStale(t, r, r.key())

	_, cmd := r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	prefs := prMsgOf[uireviewsource.PreferencesMsg](t, cmd)
	if prefs.Preferred != r.key() || prefs.Scope != git.ScopeBranch {
		t.Fatalf("the diff opens on %q in scope %v, want the worktree in branch scope", prefs.Preferred, prefs.Scope)
	}
	if base, err := r.st.ReviewBase(prLinkedID, r.key()); err != nil || base != r.base {
		t.Fatalf("the stored base is %q (%v), want the commit the prepare verified, %s", base, err, r.base)
	}
}

func prQuietDrop(t *testing.T, m *Model, msg tea.Msg, status string) {
	t.Helper()
	_, cmd := m.handleMsg(msg)
	if cmd != nil || m.base != baseList || m.review.Active() || m.errBar.text != status {
		t.Fatalf("the stale answer was not dropped quietly: cmd %v, base %v, notice %q (was %q)", cmd != nil, m.base, m.errBar.text, status)
	}
	if pick, ok := m.ledger.lifecycle.PickedRepos[prLinkedID]; ok {
		t.Fatalf("the stale answer picked %q", pick)
	}
}

func TestAnAnswerForAnUnlinkedRowIsDroppedQuietly(t *testing.T) {
	r := prWorktreeSetup(t)
	msg := r.diffMsg(t, r.prepare(t))
	r.m.workspace.pr.links, r.m.workspace.pr.heads = nil, nil
	r.m.prSetData()
	prQuietDrop(t, r.m, msg, r.m.errBar.text)
}

func TestAnAnswerForARelaunchedSessionIsDroppedQuietly(t *testing.T) {
	r := prWorktreeSetup(t)
	msg := r.diffMsg(t, r.prepare(t))
	prLinkedSession(t, r.m).AgentLaunchedAt = time.Now().Add(time.Hour)
	prQuietDrop(t, r.m, msg, r.m.errBar.text)
}

func TestAnAnswerForARowRelinkedToAnotherSessionIsDroppedQuietly(t *testing.T) {
	r := prWorktreeSetup(t)
	msg := r.diffMsg(t, r.prepare(t))
	other := prLinkedSession(t, r.m)
	clone := *other
	clone.ID, clone.Name = "another-session", "another"
	r.m.workspace.sessions = append(r.m.workspace.sessions, clone)
	r.m.workspace.pr.links = map[string]string{"acme/web#101": clone.ID}
	r.m.workspace.pr.heads = nil
	r.m.prSetData()
	if got := r.m.workspace.pr.resolved["acme/web#101"].SessionID; got != clone.ID {
		t.Fatalf("test setup: the row resolves to %q", got)
	}
	prQuietDrop(t, r.m, msg, r.m.errBar.text)
}

func TestTheAtHeadAnswerChecksTheLinkToo(t *testing.T) {
	r := prAtHeadRig(t)
	msg := r.atHead(t)
	r.m.workspace.pr.links, r.m.workspace.pr.heads = nil, nil
	r.m.prSetData()
	prQuietDrop(t, r.m, msg, r.m.errBar.text)
}

// prDroppedSessionless delivers a stale answer of the session-less prepare
// and runs the clear it queues, which removes the tree the prepare made.
func prDroppedSessionless(t *testing.T, r *prWorktreeRig, msg prSessionlessMsg) {
	t.Helper()
	status := r.m.errBar.text
	_, cmd := r.m.handleMsg(msg)
	pr := &r.m.workspace.pr
	if r.m.base != baseList || pr.review.open || r.m.errBar.text != status {
		t.Fatalf("the answer was not dropped quietly: base %v, review %+v, notice %q (was %q)", r.m.base, pr.review, r.m.errBar.text, status)
	}
	cleared := prMsgOf[prSessionlessClearedMsg](t, cmd)
	if cleared.err != nil || prDirEntries(t, r.dir()) != nil || prWorktreeCount(t, r.repo) != 1 {
		t.Fatalf("the stale target was not cleared: err %v, worktrees %v", cleared.err, prDirEntries(t, r.dir()))
	}
}

func TestACloneThatChangedDuringTheSessionlessPrepareDropsTheAnswerAndClearsTheTarget(t *testing.T) {
	r := prSessionlessSetup(t)
	msg := r.openSessionless(t)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	r.m.workspace.pr.cfg.Repos[0].Path = t.TempDir()
	prDroppedSessionless(t, r, msg)
}

func TestARowThatGotASessionDuringTheSessionlessPrepareDropsTheAnswer(t *testing.T) {
	r := prSessionlessSetup(t)
	msg := r.openSessionless(t)
	r.m.workspace.pr.links = map[string]string{"acme/web#101": prLinkedID}
	r.m.prSetData()
	prDroppedSessionless(t, r, msg)
}

func prDropRow(r *prWorktreeRig) {
	pr := &r.m.workspace.pr
	pr.own, pr.others = nil, nil
	r.m.prSetData()
}

func TestARowThatLeftTheListDuringTheSessionlessPrepareDropsTheAnswerAndClearsTheTarget(t *testing.T) {
	r := prSessionlessSetup(t)
	msg := r.openSessionless(t)
	if msg.err != nil {
		t.Fatal(msg.err)
	}
	prDropRow(r)
	if r.m.prHasRow("acme/web#101") {
		t.Fatal("test setup: the row is still listed")
	}
	prDroppedSessionless(t, r, msg)
}

func TestARowThatLeftTheListDuringTheLinkedPrepareDropsTheAnswerQuietly(t *testing.T) {
	r := prWorktreeSetup(t)
	msg := r.diffMsg(t, r.prepare(t))
	prDropRow(r)
	if r.m.prHasRow("acme/web#101") {
		t.Fatal("test setup: the row is still listed")
	}
	prQuietDrop(t, r.m, msg, r.m.errBar.text)
}

func TestTheAtHeadReviewStoresRepoBaseAndScopeAndAPlainReviewLoadsThem(t *testing.T) {
	r := prAtHeadRig(t)
	root := uireviewsource.Canonical(r.repo)
	if err := r.st.SetReviewRepo(prLinkedID, "/sibling/repo"); err != nil {
		t.Fatal(err)
	}

	r.atHead(t)

	if repo, err := r.st.ReviewRepo(prLinkedID); err != nil || repo != root {
		t.Fatalf("the stored repo is %q (%v), want the session's own checkout %q in place of the sibling", repo, err, root)
	}
	if base, err := r.st.ReviewBase(prLinkedID, root); err != nil || base != r.base {
		t.Fatalf("the stored base is %q (%v), want %s", base, err, r.base)
	}
	if scope, err := r.st.ReviewScope(prLinkedID); err != nil || scope != "branch" {
		t.Fatalf("the stored scope is %q (%v), want branch", scope, err)
	}
	sess := *prLinkedSession(t, r.m)
	plain := prMsgOf[uireviewsource.PreferencesMsg](t, uireviewsource.PreferencesCmd(r.st, sess, uireview.LoadRequest{}, "", false, uisettings.ReviewScopeSetting))
	if plain.Preferred != root || plain.Scope != git.ScopeBranch {
		t.Fatalf("a plain review opens on %q in scope %v, want %q in branch scope", plain.Preferred, plain.Scope, root)
	}
}

func TestTheWorktreeReviewStoresNoRepo(t *testing.T) {
	r := prWorktreeSetup(t)

	r.diffMsg(t, r.prepare(t))

	if repo, err := r.st.ReviewRepo(prLinkedID); err != nil || repo != "" {
		t.Fatalf("the worktree review stored repo %q (%v), want none", repo, err)
	}
}
