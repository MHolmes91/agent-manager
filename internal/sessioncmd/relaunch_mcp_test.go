package sessioncmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

func TestRelaunchInPaneHonorsTheMCPSetting(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	start := func(t *testing.T) (*sessionHarness, string) {
		t.Helper()
		h := newSessionHarness(t)
		created, err := h.sessions.Create(h.caller.ID, CreateSessionOptions{Name: "again", Tool: "echoer"})
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		waitForAgentGone(t, h.driver, created.ID)
		return h, created.ID
	}
	registering := func(t *testing.T) *hooks.Manager {
		t.Helper()
		return hooks.NewManager(t.TempDir())
	}

	t.Run("registers a CLI left on", func(t *testing.T) {
		h, id := start(t)
		manager := registering(t)
		tool := testConfigTool(t, "echoer")
		tool.MCP = registerFile
		if _, _, err := RelaunchInPane(h.driver, h.store, manager, nil, id, tool, "", resumeOverride{}); err != nil {
			t.Fatalf("RelaunchInPane: %v", err)
		}
		if _, err := os.Stat(filepath.Join(manager.Dir(), registrationFile)); err != nil {
			t.Fatalf("a CLI left on wrote no registration: %v", err)
		}
	})
	t.Run("registers nothing for a CLI turned off", func(t *testing.T) {
		h, id := start(t)
		manager := registering(t)
		tool := testConfigTool(t, "echoer")
		tool.MCP = registerFile
		if err := h.store.SetMCPDisabled(map[string]bool{"echoer": true}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := RelaunchInPane(h.driver, h.store, manager, nil, id, tool, "", resumeOverride{}); err != nil {
			t.Fatalf("RelaunchInPane: %v", err)
		}
		if _, err := os.Stat(filepath.Join(manager.Dir(), registrationFile)); !os.IsNotExist(err) {
			t.Fatalf("a CLI turned off wrote a registration: %v", err)
		}
	})
	t.Run("returns a failed read before running the command", func(t *testing.T) {
		h, id := start(t)
		manager := registering(t)
		tool := testConfigTool(t, "echoer")
		tool.MCP = registerFile
		breakMCPSettingRead(t, h)
		_, want := h.store.MCPDisabled()
		if _, _, err := RelaunchInPane(h.driver, h.store, manager, nil, id, tool, "", resumeOverride{}); err == nil || !strings.Contains(err.Error(), want.Error()) {
			t.Fatalf("RelaunchInPane = %v, want the failed settings read %q", err, want)
		}
		if _, err := os.Stat(filepath.Join(manager.Dir(), registrationFile)); !os.IsNotExist(err) {
			t.Fatalf("a failed read still wrote a registration: %v", err)
		}
	})
}
