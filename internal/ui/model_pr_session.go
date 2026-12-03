package ui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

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

func (m *Model) prHeadsArrived(msg prHeadsMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on {
		return nil
	}
	pr.heads = msg.heads
	m.prSetData()
	return m.prLinkCmd()
}

func (m *Model) prSetData() {
	pr := &m.workspace.pr
	m.prResolve()
	banner := pr.banner
	if pr.stateWarn != "" {
		banner.Warnings = append(slices.Clone(banner.Warnings), pr.stateWarn)
	}
	pr.list.SetOptions(m.prOptions())
	pr.list.SetData(list.Data{Others: pr.others, Own: pr.own, Sessions: m.prSessions(), Hidden: pr.hidden, Banner: banner})
}

// prSessionFor offers only a session still live in the store, so one
// archived or removed since the last resolve is never opened.
func (m *Model) prSessionFor(pr domain.PR) (store.Session, bool) {
	r := m.workspace.pr.resolved[list.RowKey(pr)]
	if r.SessionID == "" {
		return store.Session{}, false
	}
	sess, ok := m.sessionByID(r.SessionID)
	if !ok || sess.Archived {
		return store.Session{}, false
	}
	return sess, true
}

// prCheckedOut is whether the last scan found sess at the head of pr.
func (m *Model) prCheckedOut(p domain.PR, id string) bool {
	return p.HeadOID != "" && slices.ContainsFunc(m.workspace.pr.heads, func(h link.Head) bool {
		return h.SessionID == id && h.SHA == p.HeadOID && strings.EqualFold(h.Repo, p.Repo)
	})
}

// prReviewSession is the session to review the selected PR in, or the
// refusal that says how to get one, with the scan that would show a checkout
// made since the last one.
func (m *Model) prReviewSession() (store.Session, domain.PR, tea.Cmd, bool) {
	item, _, ok := m.workspace.pr.list.Selected()
	if !ok {
		return store.Session{}, domain.PR{}, nil, false
	}
	res := m.workspace.pr.resolved[list.RowKey(item.PR)]
	if res.SessionID == "" {
		m.prSay(prNoSession)
		return store.Session{}, item.PR, nil, false
	}
	sess, live := m.prSessionFor(item.PR)
	if live && m.prCheckedOut(item.PR, sess.ID) {
		return sess, item.PR, nil, true
	}
	n := strconv.Itoa(item.PR.Number)
	name := res.Name
	if name == "" {
		name = res.SessionID
	}
	m.prSay("#" + n + " is not checked out in " + list.OneLine(name) + " yet: ask the agent to run gh pr checkout " + n + " --detach")
	return store.Session{}, item.PR, m.prHeadsCmd(), false
}

// prOpen is enter: it leaves the view before it moves the real rail, because
// focus entry re-checks the rail's selection and the list being clear. An
// archived session is attached, as the session list does, and a dead one is
// focused with the hint that space brings it back.
func (m *Model) prOpen() tea.Cmd {
	item, _, ok := m.workspace.pr.list.Selected()
	if !ok {
		return nil
	}
	sess, ok := m.sessionByID(m.workspace.pr.resolved[list.RowKey(item.PR)].SessionID)
	if !ok {
		m.prSay(prNoSession)
		return nil
	}
	m.prLeave()
	if sess.Archived {
		m.clearErr()
		return m.attachCmd(sess.ID)
	}
	if !m.prShow(sess) {
		return m.prShowFailed(sess)
	}
	_, cmd := m.focusSelected()
	if sess.Status == status.Dead {
		m.reportWarn(prDeadFocus)
	}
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
	sess, p, scan, ok := m.prReviewSession()
	if !ok {
		return scan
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
