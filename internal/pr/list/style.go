package list

import "github.com/charmbracelet/lipgloss"

// Palette holds hex colours. The list paints foregrounds only: the root fills the selected row
// with Selected, which Lines hands back in Line.Tone.
type Palette struct {
	Selected                                   string
	Bright, Text, Dim, Subtle, Accent, Accent2 string
	Working, Waiting, Errored, Idle            string
}

const marker = "▌"

type styles struct {
	marker, tabOn, tabOff, header lipgloss.Style
	name, meta, nameSel, metaSel  lipgloss.Style
	errored, waiting, dim         lipgloss.Style
	working, idle, subtle, accent lipgloss.Style
}

func fg(hex string) lipgloss.Style { return lipgloss.NewStyle().Foreground(lipgloss.Color(hex)) }

func newStyles(p Palette) styles {
	return styles{
		marker:  fg(p.Accent),
		tabOn:   fg(p.Accent).Bold(true),
		tabOff:  fg(p.Subtle),
		header:  fg(p.Accent2).Bold(true),
		name:    fg(p.Text),
		meta:    fg(p.Subtle),
		nameSel: fg(p.Bright).Bold(true),
		metaSel: fg(p.Dim),
		errored: fg(p.Errored),
		waiting: fg(p.Waiting),
		dim:     fg(p.Dim),
		working: fg(p.Working),
		idle:    fg(p.Idle),
		subtle:  fg(p.Subtle),
		accent:  fg(p.Accent),
	}
}

func paint(st lipgloss.Style, s string) string {
	if s == "" {
		return ""
	}
	return st.Render(s)
}

func (s styles) session(state SessionState) lipgloss.Style {
	switch state {
	case SessionLive, SessionWorking:
		return s.working
	case SessionWaiting:
		return s.waiting
	case SessionIdle:
		return s.idle
	case SessionDead:
		return s.errored
	}
	return s.subtle
}
