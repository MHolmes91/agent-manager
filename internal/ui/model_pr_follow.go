package ui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/store"
	tea "github.com/charmbracelet/bubbletea"
)

// prFollow is the agent that was selected when P opened the view, and what the
// view still waits for before it puts the cursor on that agent's PR. The rail
// selection is never read again: it can move while the first read is in flight.
type prFollow struct {
	id, parentID string
	waiting      bool
	// fetched is set once a read of this visit answered, so the heads answer
	// that follows it can tell a PR that is not listed from one still loading.
	fetched bool
}

func (m *Model) prEnterFor(sess store.Session) tea.Cmd {
	cmd := m.prEnter()
	m.workspace.pr.follow = prFollow{id: sess.ID, parentID: sess.ParentID, waiting: true}
	m.prSyncSessions()
	m.prFollowApply()
	return cmd
}

// prFollowApply moves the cursor to the followed agent's PR once the rows
// have it, revealing a row that the other tab, a search or h hides, and says
// each change it made.
func (m *Model) prFollowApply() {
	pr := &m.workspace.pr
	if !pr.follow.waiting || pr.list == nil {
		return
	}
	l := pr.list
	if l.Searching() {
		pr.follow = prFollow{}
		return
	}
	key, number, ok := m.prFollowPick(pr.follow.id, pr.follow.parentID)
	if !ok {
		return
	}
	before, shown, cleared := l.View(), false, false
	res := l.Select(key)
	for range 2 {
		if res == list.Concealed {
			l.Key("h")
			shown = true
		} else if res == list.Filtered {
			l.Key("esc")
			cleared = true
		} else {
			break
		}
		res = l.Select(key)
	}
	if res != list.Selected {
		return
	}
	pr.follow = prFollow{}
	var changes []string
	for _, c := range []struct {
		on   bool
		text string
	}{{l.View() != before, "tab switched"}, {cleared, "search cleared"}, {shown, "hidden shown"}} {
		if c.on {
			changes = append(changes, c.text)
		}
	}
	if len(changes) > 0 {
		m.prSay("showing #" + strconv.Itoa(number) + ": " + strings.Join(changes, ", "))
	}
}

// prFollowSettle runs after a heads answer. Once a read of the visit has
// answered and the heads are in, a PR that is still not listed is not coming.
func (m *Model) prFollowSettle() {
	pr := &m.workspace.pr
	f := pr.follow
	if !f.waiting || !f.fetched {
		return
	}
	pr.follow = prFollow{}
	if sess, ok := m.sessionByID(f.id); ok && m.prFollowExpectsPR(sess, f.parentID) {
		m.prSay("no open PR in the list for " + sess.Name)
	}
}

// prFollowExpectsPR is whether the agent was made for a PR: it has an explicit
// link, or it carries the name a session started for a configured repo's PR
// does. A plain agent with no PR says nothing.
func (m *Model) prFollowExpectsPR(sess store.Session, parentID string) bool {
	pr := &m.workspace.pr
	names := []string{sess.Name}
	if parent, ok := m.sessionByID(parentID); ok {
		names = append(names, parent.Name)
	}
	for _, id := range []string{sess.ID, parentID} {
		if id != "" && slices.Contains(mapValues(pr.links), id) {
			return true
		}
	}
	for _, name := range names {
		for _, repo := range pr.cfg.Repos {
			base := repo.Name[strings.LastIndex(repo.Name, "/")+1:]
			if n, ok := strings.CutPrefix(name, "pr-"+base+"-"); ok && isNumber(n) {
				return true
			}
		}
	}
	return false
}

func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

func isNumber(s string) bool {
	_, err := strconv.ParseUint(s, 10, 32)
	return err == nil && s != ""
}

type prCandidate struct {
	key         string
	source      link.Source
	hidden, own bool
	number      int
}

// before is the fixed order of the pick: an explicit link before a name match
// before a checked-out head, then a row shown now before one only h shows, the
// own tab before the others tab, the highest number, and the key itself.
func (c prCandidate) before(o prCandidate) bool {
	flag := func(a, b bool) int {
		switch {
		case a == b:
			return 0
		case a:
			return -1
		}
		return 1
	}
	return cmp.Or(
		cmp.Compare(c.source, o.source),
		flag(!c.hidden, !o.hidden),
		flag(c.own, o.own),
		cmp.Compare(o.number, c.number),
		cmp.Compare(c.key, o.key),
	) < 0
}

// prFollowPick is the listed PR that resolves to the agent or to its parent
// (a terminal tab shares its agent's checkout), by prCandidate's order.
func (m *Model) prFollowPick(id, parentID string) (key string, number int, ok bool) {
	pr := &m.workspace.pr
	if pr.list == nil || id == "" {
		return "", 0, false
	}
	var best prCandidate
	for k, res := range pr.resolved {
		if res.SessionID == "" || (res.SessionID != id && res.SessionID != parentID) {
			continue
		}
		c := prCandidate{key: k, source: res.Source}
		for _, v := range []list.View{list.Own, list.Others} {
			if item, onlyH, found := pr.list.Find(v, k); found {
				c.hidden, c.own, c.number = onlyH && !pr.list.ShowHidden(), v == list.Own, item.PR.Number
				break
			}
		}
		if c.number != 0 && (!ok || c.before(best)) {
			best, ok = c, true
		}
	}
	return best.key, best.number, ok
}
