package prdiff

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
)

func sweepLeaves(t *testing.T, r prRepo, dir, wt, keepFile, wantBody, wantReason string) {
	t.Helper()
	err := SweepWorktrees(context.Background(), Deps{}, dir)
	var left *LeftError
	if !errors.As(err, &left) || len(left.Trees) != 1 || left.Trees[0].Path != wt {
		t.Fatalf("err = %v, want a LeftError naming %s", err, wt)
	}
	if !strings.Contains(err.Error(), wantReason) {
		t.Fatalf("err = %q, want it to say %q", err, wantReason)
	}
	if keepFile != "" {
		if body, err := os.ReadFile(keepFile); err != nil || string(body) != wantBody {
			t.Fatalf("the file is %q, %v", body, err)
		}
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want the registration kept", n)
	}
}

func TestSweepKeepsAnIgnoredFileSavedInAnOwnedWorktree(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	if err := os.WriteFile(filepath.Join(r.clone, ".git", "info", "exclude"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(wt, "notes.log")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	sweepLeaves(t, r, dir, wt, keep, "mine", "has local changes, ignored or untracked files")
}

func TestSweepKeepsAnUntrackedFileEvenWhenStatusHidesIt(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	gitIn(t, r.clone, "config", "status.showUntrackedFiles", "no")
	keep := filepath.Join(wt, "scratch.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	sweepLeaves(t, r, dir, wt, keep, "mine", "has local changes, ignored or untracked files")
}

func TestSweepKeepsAWorktreeWhoseDetachedHeadHoldsALocalCommit(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	before := gitIn(t, wt, "rev-parse", "HEAD")
	mine := commitFile(t, wt, "my local commit")
	sweepLeaves(t, r, dir, wt, "", "", "HEAD moved from "+before[:7]+" to "+mine[:7])
	if got := gitIn(t, wt, "rev-parse", "HEAD"); got != mine {
		t.Fatalf("HEAD = %s, want %s", got, mine)
	}
}

func TestSweepKeepsAWorktreeWhoseMarkerIsNotACommitID(t *testing.T) {
	for name, body := range map[string]string{
		"empty":    "",
		"not hex":  strings.Repeat("z", 40) + "\n",
		"too long": strings.Repeat("a", 41) + "\n",
		"short":    "abc123\n",
	} {
		t.Run(name, func(t *testing.T) {
			r := newPRRepo(t, "acme/widgets", 7)
			dir := wtDir(t)
			wt := filepath.Join(dir, "acme-widgets-7")
			addOwned(t, r.clone, wt)
			_, reg := registration(wt)
			if err := os.WriteFile(filepath.Join(reg, ownedMarker), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			keep := filepath.Join(wt, "f.txt")
			sweepLeaves(t, r, dir, wt, keep, gitShowF(t, wt), "marker is not a commit id")
		})
	}
}

func gitShowF(t *testing.T, wt string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(wt, "f.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestSweepSaysATreeMayBePartiallyRemovedWhenGitFailedWhileRemoving(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	gitRun := &prexec.Fake{}
	real := promptlessGit{}
	gitRun.Handler = func(name string, args []string) ([]byte, error) {
		if args[len(args)-2] == "remove" {
			if err := os.RemoveAll(wt); err != nil {
				t.Error(err)
			}
			return nil, prexec.Failure("error: unlink failed\nsecond")
		}
		return real.Run(context.Background(), name, args...)
	}

	err := SweepWorktrees(context.Background(), Deps{Git: gitRun}, dir)
	if err == nil || err.Error() != "left "+wt+": error: unlink failed (the tree may be partially removed)" {
		t.Fatalf("err = %v", err)
	}
}

func TestSweepDoesNotSayPartiallyRemovedWhenGitRefusedBeforeStarting(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	real := promptlessGit{}
	fake := &prexec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		if args[len(args)-2] == "remove" {
			return nil, prexec.Failure("fatal: refused")
		}
		return real.Run(context.Background(), name, args...)
	}}

	err := SweepWorktrees(context.Background(), Deps{Git: fake}, dir)
	if err == nil || err.Error() != "left "+wt+": fatal: refused" {
		t.Fatalf("err = %v", err)
	}
}

func TestPrepareWorktreeKeepsACleanPreviousTreeWhenTheFetchFails(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	d := Deps{
		Info: ghSays(new([]string), map[string]string{"acme/widgets": r.prSHA}),
		Fetch: func(context.Context, string, string, int, string) (Refs, error) {
			return Refs{}, errors.New("network down")
		},
	}

	if _, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7); err == nil || !strings.Contains(err.Error(), "network down") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(entries(t, dir), " "); got != "acme-widgets-7" {
		t.Fatalf("dir holds %q, want the previous tree kept", got)
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want the registration kept", n)
	}
}

func TestPrepareWorktreeKeepsACleanPreviousTreeWhenTheHeadMoved(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	d := Deps{Info: ghSays(new([]string), map[string]string{"acme/widgets": strings.Repeat("1", 40)}), Fetch: Fetch}

	if _, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7); err == nil {
		t.Fatal("want an error")
	}
	if got := strings.Join(entries(t, dir), " "); got != "acme-widgets-7" {
		t.Fatalf("dir holds %q, want the previous tree kept", got)
	}
	if n := worktreeCount(t, r.clone); n != 2 {
		t.Fatalf("the clone has %d worktrees, want the registration kept", n)
	}
}

func TestPrepareWorktreeReplacesACleanPreviousTreeOnceTheHeadIsVerified(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	d := Deps{Info: ghSays(new([]string), map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	p, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, p.Path, "rev-parse", "HEAD"); got != r.prSHA {
		t.Fatalf("HEAD = %s", got)
	}
	_, reg := registration(p.Path)
	marker, err := os.ReadFile(filepath.Join(reg, ownedMarker))
	if err != nil || string(marker) != r.prSHA+"\n" {
		t.Fatalf("marker = %q, %v, want the prepared head and a newline", marker, err)
	}
}

func TestPrepareWorktreeRefusesAPreviousTreeThatHoldsAnIgnoredFileBeforeAnyNetwork(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	gitIn(t, r.clone, "config", "status.showUntrackedFiles", "no")
	keep := filepath.Join(wt, "scratch.txt")
	if err := os.WriteFile(keep, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	_, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	var left *LeftError
	if !errors.As(err, &left) || left.Trees[0].Path != wt {
		t.Fatalf("err = %v, want a LeftError naming %s", err, wt)
	}
	if len(asked) != 0 {
		t.Fatalf("gh was asked %q before the refusal", asked)
	}
	if body, err := os.ReadFile(keep); err != nil || string(body) != "mine" {
		t.Fatalf("the file is %q, %v", body, err)
	}
}

func TestAnExistingUnmarkedTreeGetsTheInspectThenRemoveHint(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	gitIn(t, r.clone, "worktree", "add", "-q", "--detach", wt, "HEAD")
	d := Deps{Info: ghSays(new([]string), map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	_, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	want := "worktree " + wt + " still exists: inspect it, then remove it with git -C " + r.clone + " worktree remove " + wt + " (add --force only if you are sure)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if strings.Contains(err.Error(), "prune") {
		t.Fatalf("err = %v suggests prune", err)
	}
}

// onGitCommonDir runs real git and calls hook after the rev-parse
// --git-common-dir that dropStaleRegistration makes.
type onGitCommonDir struct{ hook func() }

func (o onGitCommonDir) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := promptlessGit{}.Run(ctx, name, args...)
	if strings.Contains(strings.Join(args, " "), "--git-common-dir") {
		o.hook()
	}
	return out, err
}

func staleSetup(t *testing.T) (r prRepo, dir, wt, reg string) {
	t.Helper()
	r = newPRRepo(t, "acme/widgets", 7)
	dir = wtDir(t)
	wt = filepath.Join(dir, "acme-widgets-7")
	reg = missingRegistration(t, r.clone, wt)
	return
}

func TestStaleRegistrationIsKeptWhenTheContextExpiresBeforeTheDelete(t *testing.T) {
	r, _, wt, reg := staleSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	g := onGitCommonDir{hook: cancel}

	err := dropStaleRegistration(ctx, Deps{Git: g}, r.clone, wt)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation", err)
	}
	if _, err := os.Stat(reg); err != nil {
		t.Fatalf("the registration was deleted: %v", err)
	}
}

func TestStaleRegistrationIsKeptWhenTheTreeIsRestoredBeforeTheDelete(t *testing.T) {
	r, _, wt, reg := staleSetup(t)
	g := onGitCommonDir{hook: func() {
		if err := os.MkdirAll(wt, 0o755); err != nil {
			t.Error(err)
		}
	}}

	if err := dropStaleRegistration(context.Background(), Deps{Git: g}, r.clone, wt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(reg); err != nil {
		t.Fatalf("the registration of a restored tree was deleted: %v", err)
	}
}

func staleWant(t *testing.T, wt string) map[string]bool {
	t.Helper()
	parent, err := filepath.EvalSymlinks(filepath.Dir(wt))
	if err != nil {
		t.Fatal(err)
	}
	return map[string]bool{
		filepath.Join(wt, ".git"):                        true,
		filepath.Join(parent, filepath.Base(wt), ".git"): true,
	}
}

func TestStaleHoldsRefusesARegistrationSwappedForASymlink(t *testing.T) {
	if os.PathSeparator == '\\' {
		t.Skip("symlinks need privileges on Windows")
	}
	_, _, wt, reg := staleSetup(t)
	if ok, err := staleHolds(context.Background(), reg, wt, staleWant(t, wt)); err != nil || !ok {
		t.Fatalf("staleHolds = %v, %v before the swap", ok, err)
	}
	other := filepath.Join(t.TempDir(), "victim")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{ownedMarker, "gitdir"} {
		body, err := os.ReadFile(filepath.Join(reg, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(other, f), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(reg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, reg); err != nil {
		t.Fatal(err)
	}

	if ok, err := staleHolds(context.Background(), reg, wt, staleWant(t, wt)); err != nil || ok {
		t.Fatalf("staleHolds = %v, %v for a symlinked registration", ok, err)
	}
}

func TestStaleHoldsRefusesAGitdirThatNamesAnotherTree(t *testing.T) {
	_, _, wt, reg := staleSetup(t)
	if ok, err := staleHolds(context.Background(), reg, wt, staleWant(t, wt)); err != nil || !ok {
		t.Fatalf("staleHolds = %v, %v before the change", ok, err)
	}
	other := filepath.Join(t.TempDir(), "elsewhere", ".git")
	if err := os.WriteFile(filepath.Join(reg, "gitdir"), []byte(other+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if ok, err := staleHolds(context.Background(), reg, wt, staleWant(t, wt)); err != nil || ok {
		t.Fatalf("staleHolds = %v, %v", ok, err)
	}
}

func TestStaleHoldsRefusesALostMarker(t *testing.T) {
	_, _, wt, reg := staleSetup(t)
	if ok, err := staleHolds(context.Background(), reg, wt, staleWant(t, wt)); err != nil || !ok {
		t.Fatalf("staleHolds = %v, %v before the change", ok, err)
	}
	if err := os.Remove(filepath.Join(reg, ownedMarker)); err != nil {
		t.Fatal(err)
	}
	if ok, err := staleHolds(context.Background(), reg, wt, staleWant(t, wt)); err != nil || ok {
		t.Fatalf("staleHolds = %v, %v without the marker", ok, err)
	}
}

func TestAMissingTreeWithARelativeBackPointerIsDropped(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	reg := missingRegistration(t, r.clone, wt)
	rel, err := filepath.Rel(reg, filepath.Join(wt, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(reg, "gitdir"), []byte(rel+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := Deps{Info: ghSays(new([]string), map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	if _, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7); err != nil {
		t.Fatal(err)
	}
}
