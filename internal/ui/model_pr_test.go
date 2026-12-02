package ui

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/config"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/store"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func prTestPR(n int, title string) domain.PR {
	p := dt.PR("acme/web", n, dt.Author("someone", "User"))
	p.Title = title
	return p
}

func prTestData() list.Data {
	return list.Data{
		Others: []classify.Item{
			{PR: prTestPR(101, "Fix the flaky login test"), State: classify.AwaitingHuman},
			{PR: prTestPR(102, "Add rate limiting"), State: classify.NewDirect},
			{PR: prTestPR(103, "Bump the toolchain"), State: classify.NewDirect},
		},
		Own: []classify.Item{{PR: prTestPR(201, "Tidy the footer"), State: classify.Approved}},
	}
}

// prModel is shotModel in the PR view, fed the test rows.
func prModel(t *testing.T) *Model {
	t.Helper()
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	m.handleKey(runeKey("p"))
	if !m.prActive() {
		t.Fatal("p did not enter the PR view")
	}
	m.workspace.pr.list.SetData(prTestData())
	preparedView(m)
	return m
}

type realRail struct {
	selection uirail.Selection
	selected  bool
	collapsed []string
	sessions  []store.Session
	effects   int
	surfaces  int
	busy      bool
}

func realRailOf(m *Model) realRail {
	selection, ok := m.rail.Selected()
	effects := len(m.effects.Main.Pending) + len(m.effects.Input.Pending) + len(m.effects.Remote.Pending)
	for _, job := range []*uieffects.Job{m.effects.Main.Active, m.effects.Input.Active, m.effects.Remote.Active} {
		if job != nil {
			effects++
		}
	}
	return realRail{
		selection: selection, selected: ok, collapsed: slices.Clone(m.rail.Collapsed()),
		sessions: slices.Clone(m.workspace.sessions), effects: effects, surfaces: len(m.surfaces), busy: m.rail.Busy(),
	}
}

func prSelected(t *testing.T, m *Model) int {
	t.Helper()
	item, _, ok := m.workspace.pr.list.Selected()
	if !ok {
		t.Fatal("the PR list has no selection")
	}
	return item.PR.Number
}

// prRowY is the frame row that paints text in the left column.
func prRowY(t *testing.T, m *Model, text string) int {
	t.Helper()
	rows := strings.Split(ansi.Strip(preparedView(m)), "\n")
	y0, y1 := m.bodyYRange()
	for y := y0; y < y1 && y < len(rows); y++ {
		if strings.Contains(rows[y], text) {
			return y
		}
	}
	t.Fatalf("the frame painted no %q in its body", text)
	return 0
}

func TestPRViewEnterAndLeaveLeaveTheRealRailUntouched(t *testing.T) {
	m := shotModel()
	m.selectSessionRow(t, "notes")
	preparedView(m)
	before := realRailOf(m)
	frame := m.layout.displayedRail
	m.handleKey(runeKey("p"))
	if !m.prActive() {
		t.Fatal("p did not enter the PR view")
	}
	preparedView(m)
	if reflect.DeepEqual(m.layout.displayedRail.Lines, frame.Lines) {
		t.Fatal("the PR view painted the real rail's frame")
	}
	m.handleKey(key("esc"))
	if m.workspace.pr.on {
		t.Fatal("esc did not leave the PR view")
	}
	if after := realRailOf(m); !reflect.DeepEqual(after, before) {
		t.Fatalf("the real rail changed across the PR view:\nbefore %+v\nafter  %+v", before, after)
	}
	if !reflect.DeepEqual(m.layout.displayedRail.Lines, frame.Lines) {
		t.Fatal("leaving did not restore the real rail's frame")
	}
	if railSelectedSession(m).Name != "notes" {
		t.Fatalf("selected %q after leaving, want notes", railSelectedSession(m).Name)
	}
	m.handleKey(runeKey("p"))
	m.handleKey(runeKey("p"))
	if m.workspace.pr.on {
		t.Fatal("p did not toggle the PR view off")
	}
}

func TestPRViewRefusedWhileRailBusy(t *testing.T) {
	t.Run("search", func(t *testing.T) {
		m := shotModel()
		preparedView(m)
		m.handleKey(runeKey("/"))
		if !m.rail.Busy() {
			t.Fatal("test setup: / did not start the search")
		}
		m.handleKey(runeKey("p"))
		if m.workspace.pr.on {
			t.Fatal("p typed into the search toggled the PR view")
		}
	})
	t.Run("row menu", func(t *testing.T) {
		m := shotModel()
		preparedView(m)
		y0, _ := m.bodyYRange()
		m.handleMouse(tea.MouseMsg{X: 2, Y: y0, Action: tea.MouseActionPress, Button: tea.MouseButtonRight})
		if !m.rail.MenuOpen() || !m.rail.Busy() {
			t.Fatal("test setup: the right click opened no row menu")
		}
		m.handleKey(runeKey("p"))
		if m.workspace.pr.on {
			t.Fatal("p entered the PR view over the row menu")
		}
	})
}

