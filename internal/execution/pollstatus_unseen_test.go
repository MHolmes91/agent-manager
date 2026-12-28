package execution

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/clis"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
)

func TestUnseenTurnTracksCodex0179FinalReply(t *testing.T) {
	cfg, err := clis.Default()
	if err != nil {
		t.Fatal(err)
	}
	engine, err := status.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	poller := &Runner{engine: engine, turnMarks: map[string]turnMark{}}
	sess := store.Session{ID: "sess-1", Tool: "codex", Status: status.Idle}
	frame := func(reply string) string {
		return "› run checks\n• Ran make test\n▸ Worked for 39s • 13:55\n• " + reply + "\n" +
			"────────────────────────────────────────────────────────────────────────────────\n" +
			"› Ask Codex to do anything\n" +
			"────────────────────────────────────────────────────────────────────────────────\n" +
			"  GPT-6-Luna low · /workspace/demo\n  codex-demo · ready"
	}
	first := map[string]turnMark{}
	if poller.unseenTurn(sess, frame("All checks passed."), 80, status.Idle, first) {
		t.Fatal("first poll cannot be an unseen turn")
	}
	poller.turnMarks = first
	second := map[string]turnMark{}
	if !poller.unseenTurn(sess, frame("One check failed."), 80, status.Idle, second) {
		t.Fatal("changed final reply should be an unseen turn")
	}
}

// A command such as /restart starts no turn, so the newest prompt has no
// reply of its own, and the pane's height alone decides how much of the
// turn above it shows.
func TestPaneHeightIsNoUnseenTurn(t *testing.T) {
	cfg, err := clis.Default()
	if err != nil {
		t.Fatal(err)
	}
	engine, err := status.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	rule := strings.Repeat("─", 80)
	rows := []string{
		"❯ run the checks", "", "● Ran them all.", "", "  The first passed.", "  The second passed.", "",
		"✻ Worked for 34s · done 08:14", "", "❯ /restart", "  ⎿  Updated to 2.1.357", "", rule, "❯ ", rule, "  ready",
	}
	sess := store.Session{ID: "sess-1", Tool: "claude", Status: status.Idle}
	for hidden := range 8 {
		poller := &Runner{engine: engine, turnMarks: map[string]turnMark{}}
		poller.unseenTurn(sess, strings.Join(rows[hidden:], "\n"), 80, status.Idle, poller.turnMarks)
		if poller.unseenTurn(sess, strings.Join(rows[hidden+1:], "\n"), 80, status.Idle, map[string]turnMark{}) {
			t.Errorf("hiding row %d (%q) read as an unseen turn", hidden, rows[hidden])
		}
	}
}
