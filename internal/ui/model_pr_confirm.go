package ui

import (
	"slices"
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	uiframe "github.com/YoanWai/agent-manager/internal/ui/frame"
	uihelp "github.com/YoanWai/agent-manager/internal/ui/help"
	uisurface "github.com/YoanWai/agent-manager/internal/ui/surface"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

type prConfirmKind int

const (
	// ConfirmEnter is a prompt: enter runs it.
	ConfirmEnter prConfirmKind = iota
	// ConfirmY is a write: y runs it, and enter does nothing.
	ConfirmY
)

const (
	prConfirmPrefix  = "confirm: "
	prConfirmIndent  = "    "
	prConfirmPreview = 3
	prCancelled      = "cancelled"
)

// prConfirmKey is a key a card adds to its footer. Run may rewrite the card
// it is given, which the surface then draws.
type prConfirmKey struct {
	Key, Label string
	Run        func(c *prConfirm) tea.Cmd
}

// prConfirm is what a card asks and does. Run and Cancel capture everything
// they act on when the card opens, never the cursor.
type prConfirm struct {
	Kind    prConfirmKind
	Text    string
	Preview []string
	Keys    []prConfirmKey
	Run     func() tea.Cmd
	Cancel  func()
}

// prConfirmSurface is prr's confirm line as a card over the PR list: the
// question, the first lines of the prompt, and the keys on its edge.
type prConfirmSurface struct {
	m *Model
	c prConfirm
}

func (m *Model) prOpenConfirm(c prConfirm) tea.Cmd {
	m.push(&prConfirmSurface{m: m, c: c})
	return nil
}

func (s *prConfirmSurface) Key(h uisurface.Host, msg tea.KeyMsg) (bool, tea.Cmd) {
	s.m.takeForeground()
	name := keybind.Normalize(msg.String())
	run, cancel := "enter", []string{"esc"}
	if s.c.Kind == ConfirmY {
		run, cancel = "y", []string{"n", "esc"}
	}
	switch {
	case name == run:
		h.Pop()
		if s.c.Run == nil {
			return true, nil
		}
		return true, s.c.Run()
	case slices.Contains(cancel, name):
		h.Pop()
		s.m.prSay(prCancelled)
		if s.c.Cancel != nil {
			s.c.Cancel()
		}
		return true, nil
	}
	for _, key := range s.c.Keys {
		if key.Key == name && key.Run != nil {
			return true, key.Run(&s.c)
		}
	}
	return true, nil
}

func (s *prConfirmSurface) hints() [][2]string {
	var out [][2]string
	if s.c.Kind == ConfirmY {
		out = [][2]string{{"y", "confirm"}, {"n/esc", "cancel"}}
	} else {
		out = [][2]string{{"enter", "send"}, {"esc", "cancel"}}
	}
	for _, key := range s.c.Keys {
		out = append(out, [2]string{key.Key, key.Label})
	}
	return out
}

// lines is prr's confirmLines: the question wrapped to the card, then up to
// three non-blank lines of the prompt, then an ellipsis when there are more.
func (s *prConfirmSurface) lines(width int) []string {
	out := strings.Split(ansi.Wrap(prConfirmPrefix+list.OneLine(s.c.Text), max(width, 1), ""), "\n")
	n := 0
	for _, line := range s.c.Preview {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if n == prConfirmPreview {
			out = append(out, prConfirmIndent+"…")
			break
		}
		out = append(out, ansi.Truncate(prConfirmIndent+list.OneLine(line), max(width, 1), "…"))
		n++
	}
	return out
}

func (s *prConfirmSurface) View(h uisurface.Host, _ string) string {
	cols, _ := h.Size()
	width := uiframe.CardWidthFor(cols)
	styles := uihelp.CurrentStyles()
	lines := s.lines(uiframe.CardInnerWidth(width))
	for i, line := range lines {
		lines[i] = styles.Muted.Render(line)
	}
	return h.CardSized(width, "confirm", strings.Join(lines, "\n"), s.hints())
}

func (s *prConfirmSurface) Click(uisurface.Host, int) tea.Cmd { return nil }

func (s *prConfirmSurface) Wheel(uisurface.Host, tea.KeyMsg) tea.Cmd { return nil }

// Footer is empty: the card names its keys on its bottom edge.
func (s *prConfirmSurface) Footer() [][2]string { return nil }

func (s *prConfirmSurface) Owner() uisurface.Owner { return uisurface.Manager }

func (s *prConfirmSurface) Dismissible() bool { return true }

func (s *prConfirmSurface) Leave(uisurface.Host) {}
