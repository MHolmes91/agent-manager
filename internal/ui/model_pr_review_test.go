package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	osexec "os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/YoanWai/agent-manager/internal/git"
	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
	"github.com/YoanWai/agent-manager/internal/store"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// prTempGit is the Deps.Git of these tests: real git, but only on paths
// under the test's own temp dirs, so no sweep or worktree add can reach
// anything else.
type prTempGit struct {
	t     *testing.T
	roots []string
	mu    sync.Mutex
	calls []string
}

func (g *prTempGit) allow(dir string) {
	g.roots = append(g.roots, dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		g.roots = append(g.roots, real)
	}
}

func (g *prTempGit) inside(p string) bool {
	for _, root := range g.roots {
		if rel, err := filepath.Rel(root, p); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (g *prTempGit) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	g.mu.Lock()
	g.calls = append(g.calls, strings.Join(args, " "))
	g.mu.Unlock()
	scoped := false
	for i, arg := range args {
		p := strings.TrimPrefix(arg, "--git-dir=")
		if i > 0 && args[i-1] == "-c" || p == os.DevNull || !filepath.IsAbs(p) {
			continue
		}
		if !g.inside(p) {
			g.t.Errorf("git outside the test's temp dirs: %s %v", name, args)
			return nil, errors.New("refused: outside the test's temp dirs")
		}
		scoped = true
	}
	if name != "git" || !scoped {
		g.t.Errorf("unscoped call: %s %v", name, args)
		return nil, errors.New("refused: unscoped")
	}
	return prexec.OS{}.Run(ctx, name, args...)
}

func (g *prTempGit) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

// prWorktreeRig is #101 linked by hand to add-rate-limiting, whose checkout
// is a temp repo on main while the PR head is a commit of feature. gh and
// the fetch are faked: the fetch writes the refs a real one would.
type prWorktreeRig struct {
	m              *Model
	st             *store.Store
	repo, config   string
	base, head     string
	git            *prTempGit
	box            *prFakeMailbox
	mu             sync.Mutex
	infoHead       string
	fetchErr       error
	fetches, infos int
	repos, remotes []string
}

func prGitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := osexec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func prWorktreeSetup(t *testing.T) *prWorktreeRig {
	t.Helper()
	if _, err := osexec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	drv, err := git.New()
	if err != nil {
		t.Skip("git not installed")
	}
	m := prSpaceModel(t, nil)
	m.workspace.pr.heads = nil
	m.prSetData()
	r := &prWorktreeRig{m: m, repo: t.TempDir(), config: t.TempDir(), git: &prTempGit{t: t}, box: &prFakeMailbox{}}
	r.git.allow(r.repo)
	r.git.allow(r.config)
	prGitRun(t, r.repo, "init", "-b", "main")
	prGitRun(t, r.repo, "config", "user.email", "t@t")
	prGitRun(t, r.repo, "config", "user.name", "t")
	if err := os.WriteFile(filepath.Join(r.repo, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prGitRun(t, r.repo, "add", "-A")
	prGitRun(t, r.repo, "commit", "-m", "base")
	r.base = prGitRun(t, r.repo, "rev-parse", "HEAD")
	prGitRun(t, r.repo, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(r.repo, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prGitRun(t, r.repo, "commit", "-am", "the PR")
	r.head = prGitRun(t, r.repo, "rev-parse", "HEAD")
	prGitRun(t, r.repo, "checkout", "main")
	prGitRun(t, r.repo, "remote", "add", "origin", "https://github.com/acme/web.git")
	r.infoHead = r.head

	m.services.gitDrv = drv
	m.services.configDir = r.config
	r.st = openTestStore(t, filepath.Join(t.TempDir(), "state.db"))
	t.Cleanup(func() { r.st.Close() })
	m.services.store = r.st
	prLinkedSession(t, m).Cwd = r.repo
	m.workspace.pr.cfg.Repos[0].Path = ""

	old := prReviewDeps
	prReviewDeps = func(string) prdiff.Deps {
		return prdiff.Deps{
			Info: func(_ context.Context, _, repo string, number int) (prdiff.Info, error) {
				r.mu.Lock()
				defer r.mu.Unlock()
				r.infos++
				r.repos = append(r.repos, repo)
				return prdiff.Info{BaseBranch: "main", HeadSHA: r.infoHead}, nil
			},
			Fetch: func(_ context.Context, root, remote string, number int, _ string) (prdiff.Refs, error) {
				r.mu.Lock()
				r.fetches++
				r.remotes = append(r.remotes, remote)
				err := r.fetchErr
				r.mu.Unlock()
				if err != nil {
					return prdiff.Refs{}, err
				}
				if !r.git.inside(root) {
					t.Errorf("fetched into %s, outside the test's temp dirs", root)
					return prdiff.Refs{}, errors.New("refused")
				}
				refs := prdiff.Refs{Head: fmt.Sprintf("refs/am-pr/%d/head", number), Base: fmt.Sprintf("refs/am-pr/%d/base", number)}
				prGitRun(t, root, "update-ref", refs.Head, r.head)
				prGitRun(t, root, "update-ref", refs.Base, r.base)
				return refs, nil
			},
			Mailbox: r.box,
			Git:     r.git,
		}
	}
	t.Cleanup(func() { prReviewDeps = old })
	prReviewScan(t, nil)
	return r
}

func (r *prWorktreeRig) dir() string { return filepath.Join(r.config, "pr", "worktrees") }

func (r *prWorktreeRig) worktree() string { return filepath.Join(r.dir(), "acme-web-101") }

func (r *prWorktreeRig) key() string { return uireviewsource.Canonical(r.worktree()) }

// prepare presses ctrl+r and delivers the fresh scan, returning the
// command that prepares the worktree.
func (r *prWorktreeRig) prepare(t *testing.T) tea.Cmd {
	t.Helper()
	_, scan := r.m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	if scan == nil {
		t.Fatalf("ctrl+r returned no scan; status %q, notice %q", prStatus(r.m), r.m.errBar.text)
	}
	_, cmd := r.m.handleMsg(scan())
	if cmd == nil {
		t.Fatalf("the scan started no review; status %q, notice %q", prStatus(r.m), r.m.errBar.text)
	}
	return cmd
}

func (r *prWorktreeRig) diffMsg(t *testing.T, cmd tea.Cmd) prDiffMsg {
	t.Helper()
	msg, ok := cmd().(prDiffMsg)
	if !ok {
		t.Fatal("the review command answered no prDiffMsg")
	}
	return msg
}

type prStoredReview struct{ repo, base, scope string }

func (r *prWorktreeRig) stored(t *testing.T) prStoredReview {
	t.Helper()
	repo, err := r.st.ReviewRepo(prLinkedID)
	if err != nil {
		t.Fatal(err)
	}
	base, err := r.st.ReviewBase(prLinkedID, r.key())
	if err != nil {
		t.Fatal(err)
	}
	scope, err := r.st.ReviewScope(prLinkedID)
	if err != nil {
		t.Fatal(err)
	}
	return prStoredReview{repo, base, scope}
}

func (r *prWorktreeRig) mailboxUsed() bool {
	r.box.mu.Lock()
	defer r.box.mu.Unlock()
	return r.box.sessionID != ""
}

func prDirEntries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestLinkedSessionNotAtHeadOpensTheDiffThroughAWorktree(t *testing.T) {
	r := prWorktreeSetup(t)
	msg := r.diffMsg(t, r.prepare(t))
	if msg.err != nil {
		t.Fatalf("the review failed: %v", msg.err)
	}
	want := prStoredReview{base: r.base, scope: "branch"}
	if got := r.stored(t); got != want {
		t.Fatalf("stored %+v, want %+v", got, want)
	}
	if got := prGitRun(t, r.worktree(), "rev-parse", "HEAD"); got != r.head {
		t.Fatalf("the worktree is at %s, want the PR head %s", got, r.head)
	}
	if got := prGitRun(t, r.repo, "rev-parse", "HEAD"); got != r.base {
		t.Fatalf("the session's own checkout moved to %s", got)
	}
	if r.mailboxUsed() {
		t.Fatal("the worktree path wrote the mailbox")
	}
	_, cmd := r.m.handleMsg(msg)
	if !r.m.workspace.pr.on || r.m.base != baseReview || r.m.review.SessionID() != prLinkedID || railSelectedSession(r.m).ID != prLinkedID {
		t.Fatalf("the diff did not open for the session: PR view %t, base %v, review %q", r.m.workspace.pr.on, r.m.base, r.m.review.SessionID())
	}
	if got := r.m.ledger.lifecycle.PickedRepos[prLinkedID]; got != r.key() {
		t.Fatalf("the review picks %q, want the worktree", got)
	}
	prefs := prMsgOf[uireviewsource.PreferencesMsg](t, cmd)
	if prefs.Preferred != r.key() || prefs.Scope != git.ScopeBranch {
		t.Fatalf("the review opens on %q in scope %v, want the worktree in branch scope", prefs.Preferred, prefs.Scope)
	}
	if !strings.Contains(r.m.errBar.text, "PR 101") || !r.m.errBar.worked() {
		t.Fatalf("notice %q (worked %t)", r.m.errBar.text, r.m.errBar.worked())
	}
}

func TestLinkedSessionAtHeadUsesTheSessionTreeAsToday(t *testing.T) {
	m := prLinkedModel(t)
	f := &prFakeReview{}
	prWireReview(t, m, f)
	config := t.TempDir()
	m.services.configDir = config
	recording := &prexec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		if slices.Contains(args, "--get-regexp") {
			return []byte("remote.origin.url https://github.com/acme/web.git\n"), nil
		}
		return nil, errors.New("no other git expected")
	}}
	wired := prReviewDeps
	prReviewDeps = func(dir string) prdiff.Deps { d := wired(dir); d.Git = recording; return d }
	t.Cleanup(func() { prReviewDeps = wired })
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	msg := prMsgOf[prDiffMsg](t, cmd)
	if msg.err != nil || msg.worktree != "" {
		t.Fatalf("review err %v, worktree %q", msg.err, msg.worktree)
	}
	if len(recording.Calls) != 1 || !slices.Contains(recording.Calls[0].Args, "--get-regexp") || prDirEntries(t, filepath.Join(config, "pr", "worktrees")) != nil {
		t.Fatalf("the at-head path ran %v beyond the remote lookup or made %v", recording.Calls, prDirEntries(t, filepath.Join(config, "pr", "worktrees")))
	}
	if f.box.sessionID != "" || !reflect.DeepEqual(f.calls(), []int{101}) {
		t.Fatalf("mailbox session %q, reviewed %v", f.box.sessionID, f.calls())
	}
	m.handleMsg(msg)
	if m.base != baseReview || m.review.SessionID() != prLinkedID {
		t.Fatalf("base %v, review %q", m.base, m.review.SessionID())
	}
}

func TestStoreIsWrittenBeforeTheDiffOpens(t *testing.T) {
	r := prWorktreeSetup(t)
	msg := r.diffMsg(t, r.prepare(t))
	if r.m.base != baseList || r.m.review.Active() {
		t.Fatal("the diff opened before its answer arrived")
	}
	if got := r.stored(t); got.base != r.base || got.scope != "branch" {
		t.Fatalf("stored %+v before the diff opens", got)
	}
	_, cmd := r.m.handleMsg(msg)
	prefs := prMsgOf[uireviewsource.PreferencesMsg](t, cmd)
	if prefs.Preferred != r.key() || r.mailboxUsed() {
		t.Fatalf("the first open reads %q, mailbox used %t", prefs.Preferred, r.mailboxUsed())
	}
}

func TestFetchFailureShowsTheErrorAndStaysInThePRView(t *testing.T) {
	r := prWorktreeSetup(t)
	r.fetchErr = errors.New("fetch PR 101: git exited 128: \x1b]52;c;aGk=\x07fatal: couldn't find remote ref\nsecond line")
	before := realRailOf(r.m)
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	if !r.m.prActive() || r.m.base != baseList || r.m.review.Active() {
		t.Fatalf("a failed fetch left the PR view: active %t, base %v", r.m.prActive(), r.m.base)
	}
	if want := "fetch PR 101: git exited 128: fatal: couldn't find remote ref"; r.m.errBar.text != want {
		t.Fatalf("notice %q, want %q", r.m.errBar.text, want)
	}
	if got := r.stored(t); got != (prStoredReview{}) || prDirEntries(t, r.dir()) != nil {
		t.Fatalf("a failed fetch stored %+v and made %v", got, prDirEntries(t, r.dir()))
	}
	if !reflect.DeepEqual(realRailOf(r.m), before) || r.m.workspace.pr.reviewing != 0 {
		t.Fatalf("a failed fetch moved the rail or left the review pending (%d)", r.m.workspace.pr.reviewing)
	}
}

func TestSecondCtrlRWhileOneIsPreparingIsRefused(t *testing.T) {
	r := prWorktreeSetup(t)
	first := r.prepare(t)
	if _, second := r.m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR}); second != nil {
		t.Fatal("a second ctrl+r started another prepare")
	}
	if r.m.errBar.text != "a PR diff is already being prepared" {
		t.Fatalf("notice %q", r.m.errBar.text)
	}
	r.m.handleMsg(r.diffMsg(t, first))
	if r.m.base != baseReview || r.git.count() == 0 {
		t.Fatalf("the first prepare did not open: base %v", r.m.base)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fetches != 1 {
		t.Fatalf("%d fetches, want one", r.fetches)
	}
}

func TestHeadMovingBetweenGhAndFetchFailsClosed(t *testing.T) {
	r := prWorktreeSetup(t)
	r.infoHead = r.base
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	if !strings.Contains(r.m.errBar.text, "but gh reports "+r.base[:7]) || !r.m.prActive() || r.m.base != baseList {
		t.Fatalf("notice %q, active %t, base %v", r.m.errBar.text, r.m.prActive(), r.m.base)
	}
	if got := r.stored(t); got != (prStoredReview{}) || prDirEntries(t, r.dir()) != nil {
		t.Fatalf("a moved head stored %+v and made %v", got, prDirEntries(t, r.dir()))
	}
}

func TestWorktreeIsSweptBeforeTheNextOpen(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	if r.m.base != baseReview {
		t.Fatalf("test setup: the first diff did not open: %q", r.m.errBar.text)
	}
	stale := filepath.Join(r.dir(), "acme-web-7")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	r.m.handleKey(key("esc"))
	if !r.m.prActive() {
		t.Fatal("test setup: esc did not return to the PR view")
	}
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	if r.m.base != baseReview {
		t.Fatalf("the second diff did not open: %q", r.m.errBar.text)
	}
	if got := prDirEntries(t, r.dir()); !reflect.DeepEqual(got, []string{"acme-web-101", "acme-web-7"}) {
		t.Fatalf("worktrees %v, want the new one and the directory that is not ours untouched", got)
	}
	if n := strings.Count(prGitRun(t, r.repo, "worktree", "list", "--porcelain"), "worktree "); n != 2 {
		t.Fatalf("%d worktrees registered, want the checkout and one PR tree", n)
	}
}

func TestNoStoreWriteOnUpdatePath(t *testing.T) {
	r := prWorktreeSetup(t)
	cmd := r.prepare(t)
	if got := r.stored(t); got != (prStoredReview{}) {
		t.Fatalf("the update path stored %+v", got)
	}
	if r.git.count() != 0 || prDirEntries(t, r.dir()) != nil {
		t.Fatalf("the update path ran git %v", r.git.calls)
	}
	msg := r.diffMsg(t, cmd)
	if got := r.stored(t); got.base != r.base {
		t.Fatalf("the command stored %+v", got)
	}
	if err := r.st.SetReviewScope(prLinkedID, ""); err != nil {
		t.Fatal(err)
	}
	r.m.handleMsg(msg)
	if got := r.stored(t); got.scope != "" || got.repo != "" {
		t.Fatalf("delivering the answer wrote the store: %+v", got)
	}
}

func TestCtrlRHintMatchesWhatItDoes(t *testing.T) {
	hinted := func(m *Model) bool { return strings.Contains(ansi.Strip(m.footer().Text), "ctrl+r review") }
	t.Run("no session, no clone", func(t *testing.T) {
		m := prModel(t)
		m.workspace.pr.cfg.Repos = nil
		if hinted(m) {
			t.Fatal("a row with no session and no clone hints ctrl+r")
		}
		if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR}); cmd != nil || prStatus(m) != prNoClone("acme/web") {
			t.Fatalf("cmd %t, status %q", cmd != nil, prStatus(m))
		}
	})
	t.Run("no session, a clone", func(t *testing.T) {
		r := prSessionlessSetup(t)
		if !hinted(r.m) {
			t.Fatal("no ctrl+r hint")
		}
		r.opened(t)
	})
	t.Run("linked, at the head", func(t *testing.T) {
		m := prLinkedModel(t)
		prWireReview(t, m, &prFakeReview{})
		if !hinted(m) {
			t.Fatal("no ctrl+r hint")
		}
		_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
		m.handleMsg(prMsgOf[prDiffMsg](t, cmd))
		if m.base != baseReview {
			t.Fatalf("the hinted ctrl+r opened nothing: %q", m.errBar.text)
		}
	})
	t.Run("linked, not at the head", func(t *testing.T) {
		r := prWorktreeSetup(t)
		if !hinted(r.m) {
			t.Fatal("no ctrl+r hint")
		}
		r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
		if r.m.base != baseReview {
			t.Fatalf("the hinted ctrl+r opened nothing: %q", r.m.errBar.text)
		}
	})
	t.Run("the help says what it does", func(t *testing.T) {
		m := prModel(t)
		help := ansi.Strip(strings.Join(m.prHelpLines(200), "\n"))
		if !strings.Contains(help, "worktree") || strings.Contains(help, "has it checked out") {
			t.Fatalf("the ctrl+r help:\n%s", help)
		}
	})
}

