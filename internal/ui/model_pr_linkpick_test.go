package ui

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/status"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// prOpenLinkPickerForMouse is the link picker's opener in mouseOpeners.
func prOpenLinkPickerForMouse(t *testing.T, m *Model) {
	m.handleKey(prToggleKey(m))
	m.workspace.pr.list.SetData(prTestData())
	m.handleKey(runeKey("l"))
}

func prPickerOpen(m *Model) bool {
	top, ok := m.top()
	return ok && surfaceName(top) == "prLinkPicker"
}

func prType(m *Model, text string) {
	for _, r := range text {
		m.handleKey(runeKey(string(r)))
	}
}

func prPickerFrame(m *Model) string { return ansi.Strip(preparedView(m)) }

// prPickerRowY is the frame row of the picker line that names text.
func prPickerRowY(t *testing.T, m *Model, text string) int {
	t.Helper()
	for y, row := range strings.Split(prPickerFrame(m), "\n") {
		if strings.Contains(row, text) {
			return y
		}
	}
	t.Fatalf("the picker paints no %q:\n%s", text, prPickerFrame(m))
	return 0
}

func prClickAt(m *Model, x, y int) tea.Cmd {
	_, press := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	_, release := m.Update(tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease})
	return tea.Batch(press, release)
}

func TestLPickerListsSessionsFiltersAndLinks(t *testing.T) {
	dir := t.TempDir()
	st := prOpenState(t, dir)
	if err := st.SetLink("acme/web#102", "notes"); err != nil {
		t.Fatal(err)
	}
	m := prMarksModel(t, dir, prMarksReader())
	m.workspace.sessions[prSessionIndex(t, m, "ui-polish")].Archived = true
	prSelectNumber(t, m, 101)
	if !strings.Contains(prFooterText(m), "l link") {
		t.Fatalf("no l hint:\n%s", prFooterText(m))
	}
	if _, cmd := m.handleKey(runeKey("l")); cmd != nil || !prPickerOpen(m) {
		t.Fatalf("l: cmd %t, picker %t", cmd != nil, prPickerOpen(m))
	}
	frame := prPickerFrame(m)
	for _, want := range []string{"link #101 to a session", "filter:", "notes  z idle; linked to #102", "db-migrations  h waiting on you",
		"add-rate-limiting  w working", "type to filter", "up/down move", "enter link", "esc cancel"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the picker paints no %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "ui-polish") {
		t.Errorf("an archived session is listed:\n%s", frame)
	}
	prType(m, "RATE")
	frame = prPickerFrame(m)
	if !strings.Contains(frame, "filter: RATE") || !strings.Contains(frame, "add-rate-limiting") || strings.Contains(frame, "db-migrations") {
		t.Fatalf("the filter does not narrow the list:\n%s", frame)
	}
	_, cmd := m.handleKey(key("enter"))
	if prPickerOpen(m) || cmd == nil {
		t.Fatalf("enter: picker %t, cmd %t", prPickerOpen(m), cmd != nil)
	}
	if got := m.workspace.pr.list.Status(); got != "linked to add-rate-limiting" {
		t.Fatalf("enter says %q", got)
	}
	prDeliver(t, m, cmd)
	if got := prOpenState(t, dir).Links()["acme/web#101"]; got != "add-rate-limiting" {
		t.Fatalf("saved link %q", got)
	}
	prSelectNumber(t, m, 101)
	if _, sess, _ := m.workspace.pr.list.Selected(); sess != list.SessionWorking {
		t.Fatalf("#101 shows session %d, want working", sess)
	}
}

func TestLPickerMovesWithKeysAndWheelAndEscCancels(t *testing.T) {
	m := prMarksModel(t, t.TempDir(), prMarksReader())
	prSelectNumber(t, m, 101)
	m.handleKey(runeKey("l"))
	first := prPickerRowY(t, m, "> ")
	m.handleKey(key("down"))
	if got := prPickerRowY(t, m, "> "); got != first+1 {
		t.Fatalf("down moved the cursor to row %d, want %d", got, first+1)
	}
	m.Update(tea.MouseMsg{X: m.layout.width / 2, Y: first, Button: tea.MouseButtonWheelUp, Action: tea.MouseActionPress})
	if got := prPickerRowY(t, m, "> "); got != first {
		t.Fatalf("the wheel moved the cursor to row %d, want %d", got, first)
	}
	if _, cmd := m.handleKey(key("esc")); cmd != nil || prPickerOpen(m) {
		t.Fatalf("esc: cmd %t, picker %t", cmd != nil, prPickerOpen(m))
	}
	if !m.prActive() {
		t.Fatal("esc in the picker left the PR view")
	}
}

