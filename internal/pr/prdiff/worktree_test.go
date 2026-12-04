package prdiff

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
)

type prRepo struct {
	dir, work, upstream string
	clone               string
	prSHA, baseSHA      string
}

// newPRRepo builds a GitHub-like upstream holding PR number of repo, and a
// clone whose origin is a fork without the PR. Both remotes carry GitHub URLs
// that the clone's config rewrites to local bare repositories, so nothing
// reaches the network.
func newPRRepo(t *testing.T, repo string, number int) prRepo {
	t.Helper()
	dir := t.TempDir()
	r := prRepo{
		dir:      dir,
		work:     filepath.Join(dir, "work"),
		upstream: filepath.Join(dir, "upstream.git"),
		clone:    filepath.Join(dir, "clone"),
	}
	fork := filepath.Join(dir, "fork.git")
	gitIn(t, dir, "init", "-q", "--bare", "-b", "main", r.upstream)
	gitIn(t, dir, "init", "-q", "--bare", "-b", "main", fork)
	gitIn(t, dir, "init", "-q", "-b", "main", r.work)
	r.baseSHA = commitFile(t, r.work, repo+" base")
	gitIn(t, r.work, "push", "-q", r.upstream, "main")
	gitIn(t, r.work, "push", "-q", fork, "main")
	gitIn(t, r.work, "checkout", "-q", "-b", "feature")
	r.prSHA = commitFile(t, r.work, repo+" pr")
	gitIn(t, r.work, "push", "-q", r.upstream, fmt.Sprintf("%s:refs/pull/%d/head", r.prSHA, number))

	gitIn(t, dir, "clone", "-q", fork, r.clone)
	name := repo[strings.Index(repo, "/")+1:]
	forkURL := "git@github.com:me/" + name + ".git"
	upURL := "https://github.com/" + repo + ".git"
	gitIn(t, r.clone, "remote", "set-url", "origin", forkURL)
	gitIn(t, r.clone, "config", "url."+fork+".insteadOf", forkURL)
	gitIn(t, r.clone, "remote", "add", "upstream", upURL)
	gitIn(t, r.clone, "config", "url."+r.upstream+".insteadOf", upURL)
	return r
}

// ghSays stands in for gh pr view: it records the repo asked and answers
// with the head commit heads gives for it.
func ghSays(asked *[]string, heads map[string]string) InfoFunc {
	return func(_ context.Context, _, repo string, number int) (Info, error) {
		*asked = append(*asked, fmt.Sprintf("%s %d", repo, number))
		return Info{BaseBranch: "main", HeadSHA: heads[repo]}, nil
	}
}

// wtDir is a fresh, not yet created <config dir>/pr/worktrees.
func wtDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "pr", "worktrees")
}