func TestLinkedSessionOutsideARepoUsesTheConfiguredClone(t *testing.T) {
	r := prWorktreeSetup(t)
	prLinkedSession(t, r.m).Cwd = t.TempDir()
	r.git.allow(prLinkedSession(t, r.m).Cwd)
	r.m.workspace.pr.cfg.Repos[0].Path = r.repo
	msg := r.diffMsg(t, r.prepare(t))
	if msg.err != nil || msg.worktree != r.key() || r.stored(t).base != r.base {
		t.Fatalf("err %v, stored %+v", msg.err, r.stored(t))
	}
}

func TestLinkedSessionOutsideARepoWithNoCloneSaysSo(t *testing.T) {
	r := prWorktreeSetup(t)
	prLinkedSession(t, r.m).Cwd = t.TempDir()
	r.git.allow(prLinkedSession(t, r.m).Cwd)
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	if want := `no local clone: set repos."acme/web".path`; r.m.errBar.text != want || !r.m.prActive() {
		t.Fatalf("notice %q, want %q", r.m.errBar.text, want)
	}
	if r.fetches != 0 || r.infos != 0 {
		t.Fatal("asked gh or fetched with no repository")
	}
}

func TestUnreadableHeadUsesTheWorktree(t *testing.T) {
	r := prWorktreeSetup(t)
	old := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { return nil }
	t.Cleanup(func() { prReadHeads = old })
	oldTimeout := prHeadsTimeout
	prHeadsTimeout = 0
	t.Cleanup(func() { prHeadsTimeout = oldTimeout })
	msg := r.diffMsg(t, r.prepare(t))
	if msg.err != nil || msg.worktree == "" {
		t.Fatalf("err %v, worktree %q", msg.err, msg.worktree)
	}
}

