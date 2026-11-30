package ui

import (
	"regexp"
	"testing"

	uifocus "github.com/YoanWai/agent-manager/internal/ui/focus"
	uicapture "github.com/YoanWai/agent-manager/internal/ui/preview/capture"
	tea "github.com/charmbracelet/bubbletea"
)

// stillFocusedModel is a focused session with a pane on screen and a caret
// in it.
func stillFocusedModel(t *testing.T) *Model {
	t.Helper()
	m := focusedModel(t)
	m.layout.width, m.layout.height = 160, 44
	m.workspace.preview = "› draft\n\n  gpt medium · ~/work\n"
	sess, _ := m.selected()
	updateFocusPane(m, sess.ID, func(*uifocus.PaneUpdate) {})
	setFocusCursor(m, paneCursor{x: 7, y: 0, ok: true, positionOK: true})
	return m
}

// ages are the labels that turn over with the clock, which two renders a
// moment apart may disagree on for reasons no message caused.
var ages = regexp.MustCompile(`\d+[smhd] ago`)

func withoutAges(frame string) string { return ages.ReplaceAllString(frame, "ago") }

// updateKeeping sends msg through Update and reports whether the frame on
// screen was kept. Kept or built, the frame left behind has to be the one a
// render would make now: a kept frame that a render changes is a stale screen.
func updateKeeping(t *testing.T, m *Model, msg tea.Msg) (kept bool, cmd tea.Cmd) {
	t.Helper()
	m.prepareFrame()
	shown := m.layout.frame
	const untouched = "\x00the frame Update was handed"
	m.layout.frame = untouched
	_, cmd = m.Update(msg)
	kept = m.layout.frame == untouched
	if kept {
		m.layout.frame = shown
	}
	left := m.layout.frame
	m.prepareFrame()
	if withoutAges(m.layout.frame) != withoutAges(left) {
		t.Fatalf("%T left a frame a render would change (kept=%t):\n got %q\nwant %q", msg, kept, left, m.layout.frame)
	}
	return kept, cmd
}

func runes(text string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text)} }

// A key the agent takes paints nothing here, so the frame stands and the
// pane's echo is the next frame built.
func TestForwardedKeysKeepTheFrame(t *testing.T) {
	t.Parallel()
	m := stillFocusedModel(t)
	for name, key := range map[string]tea.KeyMsg{
		"letter":    runes("a"),
		"word":      runes("several letters in one read"),
		"enter":     {Type: tea.KeyEnter},
		"backspace": {Type: tea.KeyBackspace},
		"tab":       {Type: tea.KeyTab},
		"up":        {Type: tea.KeyUp},
		"ctrl+c":    {Type: tea.KeyCtrlC},
		"paste":     {Type: tea.KeyRunes, Runes: []rune("pasted text"), Paste: true},
	} {
		if kept, _ := updateKeeping(t, m, key); !kept {
			t.Errorf("%s: a key forwarded to the pane built a frame", name)
		}
		if !m.focused() {
			t.Fatalf("%s left focus", name)
		}
		m.drainEffects(t)
	}
}

// What the manager does with a key is painted at once.
func TestKeysTheManagerActsOnBuildAFrame(t *testing.T) {
	t.Parallel()
	for name, press := range map[string]func(m *Model) tea.KeyMsg{
		"detach": func(*Model) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyCtrlQ} },
		"resize": func(*Model) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyCtrlCloseBracket} },
		"saved":  func(*Model) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyF4} },
		"caret back on": func(m *Model) tea.KeyMsg {
			// The manager paints the caret cell itself here, and a blink left it off.
			m.focus.imeCursor = nil
			m.focus.pane.Blink()
			return runes("a")
		},
		"scrolled back": func(m *Model) tea.KeyMsg {
			sess, _ := m.selected()
			updateFocusPane(m, sess.ID, func(update *uifocus.PaneUpdate) { update.History = 200 })
			m.focus.pane.ScrollLines(-10, sess.ID, 10)
			if !m.focus.pane.ScrolledBack() {
				t.Fatal("test setup: the pane did not scroll back")
			}
			return runes("a")
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := stillFocusedModel(t)
			key := press(m)
			if kept, _ := updateKeeping(t, m, key); kept {
				t.Fatalf("%s kept the frame it changed", name)
			}
		})
	}
}

