package prdiff

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func gitIn(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) (string, func(msg string) string) {
	t.Helper()
	root := t.TempDir()
	gitIn(t, root, "init", "-q", "-b", "main")
	n := 0
	commit := func(msg string) string {
		n++
		name := filepath.Join(root, "f.txt")
		if err := os.WriteFile(name, []byte(msg+"\n"+strings.Repeat("x", n)), 0o644); err != nil {
			t.Fatal(err)
		}
		gitIn(t, root, "add", "-A")
		gitIn(t, root, "commit", "-q", "-m", msg)
		return gitIn(t, root, "rev-parse", "HEAD")
	}
	return root, commit
}

func TestChooseNoLastUsesBase(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	got, err := Choose(context.Background(), root, "origin/main", "HEAD", "")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Base{Ref: "origin/main"}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestChooseAncestorIsIncremental(t *testing.T) {
	root, commit := newRepo(t)
	a := commit("a")
	commit("b")
	got, err := Choose(context.Background(), root, "base", "HEAD", a[:7])
	if err != nil {
		t.Fatal(err)
	}
	if want := (Base{Ref: a, Incremental: true}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestChooseLastEqualsHeadIsIncremental(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	b := commit("b")
	got, err := Choose(context.Background(), root, "base", "HEAD", b[:10])
	if err != nil {
		t.Fatal(err)
	}
	if want := (Base{Ref: b, Incremental: true}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestChooseAmendedHeadFallsBack(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	b := commit("b")
	gitIn(t, root, "commit", "-q", "--amend", "-m", "b amended")
	got, err := Choose(context.Background(), root, "base", "HEAD", b)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Base{Ref: "base", ForcePushed: true}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestChooseUnknownLastFallsBack(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	got, err := Choose(context.Background(), root, "base", "HEAD", strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Base{Ref: "base", ForcePushed: true}); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestChooseRejectsBadLast(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	for _, last := range []string{"-x", "abc", strings.Repeat("z", 40), strings.Repeat("a", 41)} {
		got, err := Choose(context.Background(), root, "base", "HEAD", last)
		if err == nil {
			t.Errorf("last %q: want error", last)
		}
		if got != (Base{}) {
			t.Errorf("last %q: got %+v, want zero Base", last, got)
		}
	}
}

func TestGitCommandDisablesPrompts(t *testing.T) {
	env := gitCommand(context.Background(), t.TempDir(), "status").Env
	for _, want := range []string{"GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never"} {
		if !slices.Contains(env, want) {
			t.Errorf("env lacks %s", want)
		}
	}
}

func TestRunGitStderrReturnsContextErrorWhenKilled(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	_, _, _, err := runGitStderr(ctx, root, "-c", "alias.slow=!sleep 3", "slow")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want context deadline exceeded", err)
	}
}
