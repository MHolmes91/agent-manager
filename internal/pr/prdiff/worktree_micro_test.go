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

func TestPrepareWorktreeChecksOutTheVerifiedHeadWhenTheRefAdvancesBeforeTheAdd(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	real := promptlessGit{}
	moved := false
	g := &prexec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), "worktree add") {
			moved = true
			gitIn(t, r.clone, "update-ref", "refs/am-pr/7/head", r.baseSHA)
		}
		return real.Run(context.Background(), name, args...)
	}}
	d := Deps{Git: g, Info: ghSays(new([]string), map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	p, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	if err != nil {
		t.Fatal(err)
	}
	if !moved {
		t.Fatal("the add was never seen")
	}
	if got := gitIn(t, p.Path, "rev-parse", "HEAD"); got != r.prSHA {
		t.Fatalf("HEAD = %s, want the verified %s", got, r.prSHA)
	}
}

func TestPrepareWorktreeKeepsTheSameNameTreeWhenTheSweepOfASiblingFails(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	sibling := filepath.Join(dir, "acme-widgets-8")
	addOwned(t, r.clone, wt)
	addOwned(t, r.clone, sibling)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	real := promptlessGit{}
	g := &prexec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		if len(args) > 1 && args[len(args)-2] == "remove" && args[len(args)-1] == sibling {
			cancel()
			return nil, prexec.Failure("fatal: interrupted")
		}
		return real.Run(context.Background(), name, args...)
	}}
	d := Deps{Git: g, Info: ghSays(new([]string), map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	if _, err := PrepareWorktree(ctx, d, dir, r.clone, "acme/widgets", 7); err == nil {
		t.Fatal("want the failed sweep to stop the prepare")
	}
	if _, err := os.Stat(filepath.Join(wt, "f.txt")); err != nil {
		t.Fatalf("the same-name tree was removed without an add attempt: %v", err)
	}
	if n := worktreeCount(t, r.clone); n != 3 {
		t.Fatalf("the clone has %d worktrees, want 3", n)
	}
}

func TestStaleRegistrationIsKeptWhenTheContextExpiresAfterTheRegistrationRead(t *testing.T) {
	_, _, wt, reg := staleSetup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	afterRegistrationRead(t, func() { cancel() })

	ok, err := staleHolds(ctx, reg, wt, staleWant(t, wt))
	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("staleHolds = %v, %v, want the cancellation", ok, err)
	}
}

func TestStaleRegistrationIsKeptWhenTheTreeIsRestoredAfterTheRegistrationRead(t *testing.T) {
	_, _, wt, reg := staleSetup(t)
	afterRegistrationRead(t, func() {
		if err := os.MkdirAll(wt, 0o755); err != nil {
			t.Error(err)
		}
	})

	if ok, err := staleHolds(context.Background(), reg, wt, staleWant(t, wt)); ok || err != nil {
		t.Fatalf("staleHolds = %v, %v for a restored tree", ok, err)
	}
}

func afterRegistrationRead(t *testing.T, hook func()) {
	t.Helper()
	old := readRegistrationFile
	readRegistrationFile = func(path string) ([]byte, error) {
		raw, err := old(path)
		hook()
		return raw, err
	}
	t.Cleanup(func() { readRegistrationFile = old })
}

func TestSweepSaysATreeMayBePartiallyRemovedWhenGitFailsAfterStartingWithoutDeletingAnything(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	real := promptlessGit{}
	g := &prexec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		if args[len(args)-2] == "remove" {
			return nil, prexec.Failure("fatal: unlink failed\nsecond")
		}
		return real.Run(context.Background(), name, args...)
	}}

	err := SweepWorktrees(context.Background(), Deps{Git: g}, dir)
	if err == nil || err.Error() != "left "+wt+": fatal: unlink failed (the tree may be partially removed)" {
		t.Fatalf("err = %v", err)
	}
}

func TestSweepSaysATreeMayBePartiallyRemovedWhenTheContextEndsWhileGitRemoves(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	wt := filepath.Join(dir, "acme-widgets-7")
	addOwned(t, r.clone, wt)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	real := promptlessGit{}
	g := &prexec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		if args[len(args)-2] == "remove" {
			cancel()
			return nil, prexec.Failure("signal: killed")
		}
		return real.Run(context.Background(), name, args...)
	}}

	err := SweepWorktrees(ctx, Deps{Git: g}, dir)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), wt+" may be partially removed") {
		t.Fatalf("err = %v, want the cancellation naming the tree as maybe partially removed", err)
	}
}