func worktreeCount(t *testing.T, root string) int {
	t.Helper()
	return strings.Count(gitIn(t, root, "worktree", "list", "--porcelain"), "worktree ")
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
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

func TestPrepareWorktreeIsDetachedAtThePRHead(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": strings.ToUpper(r.prSHA)}), Fetch: Fetch}
	head, branch := gitIn(t, r.clone, "rev-parse", "HEAD"), gitIn(t, r.clone, "symbolic-ref", "HEAD")

	p, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	want := Prepared{Path: filepath.Join(dir, "acme-widgets-7"), HeadSHA: r.prSHA, BaseRef: "refs/am-pr/7/base", BaseSHA: r.baseSHA}
	if p != want {
		t.Fatalf("Prepared = %+v, want %+v", p, want)
	}
	if got := gitIn(t, p.Path, "rev-parse", "HEAD"); got != r.prSHA {
		t.Fatalf("worktree HEAD = %s, want %s", got, r.prSHA)
	}
	if err := exec.Command("git", "-C", p.Path, "symbolic-ref", "-q", "HEAD").Run(); err == nil {
		t.Fatal("the worktree is on a branch, want detached")
	}
	if got := gitIn(t, p.Path, "rev-parse", p.BaseRef); got != r.baseSHA {
		t.Fatalf("%s in the worktree = %s, want %s", p.BaseRef, got, r.baseSHA)
	}
	if strings.Join(asked, "|") != "acme/widgets 7" {
		t.Fatalf("gh asked %q", asked)
	}
	if gitIn(t, r.clone, "rev-parse", "HEAD") != head || gitIn(t, r.clone, "symbolic-ref", "HEAD") != branch {
		t.Fatal("the clone's HEAD moved")
	}
	if got := gitIn(t, r.clone, "status", "--porcelain"); got != "" {
		t.Fatalf("the clone is dirty:\n%s", got)
	}
}

func TestPrepareWorktreeRunsNoCheckoutHook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the hook is a shell script")
	}
	r := newPRRepo(t, "acme/widgets", 7)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	hook := filepath.Join(r.clone, ".git", "hooks", "post-checkout")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(t.TempDir(), "probe")
	gitIn(t, r.clone, "worktree", "add", "-q", "--detach", probe, "HEAD")
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the probe checkout ran no hook, so this test proves nothing: %v", err)
	}
	gitIn(t, r.clone, "worktree", "remove", "--force", probe)
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}

	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}
	if _, err := PrepareWorktree(context.Background(), d, wtDir(t), r.clone, "acme/widgets", 7); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the post-checkout hook ran (stat err %v)", err)
	}
}

func TestPrepareWorktreeNameComesFromValidatedPartsOnly(t *testing.T) {
	fake := &prexec.Fake{}
	d := Deps{
		Git: fake,
		Info: func(context.Context, string, string, int) (Info, error) {
			t.Error("gh was asked")
			return Info{}, nil
		},
		Fetch: func(context.Context, string, string, int, string) (Refs, error) {
			t.Error("git fetch ran")
			return Refs{}, nil
		},
	}
	dir := wtDir(t)
	root := t.TempDir()
	type call struct {
		dir, root, repo string
		number          int
	}
	var calls []call
	for _, repo := range []string{"../x/y", "a/b/../c", "a/.", "a/..", "./b", "../b", "", "a", "a/b/c", "-a/b", "a/b c", `a\b/c`, "a/b\n", "/b"} {
		calls = append(calls, call{dir, root, repo, 7})
	}
	calls = append(calls,
		call{dir, root, "acme/widgets", 0},
		call{dir, root, "acme/widgets", -1},
		call{"wt", root, "acme/widgets", 7},
		call{"", root, "acme/widgets", 7},
		call{string(filepath.Separator), root, "acme/widgets", 7},
		call{t.TempDir(), root, "acme/widgets", 7},
		call{filepath.Join(t.TempDir(), "worktrees"), root, "acme/widgets", 7},
		call{dir, "clone", "acme/widgets", 7},
	)
	for _, c := range calls {
		if p, err := PrepareWorktree(context.Background(), d, c.dir, c.root, c.repo, c.number); err == nil {
			t.Errorf("PrepareWorktree(%q, %q, %q, %d) = %+v, want a refusal", c.dir, c.root, c.repo, c.number, p)
		}
	}
	if len(fake.Calls) != 0 {
		t.Fatalf("git calls = %+v, want none", fake.Calls)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("dir was created (lstat err %v)", err)
	}
}

func TestPrepareWorktreeFailsClosedWhenTheHeadMoved(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	moved := strings.Repeat("1", 40)
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": moved}), Fetch: Fetch}
	previous := filepath.Join(dir, "acme-widgets-6")
	gitIn(t, r.clone, "worktree", "add", "-q", "--detach", previous, "HEAD")

	_, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, s := range []string{"upstream's pull/7/head", r.prSHA[:7], moved[:7], "gh reports"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("err = %v, lacks %q", err, s)
		}
	}
	if got := strings.Join(entries(t, dir), " "); got != "acme-widgets-6" {
		t.Fatalf("dir holds %q, want the previous worktree kept", got)
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want the main one and the previous one", n)
	}
}

