package ui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	"github.com/YoanWai/agent-manager/internal/status"
	uiframe "github.com/YoanWai/agent-manager/internal/ui/frame"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// prHintCase is one state of the PR view. The parity matrix is the product
// of prHintAxes: a task that adds a key adds the axis or value that shows
// it, and every test here walks it.
type prHintCase struct {
	view    list.View
	session string
	// clone configures a local clone of the PR's repo, which ctrl+r opens
	// the diff from when there is no session.
	clone    bool
	draft    bool
	closed   bool
	readOnly bool
	conceal  bool
	// concealOther puts a concealed row in the view not shown.
	concealOther bool
	// many conceals a dozen rows, so h's count has two digits.
	many       bool
	showHidden bool
	handled    bool
	pending    bool
	empty      bool
	// query applies the search "pr", which every row of the fixture
	// matches; typing leaves it being typed.
	query, typing bool
}

type prHintValue struct {
	name string
	set  func(*prHintCase)
}

var prHintAxes = []struct {
	name   string
	values []prHintValue
}{
	{"view", []prHintValue{{"others", nil}, {"own", func(c *prHintCase) { c.view = list.Own }}}},
	{"session", []prHintValue{
		{"none", nil},
		{"none with a clone", func(c *prHintCase) { c.clone = true }},
		{"working", func(c *prHintCase) { c.session = status.Working }},
		{"waiting", func(c *prHintCase) { c.session = status.Waiting }},
		{"idle", func(c *prHintCase) { c.session = status.Idle }},
		{"dead", func(c *prHintCase) { c.session = status.Dead }},
	}},
	{"draft", []prHintValue{{"ready", nil}, {"draft", func(c *prHintCase) { c.draft = true }}}},
	{"state", []prHintValue{{"open", nil}, {"closed", func(c *prHintCase) { c.closed = true }}}},
	{"read_only", []prHintValue{{"writes", nil}, {"read_only", func(c *prHintCase) { c.readOnly = true }}}},
	{"hidden", []prHintValue{
		{"nothing", nil},
		{"concealed", func(c *prHintCase) { c.conceal = true }},
		{"shown", func(c *prHintCase) { c.conceal, c.showHidden = true, true }},
		{"handled", func(c *prHintCase) { c.handled, c.showHidden = true, true }},
		{"other view", func(c *prHintCase) { c.concealOther = true }},
		{"many", func(c *prHintCase) { c.conceal, c.many = true, true }},
	}},
	{"messages", []prHintValue{{"quiet", nil}, {"pending", func(c *prHintCase) { c.pending = true }}}},
	{"rows", []prHintValue{{"rows", nil}, {"empty", func(c *prHintCase) { c.empty = true }}}},
}

type prNamedCase struct {
	name string
	c    prHintCase
}

// prHintMatrix is every combination of the axes, with an empty view kept
// once per view, read_only and messages value, since it has no row.
func prHintMatrix() []prNamedCase {
	out := []prNamedCase{{}}
	for _, axis := range prHintAxes {
		var next []prNamedCase
		for _, nc := range out {
			for _, v := range axis.values {
				c := nc.c
				if v.set != nil {
					v.set(&c)
				}
				next = append(next, prNamedCase{name: strings.TrimPrefix(nc.name+"/"+v.name, "/"), c: c})
			}
		}
		out = next
	}
	seen := map[prHintCase]bool{}
	var kept []prNamedCase
	for _, nc := range out {
		if nc.c.empty {
			nc.c = prHintCase{view: nc.c.view, readOnly: nc.c.readOnly, pending: nc.c.pending, empty: true}
		}
		if !seen[nc.c] {
			seen[nc.c] = true
			kept = append(kept, nc)
		}
	}
	return append(kept, prSearchCases()...)
}

// prSearchCases are the search states, a search applied and a search being
// typed, over the axes that change which keys the rows and the screen
// offer. A search does not reach the other axes, so they stay out of the
// product.
func prSearchCases() []prNamedCase {
	var out []prNamedCase
	for _, search := range []struct {
		name  string
		query bool
	}{{"query", true}, {"typing", false}} {
		for _, view := range []list.View{list.Others, list.Own} {
			for _, session := range []string{"", status.Working} {
				for _, conceal := range []bool{false, true} {
					for _, readOnly := range []bool{false, true} {
						for _, empty := range []bool{false, true} {
							c := prHintCase{view: view, session: session, conceal: conceal, readOnly: readOnly, empty: empty,
								query: search.query, typing: !search.query}
							if empty {
								c = prHintCase{view: view, readOnly: readOnly, empty: true, query: c.query, typing: c.typing}
							}
							name := fmt.Sprintf("%s/view %d/%q/conceal %t/read_only %t/empty %t", search.name, view, session, conceal, readOnly, empty)
							out = append(out, prNamedCase{name: name, c: c})
						}
					}
				}
			}
		}
	}
	seen := map[prHintCase]bool{}
	kept := out[:0]
	for _, nc := range out {
		if !seen[nc.c] {
			seen[nc.c] = true
			kept = append(kept, nc)
		}
	}
	return kept
}

