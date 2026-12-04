package ui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/YoanWai/agent-manager/internal/deps"
	"github.com/YoanWai/agent-manager/internal/git"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
	"github.com/YoanWai/agent-manager/internal/store"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	uisettings "github.com/YoanWai/agent-manager/internal/ui/settings"
	tea "github.com/charmbracelet/bubbletea"
)

// prSessionless is a PR review with no session behind it: a synthetic
// target id over a throwaway worktree of the configured clone. key is the
// row's, and path the worktree's resolved path, which the review rows are
// keyed by. epoch is the prepare's count in prWorktreeLedger.
type prSessionless struct {
	id, key, repo string
	n             int
	path          string
	open          bool
	epoch         uint64
}

type prSessionlessMsg struct {
	gen    uint64
	target prSessionless
	err    error
}

type prSessionlessClearedMsg struct{ err error }

// prReviewLaunch is the synthetic session's whole identity:
// handleReviewPreferences drops an answer whose session was created,
// launched or socketed differently, so none of them may ever move.
var prReviewLaunch = time.Unix(0, 0).UTC()

// prLedger serializes the commands that prepare or clear PR worktrees.
// Every prepare sweeps the directory and rewrites its target's review rows,
// so a clear started at an earlier close leaves alone what a later prepare
// made: dirs counts the prepares of each directory, rows names the one that
// last wrote each target's rows. Callers hold the lock.
type prLedger struct {
	sync.Mutex
	dirs, rows map[string]uint64
}

var prWorktreeLedger = &prLedger{dirs: map[string]uint64{}, rows: map[string]uint64{}}

// prepared counts a prepare that made a worktree in dir and is about to
// write id's rows.
func (l *prLedger) prepared(dir, id string) uint64 {
	l.dirs[dir]++
	l.rows[dir+"\x00"+id] = l.dirs[dir]
	return l.dirs[dir]
}

// cleared reports whether epoch's prepare was the last to write id's rows,
// and forgets it.
func (l *prLedger) cleared(dir, id string, epoch uint64) bool {
	row := dir + "\x00" + id
	if l.rows[row] != epoch {
		return false
	}
	delete(l.rows, row)
	return true
}

func prReviewID(repo string, n int) (string, error) {
	if err := prdiff.ValidRepo(repo); err != nil {
		return "", err
	}
	if n <= 0 {
		return "", fmt.Errorf("invalid PR number %d", n)
	}
	return "pr:" + repo + "#" + strconv.Itoa(n), nil
}

func prSyntheticSession(t prSessionless) store.Session {
	return store.Session{ID: t.id, Name: list.OneLine(t.repo) + "#" + strconv.Itoa(t.n), Cwd: t.path, CreatedAt: prReviewLaunch}
}

// prReviewSession is what diffSession answers for the open PR review, whose
// id matches no session.
func (m *Model) prReviewSession() (store.Session, bool) {
	t := m.workspace.pr.review
	if !t.open || m.review.SessionID() != t.id {
		return store.Session{}, false
	}
	return prSyntheticSession(t), true
}

// prOpenSessionlessReview is ctrl+r on a row with no session to review for:
// the diff opens on a throwaway worktree of the configured clone, under a
// target of the PR's own.
func (m *Model) prOpenSessionlessReview(s prRowState) tea.Cmd {
	pr := &m.workspace.pr
	p := s.Item.PR
	clone, _ := pr.cfg.RepoByName(p.Repo)
	if clone.Path == "" {
		m.prSay(prNoClone(p.Repo))
		return nil
	}
	id, err := prReviewID(p.Repo, p.Number)
	if err != nil {
		m.prSay(err.Error())
		return nil
	}
	pr.reviewing = pr.gen
	m.reportDone("preparing a worktree for " + list.OneLine(p.Repo) + "#" + strconv.Itoa(p.Number))
	w := prWorktreeWork{
		deps: prReviewDeps(m.services.configDir), store: m.services.store, configDir: m.services.configDir,
		clone: clone.Path, repo: p.Repo, number: p.Number, sessionID: id, storeRepo: true,
	}
	target := prSessionless{id: id, key: list.RowKey(p), repo: p.Repo, n: p.Number}
	gen, timeout := pr.gen, prReviewTimeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		msg := prSessionlessMsg{gen: gen, target: target}
		msg.target.path, msg.target.epoch, msg.err = w.run(ctx)
		return msg
	}
}

