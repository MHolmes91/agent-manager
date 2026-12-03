package ui

import (
	"reflect"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/list"
	uiframe "github.com/YoanWai/agent-manager/internal/ui/frame"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func prSearchType(m *Model, text string) {
	for _, r := range text {
		if r == ' ' {
			m.handleKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
			continue
		}
		m.handleKey(runeKey(string(r)))
	}
}

func prSearching(t *testing.T, text string) *Model {
	t.Helper()
	m := prModel(t)
	m.handleKey(runeKey("/"))
	if !m.workspace.pr.list.Searching() {
		t.Fatal("/ did not start a search")
	}
	prSearchType(m, text)
	return m
}

func prSearchFooter(m *Model) string {
	preparedView(m)
	return ansi.Strip(m.footer().Text)
}

func TestTypingInSearchNeverTriggersActions(t *testing.T) {
	m := prSearching(t, "")
	before := realRailOf(m)
	for _, k := range strings.Split("x a d m q p ? P r h s o l u H M c f C R n N j k g G 1 2 / space", " ") {
		if k == "space" {
			_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}})
			if cmd != nil {
				t.Fatal("space returned work while typing")
			}
			continue
		}
		_, cmd := m.handleKey(runeKey(k))
		if cmd != nil || !m.prActive() || !m.workspace.pr.list.Searching() || len(m.surfaces) != 0 || m.effects.Quitting ||
			m.layout.split.ResizeMode || !reflect.DeepEqual(realRailOf(m), before) {
			t.Fatalf("%q while typing: cmd %t, active %t, searching %t, surfaces %d, quitting %t", k, cmd != nil, m.prActive(),
				m.workspace.pr.list.Searching(), len(m.surfaces), m.effects.Quitting)
		}
	}
	if got, want := m.workspace.pr.list.Query(), "xadmqp?PrhsoluHMcfCRnNjkgG12/ "; got != want {
		t.Errorf("the typed keys are %q, want them all as text: %q", got, want)
	}
	if m.workspace.pr.list.View() != list.Others || m.workspace.pr.list.ShowHidden() {
		t.Error("a typed letter switched the view or the hidden toggle")
	}
}

func TestTypingARunOfKeysIsTextNotACommand(t *testing.T) {
	m := prSearching(t, "")
	_, cmd := m.handleKey(runeKey("xadmqp?"))
	if cmd != nil || !m.prActive() || !m.workspace.pr.list.Searching() || m.workspace.pr.list.Query() != "xadmqp?" || m.effects.Quitting {
		t.Fatalf("a typed run: cmd %t, active %t, query %q, quitting %t", cmd != nil, m.prActive(), m.workspace.pr.list.Query(), m.effects.Quitting)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q p\x1b?"), Paste: true})
	if got := m.workspace.pr.list.Query(); got != "xadmqp?q p" {
		t.Errorf("a paste left %q, want it appended as clean text", got)
	}
}

func TestSearchInTheRealSweepIsTextOrNothing(t *testing.T) {
	for _, msg := range prSweepKeys() {
		m := prSearching(t, "")
		before := realRailOf(m)
		_, cmd := m.handleKey(msg)
		name := msg.String()
		if name == "ctrl+c" {
			continue
		}
		if cmd != nil || !m.prActive() || len(m.surfaces) != 0 || m.effects.Quitting || m.layout.split.ResizeMode ||
			!reflect.DeepEqual(realRailOf(m), before) || m.workspace.pr.list.View() != list.Others || m.workspace.pr.list.ShowHidden() {
			t.Errorf("%q (alt %t) while typing: cmd %t, active %t, surfaces %d, quitting %t, resize %t", name, msg.Alt, cmd != nil,
				m.prActive(), len(m.surfaces), m.effects.Quitting, m.layout.split.ResizeMode)
		}
	}
}

func TestCtrlCStillQuitsWhileTyping(t *testing.T) {
	m := prSearching(t, "ab")
	m.handleKey(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !m.effects.Quitting {
		t.Error("ctrl+c while typing did not quit")
	}
}

func TestEscInSearchDoesNotLeaveThePRView(t *testing.T) {
	m := prSearching(t, "ab")
	m.handleKey(tea.KeyMsg{Type: tea.KeyEscape})
	l := m.workspace.pr.list
	if !m.prActive() || l.Searching() || l.Query() != "" {
		t.Fatalf("esc while typing: active %t, searching %t, query %q; want the view kept and the query cleared", m.prActive(), l.Searching(), l.Query())
	}
	m.handleKey(runeKey("/"))
	prSearchType(m, "login")
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !m.prActive() || l.Searching() || l.Query() != "login" || l.Visible() != 1 {
		t.Fatalf("enter: active %t, searching %t, query %q, rows %d", m.prActive(), l.Searching(), l.Query(), l.Visible())
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEscape})
	if !m.prActive() || l.Query() != "" || l.Visible() != 3 {
		t.Fatalf("esc on an applied query: active %t, query %q, rows %d; want the view kept and the filter cleared", m.prActive(), l.Query(), l.Visible())
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEscape})
	if m.prActive() {
		t.Fatal("esc with no query stayed in the PR view")
	}
}