func TestLPickerClickSelectsThenLinks(t *testing.T) {
	dir := t.TempDir()
	m := prMarksModel(t, dir, prMarksReader())
	prSelectNumber(t, m, 103)
	m.handleKey(runeKey("l"))
	y := prPickerRowY(t, m, "flaky-e2e")
	x := strings.Index(strings.Split(prPickerFrame(m), "\n")[y], "flaky-e2e")
	if cmd := prClickAt(m, x, y); !prPickerOpen(m) || len(prRunAll(cmd)) != 0 {
		t.Fatal("the first click did more than select")
	}
	if got := prPickerRowY(t, m, "> "); got != y {
		t.Fatalf("the click put the cursor on row %d, want %d", got, y)
	}
	cmd := prClickAt(m, x, y)
	if prPickerOpen(m) {
		t.Fatal("a click on the selected row did not link")
	}
	prDeliver(t, m, cmd)
	if got := prOpenState(t, dir).Links()["acme/web#103"]; got != "flaky-e2e" {
		t.Fatalf("saved link %q", got)
	}
}

func TestLReplacingALinkAsksY(t *testing.T) {
	dir := t.TempDir()
	st := prOpenState(t, dir)
	if err := st.SetLink("acme/web#101", "notes"); err != nil {
		t.Fatal(err)
	}
	m := prMarksModel(t, dir, prMarksReader())
	prSelectNumber(t, m, 101)
	m.handleKey(runeKey("l"))
	prType(m, "notes")
	if _, cmd := m.handleKey(key("enter")); cmd != nil || prPickerOpen(m) {
		t.Fatalf("the same session: cmd %t, picker %t", cmd != nil, prPickerOpen(m))
	}
	if got := m.workspace.pr.list.Status(); got != "already linked to notes" {
		t.Fatalf("the same session says %q", got)
	}
	m.handleKey(runeKey("l"))
	prType(m, "db")
	if _, cmd := m.handleKey(key("enter")); cmd != nil || !prPickerOpen(m) {
		t.Fatalf("a replace wrote without asking: cmd %t, picker %t", cmd != nil, prPickerOpen(m))
	}
	frame := prPickerFrame(m)
	for _, want := range []string{"replace the existing link? y/n", "y replace", "n/esc cancel"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the question paints no %q:\n%s", want, frame)
		}
	}
	if _, cmd := m.handleKey(key("enter")); cmd != nil || !strings.Contains(prPickerFrame(m), "replace the existing link?") {
		t.Fatal("enter confirmed the replace")
	}
	m.handleKey(runeKey("n"))
	if frame := prPickerFrame(m); strings.Contains(frame, "replace the existing link?") || !strings.Contains(frame, "db-migrations") {
		t.Fatalf("n did not go back to the list:\n%s", frame)
	}
	m.handleKey(key("enter"))
	_, cmd := m.handleKey(runeKey("y"))
	if prPickerOpen(m) || cmd == nil {
		t.Fatalf("y: picker %t, cmd %t", prPickerOpen(m), cmd != nil)
	}
	prDeliver(t, m, cmd)
	if got := m.workspace.pr.list.Status(); got != "linked to db-migrations" {
		t.Fatalf("y says %q", got)
	}
	if got := prOpenState(t, dir).Links()["acme/web#101"]; got != "db-migrations" {
		t.Fatalf("saved link %q", got)
	}
}

func TestLDeadSessionTextIsPrrs(t *testing.T) {
	dir := t.TempDir()
	m := prMarksModel(t, dir, prMarksReader())
	m.workspace.sessions[prSessionIndex(t, m, "flaky-e2e")].Status = status.Dead
	prSelectNumber(t, m, 103)
	m.handleKey(runeKey("l"))
	prType(m, "flaky")
	frame := prPickerFrame(m)
	for _, want := range []string{"flaky-e2e  x dead: space will revive it, then send", "on enter, links by id only; space revives it later"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the picker paints no %q:\n%s", want, frame)
		}
	}
	_, cmd := m.handleKey(key("enter"))
	prDeliver(t, m, cmd)
	want := "linked to flaky-e2e (dead). It is revived the next time you press space; enter only shows its last screen."
	if got := m.workspace.pr.list.Status(); got != want {
		t.Fatalf("status %q, want %q", got, want)
	}
}

func TestLNoSessions(t *testing.T) {
	m := prMarksModel(t, t.TempDir(), prMarksReader())
	for i := range m.workspace.sessions {
		m.workspace.sessions[i].Archived = true
	}
	if _, cmd := m.handleKey(runeKey("l")); cmd != nil || prPickerOpen(m) {
		t.Fatalf("l with no sessions: cmd %t, picker %t", cmd != nil, prPickerOpen(m))
	}
	if got := m.workspace.pr.list.Status(); got != "no sessions to link" {
		t.Fatalf("l says %q", got)
	}
}

func TestLPickerSanitisesSessionNames(t *testing.T) {
	m := prMarksModel(t, t.TempDir(), prMarksReader())
	m.workspace.sessions[prSessionIndex(t, m, "notes")].Name = "evil\x1b]52;c;aGk=\x07name\x1b[2J"
	prSelectNumber(t, m, 101)
	m.handleKey(runeKey("l"))
	frame := preparedView(m)
	for _, bad := range []string{"\x1b]52", "\x07", "\x1b[2J"} {
		if strings.Contains(frame, bad) {
			t.Errorf("the picker paints %q", bad)
		}
	}
	for _, line := range strings.Split(frame, "\n") {
		if w := ansi.StringWidth(line); w > m.layout.width {
			t.Errorf("a line is %d wide: %q", w, ansi.Strip(line))
		}
	}
}
