package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// prAddOwned adds a worktree of repo at path and claims it as the prepare
// does, with a marker in its registration.
func prAddOwned(t *testing.T, repo, path string) {
	t.Helper()
	prGitRun(t, repo, "worktree", "add", "--detach", path, "HEAD")
	gitDir := prGitRun(t, path, "rev-parse", "--absolute-git-dir")
	if err := os.WriteFile(filepath.Join(gitDir, "am-pr-owned"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestClosingAReviewKeepsAnEditSavedInItsWorktreeAndSaysSo(t *testing.T) {
	r := prSessionlessSetup(t)
	r.opened(t)
	edit := filepath.Join(r.worktree(), "f.txt")
	if err := os.WriteFile(edit, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	msg := r.closeAndClear(t)
	if msg.err == nil || !strings.HasPrefix(msg.err.Error(), "left "+r.worktree()+": ") {
		t.Fatalf("clear err = %v, want it to name the tree it left", msg.err)
	}
	if body, err := os.ReadFile(edit); err != nil || string(body) != "my edit" {
		t.Fatalf("the edit is %q, %v", body, err)
	}
	if n := prWorktreeCount(t, r.repo); n != 2 {
		t.Fatalf("the clone has %d worktrees, want the registration kept", n)
	}
	r.m.handleMsg(msg)
	got := r.m.errBar.text
	if !strings.HasPrefix(got, "clearing the PR review: left ") || !strings.Contains(got, r.worktree()) || strings.Contains(got, "\n") {
		t.Fatalf("notice %q", got)
	}
}

func TestEnteringThePRViewKeepsAnEditedWorktreeAndSaysSo(t *testing.T) {
	r := prSweepRig(t)
	leaked := r.worktree()
	prAddOwned(t, r.repo, leaked)
	edit := filepath.Join(leaked, "f.txt")
	if err := os.WriteFile(edit, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.m.prLeave()
	msg := prMsgOf[prSweepMsg](t, r.m.prEnter())
	if msg.err == nil || !strings.HasPrefix(msg.err.Error(), "left "+leaked+": ") {
		t.Fatalf("sweep err = %v", msg.err)
	}
	if body, err := os.ReadFile(edit); err != nil || string(body) != "my edit" {
		t.Fatalf("the edit is %q, %v", body, err)
	}
	r.m.handleMsg(msg)
	if got := r.m.errBar.text; !strings.HasPrefix(got, "clearing the PR worktrees: left "+leaked+": ") || strings.Contains(got, "\n") {
		t.Fatalf("notice %q", got)
	}
}
