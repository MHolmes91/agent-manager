package prdiff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// worktreeName is <owner>-<name>-<n>, the only entry name a sweep removes.
var worktreeName = regexp.MustCompile(`^[A-Za-z0-9_.-]+-[1-9][0-9]*$`)

// checkWorktreeDir refuses any dir but an absolute, already clean
// <config dir>/pr/worktrees that neither it nor its pr parent redirects, so
// a wrong argument cannot point the sweep at a root, a home directory or a
// tree outside the profile. Callers go on to use dir itself, never a
// cleaned or resolved copy, so what was checked is what is touched.
func checkWorktreeDir(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("worktree directory %q is not absolute", dir)
	}
	clean := filepath.Clean(dir)
	if dir != clean {
		return fmt.Errorf("worktree directory %q is not in its clean form %q", dir, clean)
	}
	if filepath.Dir(clean) == clean {
		return fmt.Errorf("worktree directory %q is a filesystem root", dir)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && clean == filepath.Clean(home) {
		return fmt.Errorf("worktree directory %q is the home directory", dir)
	}
	parent := filepath.Dir(clean)
	if filepath.Base(clean) != "worktrees" || filepath.Base(parent) != "pr" {
		return fmt.Errorf("worktree directory %q does not end in pr/worktrees", dir)
	}
	for _, p := range []string{parent, clean} {
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory or is a symlink", p)
		}
	}
	return nil
}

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
	if err := checkWorktreeDir(dir); err != nil {
		return Prepared{}, err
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
	if err := SweepWorktrees(ctx, d, dir); err != nil {
		return Prepared{}, fmt.Errorf("clear %s: %w", dir, err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return Prepared{}, fmt.Errorf("could not clear %s: %w", path, err)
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

// SweepWorktrees removes every directory directly under dir named
// <owner>-<name>-<n>, through git when it is a worktree so its repository
// forgets it, and by deleting it otherwise. Symlinks, files and other names
// are left alone. dir must be an absolute, clean .../pr/worktrees that, like
// its pr parent, is not a symlink. It tries every entry and returns the first
// error.
func SweepWorktrees(ctx context.Context, d Deps, dir string) error {
	if err := checkWorktreeDir(dir); err != nil {
		return err
	}
	list, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var first error
	for _, e := range list {
		if !e.IsDir() || !worktreeName.MatchString(e.Name()) {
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
		if _, err := d.git().Run(ctx, "git", "--git-dir="+common, "worktree", "remove", "--force", "--force", path); err == nil {
			return nil
		}
	}
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	if common == "" {
		return nil
	}
	if _, err := d.git().Run(ctx, "git", "--git-dir="+common, "worktree", "prune"); err != nil {
		return fmt.Errorf("prune the worktrees of %s: %w", common, err)
	}
	return nil
}

// commonDir reads the repository a linked worktree belongs to from its .git
// file, and trusts it only when that repository's own record of the
// worktree points back at this .git file. Anything else gets "" and no git
// at all: git pointed at a guessed directory could find, and prune, an
// unrelated repository around it.
func commonDir(worktree string) string {
	file := filepath.Join(worktree, ".git")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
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
	gitdir = absUnder(worktree, gitdir)
	common := filepath.Dir(filepath.Dir(gitdir))
	if raw, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common = absUnder(gitdir, strings.TrimSpace(string(raw)))
	}
	if filepath.Dir(gitdir) != filepath.Join(common, "worktrees") {
		return ""
	}
	raw, err = os.ReadFile(filepath.Join(gitdir, "gitdir"))
	if err != nil {
		return ""
	}
	back, err := os.Stat(absUnder(gitdir, strings.TrimSpace(string(raw))))
	if err != nil || !os.SameFile(back, info) {
		return ""
	}
	return common
}

// absUnder resolves p against base when it is relative, as git does for the
// paths in a worktree's .git, commondir and gitdir files.
func absUnder(base, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}
