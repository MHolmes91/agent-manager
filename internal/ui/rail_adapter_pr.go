package ui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"
	uitheme "github.com/YoanWai/agent-manager/internal/ui/theme"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// prRailFrame pre-paints each line in its own tone, as the rail does, so a
// selected row keeps its fill under the column's panel.
func (m *Model) prRailFrame(width, height int) uirail.Frame {
	m.prSyncSessions()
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

func (m *Model) prTiers() []legendSection { return m.prTiersFor(prSpecs(), m.prRowState()) }

// prEscKey names esc's pair: esc alone clears an applied search, and with
// none it shares the pair with the PR view key.
func prEscKey(m *Model, s prRowState) string {
	if s.Query != "" {
		return "esc"
	}
	return m.prBackKey()
}

func (m *Model) prBackKey() string {
	if glyph := m.listGlyph(keybind.PRView); glyph != "" {
		return "esc/" + glyph
	}
	return "esc"
}

// prViewToggle names the toggle beside navigate, where a narrow footer
// still paints it.
func (m *Model) prViewToggle(s legendSection) legendSection {
	glyph := m.listGlyph(keybind.PRView)
	if glyph == "" {
		return s
	}
	at := slices.IndexFunc(s.Pairs, func(pair [2]string) bool { return pair[1] == "navigate" }) + 1
	s.Pairs = slices.Insert(slices.Clone(s.Pairs), at, [2]string{glyph, m.prViewLabel()})
	s.ActionPairs = slices.Insert(slices.Clone(s.ActionPairs), at, true)
	return s
}

// prViewLabel is PR #n when the selected agent has a listed PR, the one P
// puts the cursor on, and PRs otherwise.
func (m *Model) prViewLabel() string {
	if sess, ok := m.selected(); ok {
		if _, number, ok := m.prFollowPick(sess.ID, sess.ParentID); ok {
			return "PR #" + list.OneLine(strconv.Itoa(number))
		}
	}
	return "PRs"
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
	sess, ok := m.prSessionFor(pr)
	switch {
	case ok:
		add(label, list.OneLine(sess.Name)+" ("+list.OneLine(sess.Status)+")", value)
	case m.prLinkedArchived(pr):
		add(label, prArchivedText(m.workspace.pr.resolved[list.RowKey(pr)], pr, prCloneOf(m.workspace.pr.cfg, pr.Repo) != ""), uitheme.MutedStyle())
	default:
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
