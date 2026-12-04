package ui

import (
	"slices"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/keybind"
	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	uinotices "github.com/YoanWai/agent-manager/internal/ui/notices"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

// prKeySpec is one key of the PR view. The footer, the ? help, prKey and the
// parity test all read the same table, so a hint shows only while its key
// works.
type prKeySpec struct {
	Key, Label string
	Row        bool
	Write      bool
	Show       func(s prRowState) bool
	Run        func(m *Model, s prRowState) (tea.Cmd, bool)

	// Actions are list actions whose bound keys press the spec; the footer
	// names the first one's key. Also are literal key names that press it.
	Actions []string
	Also    []string
	Help    string
	HelpKey string
	// LabelFor is the label where it varies with the row or the screen; an
	// empty one keeps a working key out of the footer.
	LabelFor func(s prRowState) string
	// FooterKey names the pair where the key's own name would not.
	FooterKey func(m *Model, s prRowState) string
	// Alert paints the pair as the screen tier's alert.
	Alert func(s prRowState) bool
	// Gesture is a pair a click does not press: the rows and the wheel do,
	// and the keyboard alone does while a search is being typed.
	Gesture bool
	// Typing keys work only while a search is typed, and every other key
	// only outside it: typed text is never a command.
	Typing bool
	// HelpOnly keys work without a footer pair, as in prr.
	HelpOnly bool
	// Refuse is what a key says when the state does not offer it, empty
	// for a key that then does nothing.
	Refuse func(s prRowState) string
}

// prRowState is what decides which keys work: the selected row, the view
// and the screen around it. Key and Action are the key being pressed.
type prRowState struct {
	Key, Action string

	View       list.View
	Row        bool
	Item       classify.Item
	Session    list.SessionState
	HasSession bool
	Draft      bool
	Open       bool
	Rerunnable bool
	// Busy is a write in flight on the row, which a second one waits for.
	Busy     bool
	Handled  bool
	Hidden   bool
	ReadOnly bool
	// Running is whether the linked session's agent is alive, which tells
	// an archived session that needs a revive from one that does not.
	Running bool
	// Clone is whether the PR's repo has a configured clone, which ctrl+r
	// reviews from when no session is live.
	Clone bool

	ShowHidden bool
	// Searching is a query being typed; Query is the one applied or typed.
	Searching bool
	// Concealed counts both views, since h shows and hides both at once.
	Concealed  int
	Rows       int
	Query      string
	FullLayout bool
	// Messages is the messages chip's label, empty while there is none;
	// Unread makes it the tier's alert.
	Messages string
	Unread   bool
	// Env is what a write is gated by besides the row.
	Env prWriteEnv
}

// prSpecs is the table every reader takes, so a test can read it as it will
// be once later keys have landed. It is set in init because a key that
// queues a lifecycle run reaches the footer, which reads the table.
var prSpecs func() []prKeySpec

func init() { prSpecs = prKeySpecs }

func (s prKeySpec) label(st prRowState) string {
	if s.LabelFor != nil {
		return s.LabelFor(st)
	}
	return s.Label
}

func (s prKeySpec) works(st prRowState) bool {
	return s.Run != nil && s.Typing == st.Searching && s.Show(st) && !(s.Write && st.ReadOnly)
}

func prKeySpecs() []prKeySpec {
	always := func(prRowState) bool { return true }
	row := func(s prRowState) bool { return s.Row }
	linked := func(s prRowState) bool { return s.Row && s.HasSession }
	moves := func(s prRowState) bool { return s.Rows > 1 }
	listKey := func(m *Model, s prRowState) (tea.Cmd, bool) {
		return nil, m.workspace.pr.list.Key(s.Key).Intent == list.Redraw
	}
	specs := []prKeySpec{
		{Key: "enter", Label: "focus", Row: true, Actions: []string{keybind.Open, keybind.Attach}, Also: []string{"enter", "right"},
			Show: linked, Run: prRunOpen, LabelFor: prEnterLabel, Refuse: prNoSessionRefuse,
			Help: "focus the session linked to this PR (attach when it is archived)"},
		{Key: "space", Label: "send", Row: true, Also: []string{"space"}, Show: row, Run: prRunSpace, LabelFor: prSpaceLabel,
			Help: "start a session for this PR in the New Session form, or send its prompt to its session, reviving or restoring it first when needed (enter sends, esc cancels)"},
		{Key: "ctrl+r", Label: "review", Row: true, Actions: []string{keybind.Review}, Also: []string{"ctrl+r"},
			Show: prReviews, Run: prRunReview, Refuse: prNoCloneRefuse,
			Help: "review this PR's diff for its session, on a throwaway worktree when the session does not have it checked out, or from the configured clone when no session is live"},
		{Key: "o", Label: "open", Row: true, Show: row, Run: prRunBrowser, Help: "open in browser"},
		{Key: "l", Label: "link", Row: true, Show: row, Run: prRunLink, Help: "link to an existing session"},
		{Key: "u", Label: "unlink", Row: true, Show: linked, Run: prRunUnlink, Refuse: prNoLink, Help: "unlink the session"},
		{Key: "a", Label: "approve", Row: true, Write: true, Show: func(s prRowState) bool { return prOthers(s) && !s.Busy },
			Run: prRunWriteKey("a"), Refuse: prWriteRefuse("a"), Help: "approve this PR (y confirms)"},
		{Key: "C", Label: "request changes", Row: true, Write: true, Show: func(s prRowState) bool { return prOthers(s) && !s.Busy },
			Run: prRunWriteKey("C"), Refuse: prWriteRefuse("C"), Help: "request changes on this PR with the configured message (y posts)"},
		{Key: "R", Label: "re-request", Row: true, Write: true, Show: func(s prRowState) bool { return s.Row && s.View == list.Own && !s.Draft && !s.Busy },
			Run: prRunWriteKey("R"), Refuse: prWriteRefuse("R"),
			Help: "re-request review (b cycles humans, humans+bots, bots only; bots only means bots that already reviewed; y confirms)"},
		{Key: "m", Label: "merge", Row: true, Write: true, Show: func(s prRowState) bool { return s.Row && !s.Draft && !s.Busy },
			Run: prRunWriteKey("m"), Refuse: prWriteRefuse("m"),
			Help: "merge (t toggles the mode for this merge; f Re-run CI first, then merges only on the merge queue; y confirms)"},
		{Key: "f", Label: "Re-run CI", Row: true, Write: true, Show: func(s prRowState) bool { return s.Row && s.Rerunnable && !s.Busy },
			Run: prRunWriteKey("f"), Refuse: prWriteRefuse("f"),
			Help: "Re-run CI: re-run the failed GitHub Actions runs of the head commit (y confirms)"},
		{Key: "x", Label: "close", Row: true, Write: true, Show: func(s prRowState) bool { return s.Row && s.Open && !s.Busy },
			Run: prRunWriteKey("x"), Refuse: prWriteRefuse("x"), Help: "close this PR (y confirms; it can be reopened)"},
		{Key: "c", Label: "checks", Row: true, Show: row, Run: prRunChecks,
			Help: "CI checks popup: x closes; re-run: enter job, f failed, r all; open: o job page, O workflow run"},
		{Key: "d", Label: "handled", Row: true, Show: row, Run: prRunHandled, LabelFor: func(s prRowState) string {
			if s.Handled {
				return "unhandle"
			}
			return "handled"
		}, Help: "mark this PR handled at its latest activity, hidden behind h until something new happens; d again clears it"},
		{Key: "H", Label: "hide", Row: true, Show: row, Run: prRunHide, LabelFor: func(s prRowState) string {
			if s.Hidden {
				return "unhide"
			}
			return "hide"
		}, Help: "hide this PR until you unhide it, unhide a hidden one (saved)"},

		{Key: "M", Label: "messages", Actions: []string{keybind.Messages}, Show: always,
			LabelFor: func(s prRowState) string { return s.Messages }, Alert: func(s prRowState) bool { return s.Unread },
			Run: func(m *Model, _ prRowState) (tea.Cmd, bool) { m.openNotices(""); return nil, true }, Help: "messages"},
		{Key: "esc", Label: "back", Also: []string{"esc"}, Show: always, FooterKey: prEscKey, Run: prRunBack,
			LabelFor: func(s prRowState) string {
				if s.Query != "" {
					return "clear"
				}
				return "back"
			}, Help: "clear an applied search, or back to the session list"},
		{Key: "P", Label: "back", Actions: []string{keybind.PRView}, Show: always, Run: prRunBack,
			LabelFor: func(s prRowState) string {
				if s.Query != "" {
					return "back"
				}
				return ""
			}, Help: "back to the session list"},
		{Key: "r", Label: "refresh", Show: always, Run: func(m *Model, _ prRowState) (tea.Cmd, bool) { return m.prRefresh(), true },
			Help: "refresh now: read the config again, then every PR"},
		{Key: "tab", Label: "view", Also: []string{"tab", "1", "2"}, HelpKey: "tab 1 2", Show: always, Run: listKey,
			Help: "switch view: 1 others' PRs, 2 my PRs"},
		{Key: "/", Label: "search", Show: always, Run: listKey, Help: "search: type to filter, enter applies, esc clears"},
		{Key: "n/N", Label: "next/prev", Also: []string{"n", "N"}, Show: func(s prRowState) bool { return s.Query != "" && s.Rows > 1 },
			Run: listKey, Help: "next, previous match"},
		{Key: "h", Label: "show hidden", Show: func(s prRowState) bool { return s.ShowHidden || s.Concealed > 0 }, Run: listKey,
			Refuse: func(prRowState) string { return "nothing hidden" },
			LabelFor: func(s prRowState) string {
				if s.ShowHidden {
					return "hide hidden"
				}
				return "show hidden (" + strconv.Itoa(s.Concealed) + ")"
			}, Help: "show or hide hidden PRs (dimmed), WAITING ON AUTHOR and HANDLED"},
		{Key: "up", Label: "navigate", Actions: []string{keybind.Up, keybind.Down}, Also: []string{"k", "up", "j", "down"}, Gesture: true,
			FooterKey: func(m *Model, _ prRowState) string {
				return strings.TrimSpace(m.listGlyph(keybind.Up) + " " + m.listGlyph(keybind.Down))
			}, Show: moves, Run: prRunMove, Help: "move up, down (wraps at the ends)"},
		{Key: "g g", Label: "top", Also: []string{"g"}, HelpOnly: true, Show: moves,
			Run: func(m *Model, _ prRowState) (tea.Cmd, bool) { m.workspace.pr.list.Key("g"); return nil, true }, Help: "top"},
		{Key: "G", Label: "bottom", HelpOnly: true, Show: moves, Run: listKey, Help: "bottom"},
		{Key: "ctrl+d", Label: "half page down", HelpOnly: true, Show: moves, Run: listKey, Help: "half page down"},
		{Key: "ctrl+u", Label: "half page up", HelpOnly: true, Show: moves, Run: listKey, Help: "half page up"},
		{Key: "?", Label: "help", Actions: []string{keybind.Help}, Show: always,
			Run: func(m *Model, _ prRowState) (tea.Cmd, bool) { m.openPRHelp(); return nil, true }, Help: "open or close this help"},
		{Key: "s", Label: "settings", Actions: []string{keybind.Settings}, Show: always,
			Run: func(m *Model, _ prRowState) (tea.Cmd, bool) { return m.openSettings(), true }, Help: "settings"},
		{Key: "q", Label: "quit", Actions: []string{keybind.Quit}, Show: always,
			Run: func(m *Model, _ prRowState) (tea.Cmd, bool) { _, cmd := m.requestQuit(); return cmd, true }, Help: "quit (sessions keep running)"},
		{Key: "ctrl+]", Label: "resize", Actions: []string{keybind.Resize}, Show: func(s prRowState) bool { return !s.FullLayout },
			Run: func(m *Model, _ prRowState) (tea.Cmd, bool) { _, cmd := m.enterResizeMode(); return cmd, true }, Help: "resize the split"},
	}
	return append(specs, prTypingSpecs()...)
}

// prNoSessionRefuse is what enter says on a row with no session.
func prNoSessionRefuse(s prRowState) string {
	if !s.Row {
		return ""
	}
	return prNoSession
}

// prReviews is whether ctrl+r has a tree to diff: the linked session's, or,
// with no live session, the configured clone's.
func prReviews(s prRowState) bool {
	return s.Row && (s.Clone || (s.HasSession && s.Session != list.SessionArchived))
}

func prNoCloneRefuse(s prRowState) string {
	if !s.Row {
		return ""
	}
	return prNoClone(list.OneLine(s.Item.PR.Repo))
}

// prEnterLabel names what enter does with the row's session.
func prEnterLabel(s prRowState) string {
	if s.Session == list.SessionArchived {
		return "attach"
	}
	return "focus"
}

func prOthers(s prRowState) bool { return s.Row && s.View == list.Others }

// prSpaceLabel names the steps space takes for the row, as prr's footer does.
func prSpaceLabel(s prRowState) string {
	switch s.Session {
	case list.SessionNone:
		return "start"
	case list.SessionDead:
		return "revive+send"
	case list.SessionArchived:
		if s.Running {
			return "restore+send"
		}
		return "restore+revive+send"
	}
	return "send"
}

func prRunOpen(m *Model, _ prRowState) (tea.Cmd, bool) {
	if m.workspace.pr.list.Key("enter").Intent != list.Open {
		return nil, false
	}
	return m.prOpen(), true
}

func prRunReview(m *Model, s prRowState) (tea.Cmd, bool) {
	if m.workspace.pr.list.Key("ctrl+r").Intent != list.Review {
		return nil, false
	}
	return m.prReviewCmd(s), true
}

func prRunMove(m *Model, s prRowState) (tea.Cmd, bool) {
	dir := "up"
	if s.Action == keybind.Down || s.Key == "j" || s.Key == "down" {
		dir = "down"
	}
	m.workspace.pr.list.Key(dir)
	return nil, true
}

func (m *Model) prRowState() prRowState {
	l := m.workspace.pr.list
	s := prRowState{
		View: l.View(), ShowHidden: l.ShowHidden(), Searching: l.Searching(), Query: l.Query(), Concealed: l.ConcealedCount(list.Others) + l.ConcealedCount(list.Own), Rows: l.Visible(),
		ReadOnly: m.prReadOnly(), FullLayout: m.prefs.fullLayout,
	}
	if glyph, label := m.messagesAlert(); glyph != "" {
		s.Messages, s.Unread = label, label != messagesReadLabel
	}
	item, sess, ok := l.Selected()
	if !ok {
		return s
	}
	s.Row, s.Item, s.Session, s.HasSession = true, item, sess, sess != list.SessionNone
	s.Running = m.workspace.pr.resolved[list.RowKey(item.PR)].Running
	s.Draft, s.Open, s.Rerunnable = item.PR.IsDraft, prIsOpen(item.PR.State), prRerunnable(item.PR)
	s.Busy = m.workspace.pr.busy[list.RowKey(item.PR)] != ""
	s.Handled, s.Hidden = item.State == classify.Handled, l.SelectedHidden()
	s.Env = m.prWriteEnvFor(item.PR)
	clone, _ := m.workspace.pr.cfg.RepoByName(item.PR.Repo)
	s.Clone = clone.Path != ""
	return s
}

// prSpecFor resolves a key as prKey always has: a bound list action first,
// then the literal name.
func prSpecFor(specs []prKeySpec, name, action string) (prKeySpec, bool) {
	if action != "" {
		for _, spec := range specs {
			if slices.Contains(spec.Actions, action) {
				return spec, true
			}
		}
	}
	for _, spec := range specs {
		if slices.Contains(spec.Also, name) || (len(spec.Also) == 0 && len(spec.Actions) == 0 && spec.Key == name) {
			return spec, true
		}
	}
	return prKeySpec{}, false
}

func (m *Model) prFooterKey(spec prKeySpec, s prRowState) string {
	switch {
	case spec.FooterKey != nil:
		return spec.FooterKey(m, s)
	case len(spec.Actions) > 0:
		return m.listGlyph(spec.Actions[0])
	}
	return spec.Key
}

// prHelpKey names every key that presses the spec, bound or literal.
func (m *Model) prHelpKey(spec prKeySpec) string {
	if spec.HelpKey != "" {
		return spec.HelpKey
	}
	if len(spec.Actions) == 0 {
		return spec.Key
	}
	drawn := m.prefs.glyphMode.Effective() == presentation.GlyphModeAdvanced
	var names []string
	add := func(name string) {
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	for _, action := range spec.Actions {
		for _, key := range m.services.listKeys.Binding(action).Keys() {
			add(presentation.KeyLabel(m.prefs.glyphMode, keybind.Keys(key).Text("", drawn)))
		}
	}
	for _, name := range spec.Also {
		if key, err := keybind.Parse(name); err == nil {
			name = keybind.Keys(key).Text("", drawn)
		}
		add(presentation.KeyLabel(m.prefs.glyphMode, name))
	}
	return strings.Join(names, " ")
}

// prTiersFor is prr's footer: the row's keys, then the screen's.
func (m *Model) prTiersFor(specs []prKeySpec, s prRowState) []legendSection {
	rows := legendSection{Title: "PR"}
	view := legendSection{Title: "View", Quiet: true}
	if s.Searching {
		view = legendSection{Title: prSearchTitle}
	}
	for _, spec := range specs {
		if spec.HelpOnly || !spec.works(s) {
			continue
		}
		pair := [2]string{list.OneLine(m.prFooterKey(spec, s)), list.OneLine(spec.label(s))}
		switch {
		case pair[0] == "" || pair[1] == "":
		case spec.Alert != nil && spec.Alert(s):
			view.Alerts = append(view.Alerts, pair)
		case spec.Row:
			rows.Pairs = append(rows.Pairs, pair)
			rows.ActionPairs = append(rows.ActionPairs, !spec.Gesture)
		default:
			view.Pairs = append(view.Pairs, pair)
			view.ActionPairs = append(view.ActionPairs, !spec.Gesture)
		}
	}
	if s.Searching {
		return []legendSection{view}
	}
	return []legendSection{rows, view}
}

// prRefConcealed stands in for any count h can name, so a count that gains
// a digit never makes the footer taller than its reference.
const prRefConcealed = 999

// prRefStates are every row and every screen the footer can show, the
// screens once per messages chip.
func (m *Model) prRefStates() (rows []prRowState, screens [][]prRowState) {
	for _, view := range []list.View{list.Others, list.Own} {
		for _, sess := range []list.SessionState{list.SessionNone, list.SessionLive, list.SessionDead, list.SessionArchived} {
			for bits := range 1 << 7 {
				bit := func(i int) bool { return bits&(1<<i) != 0 }
				if bit(6) && sess != list.SessionArchived {
					continue
				}
				rows = append(rows, prRowState{
					View: view, Row: true, Session: sess, HasSession: sess != list.SessionNone,
					Draft: bit(0), Open: bit(1), Rerunnable: bit(2), Handled: bit(3), Hidden: bit(4), ReadOnly: bit(5), Running: bit(6),
				})
			}
		}
	}
	for _, msg := range []prRowState{{Messages: uinotices.FeedPendingText, Unread: true}, {Messages: messagesReadLabel}} {
		var variant []prRowState
		for _, shown := range []bool{false, true} {
			for _, concealed := range []int{0, prRefConcealed} {
				for _, query := range []string{"", "query"} {
					s := msg
					s.ShowHidden, s.Concealed, s.Rows, s.Query, s.FullLayout = shown, concealed, 2, query, m.prefs.fullLayout
					variant = append(variant, s)
				}
			}
		}
		screens = append(screens, variant)
	}
	return rows, screens
}

// prLegendRefs joins the footer's height reference, so moving the cursor
// or toggling the view never changes the footer's rows and with them every
// session's pane. Each tier is the union of its keys over every state, each
// at its widest label: a footer wraps by whole keys, so no state's tier
// takes more rows than that union.
func (m *Model) prLegendRefs() [][]legendSection {
	pr := &m.workspace.pr
	specs := prSpecs()
	var key strings.Builder
	key.WriteString(strconv.FormatBool(m.prefs.fullLayout) + string(m.prefs.glyphMode))
	for _, spec := range specs {
		key.WriteString("\x00" + m.prFooterKey(spec, prRowState{}) + strconv.FormatBool(spec.Run != nil))
	}
	if pr.refKey == key.String() {
		return pr.refs
	}
	rowStates, screens := m.prRefStates()
	rows := m.prUnionTier(specs, rowStates, 0)
	pr.refs = nil
	for _, states := range screens {
		pr.refs = append(pr.refs, []legendSection{rows, m.prUnionTier(specs, states, 1)})
	}
	pr.refs = append(pr.refs, []legendSection{m.prTypingTier(specs)})
	pr.refKey = key.String()
	return pr.refs
}

func (m *Model) prUnionTier(specs []prKeySpec, states []prRowState, tier int) legendSection {
	// A key whose pair names it differently by state, as esc does, holds each
	// of its names, each at its widest label.
	widest := make([][][2]string, len(specs))
	alert := make([]bool, len(specs))
	for _, s := range states {
		for i, spec := range specs {
			if spec.HelpOnly || spec.Row != (tier == 0) || !spec.works(s) {
				continue
			}
			pair := [2]string{list.OneLine(m.prFooterKey(spec, s)), list.OneLine(spec.label(s))}
			alert[i] = alert[i] || (spec.Alert != nil && spec.Alert(s))
			if pair[0] == "" || pair[1] == "" {
				continue
			}
			at := slices.IndexFunc(widest[i], func(p [2]string) bool { return p[0] == pair[0] })
			switch {
			case at < 0:
				widest[i] = append(widest[i], pair)
			case ansi.StringWidth(pair[1]) > ansi.StringWidth(widest[i][at][1]):
				widest[i][at] = pair
			}
		}
	}
	out := legendSection{Title: "PR"}
	if tier == 1 {
		out = legendSection{Title: "View", Quiet: true}
	}
	for i, spec := range specs {
		for _, pair := range widest[i] {
			if alert[i] {
				out.Alerts = append(out.Alerts, pair)
				continue
			}
			out.Pairs = append(out.Pairs, pair)
			out.ActionPairs = append(out.ActionPairs, !spec.Gesture)
		}
	}
	return out
}