// The caret the manager paints blinks; the terminal's own cursor needs no
// frame to do that.
func TestCaretTickBuildsAFrameOnlyForAPaintedCaret(t *testing.T) {
	t.Parallel()
	m := stillFocusedModel(t)
	if kept, _ := updateKeeping(t, m, uicapture.CaretMsg{}); !kept {
		t.Fatal("a caret tick built a frame though the terminal's cursor marks the caret")
	}
	m.focus.imeCursor = nil
	if kept, _ := updateKeeping(t, m, uicapture.CaretMsg{}); kept {
		t.Fatal("a caret tick kept the frame though the manager paints the caret")
	}
}

// A write that landed changes nothing on screen; one that failed puts its
// reason on the status line.
func TestFinishedWriteKeepsTheFrameUnlessItFailed(t *testing.T) {
	t.Parallel()
	m := stillFocusedModel(t)
	if kept, _ := updateKeeping(t, m, runes("a")); !kept {
		t.Fatal("test setup: the key built a frame")
	}
	m.nextEffectCmd()
	job := m.effects.Input.Active
	if job == nil {
		t.Fatal("the key queued no write")
	}
	if kept, _ := updateKeeping(t, m, job.Command()); !kept {
		t.Fatalf("a write that landed built a frame; status line = %q", m.errBar.text)
	}

	// The same write after its session is gone is refused, and says so.
	sess, _ := m.selected()
	updateKeeping(t, m, runes("b"))
	if err := m.services.store.Delete(sess.ID); err != nil {
		t.Fatalf("delete: %v", err)
	}
	m.nextEffectCmd()
	job = m.effects.Input.Active
	if job == nil {
		t.Fatal("the second key queued no write")
	}
	if kept, _ := updateKeeping(t, m, job.Command()); kept || m.errBar.text == "" {
		t.Fatalf("a refused write kept the frame (kept=%t, status line = %q)", kept, m.errBar.text)
	}
}

// A key can end something on its way to the pane: the surface above the
// focused one takes it as the end of a divider gesture and passes it on. The
// agent still gets the key, and the gesture's hint and seam have to go.
func TestAgentKeyThatEndsADividerGestureBuildsAFrame(t *testing.T) {
	t.Parallel()
	for name, during := range map[string][]tea.KeyMsg{
		"armed":         nil,
		"nudged":        {{Type: tea.KeyLeft}, {Type: tea.KeyLeft}},
		"several runes": nil,
	} {
		t.Run(name, func(t *testing.T) {
			m := stillFocusedModel(t)
			updateKeeping(t, m, tea.KeyMsg{Type: tea.KeyCtrlCloseBracket})
			if !m.layout.split.ResizeMode {
				t.Fatal("test setup: resize mode did not arm")
			}
			for _, key := range during {
				updateKeeping(t, m, key)
				m.drainEffects(t)
			}
			if !m.layout.split.ResizeMode {
				t.Fatal("test setup: the gesture ended before the agent's key")
			}
			key := runes("a")
			if name == "several runes" {
				key = runes("ab")
			}
			if kept, _ := updateKeeping(t, m, key); kept {
				t.Fatal("the key that ended the gesture kept the frame that showed it")
			}
			if m.layout.split.ResizeMode {
				t.Fatal("the gesture outlived the agent's key")
			}
			// With the gesture over, the next key is an ordinary one again.
			m.drainEffects(t)
			if kept, _ := updateKeeping(t, m, runes("c")); !kept {
				t.Fatal("a key after the gesture built a frame")
			}
		})
	}
}
