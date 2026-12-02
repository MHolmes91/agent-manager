package ui

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
	"github.com/YoanWai/agent-manager/internal/sessioncmd"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	tea "github.com/charmbracelet/bubbletea"
)

type prHeadsMsg struct {
	gen   uint64
	heads []link.Head
}

// prDiffMsg carries the generation and the PR number because the review
// runs while the view is still on: the answer is fenced like a fetch, and a
// refused one can still say which PR it was for.
type prDiffMsg struct {
	gen       uint64
	sessionID string
	number    int
	notice    string
	err       error
}

var (
	prHeadsTimeout  = 15 * time.Second
	prReviewTimeout = 2 * time.Minute
	prReadHeads     = link.Heads
	prReviewDeps    = func(configDir string) prdiff.Deps {
		return prdiff.Deps{Info: prdiff.GHInfo, Fetch: prdiff.Fetch, Mailbox: sessioncmd.NewMailbox(configDir)}
	}
)

func (m *Model) prHeadsCmd() tea.Cmd {
	var dirs []link.Dir
	for _, sess := range m.workspace.sessions {
		if !sess.Archived {
			dirs = append(dirs, link.Dir{SessionID: sess.ID, Dir: m.sessionDir(sess)})
		}
	}
	gen, read, timeout := m.workspace.pr.gen, prReadHeads, prHeadsTimeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		heads := read(ctx, dirs)
		// A cancelled scan returns only the directories that finished, which
		// would unlink every other session until the next scan.
		if ctx.Err() != nil {
			return nil
		}
		return prHeadsMsg{gen: gen, heads: heads}
	}
}

func (m *Model) prHeadsArrived(msg prHeadsMsg) {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on {
		return
	}
	pr.heads = msg.heads
	m.prSetData()
}

func (m *Model) prSetData() {
	pr := &m.workspace.pr
	pr.list.SetOptions(m.prOptions())
	pr.list.SetData(list.Data{Others: pr.others, Own: pr.own, Sessions: m.prSessions(), Banner: pr.banner})
}

func (m *Model) prSessions() map[string]list.SessionState {
	pr := &m.workspace.pr
	states := map[string]list.SessionState{}
	for _, items := range [][]classify.Item{pr.others, pr.own} {
		for _, item := range items {
			if sess, ok := m.prSessionFor(item.PR); ok {
				states[list.RowKey(item.PR)] = prSessionState(sess.Status)
			}
		}
	}
	return states
}

// prSessionFor matches only heads whose session is still live in the store,
// so one archived or removed since the scan is never offered. A terminal
// shares its agent's checkout, so a session with no parent is tried first.
func (m *Model) prSessionFor(pr domain.PR) (store.Session, bool) {
	var parents, children []link.Head
	for _, head := range m.workspace.pr.heads {
		sess, ok := m.sessionByID(head.SessionID)
		switch {
		case !ok || sess.Archived:
		case sess.ParentID == "":
			parents = append(parents, head)
		default:
			children = append(children, head)
		}
	}
	id, ok := link.Match(append(parents, children...), pr)
	if !ok {
		return store.Session{}, false
	}
	return m.sessionByID(id)
}

func prSessionState(st string) list.SessionState {
	switch st {
	case status.Working:
		return list.SessionWorking
	case status.Waiting, status.Errored:
		return list.SessionWaiting
	case status.Idle, status.Finished:
		return list.SessionIdle
	case status.Dead:
		return list.SessionDead
	}
	return list.SessionLive
}

// prSelectedSession is the session that has the selected PR checked out, or
// the hint that names how to get one.
func (m *Model) prSelectedSession() (store.Session, domain.PR, bool) {
	item, _, ok := m.workspace.pr.list.Selected()
	if !ok {
		return store.Session{}, domain.PR{}, false
	}
	sess, ok := m.prSessionFor(item.PR)
	if !ok {
		n := strconv.Itoa(item.PR.Number)
		m.reportErr("no session has " + list.OneLine(item.PR.Repo) + "#" + n + " checked out; run gh pr checkout " + n + " in a session")
	}
	return sess, item.PR, ok
}

