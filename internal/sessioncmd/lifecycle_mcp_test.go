package sessioncmd

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/git"
	"github.com/YoanWai/agent-manager/internal/lifecyclehook"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
)

// breakMCPSettingRead makes the mcp_disabled read fail while every other
// settings read keeps working, so a launch reaches the MCP setting before it
// fails. abs of the smallest int64 raises an overflow error in SQLite, and the
// CASE evaluates it only for that key's row.
func breakMCPSettingRead(t *testing.T, h *sessionHarness) {
	t.Helper()
	if err := h.store.SetMCPDisabled(map[string]bool{"echoer": true}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(h.sessions.configDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`ALTER TABLE settings RENAME TO settings_real`,
		`CREATE VIEW settings AS SELECT key, CASE WHEN key = 'mcp_disabled' THEN abs(-9223372036854775808) ELSE value END AS value FROM settings_real`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	if _, err := h.store.MCPDisabled(); err == nil {
		t.Fatal("the mcp_disabled read still works")
	}
	if _, err := h.store.ProactiveCoordination(); err != nil {
		t.Fatalf("an unrelated settings read broke too: %v", err)
	}
}

func TestLifecycleLaunchDiscardsItsWorktreeWhenTheMCPSettingCannotBeRead(t *testing.T) {
	h := newSessionHarness(t)
	repo := newGitRepo(t)
	gitDriver, err := git.New()
	if err != nil {
		t.Skipf("git: %v", err)
	}
	runtime := harnessRuntime(t, h)
	runtime.Git = gitDriver
	lifecycle, err := NewLifecycle(runtime)
	if err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(t.TempDir(), "rolled-back")
	if out, err := exec.Command("git", "-C", repo, "worktree", "add", "-b", "am/rolled-back", worktree).CombinedOutput(); err != nil {
		t.Fatalf("git worktree add: %v: %s", err, out)
	}
	breakMCPSettingRead(t, h)

	sess := store.Session{ID: "rolled", Name: "rolled", Tool: "echoer", Cwd: worktree, Status: status.Starting, WorktreeRepo: repo, WorktreeBranch: "am/rolled-back"}
	_, want := h.store.MCPDisabled()
	_, err = lifecycle.Launch(LaunchRequest{
		Session: sess, Tool: runtime.Config.Tools["echoer"], BaseCommand: "sleep 30",
		Pane: PaneSize{Width: 80, Height: 24}, RollbackWorktree: true, Reason: lifecyclehook.ReasonSpawn,
	})
	if err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("Launch = %v, want the failed settings read %q", err, want)
	}
	if _, statErr := os.Stat(worktree); !os.IsNotExist(statErr) {
		t.Fatalf("the rollback worktree %s survived a failed launch: %v", worktree, statErr)
	}
	if out, _ := exec.Command("git", "-C", repo, "branch", "--list", "am/rolled-back").Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatalf("the rollback branch survived a failed launch: %q", out)
	}
	if h.driver.Exists(sess.ID) {
		t.Fatal("a pane was created for a launch that failed")
	}
	if _, err := h.store.Get(sess.ID); err == nil {
		t.Fatal("a row was stored for a launch that failed")
	}
}