// prHintModel is the PR view in state c, its selected row #301.
func prHintModel(t *testing.T, c prHintCase) *Model {
	t.Helper()
	m := shotModel()
	m.selectSessionRow(t, "notes")
	m.handleKey(prToggleKey(m))
	if !m.prActive() {
		t.Fatal("the PR toggle key did not enter the PR view")
	}
	m.workspace.pr.cfg.ReadOnly = c.readOnly
	m.release.FeedPending = c.pending
	if c.clone {
		m.workspace.pr.cfg.Repos = append(m.workspace.pr.cfg.Repos, prconfig.Repo{Name: "acme/web", Path: "/nonexistent/acme-web"})
	}
	selected := prTestPR(301, "The selected PR")
	selected.HeadOID, selected.IsDraft, selected.State = prTestSHA, c.draft, "OPEN"
	if c.closed {
		selected.State = "CLOSED"
	}
	state := classify.AwaitingHuman
	if c.view == list.Own {
		state = classify.Approved
	}
	if c.handled {
		state = classify.Handled
	}
	items := []classify.Item{{PR: selected, State: state}, {PR: prTestPR(302, "Another PR"), State: classify.NewDirect}}
	if c.conceal {
		items = append(items, classify.Item{PR: prTestPR(303, "A concealed PR"), State: classify.WaitingOnAuthor})
	}
	if c.many {
		for n := 304; n < 315; n++ {
			items = append(items, classify.Item{PR: prTestPR(n, "Another concealed PR"), State: classify.WaitingOnAuthor})
		}
	}
	if c.empty {
		items = nil
	}
	var other []classify.Item
	if c.concealOther {
		other = []classify.Item{{PR: prTestPR(401, "Concealed elsewhere"), State: classify.WaitingOnAuthor}}
	}
	res := refresh.Result{Others: items, Own: other}
	if c.view == list.Own {
		res = refresh.Result{Others: other, Own: items}
	}
	gen := m.workspace.pr.gen
	m.handleMsg(prFetchMsg{gen: gen, poller: m.workspace.pr.poller, res: res})
	if c.session != "" {
		m.workspace.sessions[prSessionIndex(t, m, prLinkedID)].Status = c.session
		m.handleMsg(prHeadsMsg{gen: gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}}})
	}
	l := m.workspace.pr.list
	if c.view == list.Own {
		l.Key("2")
	}
	if c.showHidden {
		l.Key("h")
	}
	for i := 0; i < l.Visible(); i++ {
		if item, _, ok := l.Selected(); !ok || item.PR.Number == 301 {
			break
		}
		l.Key("j")
	}
	if item, _, ok := l.Selected(); !c.empty && (!ok || item.PR.Number != 301) {
		t.Fatalf("test setup: #301 is not selected in %+v", c)
	}
	if c.query || c.typing {
		l.Key("/")
		for _, r := range "pr" {
			l.Key(string(r))
		}
		if c.query {
			l.Key("enter")
		}
	}
	l.SetStatus("")
	return m
}

// prSeen is everything a key in the PR view can visibly change.
type prSeen struct {
	on, quitting, resize bool
	surfaces             int
	err                  string
	view                 list.View
	selected             int
	shown                bool
	status               string
	searching            bool
	query                string
	rail                 realRail
}

func prObserve(m *Model) prSeen {
	seen := prSeen{on: m.workspace.pr.on, quitting: m.effects.Quitting, resize: m.layout.split.ResizeMode,
		surfaces: len(m.surfaces), err: m.errBar.text, rail: realRailOf(m)}
	if l := m.workspace.pr.list; l != nil {
		seen.view, seen.shown, seen.status = l.View(), l.ShowHidden(), l.Status()
		seen.searching, seen.query = l.Searching(), l.Query()
		if item, _, ok := l.Selected(); ok {
			seen.selected = item.PR.Number
		}
	}
	return seen
}

