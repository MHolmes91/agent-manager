package ui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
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
		lines[i] = uirail.Line{Text: uitheme.Paint(row.Text, width, tone), Tone: tone}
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
	l := m.workspace.pr.list
	texts := prWrap("", "Select a pull request to inspect it.", uitheme.MutedStyle(), inner)
	if item, _, ok := l.Selected(); ok {
		texts = m.prDetail(item, inner)
	}
	if status := list.OneLine(l.Status()); status != "" {
		texts = append(append(texts, ""), prWrap("", status, uitheme.MutedStyle(), inner)...)
	}
	lines := make([]contentLine, 0, min(len(texts), max(height, 0)))
	for _, text := range texts[:min(len(texts), max(height, 0))] {
		lines = append(lines, contentLine{Text: gutter + ansi.Truncate(text, inner, "…")})
	}
	return lines, true
}

const prLabelWidth = 11

func (m *Model) prDetail(item classify.Item, inner int) []string {
	pr := item.PR
	value := uitheme.ValueStyle()
	var out []string
	add := func(label, text string, style lipgloss.Style) {
		out = append(out, prWrap(label, text, style, inner)...)
	}
	field := func(label, text string) {
		if text != "" {
			add(fmt.Sprintf("%-*s", prLabelWidth, label), text, value)
		}
	}
	add("", list.OneLine(pr.Title), lipgloss.NewStyle().Foreground(uitheme.ColorBright()).Bold(true))
	add("", list.OneLine(pr.URL), uitheme.SubtleStyle())
	add("by ", list.OneLine(pr.Author.Login), value)
	add("", list.StateName(item.State), uitheme.LabelStyle())
	out = append(out, "")
	field("head", ansi.Truncate(list.OneLine(pr.HeadOID), 7, ""))
	field("checks", prWord(pr.ChecksState))
	field("review", prWord(pr.ReviewDecision))
	var requests []string
	for _, r := range pr.Requests {
		name := r.User
		if name == "" {
			name = r.TeamSlug
		}
		if name = list.OneLine(name); name != "" {
			requests = append(requests, name)
		}
	}
	field("requested", strings.Join(requests, ", "))
	label := fmt.Sprintf("%-*s", prLabelWidth, "session")
	if sess, ok := m.prSessionFor(pr); ok {
		add(label, list.OneLine(sess.Name)+" ("+list.OneLine(sess.Status)+")", value)
	} else {
		add(label, "none checked out", uitheme.MutedStyle())
	}
	return out
}

func prWord(s string) string { return strings.ToLower(strings.ReplaceAll(list.OneLine(s), "_", " ")) }

// prWrap wraps the plain text before styling it, so every line opens its own
// style instead of inheriting one that a line above it left open.
func prWrap(label, text string, style lipgloss.Style, inner int) []string {
	indent := ansi.StringWidth(label)
	pieces := strings.Split(ansi.Wrap(text, max(inner-indent, 1), ""), "\n")
	out := make([]string, len(pieces))
	for i, piece := range pieces {
		prefix := label
		if i > 0 {
			prefix = strings.Repeat(" ", indent)
		}
		if prefix != "" {
			prefix = uitheme.MutedStyle().Render(prefix)
		}
		out[i] = prefix + style.Render(piece)
	}
	return out
}