func TestPRViewRefusedWithSurfaceOpen(t *testing.T) {
	for name, open := range map[string]func(m *Model){
		"help":   func(m *Model) { m.openHelp() },
		"resize": func(m *Model) { m.enterResizeMode() },
	} {
		t.Run(name, func(t *testing.T) {
			m := shotModel()
			preparedView(m)
			open(m)
			if len(m.surfaces) == 0 {
				t.Fatal("test setup: nothing opened")
			}
			if m.prCanEnter() {
				t.Fatal("the PR view may open under a surface")
			}
			m.handleKey(runeKey("p"))
			if m.workspace.pr.on {
				t.Fatal("p entered the PR view under a surface")
			}
		})
	}
}

func TestPRViewRefusedWhileFocusedOrQuitting(t *testing.T) {
	m := shotModel()
	m.push(newFocusSurface(m))
	if m.prCanEnter() {
		t.Fatal("the PR view may open over a focused session")
	}
	for name, set := range map[string]func(m *Model){
		"quitting": func(m *Model) { m.effects.Quitting = true },
		"booting":  func(m *Model) { m.startup.Booting = true },
	} {
		t.Run(name, func(t *testing.T) {
			m := shotModel()
			set(m)
			m.handleKey(runeKey("p"))
			if m.workspace.pr.on {
				t.Fatalf("p entered the PR view while %s", name)
			}
		})
	}
}

func TestPRViewSwallowsEveryUnmappedKey(t *testing.T) {
	keys := map[string]tea.KeyMsg{
		"space":      {Type: tea.KeySpace, Runes: []rune{' '}},
		"ctrl+r":     {Type: tea.KeyCtrlR},
		"ctrl+@":     {Type: tea.KeyCtrlAt},
		"shift+up":   {Type: tea.KeyShiftUp},
		"shift+down": {Type: tea.KeyShiftDown},
	}
	for _, r := range []string{"x", "X", "a", "d", "v", "V", "f", "F", "n", "m"} {
		keys[r] = runeKey(r)
	}
	for name, msg := range keys {
		t.Run(name, func(t *testing.T) {
			m := prModel(t)
			before := realRailOf(m)
			_, cmd := m.handleKey(msg)
			if after := realRailOf(m); !reflect.DeepEqual(after, before) {
				t.Fatalf("%s reached the real rail:\nbefore %+v\nafter  %+v", name, before, after)
			}
			if cmd != nil || !m.prActive() || m.rail.Busy() {
				t.Fatalf("%s: cmd %v, active %t, busy %t", name, cmd != nil, m.prActive(), m.rail.Busy())
			}
		})
	}
}

func TestPRViewOpenReviewAndRefreshAreInert(t *testing.T) {
	for _, msg := range []tea.KeyMsg{key("enter"), {Type: tea.KeyRight}, runeKey("A"), runeKey("r"), {Type: tea.KeyCtrlR}} {
		m := prModel(t)
		before := realRailOf(m)
		if _, cmd := m.handleKey(msg); cmd != nil || !m.prActive() {
			t.Fatalf("%s: cmd %v, active %t", msg, cmd != nil, m.prActive())
		}
		if after := realRailOf(m); !reflect.DeepEqual(after, before) {
			t.Fatalf("%s reached the real rail", msg)
		}
	}
}

func TestPRViewKeysFenceTheForeground(t *testing.T) {
	m := prModel(t)
	for _, msg := range []tea.KeyMsg{runeKey("j"), runeKey("x")} {
		before := m.gens.foreground
		m.handleKey(msg)
		if m.gens.foreground <= before {
			t.Errorf("%s did not take the foreground", msg)
		}
	}
}

func TestPRViewHelpSettingsMessagesQuitStillWork(t *testing.T) {
	m := prModel(t)
	m.services.cfg = config.Config{Tools: map[string]config.Tool{"claude": {Command: "cat"}}}
	m.handleKey(runeKey("?"))
	if !m.helpOpen() {
		t.Fatal("? opened no key map")
	}
	m.Pop()
	m.handleKey(runeKey("M"))
	if !m.noticesOpen() {
		t.Fatal("M opened no messages")
	}
	m.Pop()
	m.handleKey(runeKey("s"))
	if !m.settingsOpen() {
		t.Fatal("s opened no settings")
	}
	m.Pop()
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlCloseBracket})
	if !m.layout.split.ResizeMode {
		t.Fatal("the resize key did not arm the divider")
	}
	m.exitResizeMode(false)
	if !m.prActive() {
		t.Fatal("the root keys left the PR view")
	}
	m.handleKey(runeKey("q"))
	if !m.effects.Quitting {
		t.Fatal("q did not quit")
	}
}