// prKeyNamed is the message Bubble Tea sends for a key the table names.
func prKeyNamed(t *testing.T, name string) tea.KeyMsg {
	t.Helper()
	for _, msg := range prSweepKeys() {
		if !msg.Alt && !msg.Paste && keybind.Normalize(msg.String()) == name {
			return msg
		}
	}
	t.Fatalf("no key message is named %q", name)
	return tea.KeyMsg{}
}

// prPressFor is the key a hint names: the first bound key of its action,
// else its first literal.
func prPressFor(t *testing.T, m *Model, spec prKeySpec) tea.KeyMsg {
	t.Helper()
	name := spec.Key
	switch {
	case len(spec.Actions) > 0:
		keys := m.services.listKeys.Binding(spec.Actions[0]).Keys()
		if len(keys) == 0 {
			t.Fatalf("%s has no bound key", spec.Actions[0])
		}
		name = keys[0].Tea()
	case len(spec.Also) > 0:
		name = spec.Also[0]
	}
	return prKeyNamed(t, name)
}

func prFooterSpecs(m *Model, specs []prKeySpec, s prRowState) []prKeySpec {
	var out []prKeySpec
	for _, spec := range specs {
		if !spec.HelpOnly && spec.works(s) && m.prFooterKey(spec, s) != "" && spec.label(s) != "" {
			out = append(out, spec)
		}
	}
	return out
}

func prTierPairs(tiers []legendSection) [][2]string {
	var pairs [][2]string
	for _, tier := range tiers {
		pairs = append(append(pairs, tier.Alerts...), tier.Pairs...)
	}
	return pairs
}

// prRefusingKeys are the keys that say a refusal where they do not work,
// named one by one so a refusal given to any other key fails the parity test.
var prRefusingKeys = map[string]bool{
	"enter": true, "ctrl+r": true, "u": true, "h": true,
	"a": true, "C": true, "R": true, "m": true, "f": true, "x": true,
}

func TestPRKeyHintParity(t *testing.T) {
	for _, spec := range prSpecs() {
		if !spec.Typing && (spec.Refuse != nil) != prRefusingKeys[spec.Key] {
			t.Errorf("%s: refuses %t, allowed to refuse %t", spec.Key, spec.Refuse != nil, prRefusingKeys[spec.Key])
		}
	}
	sweep := prSweepKeys()
	for _, nc := range prHintMatrix() {
		m := prHintModel(t, nc.c)
		state := m.prRowState()
		specs := prSpecs()
		shown := prFooterSpecs(m, specs, state)
		painted := prTierPairs(m.prTiers())
		if len(painted) != len(shown) {
			t.Errorf("%s: the footer paints %v, the table shows %d keys", nc.name, painted, len(shown))
		}
		for _, pair := range painted {
			spec, ok := prSpecOfPair(m, specs, state, pair)
			if !ok || spec.Run == nil {
				t.Errorf("%s: the footer hints %q, which no key with an action has", nc.name, pair)
			}
		}
		for _, spec := range shown {
			fresh := prHintModel(t, nc.c)
			before := prObserve(fresh)
			_, cmd := fresh.handleKey(prPressFor(t, fresh, spec))
			if cmd == nil && reflect.DeepEqual(prObserve(fresh), before) {
				t.Errorf("%s: the hint %s %q did nothing when pressed", nc.name, spec.Key, spec.label(state))
			}
		}
		if nc.c.typing {
			prParityTyping(t, nc, m, sweep)
			continue
		}
		help := ansi.Strip(strings.Join(m.prHelpLines(200), "\n"))
		for _, msg := range sweep {
			// The root presses each rune of a typed run in turn, and the
			// sweep presses every rune on its own.
			if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Paste {
				continue
			}
			saved := *m.workspace.pr.list
			before := prObserve(m)
			_, cmd := m.handleKey(msg)
			if cmd == nil && reflect.DeepEqual(prObserve(m), before) {
				*m.workspace.pr.list = saved
				continue
			}
			name := keybind.Normalize(msg.String())
			action, _ := m.services.listKeys.ActionFor(name)
			spec, ok := prSpecFor(specs, name, action)
			after := prObserve(m)
			switch {
			case name == "ctrl+c":
			case !ok:
				t.Errorf("%s: %q (alt %t) does something but no key of the table runs it", nc.name, name, msg.Alt)
			case !spec.works(state):
				// Only a refusal may answer a key the state does not offer,
				// and it may change nothing but the status line.
				refusal := ""
				if spec.Refuse != nil && prRefusingKeys[spec.Key] {
					refusal = spec.Refuse(state)
				}
				after.status = before.status
				if refusal == "" || cmd != nil || prObserve(m).status != refusal || !reflect.DeepEqual(after, before) {
					t.Errorf("%s: %q is not offered here, yet it did something (refusal %q, status %q, cmd %t)",
						nc.name, name, refusal, prObserve(m).status, cmd != nil)
				}
			case !slices.ContainsFunc(shown, func(s prKeySpec) bool { return s.Key == spec.Key }) && !prHelpListed(help, m.prHelpKey(spec), spec.Help):
				t.Errorf("%s: %q works but is in neither the footer nor the help", nc.name, name)
			}
			m = prHintModel(t, nc.c)
		}
	}
}

