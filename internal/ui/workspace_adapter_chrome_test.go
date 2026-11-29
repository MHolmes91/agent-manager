package ui

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/store"
)

// The startup pass restyles the sessions tmux still holds and steps over
// the rows whose window is gone, which on a long-used profile is most of
// them.
func TestStartupChromeReachesOnlyLiveSessions(t *testing.T) {
	t.Parallel()
	m := buildModel(t)
	createSession(t, m, "alive", t.TempDir(), "")
	createSession(t, m, "gone", t.TempDir(), "")
	var alive, gone store.Session
	for _, sess := range m.sessionRows() {
		switch sess.Name {
		case "alive":
			alive = sess
		case "gone":
			gone = sess
		}
	}
	if err := m.services.tmux.Kill(gone.ID); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if err := m.services.tmux.SetLabel(alive.ID, "stale"); err != nil {
		t.Fatalf("SetLabel: %v", err)
	}

	if msg := m.refreshExistingSessionUX(); msg != nil {
		t.Fatalf("startup chrome pass = %v, want no message", msg)
	}

	label, err := m.services.tmux.Display(alive.ID, "#{status-left}")
	if err != nil {
		t.Fatalf("read label: %v", err)
	}
	if !strings.Contains(label, "alive") {
		t.Fatalf("status-left = %q, want the live session's name back", label)
	}
	if m.services.tmux.Exists(gone.ID) {
		t.Fatal("the pass must not bring back a session whose window is gone")
	}
}
