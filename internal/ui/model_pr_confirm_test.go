package ui

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	uiquicksend "github.com/YoanWai/agent-manager/internal/ui/quick/send"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func prOpenTestCard(m *Model, c prConfirm) { m.prOpenConfirm(c) }

func TestEscCancelsTheCard(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	m.handleKey(prSpaceKey)
	if _, cmd := m.handleKey(key("esc")); cmd != nil {
		t.Fatal("esc returned work")
	}
	if len(m.surfaces) != 0 || prStatus(m) != "cancelled" || prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatalf("surfaces %d, status %q", len(m.surfaces), prStatus(m))
	}
	if !m.prActive() {
		t.Fatal("cancelling left the PR view")
	}
}

func TestCardKeysAndFootAreClickable(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	m.handleKey(prSpaceKey)
	preparedView(m)
	x, y := paintedCell(t, m, "esc")
	if m = leftClick(m, x, y); len(m.surfaces) != 0 || prStatus(m) != "cancelled" {
		t.Fatalf("a click on esc left %d surfaces, status %q", len(m.surfaces), prStatus(m))
	}
	m.handleKey(prSpaceKey)
	preparedView(m)
	x, y = paintedCell(t, m, "enter")
	if m = leftClick(m, x, y); len(m.surfaces) != 0 || !prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatalf("a click on enter left %d surfaces, sent %t", len(m.surfaces), prHasEffect[uiquicksend.SendRequest](m))
	}
}

func TestCardSurfaceAnswersTheMouse(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	m.handleKey(prSpaceKey)
	preparedView(m)
	m = wheelOnCard(m, tea.MouseButtonWheelDown)
	card := m.layout.card
	m = leftClick(m, (card.left+card.right)/2, card.top+2)
	if len(m.surfaces) != 1 || prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatalf("the wheel or a click on the body changed the card: %d surfaces", len(m.surfaces))
	}
	if m = leftClick(m, 0, 0); len(m.surfaces) != 0 || prStatus(m) != "cancelled" {
		t.Fatalf("a click off the card left %d surfaces, status %q", len(m.surfaces), prStatus(m))
	}
}

// A write card runs on y, not on enter, and an extra key may rewrite the
// card, which is what the writes of later keys build on.
func TestYCardsRunOnYAndEnterDoesNothing(t *testing.T) {
	m := prModel(t)
	ran, cancelled := 0, 0
	prOpenTestCard(m, prConfirm{
		Kind: ConfirmY, Text: "approve acme/web#101", Run: func() tea.Cmd { ran++; return nil }, Cancel: func() { cancelled++ },
		Keys: []prConfirmKey{{Key: "b", Label: "mode", Run: func(c *prConfirm) tea.Cmd { c.Text = "approve acme/web#101, bots"; return nil }}},
	})
	m.handleKey(key("enter"))
	if ran != 0 || len(m.surfaces) != 1 {
		t.Fatalf("enter confirmed a write card: ran %d", ran)
	}
	m.handleKey(runeKey("b"))
	if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "confirm: approve acme/web#101, bots") || !strings.Contains(frame, "y confirm") || !strings.Contains(frame, "b mode") {
		t.Fatalf("the card did not take the key's rewrite:\n%s", frame)
	}
	m.handleKey(runeKey("y"))
	if ran != 1 || len(m.surfaces) != 0 || cancelled != 0 {
		t.Fatalf("y: ran %d, surfaces %d, cancelled %d", ran, len(m.surfaces), cancelled)
	}
	prOpenTestCard(m, prConfirm{Kind: ConfirmY, Text: "x", Run: func() tea.Cmd { ran++; return nil }, Cancel: func() { cancelled++ }})
	m.handleKey(runeKey("n"))
	prOpenTestCard(m, prConfirm{Kind: ConfirmY, Text: "x", Run: func() tea.Cmd { ran++; return nil }, Cancel: func() { cancelled++ }})
	m.handleKey(key("esc"))
	if ran != 1 || cancelled != 2 || len(m.surfaces) != 0 || prStatus(m) != "cancelled" {
		t.Fatalf("n and esc: ran %d, cancelled %d, status %q", ran, cancelled, prStatus(m))
	}
}

func TestCardPreviewKeepsThreeNonBlankLinesAndAnEllipsis(t *testing.T) {
	m := prModel(t)
	prOpenTestCard(m, prConfirm{Kind: ConfirmEnter, Text: "send", Preview: []string{"one", "", "  ", "two", "three", "four", "five"}})
	frame := ansi.Strip(preparedView(m))
	for _, want := range []string{"    one", "    two", "    three", "    …"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the card lacks %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "four") {
		t.Errorf("the card shows a fourth line:\n%s", frame)
	}
	m.handleKey(key("esc"))
	prOpenTestCard(m, prConfirm{Kind: ConfirmEnter, Text: "send", Preview: []string{"one", "two", "three"}})
	if frame := ansi.Strip(preparedView(m)); strings.Contains(frame, "…") {
		t.Errorf("three lines got an ellipsis:\n%s", frame)
	}
}
