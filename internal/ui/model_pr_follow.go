package ui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	"github.com/YoanWai/agent-manager/internal/store"
	tea "github.com/charmbracelet/bubbletea"
)

// prFollow is the agent that was selected when P opened the view, and what the
// view still waits for before it puts the cursor on that agent's PR. The rail
// selection is never read again: it can move while the first read is in flight.
type prFollow struct {
	id, parentID string
	waiting      bool
	// fetched is set once a read of this visit was accepted; read holds the
	// repos that read covered, and settleSeq is the first heads request issued
	// after it. Only a reply to that request or a later one can tell a PR that
	// is not listed from one still loading.
	fetched   bool
	read      map[string]bool
	settleSeq uint64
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
	if m.effects.Quitting {
		pr.follow = prFollow{}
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

// followFetched records the accepted read: which repos it covered and the
// heads request that will start after it.
func (pr *prState) followFetched(res refresh.Result) {
	if !pr.follow.waiting {
		return
	}
	read := make(map[string]bool, len(res.Repos))
	for repo := range res.Repos {
		read[repo] = true
	}
	pr.follow.fetched, pr.follow.read, pr.follow.settleSeq = true, read, pr.headsSeq+1
}

// prFollowSettle runs after a heads answer. Once a read of the visit was
// accepted, a reply to a heads request issued after it, with every repo the
// agent's PR could be in read, shows that the PR is not listed. An older reply
// updates the heads but never settles; a partial read leaves the follow armed.
func (m *Model) prFollowSettle(seq uint64) {
	pr := &m.workspace.pr
	f := pr.follow
	if !f.waiting || !f.fetched || seq < f.settleSeq {
		return
	}
	if m.effects.Quitting {
		pr.follow = prFollow{}
		return
	}
	sess, ok := m.sessionByID(f.id)
	if !ok {
		pr.follow = prFollow{}
		return
	}
	repos, expected := m.prFollowExpected(sess, f.parentID)
	if !expected {
		repos = nil
		for _, r := range pr.cfg.Repos {
			repos = append(repos, r.Name)
		}
	}
	for _, repo := range repos {
		if !m.prFollowCovered(repo) {
			return
		}
	}
	pr.follow = prFollow{}
	if expected {
		m.prSay("no open PR in the list for " + sess.Name)
	}
}

// prFollowCovered is whether the accepted read covered repo. An entry with
// exactly that spelling is checked under it: a legacy config can hold two
// spellings of one repo, and one read must not stand in for the other. Only a
// name with no such entry maps to its configured spelling, and a name that
// maps to none was never read, so its PR is absent.
func (m *Model) prFollowCovered(repo string) bool {
	cfg, read := m.workspace.pr.cfg, m.workspace.pr.follow.read
	if slices.ContainsFunc(cfg.Repos, func(r prconfig.Repo) bool { return r.Name == repo }) {
		return read[repo]
	}
	configured, known := cfg.RepoByName(repo)
	return !known || read[configured.Name]
}

// prFollowExpected is whether the agent was made for a PR, and the repos that
// PR could be in: the repo of each explicit link it holds, or it carries the
// name a session started for a configured repo's PR does. A plain agent with
// no PR says nothing.
func (m *Model) prFollowExpected(sess store.Session, parentID string) (repos []string, ok bool) {
	pr := &m.workspace.pr
	names := []string{sess.Name}
	if parent, found := m.sessionByID(parentID); found {
		names = append(names, parent.Name)
	}
	for key, id := range pr.links {
		if id != "" && (id == sess.ID || id == parentID) {
			repo, _, _ := strings.Cut(key, "#")
			repos, ok = append(repos, repo), true
		}
	}
	for _, name := range names {
		for _, repo := range pr.cfg.Repos {
			base := repo.Name[strings.LastIndex(repo.Name, "/")+1:]
			if n, found := strings.CutPrefix(name, "pr-"+base+"-"); found && isNumber(n) {
				repos, ok = append(repos, repo.Name), true
			}
		}
	}
	return repos, ok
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