func TestSweepRemovesOnlyDirectoriesUnderDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	r := newPRRepo(t, "acme/widgets", 7)
	parent := t.TempDir()
	dir := filepath.Join(parent, "pr", "worktrees")
	sibling := filepath.Join(parent, "sibling")
	outside := t.TempDir()
	keep := filepath.Join(outside, "keep.txt")
	for _, p := range []string{filepath.Join(sibling, "s.txt"), keep, filepath.Join(dir, "stale-3", "x.txt"), filepath.Join(dir, "keepme", "x.txt"), filepath.Join(dir, "x-0", "x.txt"), filepath.Join(dir, "note")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "stale-3", ".git"), []byte("gitdir: /nonexistent/repo/.git/worktrees/stale-3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wt := filepath.Join(dir, "acme-widgets-7")
	gitIn(t, r.clone, "worktree", "add", "-q", "--detach", wt, "HEAD")
	for _, link := range []string{filepath.Join(dir, "link"), filepath.Join(wt, "escape"), filepath.Join(dir, "stale-3", "escape")} {
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
	}

	if err := SweepWorktrees(context.Background(), Deps{}, dir); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(entries(t, dir), " "); got != "keepme link note x-0" {
		t.Fatalf("dir holds %q, want the symlink, the file and the directories not named by us untouched", got)
	}
	for _, p := range []string{keep, filepath.Join(sibling, "s.txt")} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s is gone: %v", p, err)
		}
	}
	if target, err := os.Readlink(filepath.Join(dir, "link")); err != nil || target != outside {
		t.Fatalf("link = %q, %v", target, err)
	}
	if n := worktreeCount(t, r.clone); n != 1 {
		t.Fatalf("the clone has %d worktrees, want the registration pruned", n)
	}
}