func TestRemovedSessionReviewsFromTheClone(t *testing.T) {
	m := prSpaceModel(t, nil)
	m.workspace.pr.heads = nil
	m.prSetData()
	m.workspace.sessions[prSessionIndex(t, m, prLinkedID)].ID = "gone"
	if _, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR}); cmd == nil || m.workspace.pr.reviewing != m.workspace.pr.gen {
		t.Fatalf("cmd %t, status %q", cmd != nil, prStatus(m))
	}
}

func TestReviewThatFindsTheHeadMovedSinceTheScanUsesTheWorktree(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.handleMsg(prHeadsMsg{gen: r.m.workspace.pr.gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}})
	_, cmd := r.m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	if cmd == nil {
		t.Fatalf("ctrl+r returned no review; status %q", prStatus(r.m))
	}
	msg := r.diffMsg(t, cmd)
	if msg.err != nil || msg.worktree != r.key() || r.mailboxUsed() {
		t.Fatalf("err %v, worktree %q, mailbox used %t", msg.err, msg.worktree, r.mailboxUsed())
	}
	r.m.handleMsg(msg)
	if r.m.base != baseReview || strings.Contains(r.m.errBar.text, "gh pr checkout") {
		t.Fatalf("base %v, notice %q", r.m.base, r.m.errBar.text)
	}
}

