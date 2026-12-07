package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
	"github.com/YoanWai/agent-manager/internal/sessioncmd"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	tea "github.com/charmbracelet/bubbletea"
)

// prIdentity is what a prepare was started for: the row, the session its
// link resolved to, that session's launch and the configured clone. The
// cursor is no part of it, so it is the same wherever the user has moved.
type prIdentity struct {
	row, repo, session, clone string
	launch                    int64
}

func (m *Model) prIdentityOf(p domain.PR) prIdentity {
	pr := &m.workspace.pr
	who := prIdentity{row: list.RowKey(p), repo: p.Repo, session: pr.resolved[list.RowKey(p)].SessionID}
	if sess, ok := m.sessionByID(who.session); ok {
		who.launch = sess.LaunchTime().UnixNano()
	}
	who.clone = prCloneOf(pr.cfg, p.Repo)
	return who
}

func prCloneOf(cfg prconfig.Config, repo string) string {
	clone, _ := cfg.RepoByName(repo)
	return clone.Path
}

// prIdentityChanged is whether the row left the list, was relinked or its
// session relaunched, or the configured clone changed, since who was taken.
// A row that left reads as unlinked, which a session-less row also is, so
// membership is asked by key.
func (m *Model) prIdentityChanged(who prIdentity) bool {
	pr := &m.workspace.pr
	if !m.prHasRow(who.row) {
		return true
	}
	now := prIdentity{row: who.row, repo: who.repo, session: pr.resolved[who.row].SessionID, clone: prCloneOf(pr.cfg, who.repo)}
	if sess, ok := m.sessionByID(now.session); ok {
		now.launch = sess.LaunchTime().UnixNano()
	}
	return now != who
}

type prHeadsMsg struct {
	gen uint64
	// seq numbers the request in prState.headsSeq: the enter's scan and the
	// one a read starts are both of one generation, and the older may answer last.
	seq   uint64
	heads []link.Head
}

// prDiffMsg carries the generation and the PR number because the review
// runs while the view is still on: the answer is fenced like a fetch, and a
// refused one can still say which PR it was for.
type prDiffMsg struct {
	gen uint64
	// seq is the request number in prWorktreeLedger the reply answers; zero
	// for a reply no worktree request stands behind.
	seq       uint64
	sessionID string
	number    int
	notice    string
	// worktree is the throwaway PR worktree the review opens on, empty when
	// it opens on the session's own checkout.
	worktree string
	// who is the row, link, launch and clone the prepare started from.
	who prIdentity
	// root is the resolved root of the session's own checkout the review
	// was pointed at, empty on the worktree route.
	root string
	err  error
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
	m.workspace.pr.headsSeq++
	gen, seq, read, timeout := m.workspace.pr.gen, m.workspace.pr.headsSeq, prReadHeads, prHeadsTimeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		heads := read(ctx, dirs)
		// A cancelled scan returns only the directories that finished, which
		// would unlink every other session until the next scan.
		if ctx.Err() != nil {
			return nil
		}
		return prHeadsMsg{gen: gen, seq: seq, heads: heads}
	}
}

