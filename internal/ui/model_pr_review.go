package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
	"github.com/YoanWai/agent-manager/internal/store"
	uireviewsource "github.com/YoanWai/agent-manager/internal/ui/review/source"
	tea "github.com/charmbracelet/bubbletea"
)

// prReviewWorktreeCmd is ctrl+r on a linked session that does not have the
// PR at its head: the diff opens for that session on a throwaway worktree
// of its repository, detached at the PR head, so the agent's tree is never
// touched.
func (m *Model) prReviewWorktreeCmd(s prRowState, sess store.Session) tea.Cmd {
	pr := &m.workspace.pr
	pr.reviewing = pr.gen
	p := s.Item.PR
	m.reportDone("preparing a worktree for " + list.OneLine(p.Repo) + "#" + strconv.Itoa(p.Number))
	job, _ := m.prWorktreeJob(p, sess)
	timeout := prReviewTimeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return job(ctx)
	}
}

// prWorktreeJob captures, on the update path, all that preparing the PR
// worktree for sess reads from the model, and returns the work the command
// runs, store writes included, with the request number it took.
func (m *Model) prWorktreeJob(p domain.PR, sess store.Session) (func(context.Context) prDiffMsg, uint64) {
	clone, _ := m.workspace.pr.cfg.RepoByName(p.Repo)
	w := prWorktreeWork{
		deps: prReviewDeps(m.services.configDir), store: m.services.store, configDir: m.services.configDir,
		sessionDir: m.sessionDir(sess), clone: clone.Path, repo: p.Repo, number: p.Number, sessionID: sess.ID,
		seq: prWorktreeLedger.request(prWorktreesDir(m.services.configDir)),
	}
	gen, who := m.workspace.pr.gen, m.prIdentityOf(p)
	return func(ctx context.Context) prDiffMsg {
		msg := prDiffMsg{gen: gen, seq: w.seq, sessionID: w.sessionID, number: w.number, who: who}
		msg.worktree, _, msg.err = w.run(ctx)
		if msg.err == nil {
			msg.notice = fmt.Sprintf("PR %d: showing the full PR diff in a throwaway worktree", w.number)
		}
		return msg
	}, w.seq
}

type prWorktreeWork struct {
	deps                               prdiff.Deps
	store                              *store.Store
	configDir, sessionDir, clone, repo string
	sessionID                          string
	number                             int
	// seq is the request number the update path took in prWorktreeLedger.
	seq uint64
	// storeRepo also stores the worktree as the review repo, for a target
	// that is only ever reviewed on it.
	storeRepo bool
}

// run prepares the worktree and stores its base and the branch scope itself:
// the mailbox is applied only on the next poll, after the diff has opened.
// A session's repo is not stored, since the tree is thrown away;
// prDiffArrived picks it for the open review alone. It answers the
// worktree's resolved path and the request's number in prWorktreeLedger,
// the path also when a store write failed after the tree was made. A
// request a newer one overtook while it waited answers errPRSuperseded and
// has touched nothing.
func (w prWorktreeWork) run(ctx context.Context) (string, uint64, error) {
	if w.store == nil {
		return "", 0, errors.New("the session store is not open")
	}
	if !filepath.IsAbs(w.configDir) {
		return "", 0, errors.New("no config directory for the PR worktree")
	}
	root, err := prdiff.RepoRoot(ctx, w.deps, w.sessionDir)
	if err != nil && prIsDir(w.clone) && ctx.Err() == nil {
		root, err = prdiff.RepoRoot(ctx, w.deps, w.clone)
	}
	dir := prWorktreesDir(w.configDir)
	if err != nil {
		if !prWorktreeLedger.current(dir, w.seq) {
			return "", 0, errPRSuperseded
		}
		if ctx.Err() != nil {
			return "", 0, ctx.Err()
		}
		return "", 0, errors.New(prNoClone(w.repo))
	}
	prWorktreeLedger.Lock()
	defer prWorktreeLedger.Unlock()
	if !prWorktreeLedger.current(dir, w.seq) {
		return "", 0, errPRSuperseded
	}
	wt, err := prdiff.PrepareWorktree(ctx, w.deps, dir, root, w.repo, w.number)
	if err != nil {
		return "", 0, err
	}
	epoch := prWorktreeLedger.prepared(dir, w.sessionID, w.seq)
	// The review looks the base up under the resolved path of the repo it
	// opens.
	key := uireviewsource.Canonical(wt.Path)
	steps := []prStoreStep{
		{"review-base", func() error { return w.store.SetReviewBase(w.sessionID, key, wt.BaseSHA) }},
		{"review-scope", func() error { return w.store.SetReviewScope(w.sessionID, "branch") }},
	}
	if w.storeRepo {
		steps = append(steps, prStoreStep{"review-repo", func() error { return w.store.SetReviewRepo(w.sessionID, key) }})
	}
	for _, step := range steps {
		if err := step.call(); err != nil {
			return key, epoch, fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return key, epoch, nil
}

type prStoreStep struct {
	name string
	call func() error
}

func prIsDir(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// prReviewPick is the session whose open review a PR worktree was picked
// for, and the pick it had before, put back once that review closes.
type prReviewPick struct {
	on                         bool
	sessionID, worktree, prior string
	hadPrior                   bool
}

// prPickWorktree picks the worktree for sess's review, which outranks the
// stored repo without replacing it.
func (m *Model) prPickWorktree(sessionID, worktree string) {
	m.prRestorePick()
	picks := &m.ledger.lifecycle.PickedRepos
	prior, had := (*picks)[sessionID]
	if *picks == nil {
		*picks = map[string]string{}
	}
	(*picks)[sessionID] = worktree
	m.workspace.pr.reviewPick = prReviewPick{on: true, sessionID: sessionID, worktree: worktree, prior: prior, hadPrior: had}
}

// prPickFollow puts the session's own pick back once the review the
// worktree was picked for is no longer the base screen.
func (m *Model) prPickFollow() {
	p := m.workspace.pr.reviewPick
	if p.on && (m.base != baseReview || m.review.SessionID() != p.sessionID) {
		m.prRestorePick()
	}
}

// prRestorePick leaves a pick the user made during the review alone.
func (m *Model) prRestorePick() {
	p := m.workspace.pr.reviewPick
	m.workspace.pr.reviewPick = prReviewPick{}
	picks := m.ledger.lifecycle.PickedRepos
	if !p.on || picks[p.sessionID] != p.worktree {
		return
	}
	if p.hadPrior {
		picks[p.sessionID] = p.prior
		return
	}
	delete(picks, p.sessionID)
}