func TestPrDiffArrivedOutranksAHandPickedRepoWithTheWorktree(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.ledger.lifecycle.PickedRepos = map[string]string{prLinkedID: r.repo}
	_, cmd := r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	if got := r.m.ledger.lifecycle.PickedRepos[prLinkedID]; got != r.key() {
		t.Fatalf("the review picks %q, want the worktree", got)
	}
	if prefs := prMsgOf[uireviewsource.PreferencesMsg](t, cmd); prefs.Preferred != r.key() {
		t.Fatalf("the review opens on %q, want the worktree", prefs.Preferred)
	}
}

// prOtherMsg is a message no route claims, standing in for the next tick
// after the review closes.
type prOtherMsg struct{}

func (r *prWorktreeRig) pick() (string, bool) {
	got, ok := r.m.ledger.lifecycle.PickedRepos[prLinkedID]
	return got, ok
}

func TestPRWorktreeReviewLeavesTheStoredRepoAlone(t *testing.T) {
	r := prWorktreeSetup(t)
	if err := r.st.SetReviewRepo(prLinkedID, r.repo); err != nil {
		t.Fatal(err)
	}
	_, cmd := r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	if got := r.stored(t).repo; got != r.repo {
		t.Fatalf("the stored review repo is %q, want the session's own %q", got, r.repo)
	}
	if prefs := prMsgOf[uireviewsource.PreferencesMsg](t, cmd); prefs.Preferred != r.key() {
		t.Fatalf("the review opens on %q, want the worktree", prefs.Preferred)
	}
}