func TestSweepRefusesARelativeOrSymlinkedDir(t *testing.T) {
	if err := SweepWorktrees(context.Background(), Deps{Git: &prexec.Fake{}}, "wt"); err == nil {
		t.Fatal("a relative dir was swept")
	}
	if err := SweepWorktrees(context.Background(), Deps{Git: &prexec.Fake{}}, wtDir(t)); err != nil {
		t.Fatalf("a missing dir: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	outside := t.TempDir()
	if err := os.Mkdir(filepath.Join(outside, "victim"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := wtDir(t)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	if err := SweepWorktrees(context.Background(), Deps{Git: &prexec.Fake{}}, link); err == nil {
		t.Fatal("a symlinked dir was swept")
	}
	if _, err := os.Stat(filepath.Join(outside, "victim")); err != nil {
		t.Fatalf("the symlink was followed: %v", err)
	}
}

func TestSweepSurvivesALockedOrDirtyWorktree(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	locked, dirty := filepath.Join(dir, "acme-widgets-7"), filepath.Join(dir, "acme-widgets-8")
	gitIn(t, r.clone, "worktree", "add", "-q", "--detach", locked, "HEAD")
	gitIn(t, r.clone, "worktree", "lock", locked)
	gitIn(t, r.clone, "worktree", "add", "-q", "--detach", dirty, "HEAD")
	for name, body := range map[string]string{"f.txt": "changed", "untracked.txt": "new"} {
		if err := os.WriteFile(filepath.Join(dirty, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	head := gitIn(t, r.clone, "rev-parse", "HEAD")

	if err := SweepWorktrees(context.Background(), Deps{}, dir); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("dir holds %q", got)
	}
	if n := worktreeCount(t, r.clone); n != 1 {
		t.Fatalf("the clone has %d worktrees, want 1", n)
	}
	if gitIn(t, r.clone, "rev-parse", "HEAD") != head || gitIn(t, r.clone, "status", "--porcelain") != "" {
		t.Fatal("the clone itself changed")
	}
}

func TestTwoPRsInDifferentReposDoNotCollide(t *testing.T) {
	a, b := newPRRepo(t, "acme/widgets", 7), newPRRepo(t, "other/widgets", 7)
	dir := wtDir(t)
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": a.prSHA, "other/widgets": b.prSHA}), Fetch: Fetch}
	ctx := context.Background()

	pa, err := PrepareWorktree(ctx, d, dir, a.clone, "acme/widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := PrepareWorktree(ctx, d, dir, b.clone, "other/widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if pa.Path == pb.Path || filepath.Base(pb.Path) != "other-widgets-7" {
		t.Fatalf("paths %q and %q", pa.Path, pb.Path)
	}
	if got := gitIn(t, pb.Path, "rev-parse", "HEAD"); got != b.prSHA {
		t.Fatalf("second worktree HEAD = %s, want %s", got, b.prSHA)
	}
	body, err := os.ReadFile(filepath.Join(pb.Path, "f.txt"))
	if err != nil || string(body) != "other/widgets pr" {
		t.Fatalf("second worktree f.txt = %q, %v", body, err)
	}
	if got := entries(t, dir); strings.Join(got, " ") != "other-widgets-7" {
		t.Fatalf("dir holds %q, want only the second PR", got)
	}
	if n := worktreeCount(t, a.clone); n != 1 {
		t.Fatalf("the first clone has %d worktrees, want 1", n)
	}
	if got := gitIn(t, a.clone, "rev-parse", "refs/am-pr/7/head"); got != a.prSHA {
		t.Fatalf("the first clone's PR ref moved to %s", got)
	}

	if _, err := PrepareWorktree(ctx, d, dir, a.clone, "acme/widgets", 7); err != nil {
		t.Fatalf("preparing the first PR again: %v", err)
	}
	if n := worktreeCount(t, b.clone); n != 1 {
		t.Fatalf("the second clone has %d worktrees, want 1", n)
	}
}

func TestSameNamedReposReplaceEachOther(t *testing.T) {
	a, b := newPRRepo(t, "a-b/c", 7), newPRRepo(t, "a/b-c", 7)
	dir := wtDir(t)
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"a-b/c": a.prSHA, "a/b-c": b.prSHA}), Fetch: Fetch}
	ctx := context.Background()

	pa, err := PrepareWorktree(ctx, d, dir, a.clone, "a-b/c", 7)
	if err != nil {
		t.Fatal(err)
	}
	pb, err := PrepareWorktree(ctx, d, dir, b.clone, "a/b-c", 7)
	if err != nil {
		t.Fatal(err)
	}
	if pa.Path != pb.Path {
		t.Fatalf("paths %q and %q, want the same name", pa.Path, pb.Path)
	}
	if got := gitIn(t, pb.Path, "rev-parse", "HEAD"); got != b.prSHA {
		t.Fatalf("worktree HEAD = %s, want the second PR's %s", got, b.prSHA)
	}
	if n := worktreeCount(t, a.clone); n != 1 {
		t.Fatalf("the first clone has %d worktrees, want 1", n)
	}
	if got := entries(t, dir); len(got) != 1 {
		t.Fatalf("dir holds %q, want one worktree", got)
	}
}

func TestSweepRefusesRootAndHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	for _, name := range []string{"Documents", "acme-widgets-7"} {
		if err := os.MkdirAll(filepath.Join(home, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// A filesystem root is only ever checked, never swept, so a broken
	// check cannot delete anything outside the test's temp directories.
	roots := []string{string(filepath.Separator)}
	if v := filepath.VolumeName(home); v != "" {
		roots = append(roots, v+string(filepath.Separator))
	}
	for _, root := range roots {
		if err := checkWorktreeDir(root); err == nil {
			t.Errorf("checkWorktreeDir(%q) accepted a filesystem root", root)
		}
	}
	if err := checkWorktreeDir(filepath.Join(home, ".config", "agent-manager", "pr", "worktrees")); err != nil {
		t.Errorf("checkWorktreeDir refused the real layout: %v", err)
	}

	fake := &prexec.Fake{}
	for _, dir := range []string{home, home + string(filepath.Separator), filepath.Join(home, "x", ".."), filepath.Join(home, "worktrees")} {
		if err := SweepWorktrees(context.Background(), Deps{Git: fake}, dir); err == nil {
			t.Errorf("SweepWorktrees(%q) succeeded, want a refusal", dir)
		}
	}
	if got := strings.Join(entries(t, home), " "); got != "Documents acme-widgets-7" {
		t.Fatalf("home holds %q", got)
	}
	if len(fake.Calls) != 0 {
		t.Fatalf("git calls = %+v", fake.Calls)
	}
}

func TestSweepLeavesDirectoriesNotNamedByUs(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".config", "agent-manager", "pr", "worktrees")
	names := []string{".git", "Documents", "acme-widgets", "x-0", "x-07", "x-7a", "-7"}
	for _, name := range append([]string{"acme-widgets-7"}, names...) {
		if err := os.MkdirAll(filepath.Join(dir, name, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	if err := SweepWorktrees(context.Background(), Deps{Git: &prexec.Fake{}}, dir); err != nil {
		t.Fatal(err)
	}
	got := entries(t, dir)
	if strings.Join(got, " ") != strings.Join(sortedCopy(names), " ") {
		t.Fatalf("dir holds %q, want only acme-widgets-7 removed", got)
	}
}

func sortedCopy(s []string) []string {
	c := append([]string(nil), s...)
	slices.Sort(c)
	return c
}

func TestSweepRunsNoGitAgainstAGuessedRepository(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	other := filepath.Join(t.TempDir(), "other-1")
	gitIn(t, r.clone, "worktree", "add", "-q", "--detach", other, "HEAD")
	write := func(name, gitdir string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name, ".git"), []byte("gitdir: "+gitdir+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	plain := filepath.Join(r.clone, "plain", "worktrees", "plain-1")
	if err := os.MkdirAll(plain, 0o755); err != nil {
		t.Fatal(err)
	}
	write("plain-1", plain)
	write("borrowed-2", filepath.Join(r.clone, ".git", "worktrees", "other-1"))
	write("missing-3", "/nonexistent/repo/.git/worktrees/missing-3")
	outside := filepath.Join(t.TempDir(), "wt-4")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	write("outside-4", outside)

	fake := &prexec.Fake{}
	if err := SweepWorktrees(context.Background(), Deps{Git: fake}, dir); err != nil {
		t.Fatal(err)
	}
	if len(fake.Calls) != 0 {
		t.Fatalf("git ran against a repository read from a .git file that does not check out: %+v", fake.Calls)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("dir holds %q", got)
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want its other worktree still registered", n)
	}
}

func TestGitIsIsolatedFromTheUserConfig(t *testing.T) {
	if os.Getenv("GIT_CONFIG_GLOBAL") != os.DevNull || os.Getenv("GIT_CONFIG_NOSYSTEM") != "1" {
		t.Fatal("TestMain lets git read the user's global or system config")
	}
}

func TestPrepareWorktreeStopsWhenTheSweepFails(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks and modes differ on Windows")
	}
	r := newPRRepo(t, "acme/widgets", 7)
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	t.Run("dir is a symlink", func(t *testing.T) {
		outside := t.TempDir()
		dir := wtDir(t)
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, dir); err != nil {
			t.Fatal(err)
		}
		if _, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7); err == nil {
			t.Fatal("prepared a worktree through a symlinked dir")
		}
		if got := entries(t, outside); len(got) != 0 {
			t.Fatalf("the symlink's target holds %q", got)
		}
	})

	t.Run("an entry cannot be removed", func(t *testing.T) {
		dir := wtDir(t)
		stuck := filepath.Join(dir, "zzz-9", "ro")
		if err := os.MkdirAll(stuck, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(stuck, "f"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(stuck, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(stuck, 0o755) })
		if _, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7); err == nil {
			t.Fatal("prepared a second worktree beside one the sweep could not remove")
		}
		if _, err := os.Lstat(filepath.Join(dir, "acme-widgets-7")); !os.IsNotExist(err) {
			t.Fatalf("the worktree was added (lstat err %v)", err)
		}
	})
	if n := worktreeCount(t, r.clone); n != 1 {
		t.Fatalf("the clone has %d worktrees, want 1", n)
	}
}

// victimTree is a worktree-named directory a refused sweep must leave.
func victimTree(t *testing.T, dir string) string {
	t.Helper()
	victim := filepath.Join(dir, "acme-widgets-3")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(victim, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(victim, "keep.txt")
}

// refusedDirs are the shapes of one pr/worktrees that must all be refused
// untouched: each is a dir another path component redirects, or spells
// differently from its clean form.
func refusedDirs(t *testing.T) (dirs map[string]string, kept []string) {
	t.Helper()
	real := wtDir(t)
	kept = append(kept, victimTree(t, real))

	target := t.TempDir()
	kept = append(kept, victimTree(t, target))
	linked := wtDir(t)
	if err := os.MkdirAll(filepath.Dir(linked), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, linked); err != nil {
		t.Fatal(err)
	}

	elsewhere := t.TempDir()
	kept = append(kept, victimTree(t, filepath.Join(elsewhere, "worktrees")))
	parentLinked := filepath.Join(t.TempDir(), "pr")
	if err := os.Symlink(elsewhere, parentLinked); err != nil {
		t.Fatal(err)
	}

	dirs = map[string]string{"symlinked pr parent": filepath.Join(parentLinked, "worktrees")}
	sep := string(filepath.Separator)
	for name, dir := range map[string]string{"real": real, "symlinked worktrees": linked} {
		dirs[name+" with a trailing separator"] = dir + sep
		dirs[name+" with a trailing dot"] = dir + sep + "."
		dirs[name+" with a dotdot"] = dir + sep + "x" + sep + ".."
	}
	return dirs, kept
}

func TestSweepRefusesAnUncleanOrRedirectedDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dirs, kept := refusedDirs(t)
	for name, dir := range dirs {
		fake := &prexec.Fake{}
		if err := SweepWorktrees(context.Background(), Deps{Git: fake}, dir); err == nil {
			t.Errorf("%s: SweepWorktrees(%q) succeeded, want a refusal", name, dir)
		}
		if len(fake.Calls) != 0 {
			t.Errorf("%s: git calls = %+v", name, fake.Calls)
		}
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s is gone: %v", p, err)
		}
	}
}

func TestPrepareWorktreeRefusesABadDirBeforeAnyCall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	dirs, kept := refusedDirs(t)
	file := filepath.Join(t.TempDir(), "pr", "worktrees")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirs["a file"] = file

	fake := &prexec.Fake{}
	d := Deps{
		Git: fake,
		Info: func(context.Context, string, string, int) (Info, error) {
			t.Error("gh was asked")
			return Info{}, nil
		},
		Fetch: func(context.Context, string, string, int, string) (Refs, error) {
			t.Error("the fetch ran")
			return Refs{}, nil
		},
	}
	for name, dir := range dirs {
		if _, err := PrepareWorktree(context.Background(), d, dir, t.TempDir(), "acme/widgets", 3); err == nil {
			t.Errorf("%s: PrepareWorktree(%q) succeeded, want a refusal", name, dir)
		}
	}
	if len(fake.Calls) != 0 {
		t.Fatalf("a refused dir ran git: %+v", fake.Calls)
	}
	for _, p := range kept {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s is gone: %v", p, err)
		}
	}
}
