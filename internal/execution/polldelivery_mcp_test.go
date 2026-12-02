package execution

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/hooks"
	"github.com/YoanWai/agent-manager/internal/mcpreg"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

// unreadableHooks is a hooks manager whose directory is a regular file, so
// looking up a session's marker fails with something other than "not found".
func unreadableHooks(t *testing.T) *hooks.Manager {
	t.Helper()
	testenv.SkipPOSIXShell(t)
	path := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return hooks.NewManager(path)
}

// What a message to a session names follows how that session launched, not
// the setting as it stands now: switching MCP on or off after the launch
// changes nothing about the tools the session holds.
func TestThePollerChoosesReplyGuidanceFromTheLaunchMarker(t *testing.T) {
	p, sess := newTestPollerWithSession(t)
	p.mcpStyles = map[string]string{sess.Tool: "codex"}

	if got, err := p.mcpStyle(sess); err != nil || got != "codex" {
		t.Fatalf("a session with no marker resolved %q, %v, want its startup style codex", got, err)
	}
	if err := p.store.SetMCPDisabled(map[string]bool{sess.Tool: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := p.mcpStyle(sess); err != nil || got != "codex" {
		t.Fatalf("a session launched with its tools and switched off since resolved %q, %v, want codex", got, err)
	}

	if err := p.hooks.SetNoMCP(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	if got, err := p.mcpStyle(sess); err != nil || got != mcpreg.StyleNone {
		t.Fatalf("a session launched without its tools resolved %q, %v, want %q", got, err, mcpreg.StyleNone)
	}
	if err := p.store.SetMCPDisabled(nil); err != nil {
		t.Fatal(err)
	}
	if got, err := p.mcpStyle(sess); err != nil || got != mcpreg.StyleNone {
		t.Fatalf("a session launched without its tools and switched on since resolved %q, %v, want %q", got, err, mcpreg.StyleNone)
	}
}

func TestThePollerReturnsAnUnreadableLaunchMarker(t *testing.T) {
	p, sess := newTestPollerWithSession(t)
	p.mcpStyles = map[string]string{sess.Tool: "codex"}
	p.hooks = unreadableHooks(t)
	if got, err := p.mcpStyle(sess); err == nil || got != "" {
		t.Fatalf("a session with an unreadable marker resolved %q, %v, want the read error", got, err)
	}
}

// The read happens before the claim, so a failure leaves the message queued
// for the next poll instead of dropping it.
func TestInboxLeavesAMessageQueuedWhenTheLaunchMarkerCannotBeRead(t *testing.T) {
	m := buildModel(t)
	sess := spawnedSession(t, m, "claude-hooked")
	queueMessage(t, m, sess.ID, "rebase on main")
	m.poller.hooks = unreadableHooks(t)
	_, want := m.poller.mcpStyle(sess)

	delivered, err := m.poller.maybeDeliverInbox(sess, "❯ ", status.Idle, true)
	if err == nil || !strings.Contains(err.Error(), want.Error()) || delivered {
		t.Fatalf("maybeDeliverInbox = %v, %v, want the failed marker read %q", delivered, err, want)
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

func TestInboxNamesTheShellCommandToASessionLaunchedWithoutMCPTools(t *testing.T) {
	for _, tc := range []struct {
		name   string
		marked bool
		want   string
	}{
		{"launched with the tools", false, "reply with the"},
		{"launched without the tools", true, "reply by running:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := buildModel(t)
			sess := spawnedSession(t, m, "claude-hooked")
			queueMessage(t, m, sess.ID, "rebase on main")
			m.poller.mcpStyles = map[string]string{sess.Tool: "claude"}
			if err := m.poller.hooks.SetNoMCP(sess.ID, tc.marked); err != nil {
				t.Fatal(err)
			}
			if err := m.store.SetMCPDisabled(map[string]bool{sess.Tool: !tc.marked}); err != nil {
				t.Fatal(err)
			}

			if delivered, err := m.poller.maybeDeliverInbox(sess, "❯ ", status.Idle, true); err != nil || !delivered {
				t.Fatalf("maybeDeliverInbox = %v, %v", delivered, err)
			}
			pane, err := m.tmux.CapturePane(sess.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(pane, tc.want) {
				t.Fatalf("the delivered message does not hold %q:\n%s", tc.want, pane)
			}
		})
	}
}