func TestPRWorktreeAnswerDroppedSetsNoPick(t *testing.T) {
	r := prWorktreeSetup(t)
	if err := r.st.SetReviewRepo(prLinkedID, r.repo); err != nil {
		t.Fatal(err)
	}
	msg := r.diffMsg(t, r.prepare(t))
	r.m.handleKey(runeKey("?"))
	if _, ok := surfaceOf[*prHelpSurface](r.m); !ok {
		t.Fatal("test setup: ? opened no key map")
	}
	r.m.handleMsg(msg)
	if r.m.base != baseList || r.m.review.Active() {
		t.Fatal("a dropped answer opened the diff")
	}
	if got, ok := r.pick(); ok {
		t.Fatalf("a dropped answer picked %q", got)
	}
	if got := r.stored(t).repo; got != r.repo {
		t.Fatalf("a dropped answer stored the review repo %q", got)
	}
}

func TestPRWorktreePriorPickIsRestoredOnEsc(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.ledger.lifecycle.PickedRepos = map[string]string{prLinkedID: r.repo}
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	r.m.handleKey(key("esc"))
	r.m.handleMsg(prOtherMsg{})
	if r.m.base != baseList || !r.m.prActive() {
		t.Fatal("test setup: esc did not close the review")
	}
	if got, _ := r.pick(); got != r.repo {
		t.Fatalf("after the review the session picks %q, want its own %q", got, r.repo)
	}
}