func TestPRViewWheelMovesTheListNotTheRail(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	y0, _ := m.bodyYRange()
	start := prSelected(t, m)
	m = wheel(m, tea.MouseButtonWheelDown, 3, y0+3)
	if prSelected(t, m) == start {
		t.Fatal("the wheel over the list did not move it")
	}
	moved := prSelected(t, m)
	m = wheel(m, tea.MouseButtonWheelDown, m.dividerX()+10, y0+3)
	if prSelected(t, m) == moved {
		t.Fatal("the wheel over the detail did not move the list")
	}
	if after := realRailOf(m); !reflect.DeepEqual(after, before) {
		t.Fatal("the wheel moved the real rail")
	}
}

func TestPRViewLeftColumnClickSelectsAListRow(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	y := prRowY(t, m, "#103")
	m = leftClick(m, 4, y)
	if got := prSelected(t, m); got != 103 {
		t.Fatalf("selected #%d, want #103", got)
	}
	if after := realRailOf(m); !reflect.DeepEqual(after, before) {
		t.Fatal("the click reached the real rail")
	}
}

func TestPRViewDoubleClickIsInert(t *testing.T) {
	at := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	defer func(now func() time.Time) { prNow = now }(prNow)
	prNow = func() time.Time { return at }
	m := prModel(t)
	before := realRailOf(m)
	y := prRowY(t, m, "#102")
	m = leftClick(leftClick(m, 4, y), 4, y)
	if after := realRailOf(m); !reflect.DeepEqual(after, before) || m.focused() || !m.prActive() {
		t.Fatal("a double click on a PR row reached the real rail")
	}
}

func TestPRViewContentColumnPressDoesNotFocusARealSession(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	y0, _ := m.bodyYRange()
	m = leftClick(m, m.dividerX()+10, y0+2)
	if m.focused() || !m.prActive() {
		t.Fatal("a press on the detail focused the real selection")
	}
	if after := realRailOf(m); !reflect.DeepEqual(after, before) {
		t.Fatal("a press on the detail reached the real rail")
	}
}

func TestPRViewRightClickIsSwallowed(t *testing.T) {
	m := shotModel()
	preparedView(m)
	y0, _ := m.bodyYRange()
	// A left press on a rail row arms the rail's click focus, which any
	// press that reaches rail.Mouse clears: the spy on the real rail.
	m = leftPress(m, 10, y0+1)
	m.handleKey(runeKey("p"))
	if !m.prActive() {
		t.Fatal("p did not enter the PR view")
	}
	m.workspace.pr.list.SetData(prTestData())
	preparedView(m)
	rail := m.rail
	start := prSelected(t, m)
	y := prRowY(t, m, "#103")
	divider := m.dividerX()
	for _, x := range []int{4, divider + 1, divider + 10} {
		for _, button := range []tea.MouseButton{tea.MouseButtonRight, tea.MouseButtonMiddle} {
			for _, action := range []tea.MouseAction{tea.MouseActionPress, tea.MouseActionRelease} {
				if _, _, ok := m.prMouse(tea.MouseMsg{X: x, Y: y, Action: action, Button: button}); !ok {
					t.Errorf("x %d button %v action %v fell through to the real rail", x, button, action)
				}
				m.handleMouse(tea.MouseMsg{X: x, Y: y, Action: action, Button: button})
			}
		}
	}
	if _, _, ok := m.prMouse(tea.MouseMsg{X: divider, Y: y, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft}); ok {
		t.Error("a left press on the divider did not fall through to the drag")
	}
	if !reflect.DeepEqual(m.rail, rail) {
		t.Fatal("a right or middle click reached the real rail")
	}
	if m.rail.MenuOpen() || prSelected(t, m) != start {
		t.Fatalf("a right or middle click acted: menu %t, selected #%d", m.rail.MenuOpen(), prSelected(t, m))
	}
}

func TestPRViewDividerDragStillWorks(t *testing.T) {
	m := prModel(t)
	y0, _ := m.bodyYRange()
	ratio, x := m.layout.split.Ratio, m.dividerX()
	m.handleMouse(tea.MouseMsg{X: x, Y: y0 + 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if !m.layout.split.Dragging {
		t.Fatal("a press on the divider started no drag")
	}
	m.handleMouse(tea.MouseMsg{X: x + 12, Y: y0 + 1, Action: tea.MouseActionMotion, Button: tea.MouseButtonLeft})
	m.handleMouse(tea.MouseMsg{X: x + 12, Y: y0 + 1, Action: tea.MouseActionRelease, Button: tea.MouseButtonLeft})
	if m.layout.split.Dragging || m.layout.split.Ratio == ratio {
		t.Fatalf("the drag did not move the divider: dragging %t ratio %v", m.layout.split.Dragging, m.layout.split.Ratio)
	}
	if !m.prActive() || !strings.Contains(ansi.Strip(preparedView(m)), "#101") {
		t.Fatal("the drag left the PR view")
	}
}