// prSessionlessArrived opens the review under the same fences as
// prDiffArrived. An answer that does not open leaves what it made to the
// clear.
func (m *Model) prSessionlessArrived(msg prSessionlessMsg) tea.Cmd {
	pr := &m.workspace.pr
	current := msg.gen == pr.gen && m.prActive() && len(m.surfaces) == 0
	if msg.gen == pr.gen {
		pr.reviewing = 0
	}
	t := msg.target
	if t.path != "" && (msg.err != nil || !current || m.effects.Quitting) {
		pr.reviewDone = append(pr.reviewDone, t)
	}
	switch {
	case m.effects.Quitting:
		return nil
	case msg.err != nil:
		m.reportErr(list.OneLine(prErrText(msg.err)))
		return nil
	case !current:
		m.reportWarn(fmt.Sprintf("the diff for PR %d is ready, but the PR view changed, so it was not opened", t.n))
		return nil
	}
	pr.list.SetStatus("")
	t.open = true
	pr.review = t
	cmd := m.prOpenSessionlessDiff(t)
	if m.base != baseReview {
		pr.review = prSessionless{}
		pr.reviewDone = append(pr.reviewDone, t)
		return nil
	}
	m.reportDone(fmt.Sprintf("PR %d: showing the full PR diff in a throwaway worktree of the configured clone", t.n))
	return cmd
}

// prOpenSessionlessDiff is openDiffWithReader for the PR's own target,
// which is no rail row.
func (m *Model) prOpenSessionlessDiff(t prSessionless) tea.Cmd {
	if m.services.gitDrv == nil {
		m.reportErr("git not found in PATH, " + deps.Hint("git"))
		return nil
	}
	sess := prSyntheticSession(t)
	preferred, picked := m.ledger.lifecycle.PickedRepos[sess.ID]
	m.reviewNav.Set(uireviewsource.Return{Kind: uireviewsource.ReturnList})
	m.clearSurfaces()
	m.base = baseReview
	m.clearErr()
	request := m.review.Open(uireviewsource.Target(sess), git.ScopeUncommitted, preferred)
	return uireviewsource.PreferencesCmd(m.services.store, sess, request, preferred, picked, uisettings.ReviewScopeSetting)
}

// prReviewFollow notices the PR review closing, however it closed, on the
// first message routed after it.
func (m *Model) prReviewFollow() {
	pr := &m.workspace.pr
	if !pr.review.open || (m.base == baseReview && m.review.SessionID() == pr.review.id) {
		return
	}
	delete(m.ledger.lifecycle.PickedRepos, pr.review.id)
	pr.reviewDone = append(pr.reviewDone, pr.review)
	pr.review = prSessionless{}
}

// prReviewClear clears each closed PR review once the effect lane holds no
// write of its own: the review saves its comments there, and a clear read
// before one lands could delete a draft.
func (m *Model) prReviewClear() tea.Cmd {
	pr := &m.workspace.pr
	var cmds []tea.Cmd
	kept := pr.reviewDone[:0]
	for _, t := range pr.reviewDone {
		if m.prReviewWriting(t.id) {
			kept = append(kept, t)
			continue
		}
		cmds = append(cmds, m.prClearCmd(t))
	}
	pr.reviewDone = kept
	return tea.Batch(cmds...)
}

func (m *Model) prReviewWriting(id string) bool {
	return slices.ContainsFunc(append([]*uieffects.Job{m.effects.Main.Active}, m.effects.Main.Pending...), func(job *uieffects.Job) bool {
		if job == nil {
			return false
		}
		change, ok := job.Request.(uireviewsource.Change)
		return ok && change.TargetID == id
	})
}

func (m *Model) prClearCmd(t prSessionless) tea.Cmd {
	d, st, dir, timeout := prReviewDeps(m.services.configDir), m.services.store, filepath.Join(m.services.configDir, "pr", "worktrees"), prReviewTimeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		prWorktreeLedger.Lock()
		defer prWorktreeLedger.Unlock()
		var errs []error
		if st != nil && prWorktreeLedger.cleared(dir, t.id, t.epoch) {
			errs = append(errs, prDropReviewRows(st, t.id, t.path))
		}
		if prWorktreeLedger.dirs[dir] == t.epoch {
			errs = append(errs, prdiff.SweepWorktrees(ctx, d, dir))
		}
		return prSessionlessClearedMsg{err: errors.Join(errs...)}
	}
}

// prDropReviewRows deletes the target's review rows, keeping its comments
// while any is a draft: drafts wait under the PR's id until a round is
// delivered.
func prDropReviewRows(st *store.Store, id, key string) error {
	state, err := st.ReviewState(id, key)
	if err != nil {
		return err
	}
	errs := []error{st.SetReviewRepo(id, ""), st.SetReviewBase(id, key, ""), st.SetReviewScope(id, "")}
	if !slices.ContainsFunc(state.Comments, func(c store.ReviewComment) bool { return c.Round == 0 }) {
		errs = append(errs, st.SetReviewState(id, key, store.ReviewState{}))
	}
	return errors.Join(errs...)
}

func (m *Model) prSessionlessCleared(msg prSessionlessClearedMsg) {
	if msg.err != nil && !m.effects.Quitting {
		m.reportWarn("clearing the PR review: " + list.OneLine(prErrText(msg.err)))
	}
}
