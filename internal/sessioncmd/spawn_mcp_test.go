package sessioncmd

import (
	"os/exec"
	"strings"
	"testing"
)

func TestSessionsCreateLeavesNothingBehindWhenTheMCPSettingCannotBeRead(t *testing.T) {
	h := newSessionHarness(t)
	repo := newGitRepo(t)
	breakMCPSettingRead(t, h)
	_, want := h.store.MCPDisabled()

	wanted := true
	_, err := h.sessions.Create(h.caller.ID, CreateSessionOptions{Name: "never-starts", Directory: repo, Worktree: &wanted})
	if err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("Create = %v, want the failed settings read %q", err, want)
	}
	rows, err := h.store.ListSessions(true)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != h.caller.ID {
		t.Fatalf("a failed create left rows %+v, want only the caller", rows)
	}
	out, err := exec.Command("git", "-C", repo, "worktree", "list", "--porcelain").Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(out), "worktree "); n != 1 {
		t.Fatalf("a failed create left %d worktrees, want only the main checkout:\n%s", n, out)
	}
}