// prParityTyping is the sweep while a search is typed: no key reaches
// anything but the query, and the keys that change it are text, backspace,
// enter and esc.
func prParityTyping(t *testing.T, nc prNamedCase, m *Model, sweep []tea.KeyMsg) {
	t.Helper()
	for _, msg := range sweep {
		if msg.Type == tea.KeyRunes && len(msg.Runes) > 1 && !msg.Paste {
			continue
		}
		name := keybind.Normalize(msg.String())
		if name == "ctrl+c" {
			continue
		}
		fresh := prHintModel(t, nc.c)
		before := prObserve(fresh)
		_, cmd := fresh.handleKey(msg)
		after := prObserve(fresh)
		changed := after.searching != before.searching || after.query != before.query
		after.searching, after.query, after.selected, after.status = before.searching, before.query, before.selected, before.status
		if cmd != nil || !reflect.DeepEqual(after, before) {
			t.Errorf("%s: %q (alt %t) while typing did more than edit the query (cmd %t)", nc.name, name, msg.Alt, cmd != nil)
		}
		editor := name == "enter" || name == "esc" || name == "backspace" || name == "space" || (!msg.Alt && utf8.RuneCountInString(name) == 1) || msg.Paste
		if changed && !editor {
			t.Errorf("%s: %q (alt %t) changed the query", nc.name, name, msg.Alt)
		}
	}
}

// prHelpListed is whether a help line opens with key and carries text.
func prHelpListed(help, key, text string) bool {
	for _, line := range strings.Split(help, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), key+" ") && strings.Contains(line, prFirstWords(text)) {
			return true
		}
	}
	return false
}

// prFirstWords is the start of a help text, which a wrapped line keeps.
func prFirstWords(text string) string {
	words := strings.Fields(text)
	return strings.Join(words[:min(len(words), 3)], " ")
}

// prSpecOfPair is the table entry a painted pair names.
func prSpecOfPair(m *Model, specs []prKeySpec, s prRowState, pair [2]string) (prKeySpec, bool) {
	for _, spec := range specs {
		if m.prFooterKey(spec, s) == pair[0] && spec.label(s) == pair[1] {
			return spec, true
		}
	}
	return prKeySpec{}, false
}

// prAllLanded is the table as it reads once every task has given each key
// its action, so the footer rules are tested before the actions land. space
// then also starts a session on a row that has none.
func prAllLanded(specs []prKeySpec) []prKeySpec {
	out := slices.Clone(specs)
	for i := range out {
		if out[i].Key == "space" {
			out[i].Show = func(s prRowState) bool { return s.Row }
		}
		if out[i].Run == nil {
			out[i].Run = func(*Model, prRowState) (tea.Cmd, bool) { return nil, true }
		}
	}
	return out
}

func prFooterString(tier legendSection) string {
	var parts []string
	for _, pair := range append(slices.Clone(tier.Alerts), tier.Pairs...) {
		parts = append(parts, pair[0]+" "+pair[1])
	}
	return strings.Join(parts, "  ")
}

