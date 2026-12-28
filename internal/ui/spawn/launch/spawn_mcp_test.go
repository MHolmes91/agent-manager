package launch

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/launch"
	"github.com/YoanWai/agent-manager/internal/sessioncmd"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

func noopRegistration(_ context.Context, _, _, command string, _ map[string]string) (string, error) {
	return command, nil
}

func mcpServices(t *testing.T) (Services, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "state.db")
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	driver, err := tmux.NewWithSocket("amlaunchmcp")
	if err != nil {
		t.Skipf("tmux: %v", err)
	}
	lifecycle, err := sessioncmd.NewLifecycle(sessioncmd.Runtime{Store: st, Driver: driver, Snapshot: st.SetSnapshot})
	if err != nil {
		t.Fatal(err)
	}
	return Services{
		Lifecycle: lifecycle,
		Store:     st,
		Config:    config.Config{CLIs: map[string]config.CLI{"claude": {Command: "cat", PromptFlag: "-p", Adapter: config.Adapter{MCP: noopRegistration}}}},
	}, dbPath
}

// failMCPSettingRead fails the mcp_disabled read alone, so Run gets as far as
// the MCP setting before it errors. abs of the smallest int64 raises an
// overflow error in SQLite, and the CASE evaluates it only for that key's row.
func failMCPSettingRead(t *testing.T, services Services, dbPath string) {
	t.Helper()
	if err := services.Store.SetMCPDisabled(map[string]bool{"claude": true}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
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
	if _, err := services.Store.MCPDisabled(); err == nil {
		t.Fatal("the mcp_disabled read still works")
	}
	if _, err := services.Store.ProactiveCoordination(); err != nil {
		t.Fatalf("an unrelated settings read broke too: %v", err)
	}
}

// A Lifecycle with no hook manager refuses the spawn before any pane or row
// exists, which leaves Run's plan to read: a CLI that registers the MCP tools
// needs no subcommand note, and one turned off has no tool descriptions, so
// its plan carries the note.
func TestRunPlansForTheMCPSetting(t *testing.T) {
	services, _ := mcpServices(t)
	request := Request{ID: "planned", ToolName: "claude", Name: "planned", Dir: t.TempDir(), Prompt: "build the api"}

	on, err := Run(services, request)
	if err == nil || !strings.Contains(err.Error(), "hook manager") || on.Plan == nil {
		t.Fatalf("Run with the setting unset = %+v, %v, want a plan and the refused spawn", on, err)
	}
	if strings.Contains(on.Plan.Command, launch.OnRequestCoordinationNote) {
		t.Fatalf("a CLI left on carries the subcommand note: %q", on.Plan.Command)
	}

	if err := services.Store.SetMCPDisabled(map[string]bool{"claude": true}); err != nil {
		t.Fatal(err)
	}
	off, err := Run(services, request)
	if err == nil || !strings.Contains(err.Error(), "hook manager") || off.Plan == nil {
		t.Fatalf("Run with claude off = %+v, %v, want a plan and the refused spawn", off, err)
	}
	if !strings.Contains(off.Plan.Command, launch.OnRequestCoordinationNote) {
		t.Fatalf("a CLI turned off lacks the subcommand note: %q", off.Plan.Command)
	}
}

func TestRunReturnsAFailedMCPSettingRead(t *testing.T) {
	services, dbPath := mcpServices(t)
	failMCPSettingRead(t, services, dbPath)
	_, want := services.Store.MCPDisabled()

	result, err := Run(services, Request{ID: "never", ToolName: "claude", Name: "never", Dir: t.TempDir(), Prompt: "build the api"})
	if err == nil || !strings.Contains(err.Error(), want.Error()) {
		t.Fatalf("Run = %v, want the failed settings read %q", err, want)
	}
	if result.Plan != nil || result.Session.ID != "" {
		t.Fatalf("a failed read still planned or spawned: %+v", result)
	}
}
