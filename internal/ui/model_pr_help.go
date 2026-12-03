package ui

import (
	"slices"
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	uiframe "github.com/YoanWai/agent-manager/internal/ui/frame"
	uihelp "github.com/YoanWai/agent-manager/internal/ui/help"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	uisurface "github.com/YoanWai/agent-manager/internal/ui/surface"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// prHelpSurface is the PR view's ? card: every key of the table, the ones
// the current row cannot use marked, as prr's help lists them.
type prHelpSurface struct {
	m      *Model
	scroll int
}

const prHelpNotNow = "(not now)"

func (m *Model) openPRHelp() { m.push(&prHelpSurface{m: m}) }

type prHelpCard struct {
	width, rows int
	lines       []string
	hints       [][2]string
}

func (s *prHelpSurface) card(h uisurface.Host) prHelpCard {
	cols, height := h.Size()
	width := uihelp.CardWidth(cols)
	inner := uiframe.CardInnerWidth(width)
	hints := s.hints()
	room := height - 5 - lipgloss.Height(uiframe.LegendInline(hints, inner, uiframe.LiveCap(s.m.prefs.glyphMode)))
	if s.m.errBar.text != "" {
		room -= 2
	}
	return prHelpCard{width: width, rows: max(room, 1), lines: s.m.prHelpLines(inner), hints: hints}
}

func (s *prHelpSurface) hints() [][2]string {
	mode := s.m.prefs.glyphMode
	return [][2]string{
		{presentation.NavigationLabel(mode, "↑↓/jk"), "scroll"}, {"pgup/pgdn", "page"}, {"g/G", "top/bottom"}, {"?/esc", "close"},
	}
}

func (s *prHelpSurface) Key(h uisurface.Host, msg tea.KeyMsg) (bool, tea.Cmd) {
	s.m.takeForeground()
	s.step(h, msg)
	return true, nil
}

func (s *prHelpSurface) step(h uisurface.Host, msg tea.KeyMsg) {
	card := s.card(h)
	limit := max(0, len(card.lines)-card.rows)
	page := max(card.rows-1, 1)
	name := keybind.Normalize(msg.String())
	switch name {
	case "up", "k":
		s.scroll--
	case "down", "j":
		s.scroll++
	case "pgup", "ctrl+u":
		s.scroll -= page
	case "pgdn", "ctrl+d":
		s.scroll += page
	case "g", "home":
		s.scroll = 0
	case "G", "end":
		s.scroll = limit
	case "esc", "?":
		h.Pop()
	default:
		if s.m.services.listKeys.Binding(keybind.Help).Has(name) {
			h.Pop()
		}
	}
	s.scroll = min(max(s.scroll, 0), limit)
}

func (s *prHelpSurface) Click(uisurface.Host, int) tea.Cmd { return nil }

func (s *prHelpSurface) Wheel(h uisurface.Host, arrow tea.KeyMsg) tea.Cmd {
	s.step(h, arrow)
	return nil
}

func (s *prHelpSurface) View(h uisurface.Host, _ string) string {
	card := s.card(h)
	styles := uihelp.CurrentStyles()
	body := presentation.Window(card.lines, card.rows, s.scroll, styles.Subtle, s.m.prefs.glyphMode)
	return h.CardSized(card.width, "? PR keys", strings.Join(body, "\n"), card.hints)
}

// Footer is empty: the card names its keys on its bottom edge.
func (s *prHelpSurface) Footer() [][2]string { return nil }

func (s *prHelpSurface) Owner() uisurface.Owner { return uisurface.Manager }

func (s *prHelpSurface) Dismissible() bool { return true }

func (s *prHelpSurface) Leave(uisurface.Host) {}

// prHelpLines lays the table out in prr's groups, each key beside its
// meaning, wrapped under the meaning's column.
func (m *Model) prHelpLines(width int) []string {
	specs := prSpecs()
	state := m.prRowState()
	styles := uihelp.CurrentStyles()
	column := 0
	specs = slices.DeleteFunc(slices.Clone(specs), func(s prKeySpec) bool { return s.Typing })
	for _, spec := range specs {
		column = max(column, ansi.StringWidth(list.OneLine(m.prHelpKey(spec))))
	}
	column = min(column+2, max(width/3, 4))
	groups := []struct {
		title string
		in    func(prKeySpec) bool
	}{
		{"Row keys", func(s prKeySpec) bool { return s.Row && !s.Write }},
		{"Write keys", func(s prKeySpec) bool { return s.Write }},
		{"Screen keys", func(s prKeySpec) bool { return !s.Row }},
	}
	var lines []string
	for i, group := range groups {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, presentation.Divider(group.title, width, styles.Section, styles.Rule, presentation.ChromeFor(m.prefs.glyphMode).SectionGlyph))
		for _, spec := range specs {
			if !group.in(spec) {
				continue
			}
			text := list.OneLine(spec.Help)
			keyStyle := styles.Key
			if !spec.works(state) {
				text += " " + prHelpNotNow
				keyStyle = styles.Subtle
			}
			key := presentation.PadRight(keyStyle.Render(ansi.Truncate(list.OneLine(m.prHelpKey(spec)), column-1, "…")), column)
			for j, piece := range strings.Split(ansi.Wrap(text, max(width-column, 1), ""), "\n") {
				if j > 0 {
					key = strings.Repeat(" ", column)
				}
				lines = append(lines, key+styles.Muted.Render(piece))
			}
		}
	}
	return lines
}
