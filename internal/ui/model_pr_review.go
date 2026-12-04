package ui

import (
	"context"
	"errors"
	"fmt"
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
	job, timeout := m.prWorktreeJob(p, sess), prReviewTimeout
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return job(ctx)
	}
}

// prWorktreeJob captures, on the update path, all that preparing the PR
// worktree for sess reads from the model, and returns the work the command
// runs, store writes included.
func (m *Model) prWorktreeJob(p domain.PR, sess store.Session) func(context.Context) prDiffMsg {
	clone, _ := m.workspace.pr.cfg.RepoByName(p.Repo)
	w := prWorktreeWork{
		deps: prReviewDeps(m.services.configDir), store: m.services.store, configDir: m.services.configDir,
		sessionDir: m.sessionDir(sess), clone: clone.Path, repo: p.Repo, number: p.Number, sessionID: sess.ID,
	}
	gen := m.workspace.pr.gen
	return func(ctx context.Context) prDiffMsg {
		msg := prDiffMsg{gen: gen, sessionID: w.sessionID, number: w.number}
		msg.worktree, msg.err = w.run(ctx)
		if msg.err == nil {
			msg.notice = fmt.Sprintf("PR %d: showing the full PR diff in a throwaway worktree", w.number)
		}
		return msg
	}
}

type prWorktreeWork struct {
	deps                               prdiff.Deps
	store                              *store.Store
	configDir, sessionDir, clone, repo string
	sessionID                          string
	number                             int
}

// run prepares the worktree and points the session's review at it in the
// store itself: the mailbox is applied only on the next poll, after the
// diff has opened on the old repo.
func (w prWorktreeWork) run(ctx context.Context) (string, error) {
	if w.store == nil {
		return "", errors.New("the session store is not open")
	}
	if !filepath.IsAbs(w.configDir) {
		return "", errors.New("no config directory for the PR worktree")
	}
	root, err := prdiff.RepoRoot(ctx, w.deps, w.sessionDir)
	if err != nil && w.clone != "" && ctx.Err() == nil {
		root, err = prdiff.RepoRoot(ctx, w.deps, w.clone)
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New(prNoClone(w.repo))
	}
	wt, err := prdiff.PrepareWorktree(ctx, w.deps, filepath.Join(w.configDir, "pr", "worktrees"), root, w.repo, w.number)
	if err != nil {
		return "", err
	}
	// The review looks the base up under the resolved path of the repo it
	// opens.
	key := uireviewsource.Canonical(wt.Path)
	for _, step := range []struct {
		name string
		call func() error
	}{
		{"review-repo", func() error { return w.store.SetReviewRepo(w.sessionID, key) }},
		{"review-base", func() error { return w.store.SetReviewBase(w.sessionID, key, wt.BaseRef) }},
		{"review-scope", func() error { return w.store.SetReviewScope(w.sessionID, "branch") }},
	} {
		if err := step.call(); err != nil {
			return "", fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return key, nil
}