func TestSearchKeyHints(t *testing.T) {
	m := prModel(t)
	if footer := prSearchFooter(m); !strings.Contains(footer, "/ search") || strings.Contains(footer, "n/N") {
		t.Fatalf("with no query the footer hints / and not n/N:\n%s", footer)
	}
	before := prObserve(m)
	m.handleKey(runeKey("n"))
	if !reflect.DeepEqual(prObserve(m), before) {
		t.Error("n with no query changed the view")
	}
	m.handleKey(runeKey("/"))
	prSearchType(m, "t")
	if footer := prSearchFooter(m); strings.Contains(footer, "n/N") {
		t.Errorf("the typing footer hints n/N:\n%s", footer)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	footer := prSearchFooter(m)
	if !strings.Contains(footer, "n/N next/prev") || !strings.Contains(footer, "/ search") {
		t.Fatalf("with an applied query the footer hints / and n/N:\n%s", footer)
	}
	first := prSelected(t, m)
	m.handleKey(runeKey("n"))
	if got := prSelected(t, m); got == first {
		t.Errorf("n stayed on #%d", got)
	}
	m.handleKey(runeKey("N"))
	if got := prSelected(t, m); got != first {
		t.Errorf("N went to #%d, want #%d", got, first)
	}
	m.handleKey(runeKey("/"))
	m.handleKey(tea.KeyMsg{Type: tea.KeyEscape})
	m.handleKey(runeKey("/"))
	prSearchType(m, "login")
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	if footer := prSearchFooter(m); strings.Contains(footer, "n/N") {
		t.Errorf("one match left, yet the footer hints n/N, which would do nothing:\n%s", footer)
	}
}

func TestSearchFooterTierAndNoClickableKeys(t *testing.T) {
	m := prSearching(t, "ab")
	footer := prSearchFooter(m)
	for _, want := range []string{"apply", "clear"} {
		if !strings.Contains(footer, want) {
			t.Errorf("the typing footer lacks %q:\n%s", want, footer)
		}
	}
	for _, gone := range []string{"search", "refresh", "quit", "back", "view", "help", "settings", "next/prev"} {
		if strings.Contains(footer, gone) {
			t.Errorf("the typing footer still offers %q:\n%s", gone, footer)
		}
	}
	if pairs := prTierPairs(m.prTiers()); !reflect.DeepEqual(pairs, [][2]string{{"enter", "apply"}, {"esc", "clear"}}) {
		t.Errorf("the typing tier is %v, want enter apply and esc clear only", pairs)
	}
	if len(m.prTiers()) != 1 {
		t.Errorf("the typing footer has %d tiers, want one", len(m.prTiers()))
	}
	frame := strings.Split(ansi.Strip(preparedView(m)), "\n")
	l := m.workspace.pr.list
	for _, label := range []string{"apply", "clear"} {
		x, y := -1, -1
		for row, line := range frame {
			if i := strings.Index(line, label); i >= 0 && strings.Contains(line, "esc") {
				x, y = ansi.StringWidth(line[:i]), row
			}
		}
		if x < 0 {
			t.Fatalf("the frame paints no %q pair:\n%s", label, strings.Join(frame, "\n"))
		}
		if hit, ok := m.layout.keyHits.At(x, y); ok {
			t.Errorf("the %q pair is clickable and presses %v while typing", label, hit.Key)
		}
		m = leftClick(m, x, y)
		if !l.Searching() || l.Query() != "ab" || !m.prActive() {
			t.Fatalf("a click on %q: searching %t, query %q, active %t; want the typing left alone", label, l.Searching(), l.Query(), m.prActive())
		}
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	preparedView(m)
	slash := -1
	for i, hit := range m.layout.keyHits {
		if hit.Key.String() == "/" {
			slash = i
		}
	}
	if slash < 0 {
		t.Fatalf("with the typing over the footer paints no clickable /: %+v", m.layout.keyHits)
	}
	hit := m.layout.keyHits[slash]
	m = leftClick(m, hit.X0, hit.Y)
	if !m.workspace.pr.list.Searching() || m.workspace.pr.list.Query() != "" {
		t.Errorf("a click on the / pair: searching %t, query %q; want a fresh search", m.workspace.pr.list.Searching(), m.workspace.pr.list.Query())
	}
}

func TestSearchPlacesTheIMECursorAtTheCaret(t *testing.T) {
	m := prModel(t)
	m.focus.imeCursor = &uiframe.CursorAnchor{}
	preparedView(m)
	if _, _, ok := m.focus.imeCursor.Get(); ok {
		t.Fatal("a cursor is placed with no search")
	}
	m.handleKey(runeKey("/"))
	prSearchType(m, "ab")
	frame := strings.Split(ansi.Strip(preparedView(m)), "\n")
	col, row, ok := m.focus.imeCursor.Get()
	if !ok {
		t.Fatal("typing a search places no cursor")
	}
	line := frame[row-1]
	at := strings.Index(line, "/ab")
	if at < 0 {
		t.Fatalf("row %d does not paint the query: %q", row, line)
	}
	if want := ansi.StringWidth(line[:at]) + len("/ab") + 1; col != want {
		t.Errorf("the cursor is at column %d, want %d, right after the query", col, want)
	}
	if strings.Contains(m.View(), uiframe.CursorMarker) {
		t.Error("the private marker reaches the terminal")
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	preparedView(m)
	if _, _, ok := m.focus.imeCursor.Get(); ok {
		t.Error("an applied query keeps the cursor")
	}
}

func TestSearchLineIsInTheListColumn(t *testing.T) {
	for _, width := range []int{40, 80, 120} {
		m := prSearching(t, "login")
		m.layout.width = width
		frame := ansi.Strip(preparedView(m))
		if !strings.Contains(frame, "/login") {
			t.Errorf("width %d: the frame paints no search line:\n%s", width, frame)
		}
		for _, line := range strings.Split(frame, "\n") {
			if w := ansi.StringWidth(line); w > width {
				t.Errorf("width %d: a line is %d wide", width, w)
			}
		}
	}
}

func TestSearchClickOnARowSelectsAndKeepsTyping(t *testing.T) {
	prPinClock(t)
	m := prSearching(t, "t")
	y := prRowY(t, m, "#103")
	m = leftClick(m, 4, y)
	l := m.workspace.pr.list
	if !l.Searching() || l.Query() != "t" || prSelected(t, m) != 103 {
		t.Fatalf("a click on #103: searching %t, query %q, selected #%d", l.Searching(), l.Query(), prSelected(t, m))
	}
}

func TestSearchTabLineClickSwitchesTheViewAndKeepsTheQuery(t *testing.T) {
	m := prSearching(t, "t")
	y0, _ := m.bodyYRange()
	row := strings.Split(ansi.Strip(preparedView(m)), "\n")[y0]
	i := strings.Index(row, "my PRs")
	if i < 0 {
		t.Fatalf("the tab line paints no my PRs: %q", row)
	}
	m = leftClick(m, ansi.StringWidth(row[:i]), y0)
	l := m.workspace.pr.list
	if l.View() != list.Own || l.Query() != "t" || !l.Searching() {
		t.Fatalf("a click on my PRs: view %v, query %q, searching %t", l.View(), l.Query(), l.Searching())
	}
}

func TestSearchFilterAppliesToTheRowsAndTheDetail(t *testing.T) {
	m := prSearching(t, "RATE")
	if got := prSelected(t, m); got != 102 {
		t.Fatalf("the filter selects #%d, want #102", got)
	}
	frame := ansi.Strip(preparedView(m))
	if strings.Contains(frame, "#101") || strings.Contains(frame, "#103") {
		t.Errorf("the filtered rows still paint the others:\n%s", frame)
	}
	m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	m.handleKey(runeKey("2"))
	if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "no PRs match /RATE") {
		t.Errorf("an empty view under a query says:\n%s", frame)
	}
}

func TestHintMatrixHoldsTheSearchStates(t *testing.T) {
	var typing, applied int
	for _, nc := range prHintMatrix() {
		l := prHintModel(t, nc.c).workspace.pr.list
		switch {
		case nc.c.typing && l.Searching() && l.Query() == "pr":
			typing++
		case nc.c.query && !l.Searching() && l.Query() == "pr":
			applied++
		case nc.c.typing || nc.c.query:
			t.Errorf("%s: searching %t, query %q", nc.name, l.Searching(), l.Query())
		}
	}
	if typing == 0 || applied == 0 {
		t.Errorf("the matrix holds %d typing and %d applied search states", typing, applied)
	}
}