// prOpen leaves the view before it moves the real rail, because focus entry
// re-checks the rail's selection and the list being clear.
func (m *Model) prOpen() tea.Cmd {
	sess, _, ok := m.prSelectedSession()
	if !ok {
		return nil
	}
	m.prLeave()
	if !m.prShow(sess) {
		return m.prShowFailed(sess)
	}
	_, cmd := m.focusSelected()
	return cmd
}

// prShow puts the real rail's cursor on sess, revealing its row as a spawn
// does when a search, the archived view, the status filter or a fold hides it.
func (m *Model) prShow(sess store.Session) bool {
	if m.focusSession(sess.ID) {
		return true
	}
	previous, ok := m.rail.Selected()
	m.queueRail(m.rail.RevealGroup(sess.Group).Mutations, 0, true)
	if m.focusSession(sess.ID) {
		return true
	}
	// RevealGroup left the cursor on the group row; a failed show must not
	// move the selection the user had.
	if ok {
		m.rail.Focus(previous)
	}
	return false
}

// prShowFailed goes back into the view, so a row the rail cannot list
// leaves the user where they pressed the key instead of on a list that
// selects nothing they asked for.
func (m *Model) prShowFailed(sess store.Session) tea.Cmd {
	cmd := tea.Batch(m.nextEffectCmd(), m.prEnter())
	m.reportErr(list.OneLine(sess.Name) + " is not listed in the sidebar")
	return cmd
}

// prReviewCmd runs the review while the view is still on, so a review that
// fails leaves the user in the PR list; only a success leaves it.
func (m *Model) prReviewCmd() tea.Cmd {
	pr := &m.workspace.pr
	if pr.reviewing == pr.gen {
		m.reportWarn("a PR diff is already being prepared")
		return nil
	}
	sess, p, ok := m.prSelectedSession()
	if !ok {
		return nil
	}
	pr.reviewing = pr.gen
	m.reportDone("preparing the diff for " + list.OneLine(p.Repo) + "#" + strconv.Itoa(p.Number))
	deps, gen, id, cwd, number, timeout := prReviewDeps(m.services.configDir), pr.gen, sess.ID, m.sessionDir(sess), p.Number, prReviewTimeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		notice, err := prdiff.Review(ctx, deps, id, cwd, number, "")
		return prDiffMsg{gen: gen, sessionID: id, number: number, notice: notice, err: err}
	}
}

// prDiffArrived refuses a result under a card, since openDiff would close
// the card the user opened over the view.
func (m *Model) prDiffArrived(msg prDiffMsg) tea.Cmd {
	pr := &m.workspace.pr
	current := msg.gen == pr.gen && m.prActive() && len(m.surfaces) == 0
	if msg.gen == pr.gen {
		pr.reviewing = 0
	}
	switch {
	case m.effects.Quitting:
		return nil
	case msg.err != nil:
		m.reportErr(list.OneLine(prFirstLine(msg.err.Error())))
		return nil
	case !current:
		m.reportWarn(fmt.Sprintf("the diff for PR %d is ready, but the PR view changed, so it was not opened", msg.number))
		return nil
	}
	sess, ok := m.sessionByID(msg.sessionID)
	if !ok || sess.Archived {
		m.reportErr(fmt.Sprintf("the session for PR %d is no longer live", msg.number))
		return nil
	}
	m.prLeave()
	if !m.prShow(sess) {
		return m.prShowFailed(sess)
	}
	cmd := m.openDiff()
	if m.base == baseReview {
		m.reportDone(list.OneLine(prFirstLine(msg.notice)))
	}
	return tea.Batch(cmd, m.nextEffectCmd())
}
