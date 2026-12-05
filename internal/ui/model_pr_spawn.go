package ui

import (
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/action"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/store"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	"github.com/YoanWai/agent-manager/internal/ui/spawn"
	uilaunch "github.com/YoanWai/agent-manager/internal/ui/spawn/launch"
	tea "github.com/charmbracelet/bubbletea"
)

const (
	prSpawnWatchEvery = 500 * time.Millisecond
	prRescanEvery     = 2 * time.Second
	prRescanMax       = 5
	prSpawnDropped    = "the PR view changed: no session was started"
)

// prSpawnRequest is what the New Session form is prefilled with.
type prSpawnRequest struct{ name, dir, group, prompt string }

// prSpawnReadyMsg answers the clone check of a space press.
type prSpawnReadyMsg struct {
	gen, seq  uint64
	key, repo string
	req       prSpawnRequest
	cloneOK   bool
}

// prSpawnTickMsg carries the visit and the chain it belongs to, so a tick of
// an abandoned chain never runs beside the one that replaced it.
type prSpawnTickMsg struct{ gen, chain uint64 }

// prSpawnWatch follows the form this view opened for a row. There is no
// completion hook for a session the form creates, so a tick chain sees the
// form close, and when it closed on a new session named tag, re-scans the
// heads a bounded number of times so the adoption is persisted. chain only
// ever grows: ending the watch keeps it.
type prSpawnWatch struct {
	active, closed bool
	key, tag       string
	known          map[string]bool
	scans          int
	chain          uint64
}

func (w *prSpawnWatch) end() { *w = prSpawnWatch{chain: w.chain} }

func prNoClone(repo string) string {
	return `no local clone: set repos."` + repo + `".path`
}

// prComposerCuts is whether the form's prompt box would keep less of text
// than a box with no limit, which is how it measures the limit itself, and
// the limit it holds.
func prComposerCuts(text string) (bool, int) {
	capped, free := promptField(), promptField()
	free.Input.CharLimit = 0
	capped.Input.SetValue(text)
	free.Input.SetValue(text)
	return capped.Input.Value() != free.Input.Value(), capped.Input.CharLimit
}

// prStartSession is space on a row with no session: it checks the row can
// be started, then the clone, and only then opens agent-manager's New
// Session form prefilled, which is the confirmation.
func (m *Model) prStartSession(s prRowState) tea.Cmd {
	if m.workspace.pr.round.pending() {
		m.prSay(prRoundBusy)
		return nil
	}
	item := s.Item
	plan, _, err := m.prSpacePlan(item, s.View == list.Own, link.Resolution{})
	if err != nil {
		m.prSay(prSpaceError(err))
		return nil
	}
	cmd, why := m.prSpawnStart(item.PR, plan)
	if why != "" {
		m.prSay(why)
	}
	return cmd
}

// prSpawnStart numbers a request to start a session for p from plan and
// returns the clone check that answers it, or why it cannot start.
func (m *Model) prSpawnStart(p domain.PR, plan action.Plan) (tea.Cmd, string) {
	pr := &m.workspace.pr
	repo, _ := pr.cfg.RepoByName(p.Repo)
	if repo.Path == "" {
		return nil, prNoClone(p.Repo)
	}
	spawnStep, ok := prSpawnStep(plan)
	if !ok {
		return nil, prNoSession
	}
	if cut, limit := prComposerCuts(spawnStep.Prompt); cut {
		return nil, fmt.Sprintf("prompt over %d characters: shorten the PR prompt in the prr config", limit)
	}
	pr.spawnSeq++
	msg := prSpawnReadyMsg{
		gen: pr.gen, seq: pr.spawnSeq, key: list.RowKey(p), repo: p.Repo,
		req: prSpawnRequest{name: spawnStep.Name, dir: repo.Path, group: spawnStep.Group, prompt: spawnStep.Prompt},
	}
	return func() tea.Msg {
		info, err := os.Stat(msg.req.dir)
		msg.cloneOK = err == nil && info.IsDir()
		return msg
	}, ""
}

func prSpawnStep(plan action.Plan) (action.Step, bool) {
	i := slices.IndexFunc(plan.Steps, func(s action.Step) bool { return s.Kind == action.Spawn })
	if i < 0 {
		return action.Step{}, false
	}
	return plan.Steps[i], true
}

