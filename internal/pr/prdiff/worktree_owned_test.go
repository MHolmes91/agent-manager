package prdiff

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
)

// addOwned adds a worktree of clone at path and claims it as PrepareWorktree
// does.
func addOwned(t *testing.T, clone, path string) {
	t.Helper()
	gitIn(t, clone, "worktree", "add", "-q", "--detach", path, "HEAD")
	_, reg := registration(path)
	if reg == "" {
		t.Fatalf("%s is not a registered worktree", path)
	}
	sha := gitIn(t, path, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(reg, ownedMarker), []byte(sha+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// argvLog is a Deps.Git that runs real git and records every argv.
type argvLog struct {
	mu    sync.Mutex
	calls []string
}

func (l *argvLog) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	l.mu.Lock()
	l.calls = append(l.calls, strings.Join(args, " "))
	l.mu.Unlock()
	return promptlessGit{}.Run(ctx, name, args...)
}

func (l *argvLog) ran(word string) bool {
	for _, c := range l.calls {
		if strings.Contains(c, " "+word+" ") || strings.HasSuffix(c, " "+word) {
			return true
		}
	}
	return false
}

func TestSweepKeepsAnEditSavedInAnOwnedWorktreeAndSaysSo(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	edit := filepath.Join(wt, "f.txt")
	if err := os.WriteFile(edit, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	log := &argvLog{}

	err := SweepWorktrees(context.Background(), Deps{Git: log}, dir)
	var left *LeftError
	if !errors.As(err, &left) || len(left.Trees) != 1 || left.Trees[0].Path != wt {
		t.Fatalf("err = %v, want a LeftError naming %s", err, wt)
	}
	if !strings.HasPrefix(err.Error(), "left "+wt+": ") || strings.Contains(err.Error(), "\n") || !strings.Contains(err.Error(), "has local changes, ignored or untracked files") {
		t.Fatalf("err = %q, want left <path>: <first line of git's reason>", err)
	}
	if body, err := os.ReadFile(edit); err != nil || string(body) != "my edit" {
		t.Fatalf("the edit is %q, %v", body, err)
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want the registration kept", n)
	}
	if log.ran("prune") || strings.Contains(strings.Join(log.calls, "\n"), "--force") {
		t.Fatalf("git calls = %q, want no prune and no force", log.calls)
	}
}

func TestSweepKeepsALockedWorktree(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	gitIn(t, r.clone, "worktree", "lock", "--reason", "mine", wt)

	err := SweepWorktrees(context.Background(), Deps{}, dir)
	var left *LeftError
	if !errors.As(err, &left) {
		t.Fatalf("err = %v, want a LeftError", err)
	}
	if got := entries(t, dir); strings.Join(got, " ") != "acme-widgets-7" {
		t.Fatalf("dir holds %q", got)
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want 2", n)
	}
}

func TestSweepRemovesACleanOwnedWorktreeWithItsRegistration(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	log := &argvLog{}

	if err := SweepWorktrees(context.Background(), Deps{Git: log}, dir); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("dir holds %q", got)
	}
	if n := worktreeCount(t, r.clone); n != 1 {
		t.Fatalf("the clone has %d worktrees, want 1", n)
	}
	if log.ran("prune") || !log.ran("remove") {
		t.Fatalf("git calls = %q, want a worktree remove and no prune", log.calls)
	}
}

func TestSweepWithACanceledContextDeletesNothing(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	fake := &prexec.Fake{}

	if err := SweepWorktrees(ctx, Deps{Git: fake}, dir); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
	if len(fake.Calls) != 0 {
		t.Fatalf("git calls = %+v", fake.Calls)
	}
	if got := entries(t, dir); strings.Join(got, " ") != "acme-widgets-7" {
		t.Fatalf("dir holds %q", got)
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want 2", n)
	}
}

func TestSweepNeverFallsBackToDeletingWhenGitFails(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	fake := &prexec.Fake{Handler: func(string, []string) ([]byte, error) {
		return nil, prexec.Failure("fatal: simulated failure\nsecond line")
	}}

	err := SweepWorktrees(context.Background(), Deps{Git: fake}, dir)
	if err == nil || err.Error() != "left "+wt+": fatal: simulated failure" {
		t.Fatalf("err = %v", err)
	}
	if len(fake.Calls) != 1 {
		t.Fatalf("git calls = %+v, want the first failing check and nothing after it", fake.Calls)
	}
	if got := entries(t, dir); strings.Join(got, " ") != "acme-widgets-7" {
		t.Fatalf("dir holds %q", got)
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want 2", n)
	}
}

func TestPrepareWorktreeRefusesASameNamedTreeThatHoldsEdits(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	edit := filepath.Join(wt, "f.txt")
	if err := os.WriteFile(edit, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	fetched := false
	d := Deps{
		Info: func(context.Context, string, string, int) (Info, error) {
			return Info{BaseBranch: "main", HeadSHA: r.prSHA}, nil
		},
		Fetch: func(ctx context.Context, root, remote string, n int, base string) (Refs, error) {
			fetched = true
			return Fetch(ctx, root, remote, n, base)
		},
	}

	_, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	want := "left " + wt + ": has local changes, ignored or untracked files"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if fetched {
		t.Fatal("the fetch ran before the refusal")
	}
	if body, err := os.ReadFile(edit); err != nil || string(body) != "my edit" {
		t.Fatalf("the edit is %q, %v", body, err)
	}
	if got := gitIn(t, r.clone, "for-each-ref", "refs/am-pr/"); got != "" {
		t.Fatalf("refs written: %q", got)
	}
}

func TestPrepareWorktreeRefusesAnUnmarkedSameNamedDirectoryUntouched(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	keep := filepath.Join(dir, "acme-widgets-7", "mine.txt")
	if err := os.MkdirAll(filepath.Dir(keep), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	_, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	if err == nil || !strings.Contains(err.Error(), "still exists: inspect it, then remove it with git -C "+r.clone+" worktree remove ") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("the directory was touched: %v", err)
	}
	if len(asked) != 0 {
		t.Fatalf("gh was asked %q", asked)
	}
}

func TestADifferentPRIsPreparedBesideALeftTree(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	left := filepath.Join(dir, "acme-widgets-6")
	addOwned(t, r.clone, left)
	if err := os.WriteFile(filepath.Join(left, "f.txt"), []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	if _, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(entries(t, dir), " "); got != "acme-widgets-6 acme-widgets-7" {
		t.Fatalf("dir holds %q", got)
	}
}

func TestPrepareWorktreeMarksTheTreeInsideTheRegistrationNotTheTree(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	p, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	_, reg := registration(p.Path)
	if !isRegular(filepath.Join(reg, ownedMarker)) {
		t.Fatalf("no marker in %s", reg)
	}
	if got := gitIn(t, p.Path, "status", "--porcelain"); got != "" {
		t.Fatalf("the new tree is dirty:\n%s", got)
	}
	if err := SweepWorktrees(context.Background(), Deps{}, dir); err != nil {
		t.Fatal(err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("dir holds %q after a sweep of a clean prepared tree", got)
	}
}

// missingRegistration leaves a marked registration of path whose directory
// was deleted by hand.
func missingRegistration(t *testing.T, clone, path string) (reg string) {
	t.Helper()
	addOwned(t, clone, path)
	_, reg = registration(path)
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	return reg
}

func TestAMissingTreeDropsOnlyItsOwnRegistration(t *testing.T) {
	a := newPRRepo(t, "acme/widgets", 7)
	b := newPRRepo(t, "other/widgets", 9)
	dir := wtDir(t)
	missingRegistration(t, a.clone, filepath.Join(dir, "acme-widgets-7"))
	other := missingRegistration(t, b.clone, filepath.Join(dir, "other-widgets-9"))
	sibling := filepath.Join(t.TempDir(), "sibling")
	gitIn(t, a.clone, "worktree", "add", "-q", "--detach", sibling, "HEAD")
	_, siblingReg := registration(sibling)
	if err := os.RemoveAll(sibling); err != nil {
		t.Fatal(err)
	}
	log := &argvLog{}
	d := Deps{Git: log, Info: ghSays(new([]string), map[string]string{"acme/widgets": a.prSHA}), Fetch: Fetch}

	p, err := PrepareWorktree(context.Background(), d, dir, a.clone, "acme/widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, p.Path, "rev-parse", "HEAD"); got != a.prSHA {
		t.Fatalf("HEAD = %s", got)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("another repository's missing registration was touched: %v", err)
	}
	if _, err := os.Stat(siblingReg); err != nil {
		t.Fatalf("an unrelated missing registration of the same repository was pruned: %v", err)
	}
	if log.ran("prune") {
		t.Fatalf("git calls = %q, want no prune", log.calls)
	}
}

func TestAnUnmarkedMissingRegistrationIsNotTakenOver(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	gitIn(t, r.clone, "worktree", "add", "-q", "--detach", wt, "HEAD")
	if err := os.RemoveAll(wt); err != nil {
		t.Fatal(err)
	}
	d := Deps{Info: ghSays(new([]string), map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	if _, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7); err == nil {
		t.Fatal("took over a registration that is not ours")
	}
	if n := strings.Count(gitIn(t, r.clone, "worktree", "list", "--porcelain"), "worktree "); n != 2 {
		t.Fatalf("the clone lists %d worktrees, want the foreign registration kept", n)
	}
}