func TestFooterRowKeysFollowPrrRules(t *testing.T) {
	m := prModel(t)
	landed := prAllLanded(prKeySpecs())
	row := func(mod func(*prRowState)) prRowState {
		s := prRowState{Row: true, Open: true}
		mod(&s)
		return s
	}
	for _, tc := range []struct {
		name   string
		specs  []prKeySpec
		state  prRowState
		footer string
	}{
		{"no row", landed, prRowState{}, ""},
		{"others, no session", landed, row(func(*prRowState) {}),
			"space start  o open  l link  a approve  C request changes  m merge  x close  c checks  d handled  H hide"},
		{"others, working session, draft", landed, row(func(s *prRowState) {
			s.Session, s.HasSession, s.Draft = list.SessionWorking, true, true
		}), "↵ focus  space send  ctrl+r review  o open  l link  u unlink  a approve  C request changes  x close  c checks  d handled  H hide"},
		{"mine, dead session, re-runnable, handled, hidden", landed, row(func(s *prRowState) {
			s.View, s.Session, s.HasSession, s.Rerunnable, s.Handled, s.Hidden = list.Own, list.SessionDead, true, true, true, true
		}), "↵ focus  space revive+send  ctrl+r review  o open  l link  u unlink  R re-request  m merge  f Re-run CI  x close  c checks  d unhandle  H unhide"},
		{"mine, draft, closed", landed, row(func(s *prRowState) { s.View, s.Draft, s.Open = list.Own, true, false }),
			"space start  o open  l link  c checks  d handled  H hide"},
		{"others, read_only", landed, row(func(s *prRowState) { s.ReadOnly = true }),
			"space start  o open  l link  c checks  d handled  H hide"},
		{"archived session", landed, row(func(s *prRowState) { s.Session, s.HasSession = list.SessionArchived, true }),
			"↵ attach  space restore+revive+send  o open  l link  u unlink  a approve  C request changes  m merge  x close  c checks  d handled  H hide"},
		{"archived session, a clone", landed, row(func(s *prRowState) { s.Session, s.HasSession, s.Clone = list.SessionArchived, true, true }),
			"↵ attach  space restore+revive+send  ctrl+r review  o open  l link  u unlink  a approve  C request changes  m merge  x close  c checks  d handled  H hide"},
		{"others, no session, a clone", landed, row(func(s *prRowState) { s.Clone = true }),
			"space start  ctrl+r review  o open  l link  a approve  C request changes  m merge  x close  c checks  d handled  H hide"},
		{"today, no session", prKeySpecs(), row(func(*prRowState) {}), "space start  o open  l link  a approve  C request changes  m merge  x close  c checks  d handled  H hide"},
		{"today, idle session, handled, hidden", prKeySpecs(), row(func(s *prRowState) {
			s.Session, s.HasSession, s.Handled, s.Hidden = list.SessionIdle, true, true, true
		}), "↵ focus  space send  ctrl+r review  o open  l link  u unlink  a approve  C request changes  m merge  x close  c checks  d unhandle  H unhide"},
	} {
		if got := prFooterString(m.prTiersFor(tc.specs, tc.state)[0]); got != tc.footer {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.footer)
		}
	}
	for _, tc := range []struct {
		name   string
		state  prRowState
		footer string
	}{
		{"one row", prRowState{Rows: 1}, "esc/P back  r refresh  tab view  / search  ? help  s settings  q quit  ctrl+] resize"},
		{"concealed", prRowState{Rows: 2, Concealed: 3, Query: "x"},
			"esc clear  P back  r refresh  tab view  / search  n/N next/prev  h show hidden (3)  ↑/k ↓/j navigate  ? help  s settings  q quit  ctrl+] resize"},
		{"shown, pending, full", prRowState{Rows: 2, ShowHidden: true, Messages: "new", Unread: true, FullLayout: true},
			"M new  esc/P back  r refresh  tab view  / search  h hide hidden  ↑/k ↓/j navigate  ? help  s settings  q quit"},
		{"read messages", prRowState{Messages: messagesReadLabel},
			"M messages  esc/P back  r refresh  tab view  / search  ? help  s settings  q quit  ctrl+] resize"},
	} {
		if got := prFooterString(m.prTiersFor(landed, tc.state)[1]); got != tc.footer {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.footer)
		}
	}
	if got := prFooterString(m.prTiersFor(prKeySpecs(), prRowState{Rows: 2, Concealed: 1})[1]); got !=
		"esc/P back  r refresh  tab view  / search  h show hidden (1)  ↑/k ↓/j navigate  ? help  s settings  q quit  ctrl+] resize" {
		t.Errorf("today's screen keys: %q", got)
	}
}

