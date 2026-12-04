package prdiff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Prepared is a throwaway worktree detached at a PR's head.
type Prepared struct{ Path, HeadSHA, BaseRef, BaseSHA string }

// PrepareWorktree fetches PR n of repo into repoRoot from the remote that
// points at repo, clears dir, and adds a detached worktree of repoRoot at
// <dir>/<owner>-<name>-<n>. The path is built from the validated repo and
// number only, and repoRoot's own checkout is never touched.
func PrepareWorktree(ctx context.Context, d Deps, dir, repoRoot, repo string, n int) (Prepared, error) {
	owner, name, err := splitRepo(repo)
	if err != nil {
		return Prepared{}, err
	}
	if n <= 0 {
		return Prepared{}, fmt.Errorf("invalid PR number %d", n)
	}
	if !filepath.IsAbs(dir) {
		return Prepared{}, fmt.Errorf("worktree directory %q is not absolute", dir)
	}
	if !filepath.IsAbs(repoRoot) {
		return Prepared{}, fmt.Errorf("repository path %q is not absolute", repoRoot)
	}

	remote, err := RemoteFor(ctx, d, repoRoot, repo)
	if err != nil {
		return Prepared{}, err
	}
	refs, head, err := fetchPR(ctx, d, repoRoot, repo, remote, n)
	if err != nil {
		return Prepared{}, err
	}
	baseSHA, err := revParse(ctx, repoRoot, refs.Base)
	if err != nil {
		return Prepared{}, err
	}

	path := filepath.Join(dir, fmt.Sprintf("%s-%s-%d", owner, name, n))
	swept := SweepWorktrees(ctx, d, dir)
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return Prepared{}, fmt.Errorf("could not clear %s: %w", path, errors.Join(swept, err))
	}
	if err := ctx.Err(); err != nil {
		return Prepared{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Prepared{}, err
	}
	// A post-checkout hook (husky's, git-lfs's) would run the repository's
	// own scripts in a tree we only read, so none runs. --force takes over a
	// registration whose directory was deleted by hand.
	if _, err := d.git().Run(ctx, "git", "-C", repoRoot, "-c", "core.hooksPath="+os.DevNull,
		"worktree", "add", "--force", "--detach", path, refs.Head); err != nil {
		return Prepared{}, fmt.Errorf("add a worktree for PR %d: %w", n, err)
	}
	if got, err := revParse(ctx, path, "HEAD"); err != nil || !strings.EqualFold(got, head) {
		_ = removeWorktree(ctx, d, path)
		return Prepared{}, fmt.Errorf("the worktree for PR %d is not at %s", n, shortSHA(head))
	}
	return Prepared{Path: path, HeadSHA: head, BaseRef: refs.Base, BaseSHA: baseSHA}, nil
}

// SweepWorktrees removes every directory directly under dir, through git
// when it is a worktree so its repository forgets it, and by deleting it
// otherwise. Symlinks and files are left alone. It tries every entry and
// returns the first error.
func SweepWorktrees(ctx context.Context, d Deps, dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("worktree directory %q is not absolute", dir)
	}
	info, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var first error
	for _, e := range list {
		if !e.IsDir() {
			continue
		}
		if err := removeWorktree(ctx, d, filepath.Join(dir, e.Name())); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// removeWorktree removes path with git worktree remove, forced twice so a
// locked or dirty tree goes too, and falls back to deleting it and pruning
// its repository's registrations.
func removeWorktree(ctx context.Context, d Deps, path string) error {
	common := commonDir(path)
	if common != "" {
		if _, err := d.git().Run(ctx, "git", "-C", common, "worktree", "remove", "--force", "--force", path); err == nil {
			return nil
		}
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	if common == "" {
		return nil
	}
	if _, err := d.git().Run(ctx, "git", "-C", common, "worktree", "prune"); err != nil {
		return fmt.Errorf("prune the worktrees of %s: %w", common, err)
	}
	return nil
}

// commonDir reads the repository a linked worktree belongs to from its .git
// file, without running git in it: git run in a directory that is not a
// worktree would walk up and find whatever repository holds dir.
func commonDir(worktree string) string {
	file := filepath.Join(worktree, ".git")
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir: ")
	if !ok || gitdir == "" {
		return ""
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(worktree, gitdir)
	}
	common := filepath.Dir(filepath.Dir(gitdir))
	if raw, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common = strings.TrimSpace(string(raw))
		if !filepath.IsAbs(common) {
			common = filepath.Join(gitdir, common)
		}
	}
	common = filepath.Clean(common)
	if info, err := os.Stat(common); err != nil || !info.IsDir() {
		return ""
	}
	return common
}
