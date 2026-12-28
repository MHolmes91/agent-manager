package sessioncmd

import (
	"context"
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
		Session: sess, Tool: runtime.Config.CLIs["echoer"], BaseCommand: "sleep 30",
		Pane: PaneSize{Width: 80, Height: 24}, RollbackWorktree: true, Reason: lifecyclehook.ReasonSpawn,
	})
	if err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("Launch = %v, want the failed settings read %q", err, want)
	}
	if _, statErr := os.Stat(worktree); !os.IsNotExist(statErr) {
		t.Fatalf("the rollback worktree %s survived a failed launch: %v", worktree, statErr)
	}
	out, err := exec.Command("git", "-C", repo, "branch", "--list", "am/rolled-back").CombinedOutput()
	if err != nil {
		t.Fatalf("git branch --list: %v: %s", err, out)
	}
	if strings.TrimSpace(string(out)) != "" {
		t.Fatalf("the rollback branch survived a failed launch: %q", out)
	}
	if h.driver.Exists(sess.ID) {
		t.Fatal("a pane was created for a launch that failed")
	}
	if _, err := h.store.Get(sess.ID); err == nil {
		t.Fatal("a row was stored for a launch that failed")
	}
}

const registrationFile = "mcp-registered"

// registerFile stands in for a CLI's registration, leaving a file under the
// hooks directory for a test to look for.
func registerFile(_ context.Context, _, hooksDir, command string, _ map[string]string) (string, error) {
	return command, os.WriteFile(filepath.Join(hooksDir, registrationFile), nil, 0o644)
}

// registeringLifecycle gives echoer a registration that leaves a file.
func registeringLifecycle(t *testing.T, h *sessionHarness) (*Lifecycle, string) {
	t.Helper()
	lifecycle, err := NewLifecycle(harnessRuntime(t, h))
	if err != nil {
		t.Fatal(err)
	}
	tool := lifecycle.runtime.Config.CLIs["echoer"]
	tool.MCP = registerFile
	lifecycle.runtime.Config.CLIs["echoer"] = tool
	return lifecycle, filepath.Join(lifecycle.runtime.Hooks.Dir(), registrationFile)
}

func TestLifecycleRelaunchHonorsTheMCPSetting(t *testing.T) {
	pane := PaneSize{Width: 80, Height: 24}
	relaunches := map[string]func(*Lifecycle, store.Session) error{
		"revive":  func(l *Lifecycle, s store.Session) error { _, err := l.Revive(s, pane); return err },
		"restart": func(l *Lifecycle, s store.Session) error { _, err := l.Restart(s, pane); return err },
	}
	dead := func(t *testing.T, h *sessionHarness) store.Session {
		t.Helper()
		sess := store.Session{ID: "again", Name: "again", Tool: "echoer", Cwd: t.TempDir(), Status: status.Dead, AgentSessionID: "old-conv"}
		if err := h.store.CreateSession(sess); err != nil {
			t.Fatal(err)
		}
		return sess
	}
	for name, relaunch := range relaunches {
		t.Run(name+" registers a CLI left on", func(t *testing.T) {
			h := newSessionHarness(t)
			lifecycle, registration := registeringLifecycle(t, h)
			sess := dead(t, h)
			if err := relaunch(lifecycle, sess); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(registration); err != nil {
				t.Fatalf("a CLI left on wrote no registration: %v", err)
			}
		})
		t.Run(name+" registers nothing for a CLI turned off", func(t *testing.T) {
			h := newSessionHarness(t)
			lifecycle, registration := registeringLifecycle(t, h)
			sess := dead(t, h)
			if err := h.store.SetMCPDisabled(map[string]bool{"echoer": true}); err != nil {
				t.Fatal(err)
			}
			if err := relaunch(lifecycle, sess); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(registration); !os.IsNotExist(err) {
				t.Fatalf("a CLI turned off wrote a registration: %v", err)
			}
			if !h.driver.Exists(sess.ID) {
				t.Fatal("a CLI turned off was not relaunched")
			}
		})
		t.Run(name+" returns a failed read before launching", func(t *testing.T) {
			h := newSessionHarness(t)
			lifecycle, registration := registeringLifecycle(t, h)
			sess := dead(t, h)
			breakMCPSettingRead(t, h)
			_, want := h.store.MCPDisabled()
			if err := relaunch(lifecycle, sess); err == nil || !strings.Contains(err.Error(), want.Error()) {
				t.Fatalf("relaunch = %v, want the failed settings read %q", err, want)
			}
			if _, err := os.Stat(registration); !os.IsNotExist(err) {
				t.Fatalf("a failed read still wrote a registration: %v", err)
			}
			if h.driver.Exists(sess.ID) {
				t.Fatal("a pane was launched after the failed read")
			}
		})
	}
}

func TestLifecycleRestartKeepsALiveAgentWhenTheMCPSettingCannotBeRead(t *testing.T) {
	h := newSessionHarness(t)
	lifecycle, err := NewLifecycle(harnessRuntime(t, h))
	if err != nil {
		t.Fatal(err)
	}
	pane := PaneSize{Width: 80, Height: 24}
	sess := store.Session{ID: "live", Name: "live", Tool: "echoer", Cwd: t.TempDir(), Status: status.Starting}
	if _, err := lifecycle.Launch(LaunchRequest{
		Session: sess, Tool: lifecycle.runtime.Config.CLIs["echoer"], BaseCommand: "sleep 30", Pane: pane, Reason: lifecyclehook.ReasonSpawn,
	}); err != nil {
		t.Fatal(err)
	}
	if running, err := AgentRunning(h.driver, sess.ID); err != nil || !running {
		t.Fatalf("the agent was not running before the restart: %v, %v", running, err)
	}
	breakMCPSettingRead(t, h)
	_, want := h.store.MCPDisabled()

	if _, err := lifecycle.Restart(sess, pane); err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("Restart = %v, want the failed settings read %q", err, want)
	}
	if running, err := AgentRunning(h.driver, sess.ID); err != nil || !running {
		t.Fatalf("a failed settings read stopped the live agent: running %v, %v", running, err)
	}
}

func TestLifecycleDeleteRemovesTheLaunchMarker(t *testing.T) {
	h := newSessionHarness(t)
	lifecycle, err := NewLifecycle(harnessRuntime(t, h))
	if err != nil {
		t.Fatal(err)
	}
	sess := store.Session{ID: "marked", Name: "marked", Tool: "echoer", Cwd: t.TempDir(), Status: status.Starting}
	if _, err := lifecycle.Launch(LaunchRequest{
		Session: sess, Tool: lifecycle.runtime.Config.CLIs["echoer"], BaseCommand: "sleep 30",
		Pane: PaneSize{Width: 80, Height: 24}, Reason: lifecyclehook.ReasonSpawn,
	}); err != nil {
		t.Fatal(err)
	}
	marker := lifecycle.runtime.Hooks.NoMCPFile(sess.ID)
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("a CLI with no MCP client launched without a marker: %v", err)
	}

	if _, err := lifecycle.DeleteForHuman(DeleteSelection{Sessions: []store.Session{sess}}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the marker outlived its session: %v", err)
	}
}
