package ui

import (
	"time"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	uitheme "github.com/YoanWai/agent-manager/internal/ui/theme"
	tea "github.com/charmbracelet/bubbletea"
)

// prState is the PR view. The real rail is never touched while it is on:
// the root paints the list in its column and routes its input here.
type prState struct {
	on         bool
	list       *list.List
	savedFrame uirail.Frame
}

var prNow = time.Now

// prActive is false while a session is focused, so a notification click
// that focuses one under the PR view paints the real rail again.
func (m *Model) prActive() bool {
	return m.workspace.pr.on && m.base == baseList && !m.focused()
}

func (m *Model) prCanEnter() bool {
	return m.base == baseList && len(m.surfaces) == 0 && !m.rail.Busy() &&
		!m.effects.Quitting && !m.startup.Booting && m.layout.width > 0
}

func (m *Model) prEnter() {
	if m.workspace.pr.list == nil {
		m.workspace.pr.list = list.New(m.prOptions(), m.prPalette())
	}
	m.workspace.pr.on = true
	m.workspace.pr.savedFrame = m.layout.displayedRail
	m.mouse.pressed = clickTarget{}
	m.takeForeground()
}

func (m *Model) prLeave() {
	m.workspace.pr.on = false
	m.layout.displayedRail = m.workspace.pr.savedFrame
	m.workspace.pr.savedFrame = uirail.Frame{}
	m.mouse.pressed = clickTarget{}
	m.takeForeground()
}

// prKey sits before the real rail: it enters the view, and inside it takes
// every key, so none reaches a rail action on the hidden selection.
func (m *Model) prKey(msg tea.KeyMsg) (tea.Cmd, bool) {
	name := keybind.Normalize(msg.String())
	action, _ := m.services.listKeys.ActionFor(name)
	if !m.prActive() {
		if action == keybind.PRView && m.prCanEnter() {
			m.prEnter()
			return nil, true
		}
		return nil, false
	}
	m.takeForeground()
	l := m.workspace.pr.list
	switch {
	case name == "esc" || action == keybind.PRView:
		m.prLeave()
	case action == keybind.Help:
		m.openHelp()
	case action == keybind.Settings:
		return m.openSettings(), true
	case action == keybind.Messages:
		m.openNotices("")
	case action == keybind.Quit:
		_, cmd := m.requestQuit()
		return cmd, true
	case action == keybind.Resize:
		_, cmd := m.enterResizeMode()
		return cmd, true
	case action == keybind.Up:
		l.Key("up")
	case action == keybind.Down:
		l.Key("down")
	case action == keybind.Open || action == keybind.Attach:
		l.Key("enter")
	case action == keybind.Review:
		l.Key("ctrl+r")
	default:
		l.Key(name)
	}
	return nil, true
}

// prMouse leaves the divider to the code that drags it and takes every
// other event, so a press beside the list never focuses the hidden
// selection and the wheel never moves the real rail.
func (m *Model) prMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd, bool) {
	if !m.prActive() || m.pressOnDivider(msg) {
		return nil, nil, false
	}
	split := m.layout.split
	l := m.workspace.pr.list
	if tea.MouseEvent(msg).IsWheel() {
		if !split.ResizeMode && !split.Dragging && !m.swallowsFlick(prNow()) {
			l.Wheel(presentation.WheelStep(msg))
		}
		return m, nil, true
	}
	if split.Dragging && msg.Action != tea.MouseActionPress {
		return nil, nil, false
	}
	if split.ResizeMode {
		return m, nil, true
	}
	if split.Dragging {
		m.exitResizeMode(split.Moved)
	}
	y0, y1 := m.bodyYRange()
	inList := msg.Y >= y0 && msg.Y < y1 && (m.prefs.fullLayout || msg.X < m.dividerX())
	if isLeftPress(msg) && inList {
		l.Click(msg.X-1, msg.Y-y0, prNow())
	}
	return m, nil, true
}

func (m *Model) prOptions() list.Options {
	return list.Options{Emoji: m.prefs.glyphMode.Effective() == presentation.GlyphModeAdvanced}
}

func (m *Model) prPalette() list.Palette {
	t := uitheme.Current()
	return list.Palette{
		Selected: t.Surface,
		Bright:   t.Bright, Text: t.Text, Dim: t.Dim, Subtle: t.Subtle, Accent: t.Accent, Accent2: t.Accent2,
		Working: t.Working, Waiting: t.Waiting, Finished: t.Finished, Errored: t.Errored, Idle: t.Idle,
	}
}
