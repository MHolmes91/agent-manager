package ui

import (
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func prPinClock(t *testing.T) {
	t.Helper()
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	old := prNow
	prNow = func() time.Time { return at }
	t.Cleanup(func() { prNow = old })
}

func prPress(m *Model, x, y int) tea.Cmd {
	_, cmd := m.handleMouse(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m.handleMouse(tea.MouseMsg{X: x, Y: y, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	return cmd
}

func TestPRViewDoubleClickOpensTheMatchedSession(t *testing.T) {
	prPinClock(t)
	m := prLinkedModel(t)
	y := prRowY(t, m, "#101")
	prPress(m, 4, y)
	cmd := prPress(m, 4, y)
	if m.workspace.pr.on {
		t.Fatal("a double click on a linked PR stayed in the PR view")
	}
	if got := railSelectedSession(m).ID; got != prLinkedID {
		t.Fatalf("the rail selects %q, want %q", got, prLinkedID)
	}
	if id, ok := prProbeFor(m); !ok || id != prLinkedID || cmd == nil {
		t.Fatalf("no focus probe for the session: %q %t, cmd %t", id, ok, cmd != nil)
	}
}

func TestPRViewSingleClickOnALinkedRowOnlySelects(t *testing.T) {
	prPinClock(t)
	m := prLinkedModel(t)
	before := realRailOf(m)
	if cmd := prPress(m, 4, prRowY(t, m, "#101")); cmd != nil {
		t.Fatal("a single click started work")
	}
	if !m.prActive() || prSelected(t, m) != 101 {
		t.Fatalf("active %t, selected #%d; want the PR view on #101", m.prActive(), prSelected(t, m))
	}
	if _, ok := prProbeFor(m); ok || !reflect.DeepEqual(realRailOf(m), before) {
		t.Fatal("a single click reached the real rail")
	}
}

func TestPRViewTabLineClickSplitsBetweenTheTabs(t *testing.T) {
	m := prModel(t)
	y0, _ := m.bodyYRange()
	row := strings.Split(ansi.Strip(preparedView(m)), "\n")[y0]
	i := strings.Index(row, "my PRs")
	if i < 0 {
		t.Fatalf("the tab line paints no my PRs: %q", row)
	}
	mine := ansi.StringWidth(row[:i])
	m = leftClick(m, mine-1, y0)
	if got := prSelected(t, m); got != 201 {
		t.Fatalf("a click on the gap before my PRs selected #%d, want the own view's #201", got)
	}
	m = leftClick(m, mine-2, y0)
	if got := prSelected(t, m); got != 101 {
		t.Fatalf("a click just after the others' tab selected #%d, want the others' view's #101", got)
	}
}

func TestPRViewDoubleClickWhileTypingEndsTheSearch(t *testing.T) {
	prPinClock(t)
	m := prLinkedModel(t)
	m.handleKey(runeKey("/"))
	prSearchType(m, "flaky")
	y := prRowY(t, m, "#101")
	prPress(m, 4, y)
	prPress(m, 4, y)
	if m.workspace.pr.on {
		t.Fatal("test setup: the double click stayed in the PR view")
	}
	if m.workspace.pr.list.Searching() {
		t.Fatal("leaving the view left the search being typed")
	}
	if m.workspace.pr.list.Query() != "flaky" {
		t.Fatalf("leaving dropped the typed query %q; want it applied, as enter does", m.workspace.pr.list.Query())
	}
}