func TestFooterOfASearchFollowsPrr(t *testing.T) {
	m := prModel(t)
	specs := prKeySpecs()
	for _, tc := range []struct {
		name   string
		state  prRowState
		footer string
	}{
		{"typing", prRowState{Searching: true, Query: "x", Rows: 2, Row: true, Open: true, HasSession: true}, "enter apply  esc clear"},
		{"typing, empty", prRowState{Searching: true}, "enter apply  esc clear"},
		{"applied", prRowState{Query: "x", Rows: 2}, "esc clear  P back  r refresh  tab view  / search  n/N next/prev  ↑/k ↓/j navigate  ? help  s settings  q quit  ctrl+] resize"},
		{"applied, one match", prRowState{Query: "x", Rows: 1}, "esc clear  P back  r refresh  tab view  / search  ? help  s settings  q quit  ctrl+] resize"},
	} {
		tiers := m.prTiersFor(specs, tc.state)
		if got := prFooterString(tiers[len(tiers)-1]); got != tc.footer || (tc.state.Searching && len(tiers) != 1) {
			t.Errorf("%s: %d tiers, last %q, want %q", tc.name, len(tiers), got, tc.footer)
		}
	}
	typing := m.prTiersFor(specs, prRowState{Searching: true})[0]
	if len(typing.ActionPairs) != 2 || typing.ActionPairs[0] || typing.ActionPairs[1] {
		t.Errorf("the typing pairs are clickable: %v", typing.ActionPairs)
	}
}

func TestWriteKeysAbsentUnderReadOnly(t *testing.T) {
	ran := 0
	landed := prAllLanded(prKeySpecs())
	for i := range landed {
		if landed[i].Write {
			landed[i].Run = func(*Model, prRowState) (tea.Cmd, bool) { ran++; return nil, true }
		}
	}
	saved := prSpecs
	prSpecs = func() []prKeySpec { return landed }
	t.Cleanup(func() { prSpecs = saved })
	for _, view := range []list.View{list.Others, list.Own} {
		m := prHintModel(t, prHintCase{view: view, readOnly: true, session: status.Idle})
		footer := ansi.Strip(m.footer().Text)
		for _, spec := range landed {
			if !spec.Write {
				continue
			}
			if strings.Contains(footer, spec.Key+" "+spec.Label) {
				t.Errorf("view %d: read_only footer hints %s %s:\n%s", view, spec.Key, spec.Label, footer)
			}
			before := prObserve(m)
			if _, cmd := m.handleKey(prPressFor(t, m, spec)); cmd != nil || ran != 0 || !reflect.DeepEqual(prObserve(m), before) {
				t.Errorf("view %d: %s under read_only ran %d, cmd %t", view, spec.Key, ran, cmd != nil)
			}
		}
		m.workspace.pr.cfg.ReadOnly = false
		if footer := ansi.Strip(m.footer().Text); !strings.Contains(footer, "merge") {
			t.Errorf("view %d: with writes on the landed footer names no merge:\n%s", view, footer)
		}
	}
}

// The states share one model, so the footer's measurement is cached per
// width the way a running manager caches it while the cursor moves.
func TestFooterHeightIsConstantAcrossAllStatesAndWidths(t *testing.T) {
	matrix := prHintMatrix()
	for _, table := range []struct {
		name  string
		specs func() []prKeySpec
	}{{"today", prKeySpecs}, {"landed", func() []prKeySpec { return prAllLanded(prKeySpecs()) }}} {
		saved := prSpecs
		prSpecs = table.specs
		fixtures := make([]*Model, len(matrix))
		for i, nc := range matrix {
			fixtures[i] = prHintModel(t, nc.c)
		}
		probe := prHintModel(t, prHintCase{})
		for _, full := range []bool{false, true} {
			for _, width := range []int{80, 100, 120, 160} {
				probe.layout.width, probe.prefs.fullLayout = width, full
				height := -1
				for i, f := range fixtures {
					key, refs := probe.workspace.pr.refKey, probe.workspace.pr.refs
					probe.workspace.pr, probe.workspace.sessions, probe.release.FeedPending = f.workspace.pr, f.workspace.sessions, f.release.FeedPending
					probe.workspace.pr.refKey, probe.workspace.pr.refs = key, refs
					got := lipgloss.Height(probe.footer().Text)
					if height < 0 {
						height = got
					}
					if got != height {
						t.Errorf("%s, width %d, full %t, %s: footer %d rows, the others %d", table.name, width, full, matrix[i].name, got, height)
					}
				}
			}
		}
		prSpecs = saved
	}
}

