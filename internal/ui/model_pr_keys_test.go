package ui

import (
	"reflect"
	"slices"
	"testing"

	"github.com/YoanWai/agent-manager/internal/keybind"
	tea "github.com/charmbracelet/bubbletea"
)

// prDesignedKeys are the keys prKey hands to the root on purpose: they
// leave the view, open a card, quit or arm the divider. Every other key
// must leave the real rail exactly as it was.
var prDesignedKeys = map[string]bool{
	"esc": true, "P": true, "?": true, "s": true, "M": true, "q": true, "ctrl+c": true, "ctrl+]": true,
	"o": true, "l": true, "u": true, "d": true, "H": true,
}

// prDesigned is a designed key, or a typed run that presses one: the root
// presses each rune of a run in turn.
func prDesigned(msg tea.KeyMsg) bool {
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Paste {
		return slices.ContainsFunc(msg.Runes, func(r rune) bool { return prDesignedKeys[string(r)] })
	}
	return prDesignedKeys[keybind.Normalize(msg.String())]
}

// prSweepKeys is every key type Bubble Tea names and every printable ASCII
// rune, each with and without alt, plus a typed run and a paste.
func prSweepKeys() []tea.KeyMsg {
	var keys []tea.KeyMsg
	for kt := tea.KeyF20; kt <= tea.KeyBackspace; kt++ {
		if kt == tea.KeyRunes || kt.String() == "" {
			continue
		}
		keys = append(keys, tea.KeyMsg{Type: kt}, tea.KeyMsg{Type: kt, Alt: true})
	}
	for r := rune(' '); r <= '~'; r++ {
		keys = append(keys, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}, Alt: true})
	}
	return append(keys,
		tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("xdv")},
		tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("p q ? s\x1b"), Paste: true},
	)
}

// prToggleKey presses whatever the table binds to the PR view, so a later
// change of the default key touches no test.
func prToggleKey(m *Model) tea.KeyMsg {
	keys := m.services.listKeys.Binding(keybind.PRView).Keys()
	if len(keys) == 0 {
		panic("the PR view has no bound key")
	}
	return runeKey(keys[0].Tea())
}

// A default shared by two actions refuses every stored table that moves one
// of them onto it, and a user's prompt binding naturally lands on p, so the
// PR view defaults to shift+p and leaves p free.
func TestDefaultListSharesNoKeyAndPutsThePRViewOnShiftP(t *testing.T) {
	list := keybind.DefaultList()
	owner := map[string]string{}
	for _, action := range list.Actions() {
		for _, k := range list.Binding(action.Name).Keys() {
			if other, dup := owner[k.Tea()]; dup {
				t.Errorf("%s is the default of both %s and %s", k.Tea(), other, action.Name)
			}
			owner[k.Tea()] = action.Name
		}
	}
	if keys := list.Binding(keybind.PRView).Keys(); len(keys) != 1 || keys[0].Tea() != "P" {
		t.Errorf("pr_view defaults to %v, want exactly P", keys)
	}
	if got, bound := list.ActionFor("p"); bound {
		t.Errorf("p is bound to %s by default, want it free for the user", got)
	}
}

func TestPRViewSwallowsLowercaseP(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	_, cmd := m.handleKey(runeKey("p"))
	if !m.prActive() || cmd != nil || !reflect.DeepEqual(realRailOf(m), before) {
		t.Fatalf("p in the PR view: active %t, cmd %t, rail changed %t", m.prActive(), cmd != nil, !reflect.DeepEqual(realRailOf(m), before))
	}
}

func TestPRViewKeySweepCoversEveryBinding(t *testing.T) {
	swept := map[string]bool{}
	for _, msg := range prSweepKeys() {
		swept[keybind.Normalize(msg.String())] = true
	}
	for _, table := range []keybind.Table{keybind.DefaultList(), keybind.DefaultSession()} {
		for _, action := range table.Actions() {
			for _, k := range table.Binding(action.Name).Keys() {
				if !swept[k.Tea()] {
					t.Errorf("%s binding %s (%s) is not in the key sweep", table.Scope(), action.Name, k.Tea())
				}
			}
		}
	}
}

func TestPRViewSwallowsEveryUnmappedKey(t *testing.T) {
	for _, msg := range prSweepKeys() {
		name := keybind.Normalize(msg.String())
		m := prModel(t)
		before := realRailOf(m)
		_, cmd := m.handleKey(msg)
		after := realRailOf(m)
		if after.selection != before.selection || after.selected != before.selected ||
			!slices.Equal(after.collapsed, before.collapsed) || !reflect.DeepEqual(after.sessions, before.sessions) || after.busy {
			t.Errorf("%q (alt %t) reached the real rail:\nbefore %+v\nafter  %+v", name, msg.Alt, before, after)
			continue
		}
		if prDesigned(msg) {
			continue
		}
		if !reflect.DeepEqual(after, before) || cmd != nil || !m.prActive() {
			t.Errorf("%q (alt %t): rail %+v -> %+v, cmd %t, active %t", name, msg.Alt, before, after, cmd != nil, m.prActive())
		}
	}
}

// A key joins prDesignedKeys only once its task gives it an action in the
// table: until then the sweep holds it to doing nothing at all.
func TestPRDesignedKeysHaveLandedActions(t *testing.T) {
	m := prModel(t)
	for name := range prDesignedKeys {
		if name == "ctrl+c" {
			continue
		}
		action, _ := m.services.listKeys.ActionFor(name)
		if spec, ok := prSpecFor(prSpecs(), name, action); !ok || spec.Run == nil {
			t.Errorf("%q is a designed key but no landed key of the table runs it", name)
		}
	}
	for _, spec := range prSpecs() {
		for _, name := range append(slices.Clone(spec.Also), spec.Key) {
			if spec.Run == nil && prDesignedKeys[name] {
				t.Errorf("%q is a designed key before its task landed", name)
			}
		}
	}
}

func TestPRRightOpensLikeEnter(t *testing.T) {
	m := prLinkedModel(t)
	_, cmd := m.handleKey(tea.KeyMsg{Type: tea.KeyRight})
	if m.workspace.pr.on {
		t.Fatal("right on a linked PR stayed in the PR view")
	}
	if got := railSelectedSession(m).ID; got != prLinkedID {
		t.Fatalf("the rail selects %q, want %q", got, prLinkedID)
	}
	if id, ok := prProbeFor(m); !ok || id != prLinkedID || cmd == nil {
		t.Fatalf("no focus probe for the session: %q %t, cmd %t", id, ok, cmd != nil)
	}
}