// prSpawnReady opens the form once the clone is known to be there and the
// view is as the press left it.
func (m *Model) prSpawnReady(msg prSpawnReadyMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on || msg.seq != pr.spawnSeq {
		return nil
	}
	if !msg.cloneOK {
		m.prSay(prNoClone(msg.repo))
		return nil
	}
	if !m.prActive() || len(m.surfaces) > 0 || pr.resolved[msg.key].SessionID != "" || !m.prHasRow(msg.key) {
		m.reportWarn(prSpawnDropped)
		return nil
	}
	open := m.openForm()
	f := m.form()
	if f == nil {
		return open
	}
	cmds := []tea.Cmd{open}
	// The repo's group only when the picker offers it: a group that is not
	// there stays the form's own default, and nothing is created for it.
	at := slices.IndexFunc(f.Picker.Groups, func(g spawn.GroupOption) bool { return g.SessionID == "" && g.Path == msg.req.group })
	if at > 0 && at != f.GroupIndex {
		cmds = append(cmds, m.moveGroupCursor(at-f.GroupIndex))
	}
	f.SetName(msg.req.name)
	f.TakePath(msg.req.dir)
	f.SetWorktree(true)
	m.formPromptFor().Input.SetValue(msg.req.prompt)
	cmds = append(cmds, m.formWorktreeProbeCmd(false))

	known := map[string]bool{}
	for _, sess := range m.workspace.sessions {
		known[sess.ID] = true
	}
	w := &pr.spawnWatch
	*w = prSpawnWatch{active: true, key: msg.key, tag: msg.req.name, known: known, chain: w.chain + 1}
	return tea.Batch(append(cmds, m.prSpawnTickCmd(prSpawnWatchEvery))...)
}

func (m *Model) prHasRow(key string) bool {
	return slices.ContainsFunc(m.prAllPRs(), func(p domain.PR) bool { return list.RowKey(p) == key })
}

func (m *Model) prSpawnTickCmd(d time.Duration) tea.Cmd {
	gen, chain := m.workspace.pr.gen, m.workspace.pr.spawnWatch.chain
	return prTick(d, func(time.Time) tea.Msg { return prSpawnTickMsg{gen: gen, chain: chain} })
}

// prSpawnTicked waits while the form is open, and after it closed while its
// spawn still waits on the lane. When the session it was opened for exists,
// it scans the heads now and again every two seconds, five scans in all; when
// the form closed without one nothing is left.
func (m *Model) prSpawnTicked(msg prSpawnTickMsg) tea.Cmd {
	pr := &m.workspace.pr
	w := &pr.spawnWatch
	if msg.gen != pr.gen || !pr.on || !w.active || msg.chain != w.chain {
		return nil
	}
	if m.effects.Quitting {
		w.end()
		return nil
	}
	var linked tea.Cmd
	if !w.closed {
		if m.form() != nil {
			return m.prSpawnTickCmd(prSpawnWatchEvery)
		}
		i := slices.IndexFunc(m.workspace.sessions, func(s store.Session) bool { return s.Name == w.tag && !w.known[s.ID] })
		switch {
		case i < 0 && m.prSpawnQueued(w.tag):
			return m.prSpawnTickCmd(prSpawnWatchEvery)
		case i < 0:
			w.end()
			return nil
		}
		w.closed = true
		linked = tea.Batch(m.prLinkStarted(w.key, m.workspace.sessions[i].ID), m.prRoundAdopt(m.workspace.sessions[i]))
	}
	w.scans++
	scan := m.prHeadsCmd()
	if w.scans >= prRescanMax {
		w.end()
		return tea.Batch(linked, scan)
	}
	return tea.Batch(linked, scan, m.prSpawnTickCmd(prRescanEvery))
}

// prSpawnQueued is whether the form's spawn of name still waits on the lane,
// so the session it makes does not exist yet. The job's life bounds the wait.
func (m *Model) prSpawnQueued(name string) bool {
	for _, job := range append([]*uieffects.Job{m.effects.Main.Active}, m.effects.Main.Pending...) {
		if job == nil {
			continue
		}
		if req, ok := job.Request.(uilaunch.Request); ok && req.Kind == uilaunch.Form && req.Name == name {
			return true
		}
	}
	return false
}

// prLinkStarted links the session the form made to the row it was opened
// for, as prr does after its spawn: a name match alone never would after u
// left a tombstone, or when two listed PRs share the tag. A link the row has
// since been given to another session is left alone, in the view's last
// resolve and again against the store when the write runs.
func (m *Model) prLinkStarted(key, id string) tea.Cmd {
	pr := &m.workspace.pr
	if pr.store == nil || pr.links[key] == id {
		return nil
	}
	if cur := pr.resolved[key].SessionID; cur != "" && cur != id {
		return nil
	}
	return m.prMarkCmd("", "", false, func(st prLinkStore) error {
		if cur := st.Links()[key]; cur != "" && cur != id {
			return nil
		}
		return st.SetLink(key, id)
	})
}
