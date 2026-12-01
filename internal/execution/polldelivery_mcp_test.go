package execution

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/mcpreg"
	"github.com/YoanWai/agent-manager/internal/status"
)

// failMCPSettingRead fails the mcp_disabled read alone, so a delivery gets as
// far as the MCP setting before it errors. abs of the smallest int64 raises an
// overflow error in SQLite, and the CASE evaluates it only for that key's row.
func failMCPSettingRead(t *testing.T, m *harness, tool string) {
	t.Helper()
	if err := m.store.SetMCPDisabled(map[string]bool{tool: true}); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", m.dbPath)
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
	if _, err := m.store.MCPDisabled(); err == nil {
		t.Fatal("the mcp_disabled read still works")
	}
	if _, err := m.store.ProactiveCoordination(); err != nil {
		t.Fatalf("an unrelated settings read broke too: %v", err)
	}
}

// A CLI turned off in Settings registered nothing at launch, so a message
// to it names the shell command whatever the tool's startup style says.
func TestThePollerReadsTheMCPSettingWhenItDelivers(t *testing.T) {
	p, _ := newTestPollerWithSession(t)
	p.mcpStyles = map[string]string{"claude": "claude", "codex": "codex"}
	if got, err := p.mcpStyle("claude"); err != nil || got != "claude" {
		t.Fatalf("claude with the setting unset resolved %q, %v, want claude", got, err)
	}
	if err := p.store.SetMCPDisabled(map[string]bool{"claude": true}); err != nil {
		t.Fatal(err)
	}
	if got, err := p.mcpStyle("claude"); err != nil || got != mcpreg.StyleNone {
		t.Fatalf("claude turned off resolved %q, %v, want %q", got, err, mcpreg.StyleNone)
	}
	if got, err := p.mcpStyle("codex"); err != nil || got != "codex" {
		t.Fatalf("codex resolved %q, %v while only claude is off, want codex", got, err)
	}
}

func TestThePollerReturnsAFailedMCPSettingRead(t *testing.T) {
	p, _ := newTestPollerWithSession(t)
	p.mcpStyles = map[string]string{"claude": "claude"}
	if err := p.store.Close(); err != nil {
		t.Fatal(err)
	}
	if got, err := p.mcpStyle("claude"); err == nil || got != "" {
		t.Fatalf("claude with an unreadable setting resolved %q, %v, want the read error", got, err)
	}
}

// The read happens before the claim, so a failure leaves the message queued
// for the next poll instead of dropping it.
func TestInboxLeavesAMessageQueuedWhenTheMCPSettingCannotBeRead(t *testing.T) {
	m := buildModel(t)
	sess := spawnedSession(t, m, "claude-hooked")
	queueMessage(t, m, sess.ID, "rebase on main")
	failMCPSettingRead(t, m, sess.Tool)
	_, want := m.store.MCPDisabled()

	delivered, err := m.poller.maybeDeliverInbox(sess, "❯ ", status.Idle, true)
	if err == nil || !strings.Contains(err.Error(), want.Error()) || delivered {
		t.Fatalf("maybeDeliverInbox = %v, %v, want the failed settings read %q", delivered, err, want)
	}
	head, queued, err := m.store.HeadMessage(sess.ID)
	if err != nil || !queued || !head.ClaimedAt.IsZero() {
		t.Fatalf("head message = %+v, queued %v, %v, want it queued and unclaimed", head, queued, err)
	}
	if count, err := m.store.QueuedCount(sess.ID); err != nil || count != 1 {
		t.Fatalf("queued = %d, %v, want 1", count, err)
	}
	pane, err := m.tmux.CapturePane(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(pane, "rebase on main") {
		t.Fatalf("the message reached the pane despite the failed read:\n%s", pane)
	}
}
