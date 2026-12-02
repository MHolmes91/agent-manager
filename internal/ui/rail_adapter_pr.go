package ui

import (
	"slices"
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	uinotices "github.com/YoanWai/agent-manager/internal/ui/notices"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	uitheme "github.com/YoanWai/agent-manager/internal/ui/theme"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// prRailFrame pre-paints each line in its own tone, as the rail does, so a
// selected row keeps its fill under the column's panel.
func (m *Model) prRailFrame(width, height int) uirail.Frame {
	l := m.workspace.pr.list
	l.SetOptions(m.prOptions())
	l.SetPalette(m.prPalette())
	rows := l.Lines(width, height)
	lines := make([]uirail.Line, len(rows))
	for i, row := range rows {
		tone := row.Tone
		if tone == "" {
			tone = uitheme.PanelHex()
		}
		lines[i] = uirail.Line{Text: uitheme.Paint(row.Text, width, tone), Tone: tone, Rule: row.Rule}
	}
	return uirail.Frame{Lines: lines, Width: width}
}

func (m *Model) prTiers() []legendSection {
	var alerts [][2]string
	var read [2]string
	switch glyph, label := m.messagesAlert(); {
	case glyph == "":
	case label == messagesReadLabel:
		read = [2]string{glyph, label}
	default:
		alerts = [][2]string{{glyph, label}}
	}
	return m.prTiersWith(alerts, read)
}

func (m *Model) prTiersWith(alerts [][2]string, read [2]string) []legendSection {
	view := [][2]string{
		read, {m.prBackKey(), "back"}, {"tab", "views"},
		{strings.TrimSpace(m.listGlyph(keybind.Up) + " " + m.listGlyph(keybind.Down)), "navigate"},
		{m.listGlyph(keybind.Help), "keys"}, {m.listGlyph(keybind.Settings), "settings"}, {m.listGlyph(keybind.Quit), "quit"},
	}
	actions := []bool{true, true, true, false, true, true, true}
	if !m.prefs.fullLayout {
		view = append(view, [2]string{m.listGlyph(keybind.Resize), "resize"})
		actions = append(actions, true)
	}
	return []legendSection{
		prTier(legendSection{Title: "PR"}, [][2]string{
			{m.listGlyph(keybind.Open), "open"}, {m.listGlyph(keybind.Review), "review"}, {"r", "refresh"}, {"h", "quiet"},
		}, []bool{true, true, true, true}),
		prTier(legendSection{Title: "View", Quiet: true, Alerts: alerts}, view, actions),
	}
}

// prTier drops the pairs whose action has no key, as the rail's tiers do.
func prTier(s legendSection, pairs [][2]string, actions []bool) legendSection {
	for i, pair := range pairs {
		if pair[0] != "" {
			s.Pairs = append(s.Pairs, pair)
			s.ActionPairs = append(s.ActionPairs, actions[i])
		}
	}
	return s
}

func (m *Model) prBackKey() string {
	if glyph := m.listGlyph(keybind.PRView); glyph != "" {
		return "esc/" + glyph
	}
	return "esc"
}

// prLegendRefs joins the footer's height reference, so toggling the view
// never changes the footer's rows and with them every session's pane.
func (m *Model) prLegendRefs() [][]legendSection {
	refs := [][]legendSection{m.prTiersWith(nil, [2]string{})}
	if glyph := m.listGlyph(keybind.Messages); glyph != "" {
		refs = append(refs,
			m.prTiersWith([][2]string{{glyph, uinotices.FeedPendingText}}, [2]string{}),
			m.prTiersWith(nil, [2]string{glyph, messagesReadLabel}))
	}
	return refs
}

// prViewToggle names the toggle beside navigate, where a narrow footer
// still paints it.
func (m *Model) prViewToggle(s legendSection) legendSection {
	glyph := m.listGlyph(keybind.PRView)
	if glyph == "" {
		return s
	}
	at := slices.IndexFunc(s.Pairs, func(pair [2]string) bool { return pair[1] == "navigate" }) + 1
	s.Pairs = slices.Insert(slices.Clone(s.Pairs), at, [2]string{glyph, "PRs"})
	s.ActionPairs = slices.Insert(slices.Clone(s.ActionPairs), at, true)
	return s
}

func (m *Model) prContentLines(width, height int) ([]contentLine, bool) {
	if !m.prActive() {
		return nil, false
	}
	gutter := strings.Repeat(" ", contentGutter)
	inner := max(width-2*contentGutter, 0)
	item, _, ok := m.workspace.pr.list.Selected()
	texts := []string{uitheme.MutedStyle().Render("Select a pull request to inspect it.")}
	if ok {
		pr := item.PR
		texts = []string{
			lipgloss.NewStyle().Foreground(uitheme.ColorBright()).Bold(true).Render(list.OneLine(pr.Title)),
			uitheme.SubtleStyle().Render(list.OneLine(pr.URL)),
			uitheme.MutedStyle().Render("by ") + uitheme.ValueStyle().Render(list.OneLine(pr.Author.Login)),
			uitheme.LabelStyle().Render(list.StateName(item.State)),
		}
	}
	lines := make([]contentLine, 0, min(len(texts), max(height, 0)))
	for _, text := range texts[:min(len(texts), max(height, 0))] {
		lines = append(lines, contentLine{Text: gutter + ansi.Truncate(text, inner, "…")})
	}
	return lines, true
}