func (m *Model) prHeadsArrived(msg prHeadsMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on {
		return nil
	}
	if msg.seq < pr.appliedHeadsSeq {
		return nil
	}
	pr.appliedHeadsSeq = msg.seq
	pr.heads = msg.heads
	m.prSetData()
	m.prFollowSettle(msg.seq)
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
	pr.list.SetData(list.Data{Others: pr.others, Own: pr.own, Sessions: m.prSessions(), Hidden: pr.hidden, Busy: pr.busy, Banner: banner})
	m.prFollowApply()
	m.prRefreshCards()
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

func prResName(res link.Resolution) string {
	if res.Name == "" {
		return list.OneLine(res.SessionID)
	}
	return list.OneLine(res.Name)
}

// prLinkedArchived is whether the row's linked session is archived, which
// space restores.
func (m *Model) prLinkedArchived(p domain.PR) bool {
	sess, ok := m.sessionByID(m.workspace.pr.resolved[list.RowKey(p)].SessionID)
	return ok && sess.Archived
}

// prArchivedText names the PR row by repo and number, since the cursor may
// move before u is pressed, and promises ctrl+r only where a configured clone
// lets it start. A listed repo is already configured, so the entry is edited,
// not added again.
func prArchivedText(res link.Resolution, p domain.PR, hasClone bool) string {
	row := list.OneLine(p.Repo) + "#" + strconv.Itoa(p.Number)
	text := prResName(res) + " is archived: space restores it; u unlinks " + row + ", then "
	if hasClone {
		return text + "ctrl+r reopens this PR's own drafts (this changes the link)"
	}
	repo := list.OneLine(p.Repo)
	return text + "set path for " + repo + " in the config entry, then press r to reopen this PR's own drafts (this changes the link)"
}

// prReviewHeadsMsg answers the read of one session's checkout that a
// review press waits on. It carries what the press captured, never the
// cursor's row.
type prReviewHeadsMsg struct {
	gen   uint64
	state prRowState
	pr    domain.PR
	res   link.Resolution
	heads []link.Head
	err   error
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

// prReviewCmd is ctrl+r. A session the last scan found at the PR's head is
// reviewed at once; for any other the checkout is read afresh first, since the
// scan is old by the time an agent has run gh pr checkout, and only a session
// that read does not find at the head is reviewed on a PR worktree. A row
// with no live session, archived or none, is reviewed from the clone.
func (m *Model) prReviewCmd(s prRowState) tea.Cmd {
	pr := &m.workspace.pr
	if pr.reviewing == pr.gen {
		m.reportWarn("a PR diff is already being prepared")
		return nil
	}
	if !s.Row {
		return nil
	}
	item := s.Item
	res := pr.resolved[list.RowKey(item.PR)]
	sess, live := m.prSessionFor(item.PR)
	switch {
	case !live:
		return m.prOpenSessionlessReview(s)
	case item.PR.HeadOID == "" || m.prCheckedOut(item.PR, sess.ID):
		return m.prStartReview(sess, s)
	}
	pr.reviewing = pr.gen
	m.prSay("checking " + prResName(res) + " for #" + strconv.Itoa(item.PR.Number) + "...")
	gen, read, timeout, dir := pr.gen, prReadHeads, prHeadsTimeout, link.Dir{SessionID: sess.ID, Dir: m.sessionDir(sess)}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		heads := read(ctx, []link.Dir{dir})
		msg := prReviewHeadsMsg{gen: gen, state: s, pr: item.PR, res: res, heads: heads}
		if ctx.Err() != nil {
			msg.heads, msg.err = nil, ctx.Err()
		}
		return msg
	}
}

// prReviewHeadsArrived acts on the fresh read for the PR and session the
// press captured, while the view is still the one that asked. A read that
// failed is answered like one that found another head.
func (m *Model) prReviewHeadsArrived(msg prReviewHeadsMsg) tea.Cmd {
	pr := &m.workspace.pr
	if msg.gen != pr.gen || !pr.on {
		return nil
	}
	pr.reviewing = 0
	sess, live := m.sessionByID(msg.res.SessionID)
	switch {
	case m.effects.Quitting:
		return nil
	case !live || sess.Archived || pr.resolved[list.RowKey(msg.pr)].SessionID != sess.ID:
		m.prSay("the PR view changed: no diff was prepared")
		return nil
	case msg.err == nil && slices.ContainsFunc(msg.heads, func(h link.Head) bool {
		return h.SessionID == sess.ID && h.SHA == msg.pr.HeadOID && strings.EqualFold(h.Repo, msg.pr.Repo)
	}):
		return m.prStartReview(sess, msg.state)
	}
	return m.prReviewWorktreeCmd(msg.state, sess)
}

// prStartReview runs the review while the view is still on, so a review
// that fails leaves the user in the PR list; only a success leaves it. A
// session whose HEAD is not the PR head after all, which the scan or an
// unknown head could not tell, is reviewed on a PR worktree instead.
func (m *Model) prStartReview(sess store.Session, s prRowState) tea.Cmd {
	pr := &m.workspace.pr
	p := s.Item.PR
	pr.reviewing = pr.gen
	m.reportDone("preparing the diff for " + list.OneLine(p.Repo) + "#" + strconv.Itoa(p.Number))
	deps, gen, id, cwd, number, timeout := prReviewDeps(m.services.configDir), pr.gen, sess.ID, m.sessionDir(sess), p.Number, prReviewTimeout
	worktree, seq := m.prWorktreeJob(p, sess)
	who := m.prIdentityOf(p)
	dir, st, repo := prWorktreesDir(m.services.configDir), m.services.store, p.Repo
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		notice, root, err := prReviewFenced(ctx, deps, st, dir, seq, id, cwd, repo, number)
		if notAt := (*prdiff.NotAtHeadError)(nil); errors.As(err, &notAt) {
			return worktree(ctx)
		}
		return prDiffMsg{gen: gen, seq: seq, sessionID: id, number: number, notice: notice, root: root, who: who, err: err}
	}
}

