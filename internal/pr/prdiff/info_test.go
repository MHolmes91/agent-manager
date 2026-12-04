package prdiff

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func fakeGH(t *testing.T, script string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake gh is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return dir
}

func TestGHInfoParses(t *testing.T) {
	log := filepath.Join(t.TempDir(), "log")
	fakeGH(t, `echo "$@" > `+log+`
pwd >> `+log+`
echo '{"baseRefName":"main","headRefOid":"0123456789abcdef0123456789abcdef01234567"}'
`)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	got, err := GHInfo(context.Background(), repo, "", 12)
	if err != nil {
		t.Fatal(err)
	}
	want := Info{"main", "0123456789abcdef0123456789abcdef01234567"}
	if got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if lines[0] != "pr view 12 --json baseRefName,headRefOid" {
		t.Errorf("argv = %q", lines[0])
	}
	if lines[1] != repo {
		t.Errorf("cwd = %q, want %q", lines[1], repo)
	}
}

func TestGHInfoFailureNamesGH(t *testing.T) {
	fakeGH(t, "echo 'not logged in' >&2\nexit 1\n")

	_, err := GHInfo(context.Background(), t.TempDir(), "", 12)
	if err == nil {
		t.Fatal("expected error")
	}
	for _, s := range []string{"gh pr view", "not logged in"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error %q lacks %q", err, s)
		}
	}
}

func TestGHInfoMissingGH(t *testing.T) {
	t.Setenv("PATH", "")

	_, err := GHInfo(context.Background(), t.TempDir(), "", 12)
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, exec.ErrNotFound) {
		t.Errorf("error %v is not exec.ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "gh") {
		t.Errorf("error %q lacks gh", err)
	}
}
