package ui

import (
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	uiframe "github.com/YoanWai/agent-manager/internal/ui/frame"
	uihelp "github.com/YoanWai/agent-manager/internal/ui/help"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	uisurface "github.com/YoanWai/agent-manager/internal/ui/surface"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

const (
	prDeadPick     = "dead: space will revive it, then send"
	prDeadPickHint = "on enter, links by id only; space revives it later"
	prDeadLinked   = " (dead). It is revived the next time you press space; enter only shows its last screen."
	prReplaceLine  = "replace the existing link? y/n"
	prNoSessions   = "no sessions to link"
	prNoMatch      = "  no session matches"
)

type prLinkPick struct {
	id, name, label string
	dead            bool
}

// prLinkPicker is prr's link picker: the sessions that are not archived,
// filtered as the user types. It links the PR and session it captured on
// opening, and asks before it replaces a link the PR already has.
type prLinkPicker struct {
	m       *Model
	gen     uint64
	key     string
	number  int
	current string
	all     []prLinkPick
	filter  string
	cursor  int
	// first and drawn are the rows the last frame drew, which a click
	// counts from.
	first, drawn int
	replace      *prLinkPick
}

func prRunLink(m *Model, s prRowState) (tea.Cmd, bool) {
	pr := &m.workspace.pr
	emoji := m.prefs.glyphMode.Effective() == presentation.GlyphModeAdvanced
	linked := map[string][]string{}
	for key, id := range pr.links {
		if id != "" {
			linked[id] = append(linked[id], key)
		}
	}
	var picks []prLinkPick
	for _, sess := range m.workspace.sessions {
		if sess.Archived {
			continue
		}
		name := sess.Name
		if name == "" {
			name = sess.ID
		}
		state := link.StateOf(prLinkSessionOf(sess))
		label := name + "  " + list.SessionIcon(state, emoji) + " "
		if state == list.SessionDead {
			label += prDeadPick
		} else {
			label += list.SessionWord(state)
		}
		if keys := linked[sess.ID]; len(keys) > 0 {
			label += "; linked to " + link.ShortRefs(keys, s.Item.PR.Repo)
		}
		picks = append(picks, prLinkPick{id: sess.ID, name: name, label: label, dead: state == list.SessionDead})
	}
	if len(picks) == 0 {
		m.prSay(prNoSessions)
		return nil, true
	}
	key := list.RowKey(s.Item.PR)
	m.push(&prLinkPicker{m: m, gen: pr.gen, key: key, number: s.Item.PR.Number, current: pr.resolved[key].SessionID, all: picks})
	return nil, true
}

func (s *prLinkPicker) items() []prLinkPick {
	if s.filter == "" {
		return s.all
	}
	q := strings.ToLower(s.filter)
	var out []prLinkPick
	for _, p := range s.all {
		if strings.Contains(strings.ToLower(p.name), q) {
			out = append(out, p)
		}
	}
	return out
}

func (s *prLinkPicker) Key(h uisurface.Host, msg tea.KeyMsg) (bool, tea.Cmd) {
	s.m.takeForeground()
	name := keybind.Normalize(msg.String())
	if s.replace != nil {
		switch name {
		case "y":
			return true, s.link(h, *s.replace)
		case "n", "esc":
			s.replace = nil
		}
		return true, nil
	}
	n := len(s.items())
	switch {
	case name == "esc":
		h.Pop()
	case name == "enter":
		if n > 0 {
			return true, s.choose(h, s.items()[s.cursor])
		}
	case name == "down" || name == "ctrl+n":
		s.cursor = min(s.cursor+1, max(n-1, 0))
	case name == "up" || name == "ctrl+p":
		s.cursor = max(s.cursor-1, 0)
	case msg.Type == tea.KeyBackspace:
		if r := []rune(s.filter); len(r) > 0 {
			s.filter = string(r[:len(r)-1])
		}
		s.cursor = 0
	case msg.Type == tea.KeySpace:
		s.filter += " "
		s.cursor = 0
	case msg.Type == tea.KeyRunes:
		s.filter += list.OneLine(string(msg.Runes))
		s.cursor = 0
	}
	return true, nil
}

// choose links at once, refuses the session already linked and asks
// before it replaces another, as prr does.
func (s *prLinkPicker) choose(h uisurface.Host, p prLinkPick) tea.Cmd {
	switch {
	case s.current == p.id:
		h.Pop()
		s.m.prSay("already linked to " + p.name)
		return nil
	case s.current != "":
		s.replace = &p
		return nil
	}
	return s.link(h, p)
}

// link writes the PR and session the picker captured, never the cursor's,
// and only for the visit that opened it.
func (s *prLinkPicker) link(h uisurface.Host, p prLinkPick) tea.Cmd {
	h.Pop()
	pr := &s.m.workspace.pr
	if s.gen != pr.gen || !pr.on {
		return nil
	}
	text := "linked to " + p.name
	if p.dead {
		text += prDeadLinked
	}
	key, id := s.key, p.id
	return s.m.prMarkCmd(text, text, false, func(st prLinkStore) error { return st.SetLink(key, id) })
}

// Click selects the row it lands on, and links on a click on the row
// already selected.
func (s *prLinkPicker) Click(h uisurface.Host, line int) tea.Cmd {
	items := s.items()
	i := s.first + line - 1
	if s.replace != nil || line < 1 || line > s.drawn || i >= len(items) {
		return nil
	}
	if i != s.cursor {
		s.cursor = i
		return nil
	}
	return s.choose(h, items[i])
}

func (s *prLinkPicker) Wheel(h uisurface.Host, arrow tea.KeyMsg) tea.Cmd {
	if s.replace == nil {
		s.Key(h, arrow)
	}
	return nil
}

func (s *prLinkPicker) hints() [][2]string {
	if s.replace != nil {
		return [][2]string{{"y", "replace"}, {"n/esc", "cancel"}}
	}
	return [][2]string{{"type", "to filter"}, {"up/down", "move"}, {"enter", "link"}, {"esc", "cancel"}}
}

func (s *prLinkPicker) View(h uisurface.Host, _ string) string {
	cols, height := h.Size()
	width := uiframe.CardWidthFor(cols)
	inner := uiframe.CardInnerWidth(width)
	hints := s.hints()
	room := height - 5 - lipgloss.Height(uiframe.LegendInline(hints, inner, uiframe.LiveCap(s.m.prefs.glyphMode)))
	if s.m.errBar.text != "" {
		room -= 2
	}
	var lines []string
	if s.replace != nil {
		lines = []string{"link to " + s.replace.name, "", prReplaceLine}
	} else {
		lines = s.lines(max(room, 3))
	}
	styles := uihelp.CurrentStyles()
	for i, line := range lines {
		lines[i] = styles.Muted.Render(ansi.Truncate(list.OneLine(line), inner, "…"))
	}
	title := "link #" + strconv.Itoa(s.number) + " to a session"
	return h.CardSized(width, title, strings.Join(lines, "\n"), hints)
}

// lines is prr's picker body: the filter, the rows around the cursor, and
// under them the dead row's hint.
func (s *prLinkPicker) lines(room int) []string {
	out := []string{"filter: " + s.filter}
	items := s.items()
	s.cursor = min(s.cursor, max(len(items)-1, 0))
	if len(items) == 0 {
		s.first, s.drawn = 0, 0
		return append(out, prNoMatch)
	}
	var hint []string
	if items[s.cursor].dead {
		hint = []string{"", prDeadPickHint}
	}
	rows := max(1, room-len(out)-len(hint))
	s.first = min(s.first, s.cursor)
	if s.cursor >= s.first+rows {
		s.first = s.cursor - rows + 1
	}
	s.drawn = min(rows, len(items)-s.first)
	for i := s.first; i < s.first+s.drawn; i++ {
		mark := "  "
		if i == s.cursor {
			mark = "> "
		}
		out = append(out, mark+items[i].label)
	}
	return append(out, hint...)
}

// Footer is empty: the card names its keys on its bottom edge.
func (s *prLinkPicker) Footer() [][2]string { return nil }

func (s *prLinkPicker) Owner() uisurface.Owner { return uisurface.Manager }

// Dismissible keeps a typed filter through a stray click.
func (s *prLinkPicker) Dismissible() bool { return s.filter == "" }

func (s *prLinkPicker) Leave(uisurface.Host) {}