func TestHintsAreSanitisedAndWidthSafe(t *testing.T) {
	hostile := "evil\x1b]52;c;aGk=\x07label\x1b[2J\r\u202e"
	landed := prAllLanded(prKeySpecs())
	landed = append(landed, prKeySpec{Key: "z\x1b[31m", Label: hostile, Row: true, Help: hostile, Show: func(prRowState) bool { return true },
		Run: func(*Model, prRowState) (tea.Cmd, bool) { return nil, true }})
	saved := prSpecs
	prSpecs = func() []prKeySpec { return landed }
	t.Cleanup(func() { prSpecs = saved })
	for _, width := range []int{30, 50, 80, 120, 160} {
		m := prHintModel(t, prHintCase{session: status.Working, conceal: true})
		m.layout.width = width
		footer := m.footer().Text
		m.openPRHelp()
		frame := preparedView(m)
		for _, text := range []string{footer, frame} {
			for _, bad := range []string{"\x1b]52", "\x1b[2J", "\x07", "\r", "\u202e", "\x1b[31m"} {
				if strings.Contains(text, bad) {
					t.Errorf("width %d: a hint carries %q", width, bad)
				}
			}
		}
		for _, line := range append(strings.Split(footer, "\n"), strings.Split(frame, "\n")...) {
			if w := ansi.StringWidth(line); w > width {
				t.Errorf("width %d: a line is %d wide: %q", width, w, ansi.Strip(line))
			}
		}
		for _, line := range m.prHelpLines(40) {
			if w := ansi.StringWidth(line); w > 40 {
				t.Errorf("a help line is %d wide at 40: %q", w, ansi.Strip(line))
			}
		}
	}
}

func TestPRKeySpecsAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, spec := range prKeySpecs() {
		id := fmt.Sprint(spec.Typing, spec.Key)
		if seen[id] || spec.Show == nil || spec.Help == "" || spec.Label == "" {
			t.Errorf("%q: duplicate %t, show %t, help %q, label %q", spec.Key, seen[id], spec.Show != nil, spec.Help, spec.Label)
		}
		seen[id] = true
	}
	m := prModel(t)
	for _, tier := range m.prTiers() {
		if w := ansi.StringWidth(tier.Title); w > 9 {
			t.Errorf("tier title %q is %d wide, past the title column", tier.Title, w)
		}
	}
	refs := m.legendReference()
	for _, ref := range m.prLegendRefs() {
		if !slices.ContainsFunc(refs, func(r []legendSection) bool { return reflect.DeepEqual(r, ref) }) {
			t.Fatalf("the footer reference leaves out %+v", ref)
		}
	}
}

// A key runs only while its hint would show: a Run that skips its own
// guard is stopped by the table, so the footer and the key cannot disagree.
func TestPRKeyRunsOnlyWhileItsHintShows(t *testing.T) {
	ran := 0
	landed := prAllLanded(prKeySpecs())
	for i := range landed {
		if landed[i].Key == "m" {
			landed[i].Run = func(*Model, prRowState) (tea.Cmd, bool) { ran++; return nil, true }
		}
	}
	saved := prSpecs
	prSpecs = func() []prKeySpec { return landed }
	t.Cleanup(func() { prSpecs = saved })
	m := prHintModel(t, prHintCase{draft: true})
	if strings.Contains(ansi.Strip(m.footer().Text), "m merge") {
		t.Fatal("test setup: the draft's footer hints merge")
	}
	before := prObserve(m)
	_, cmd := m.handleKey(runeKey("m"))
	after := prObserve(m)
	if after.status != prDraftNA {
		t.Fatalf("m on a draft says %q, want prr's %q", after.status, prDraftNA)
	}
	after.status = before.status
	if ran != 0 || cmd != nil || !reflect.DeepEqual(after, before) {
		t.Fatalf("m on a draft ran %d times, cmd %t", ran, cmd != nil)
	}
	m = prHintModel(t, prHintCase{})
	if m.handleKey(runeKey("m")); ran != 1 {
		t.Fatalf("m on a ready PR ran %d times, want 1", ran)
	}
}

