package ui

import (
	"slices"

	tea "github.com/charmbracelet/bubbletea"
)

const prSearchTitle = "Search"

// prTypingSpecs are the keys of a search being typed, the only keys the
// footer offers then. They are gestures: the painted pairs press nothing,
// as the rail's search keeps the mouse off its own footer, since a click
// that fired enter or esc would end the typing under the pointer.
func prTypingSpecs() []prKeySpec {
	typing := func(prRowState) bool { return true }
	return []prKeySpec{
		{Key: "enter", Label: "apply", Typing: true, Gesture: true, Also: []string{"enter"}, Show: typing, Run: prRunTyping,
			Help: "apply the search and keep the filter"},
		{Key: "esc", Label: "clear", Typing: true, Gesture: true, Also: []string{"esc"}, Show: typing, Run: prRunTyping,
			Help: "clear the search"},
	}
}

func prRunTyping(m *Model, s prRowState) (tea.Cmd, bool) {
	m.workspace.pr.list.Key(s.Key)
	return nil, true
}

// prRunBack leaves the view, but esc first clears a search that is applied,
// as in prr.
func prRunBack(m *Model, s prRowState) (tea.Cmd, bool) {
	if s.Key == "esc" && s.Query != "" {
		m.workspace.pr.list.Key("esc")
		return nil, true
	}
	m.prLeave()
	return nil, true
}

// prTypingTier is the footer reference of a search being typed.
func (m *Model) prTypingTier(specs []prKeySpec) legendSection {
	tier := m.prUnionTier(specs, []prRowState{{Searching: true, Rows: 2}}, 1)
	tier.Title, tier.Quiet = prSearchTitle, false
	return tier
}

// prTyping takes every key while a search is typed: its own keys run from
// the table, a paste joins the query, and the rest is text or ignored. The
// root swallows nothing else, so P, q, ? and r are letters here.
func (m *Model) prTyping(msg tea.KeyMsg, name string) tea.Cmd {
	l := m.workspace.pr.list
	if msg.Paste {
		l.Paste(string(msg.Runes))
		return nil
	}
	s := m.prRowState()
	s.Key = name
	for _, spec := range prSpecs() {
		if spec.Typing && slices.Contains(spec.Also, name) && spec.works(s) {
			cmd, _ := spec.Run(m, s)
			return cmd
		}
	}
	l.Key(name)
	return nil
}
