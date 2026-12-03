package ui

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

func prHelpOf(t *testing.T, m *Model) *prHelpSurface {
	t.Helper()
	s, ok := surfaceOf[*prHelpSurface](m)
	if !ok {
		t.Fatal("the PR help is not open")
	}
	return s
}

func TestPRQuestionMarkOpensThePRHelp(t *testing.T) {
	m := prModel(t)
	m.handleKey(runeKey("?"))
	prHelpOf(t, m)
	if m.helpOpen() {
		t.Fatal("? in the PR view opened the global key map too")
	}
	if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "PR keys") {
		t.Fatalf("the card is not painted:\n%s", frame)
	}
}

func TestHelpSurfaceListsEveryKeySpec(t *testing.T) {
	m := prHintModel(t, prHintCase{session: ""})
	help := ansi.Strip(strings.Join(m.prHelpLines(400), "\n"))
	for _, title := range []string{"Row keys", "Write keys", "Screen keys"} {
		if !strings.Contains(help, title) {
			t.Errorf("the help has no %s group", title)
		}
	}
	state := m.prRowState()
	for _, spec := range prKeySpecs() {
		if spec.Typing {
			continue
		}
		key := m.prHelpKey(spec)
		line := ""
		for _, l := range strings.Split(help, "\n") {
			if strings.HasPrefix(strings.TrimSpace(l), key+" ") && strings.Contains(l, spec.Help) {
				line = l
			}
		}
		if line == "" {
			t.Errorf("the help does not list %q with %q:\n%s", key, spec.Help, help)
			continue
		}
		if marked := strings.Contains(line, prHelpNotNow); marked == spec.works(state) {
			t.Errorf("%q: marked not now %t, works %t", key, marked, spec.works(state))
		}
	}
	if strings.Contains(help, "e edits") {
		t.Error("the help names an e key the card does not have")
	}
	for _, want := range []string{"approve this PR (y confirms)", "↵ A →", "tab 1 2", "ctrl+r", "clear an applied search", "request changes on this PR with the configured message (y posts)"} {
		if !strings.Contains(help, want) {
			t.Errorf("the help lost %q", want)
		}
	}
}

func TestHelpSurfaceScrollsAndClosesWithKeyAndMouse(t *testing.T) {
	m := prModel(t)
	m.layout.height = 16
	m.handleKey(runeKey("?"))
	s := prHelpOf(t, m)
	preparedView(m)
	steps := []struct {
		msg  tea.KeyMsg
		want func(scroll int) bool
	}{
		{runeKey("j"), func(n int) bool { return n == 1 }},
		{key("down"), func(n int) bool { return n == 2 }},
		{runeKey("k"), func(n int) bool { return n == 1 }},
		{key("up"), func(n int) bool { return n == 0 }},
		{key("pgdown"), func(n int) bool { return n > 1 }},
		{key("pgup"), func(n int) bool { return n == 0 }},
		{tea.KeyMsg{Type: tea.KeyCtrlD}, func(n int) bool { return n > 1 }},
		{tea.KeyMsg{Type: tea.KeyCtrlU}, func(n int) bool { return n == 0 }},
		{runeKey("G"), func(n int) bool { return n > 1 }},
		{runeKey("g"), func(n int) bool { return n == 0 }},
	}
	for _, step := range steps {
		m.handleKey(step.msg)
		if !step.want(s.scroll) {
			t.Fatalf("%s left the scroll at %d", step.msg, s.scroll)
		}
	}
	m.handleKey(runeKey("G"))
	bottom := s.scroll
	m.handleKey(runeKey("j"))
	if s.scroll != bottom {
		t.Fatalf("j past the end scrolled to %d, the end is %d", s.scroll, bottom)
	}
	m.handleKey(runeKey("g"))
	m = wheelOnCard(m, tea.MouseButtonWheelDown)
	if s.scroll == 0 {
		t.Fatal("the wheel did not scroll the card")
	}
	m = wheelOnCard(m, tea.MouseButtonWheelUp)
	if s.scroll != 0 {
		t.Fatalf("the wheel up left the scroll at %d", s.scroll)
	}
	if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "more below") {
		t.Fatalf("a long help shows no more marker:\n%s", frame)
	}
	m.handleKey(runeKey("?"))
	if _, ok := surfaceOf[*prHelpSurface](m); ok || !m.prActive() {
		t.Fatal("? did not close the help back to the PR view")
	}
	m.handleKey(runeKey("?"))
	m.handleKey(key("esc"))
	if _, ok := surfaceOf[*prHelpSurface](m); ok || !m.prActive() {
		t.Fatal("esc did not close the help back to the PR view")
	}
	m.handleKey(runeKey("?"))
	before := m.workspace.pr.list.View()
	m.handleKey(key("tab"))
	if m.workspace.pr.list.View() != before {
		t.Fatal("a key under the help reached the PR list")
	}
	if m = leftClick(m, 0, 0); !m.prActive() || len(m.surfaces) != 0 {
		t.Fatal("a click on the backdrop did not close the help")
	}
}

func TestHelpFootKeysAreClickable(t *testing.T) {
	m := prModel(t)
	m.layout.height = 16
	m.handleKey(runeKey("?"))
	s := prHelpOf(t, m)
	m.handleKey(runeKey("G"))
	if s.scroll == 0 {
		t.Fatal("test setup: the help does not scroll")
	}
	m = clickLabel(t, m, "top/bottom")
	if s.scroll != 0 {
		t.Fatalf("clicking top/bottom left the scroll at %d", s.scroll)
	}
	m = clickLabel(t, m, "close")
	if _, ok := surfaceOf[*prHelpSurface](m); ok || !m.prActive() {
		t.Fatal("clicking close did not close the help")
	}
}

func TestHelpMarksKeysTheRowCannotUse(t *testing.T) {
	m := prHintModel(t, prHintCase{empty: true})
	help := ansi.Strip(strings.Join(m.prHelpLines(400), "\n"))
	for _, l := range strings.Split(help, "\n") {
		if strings.Contains(l, "focus the session") && !strings.Contains(l, prHelpNotNow) {
			t.Errorf("enter is not marked on an empty view: %q", l)
		}
		if (strings.Contains(l, "refresh now") || strings.Contains(l, "messages")) && strings.Contains(l, prHelpNotNow) {
			t.Errorf("r is marked although it works: %q", l)
		}
	}
	m.workspace.pr.list.SetData(list.Data{})
	if lines := m.prHelpLines(10); len(lines) == 0 {
		t.Fatal("a narrow help has no lines")
	}
}