// prr's h toggle is global, so the hint counts both views: it shows and
// works together, and with nothing concealed anywhere both refuse.
func TestPRHHintAndKeyAgreeAcrossViews(t *testing.T) {
	m := prHintModel(t, prHintCase{concealOther: true})
	if got := m.workspace.pr.list.ConcealedCount(m.workspace.pr.list.View()); got != 0 {
		t.Fatalf("test setup: the current view conceals %d rows", got)
	}
	if footer := ansi.Strip(m.footer().Text); !strings.Contains(footer, "h show hidden (1)") {
		t.Fatalf("a row concealed in the other view is not hinted:\n%s", footer)
	}
	if m.handleKey(runeKey("h")); !m.workspace.pr.list.ShowHidden() {
		t.Fatal("h did not show the other view's concealed row")
	}
	if footer := ansi.Strip(m.footer().Text); !strings.Contains(footer, "h hide hidden") {
		t.Fatalf("the footer does not offer to hide again:\n%s", footer)
	}
	m = prHintModel(t, prHintCase{})
	if footer := ansi.Strip(m.footer().Text); strings.Contains(footer, "hidden") {
		t.Fatalf("nothing concealed, yet the footer hints h:\n%s", footer)
	}
	before := prObserve(m)
	m.handleKey(runeKey("h"))
	after := prObserve(m)
	if after.status != "nothing hidden" {
		t.Fatalf("h with nothing concealed says %q, want nothing hidden", after.status)
	}
	after.status = before.status
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("h with nothing concealed changed more than the status:\n%+v\n%+v", before, after)
	}
}

// A key the state refuses says its refusal and changes nothing else; one
// with no refusal leaves even the status alone.
func TestPRUnavailableKeysRefuseOrDoNothing(t *testing.T) {
	m := prHintModel(t, prHintCase{})
	before := prObserve(m)
	if _, cmd := m.handleKey(key("enter")); cmd != nil {
		t.Fatal("enter without a session returned work")
	}
	after := prObserve(m)
	want := "no session: space starts one"
	if after.status != want {
		t.Fatalf("enter without a session says %q, want %q", after.status, want)
	}
	after.status = before.status
	if !reflect.DeepEqual(after, before) {
		t.Fatalf("the refusal changed more than the status:\n%+v\n%+v", before, after)
	}
	for _, tc := range []struct {
		name string
		c    prHintCase
		msg  tea.KeyMsg
		full bool
	}{
		{"navigate on an empty view", prHintCase{empty: true}, key("down"), false},
		{"G on an empty view", prHintCase{empty: true}, runeKey("G"), false},
		{"resize in the full layout", prHintCase{}, tea.KeyMsg{Type: tea.KeyCtrlCloseBracket}, true},
	} {
		m := prHintModel(t, tc.c)
		m.prefs.fullLayout = tc.full
		m.workspace.pr.list.SetStatus("kept")
		before := prObserve(m)
		if _, cmd := m.handleKey(tc.msg); cmd != nil || !reflect.DeepEqual(prObserve(m), before) {
			t.Errorf("%s: cmd %t, state %+v -> %+v", tc.name, cmd != nil, before, prObserve(m))
		}
	}
}

// The PR reference is tested on its own: the rail's reference already
// reserves the most rows at these widths and would hide a PR one too short.
func TestPRLegendRefsHoldEveryPaintedFooter(t *testing.T) {
	matrix := prHintMatrix()
	badge, quiet := uiframe.TitleStyles()
	for _, table := range []struct {
		name  string
		specs func() []prKeySpec
	}{{"today", prKeySpecs}, {"landed", func() []prKeySpec { return prAllLanded(prKeySpecs()) }}} {
		saved := prSpecs
		prSpecs = table.specs
		for _, full := range []bool{false, true} {
			probe := prHintModel(t, prHintCase{})
			probe.prefs.fullLayout = full
			refs := probe.prLegendRefs()
			cap := uiframe.LiveCap(probe.prefs.glyphMode)
			for _, nc := range matrix {
				m := prHintModel(t, nc.c)
				m.prefs.fullLayout = full
				painted := m.prTiers()
				if !slices.ContainsFunc(refs, func(ref []legendSection) bool { return prTiersWithin(painted, ref) }) {
					t.Errorf("%s, full %t, %s: no reference holds %+v", table.name, full, nc.name, painted)
					continue
				}
				for _, width := range []int{80, 100, 120, 160, 200} {
					_, need := uiframe.LegendLayout([][]legendSection{painted}, width, uiframe.MaxRows, cap, badge, quiet, uiframe.Separator())
					_, held := uiframe.LegendLayout(refs, width, uiframe.MaxRows, cap, badge, quiet, uiframe.Separator())
					if held < need {
						t.Errorf("%s, full %t, width %d, %s: the PR reference holds %d rows, the footer paints %d", table.name, full, width, nc.name, held, need)
					}
				}
			}
		}
		prSpecs = saved
	}
}