// prReviewFenced is prdiff.ReviewFor under the worktree ledger: its fetch
// writes refs in the session's repository and its mailbox lines are writes
// too, so a request a newer one overtook must not start them. The lock is
// let go before the caller's worktree fallback, which takes it again. The
// mailbox is applied only on a later poll, so the repo (the session's own
// checkout, never a disposable worktree), base commit and scope are stored
// here too, and the review opens on the answered root without racing it.
func prReviewFenced(ctx context.Context, deps prdiff.Deps, st *store.Store, dir string, seq uint64, id, cwd, repo string, number int) (string, string, error) {
	prWorktreeLedger.Lock()
	defer prWorktreeLedger.Unlock()
	if !prWorktreeLedger.current(dir, seq) {
		return "", "", errPRSuperseded
	}
	var res prdiff.ReviewResult
	notice, err := prdiff.ReviewFor(ctx, deps, id, cwd, number, "", prdiff.ReviewOptions{Repo: repo, Result: &res})
	if err != nil {
		return "", "", err
	}
	if !prWorktreeLedger.current(dir, seq) {
		return notice, "", nil
	}
	root := uireviewsource.Canonical(res.Root)
	if st == nil {
		return "", "", errors.New("the session store is not open")
	}
	if err := st.SetReviewRepo(id, root); err != nil {
		return "", "", fmt.Errorf("review-repo: %w", err)
	}
	if err := st.SetReviewBase(id, root, res.BaseSHA); err != nil {
		return "", "", fmt.Errorf("review-base: %w", err)
	}
	if err := st.SetReviewScope(id, "branch"); err != nil {
		return "", "", fmt.Errorf("review-scope: %w", err)
	}
	return notice, root, nil
}

// prDiffArrived refuses a result under a card, since openDiff would close
// the card the user opened over the view. It keeps the PR view on beneath the
// review, so esc there comes back to the list as it was left; the view's
// answers and ticks find a base that is not the list and wait.
func (m *Model) prDiffArrived(msg prDiffMsg) tea.Cmd {
	pr := &m.workspace.pr
	current := msg.gen == pr.gen && m.prActive() && len(m.surfaces) == 0
	if msg.gen == pr.gen {
		pr.reviewing = 0
	}
	switch {
	case m.effects.Quitting, errors.Is(msg.err, errPRSuperseded), m.prOvertaken(msg.seq), m.prIdentityChanged(msg.who):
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
	if !m.prShow(sess) {
		cmd := m.nextEffectCmd()
		m.reportErr(list.OneLine(sess.Name) + " is not listed in the sidebar")
		return cmd
	}
	pr.list.SetStatus("")
	if msg.worktree != "" {
		m.prPickWorktree(sess.ID, msg.worktree)
	} else if msg.root != "" {
		m.prPickWorktree(sess.ID, msg.root)
	}
	cmd := m.openDiff()
	if m.base == baseReview {
		m.reportDone(list.OneLine(prFirstLine(msg.notice)))
	}
	return tea.Batch(cmd, m.nextEffectCmd())
}