func TestPRWorktreePickIsDeletedWhenThereWasNone(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	r.m.handleKey(key("esc"))
	r.m.handleMsg(prOtherMsg{})
	if got, ok := r.pick(); ok {
		t.Fatalf("after the review the session still picks %q", got)
	}
}

func TestPRWorktreePickIsRestoredWhenTheReviewClosesAnotherWay(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.ledger.lifecycle.PickedRepos = map[string]string{prLinkedID: r.repo}
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	r.m.closeDiff()
	r.m.handleMsg(prOtherMsg{})
	if got, _ := r.pick(); got != r.repo {
		t.Fatalf("after closeDiff the session picks %q, want %q", got, r.repo)
	}
}

func TestPRWorktreePickDoesNotLeakAcrossTwoOpens(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.ledger.lifecycle.PickedRepos = map[string]string{prLinkedID: r.repo}
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	r.m.handleKey(key("esc"))
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	if got, _ := r.pick(); got != r.key() || r.m.base != baseReview {
		t.Fatalf("the second open picks %q, base %v", got, r.m.base)
	}
	r.m.closeDiff()
	// A second answer delivered with no message between the close and it
	// must still put back the session's own pick, not the first worktree.
	r.m.prDiffArrived(prDiffMsg{gen: r.m.workspace.pr.gen, sessionID: prLinkedID, number: 101, worktree: "/elsewhere/acme-web-101", notice: "PR 101", who: r.m.prIdentityOf(r.m.prAllPRs()[0])})
	if got, _ := r.pick(); got != "/elsewhere/acme-web-101" {
		t.Fatalf("the third open picks %q", got)
	}
	r.m.closeDiff()
	r.m.handleMsg(prOtherMsg{})
	if got, _ := r.pick(); got != r.repo {
		t.Fatalf("after three opens the session picks %q, want its own %q", got, r.repo)
	}
}

func TestPRWorktreeRestoreKeepsAPickMadeDuringTheReview(t *testing.T) {
	r := prWorktreeSetup(t)
	r.m.handleMsg(r.diffMsg(t, r.prepare(t)))
	r.m.ledger.lifecycle.PickedRepos[prLinkedID] = "/picked/by/hand"
	r.m.closeDiff()
	r.m.handleMsg(prOtherMsg{})
	if got, _ := r.pick(); got != "/picked/by/hand" {
		t.Fatalf("the restore overwrote a pick made in the review: %q", got)
	}
}
