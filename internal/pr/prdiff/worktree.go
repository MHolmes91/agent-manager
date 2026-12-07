package prdiff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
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

// ownedMarker is the file PrepareWorktree writes in a worktree's
// registration (inside the git admin directory, so the tree stays clean) to
// claim it: a name alone proves nothing, and the user's editor can be open on
// the tree. It holds the commit the tree was prepared at, so a removal can
// tell a commit made in the tree from the one it was given.
const ownedMarker = "am-pr-owned"

var commitID = regexp.MustCompile(`^([0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

// Prepared is a throwaway worktree detached at a PR's head.
type Prepared struct{ Path, HeadSHA, BaseRef, BaseSHA string }

// Left is a worktree a sweep did not remove, and why.
type Left struct{ Path, Reason string }

// LeftError reports every tree a sweep left in place, each with its reason.
// A tree we refused ourselves is untouched; one whose reason says it may be
// partially removed is where git stopped, so inspect it before trusting it.
type LeftError struct{ Trees []Left }

func (e *LeftError) Error() string {
	parts := make([]string, len(e.Trees))
	for i, l := range e.Trees {
		parts[i] = "left " + l.Path + ": " + l.Reason
	}
	return strings.Join(parts, "; ")
}

// PrepareWorktree fetches PR n of repo into repoRoot from the remote that
// points at repo, removes the other clean worktrees of ours in dir, and adds
// a detached worktree of repoRoot at <dir>/<owner>-<name>-<n>. The path is
// built from the validated repo and number only, and repoRoot's own checkout
// is never touched. A tree of the same name that cannot be removed cleanly
// stops the prepare before any ref is written. That tree is the one the sweep
// skips: it is removed only at the add, so a failed sweep of its siblings
// cannot lose it.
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

	path := filepath.Join(dir, fmt.Sprintf("%s-%s-%d", owner, name, n))
	if err := checkSameName(ctx, d, repoRoot, path); err != nil {
		return Prepared{}, err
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

	if _, err := sweep(ctx, d, dir, path); err != nil {
		return Prepared{}, fmt.Errorf("clear %s: %w", dir, err)
	}
	if err := ctx.Err(); err != nil {
		return Prepared{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Prepared{}, err
	}
	if err := clearSameName(ctx, d, repoRoot, path); err != nil {
		return Prepared{}, err
	}
	if err := dropStaleRegistration(ctx, d, repoRoot, path); err != nil {
		return Prepared{}, err
	}
	// A post-checkout hook (husky's, git-lfs's) would run the repository's
	// own scripts in a tree we only read, so none runs. The verified commit,
	// not refs.Head, is what is added: that ref can move after the check.
	if _, err := d.git().Run(ctx, "git", isolated([]string{"-C", repoRoot},
		"worktree", "add", "--detach", path, head)...); err != nil {
		return Prepared{}, fmt.Errorf("add a worktree for PR %d: %w", n, err)
	}
	common, reg := registration(path)
	if common == "" {
		return Prepared{}, fmt.Errorf("the worktree for PR %d is not registered where git says", n)
	}
	if err := os.WriteFile(filepath.Join(reg, ownedMarker), []byte(head+"\n"), 0o600); err != nil {
		_ = gitRemove(ctx, d, common, path)
		return Prepared{}, fmt.Errorf("mark the worktree for PR %d: %w", n, err)
	}
	if got, err := revParse(ctx, path, "HEAD"); err != nil || !strings.EqualFold(got, head) {
		_ = gitRemove(ctx, d, common, path)
		return Prepared{}, fmt.Errorf("the worktree for PR %d is not at %s", n, shortSHA(head))
	}
	return Prepared{Path: path, HeadSHA: head, BaseRef: refs.Base, BaseSHA: baseSHA}, nil
}

// checkSameName refuses, before any network call, a tree at path that is not
// ours or that holds anything of the user's. A clean tree of ours passes and
// stays where it is: it is removed only once the new head is verified, so a
// failed prepare keeps the review tree it had.
func checkSameName(ctx context.Context, d Deps, repoRoot, path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	_, reg, ok := ownedTree(path)
	if !ok {
		return stillExists(repoRoot, path)
	}
	reason := notRemovable(ctx, d, path, reg)
	if err := ctx.Err(); err != nil {
		return err
	}
	if reason != "" {
		return &LeftError{Trees: []Left{{Path: path, Reason: reason}}}
	}
	return nil
}

// clearSameName makes room for path: an entry there that is ours and clean
// is removed, anything else stops the prepare with the tree untouched.
func clearSameName(ctx context.Context, d Deps, repoRoot, path string) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	l, err := removeOwned(ctx, d, path)
	if err != nil {
		return err
	}
	if l != nil {
		return &LeftError{Trees: []Left{*l}}
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return stillExists(repoRoot, path)
	}
	return nil
}

func stillExists(repoRoot, path string) error {
	return fmt.Errorf("worktree %s still exists: inspect it, then remove it with git -C %s worktree remove %s (add --force only if you are sure)", path, repoRoot, path)
}

// SweepWorktrees removes the clean worktrees of ours directly under dir: a
// directory named <owner>-<name>-<n> whose registration carries our marker.
// It never forces. A tree git will not remove, because it holds edits, is
// locked or any other reason, stays as it is with its registration, and the
// error names it as a *LeftError once every entry was tried. Anything not
// provably ours is left alone without a word. dir must be an absolute, clean
// .../pr/worktrees that, like its pr parent, is not a symlink.
func SweepWorktrees(ctx context.Context, d Deps, dir string) error {
	left, err := sweep(ctx, d, dir, "")
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return &LeftError{Trees: left}
	}
	return nil
}

func sweep(ctx context.Context, d Deps, dir, skip string) ([]Left, error) {
	if err := checkWorktreeDir(dir); err != nil {
		return nil, err
	}
	list, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var left []Left
	for _, e := range list {
		if !e.IsDir() || !worktreeName.MatchString(e.Name()) {
			continue
		}
		entry := filepath.Join(dir, e.Name())
		if entry == skip {
			continue
		}
		l, err := removeOwned(ctx, d, entry)
		if err != nil {
			return left, err
		}
		if l != nil {
			left = append(left, *l)
		}
	}
	return left, nil
}

// ownedTree is the registration of path when path is a directory whose
// registration points back at it and carries our marker.
func ownedTree(path string) (common, reg string, ok bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() {
		return "", "", false
	}
	common, reg = registration(path)
	if common == "" || !isRegular(filepath.Join(reg, ownedMarker)) {
		return "", "", false
	}
	return common, reg, true
}

// notRemovable says why the tree at path, ours by its marker, must stay, or
// "" when removing it loses nothing the user could have made. git worktree
// remove refuses tracked changes only: it deletes ignored files, deletes
// untracked ones when status.showUntrackedFiles is off, and drops the only
// reference to a commit made on the detached HEAD. So the status is asked
// for everything with explicit flags, and HEAD must still be the commit the
// tree was prepared at.
func notRemovable(ctx context.Context, d Deps, path, reg string) string {
	raw, err := os.ReadFile(filepath.Join(reg, ownedMarker))
	prepared := strings.TrimSpace(string(raw))
	if err != nil || !commitID.MatchString(prepared) {
		return "the ownership marker is not a commit id"
	}
	out, err := d.git().Run(ctx, "git", isolated([]string{"-C", path}, "rev-parse", "HEAD")...)
	if err != nil {
		return firstLine(err)
	}
	if head := strings.TrimSpace(string(out)); !strings.EqualFold(head, prepared) {
		return "HEAD moved from " + shortSHA(prepared) + " to " + shortSHA(head)
	}
	out, err = d.git().Run(ctx, "git", isolated([]string{"-C", path},
		"status", "--porcelain", "--ignored", "--untracked-files=all", "--ignore-submodules=none")...)
	if err != nil {
		return firstLine(err)
	}
	if len(bytes.TrimSpace(out)) > 0 {
		return "has local changes, ignored or untracked files"
	}
	return ""
}

// removeOwned removes path with git worktree remove, without force, when it
// is ours and holds nothing of the user's. A tree we refuse ourselves stays
// as it was, with no deletion by other means and no prune, and a canceled
// context stops before git is asked. Once git has started, a failure or a
// cancellation may have left the tree partially removed, and says so.
func removeOwned(ctx context.Context, d Deps, path string) (*Left, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	common, reg, ok := ownedTree(path)
	if !ok {
		return nil, nil
	}
	if reason := notRemovable(ctx, d, path, reg); reason != "" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &Left{Path: path, Reason: reason}, nil
	}
	if err := gitRemove(ctx, d, common, path); err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, fmt.Errorf("%s may be partially removed: %w", path, cerr)
		}
		return &Left{Path: path, Reason: firstLine(err) + " (the tree may be partially removed)"}, nil
	}
	return nil, nil
}

func gitRemove(ctx context.Context, d Deps, common, path string) error {
	_, err := d.git().Run(ctx, "git", isolated([]string{"--git-dir=" + common}, "worktree", "remove", path)...)
	return err
}

func firstLine(err error) string {
	s := strings.TrimSpace(prexec.Stderr(err))
	if s == "" {
		s = err.Error()
	}
	first, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(first)
}

func isRegular(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode().IsRegular()
}

// dropStaleRegistration deletes the registration of path in repoRoot's
// repository when it is ours (marked), names exactly path, and the tree
// is gone: a directory removed by hand. It touches nothing else, since a
// repository-wide prune would also forget unrelated worktrees that are only
// missing for now, on a removed drive for one.
func dropStaleRegistration(ctx context.Context, d Deps, repoRoot, path string) error {
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	out, err := d.git().Run(ctx, "git", isolated([]string{"-C", repoRoot}, "rev-parse", "--git-common-dir")...)
	if err != nil {
		return nil
	}
	common := absUnder(repoRoot, strings.TrimSpace(string(out)))
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil
	}
	want := map[string]bool{
		filepath.Join(filepath.Dir(path), filepath.Base(path), ".git"): true,
		filepath.Join(parent, filepath.Base(path), ".git"):             true,
	}
	list, err := os.ReadDir(filepath.Join(common, "worktrees"))
	if err != nil {
		return nil
	}
	for _, e := range list {
		reg := filepath.Join(common, "worktrees", e.Name())
		ok, err := staleHolds(ctx, reg, path, want)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err := os.RemoveAll(reg); err != nil {
			return fmt.Errorf("remove the stale registration of %s: %w", path, err)
		}
	}
	return nil
}

// staleHolds is the check made immediately before a registration is deleted,
// after the git call and the directory scan that found it: reg is still a
// real directory (not a link someone swapped in) that is ours, unlocked, and
// names path. The context and the absence of the tree are checked last, after
// the registration reads, so the window left is the delete call itself.
func staleHolds(ctx context.Context, reg, path string, want map[string]bool) (bool, error) {
	info, err := os.Lstat(reg)
	if err != nil || !info.IsDir() || !isRegular(filepath.Join(reg, ownedMarker)) || pathExists(filepath.Join(reg, "locked")) {
		return false, ctx.Err()
	}
	raw, err := readRegistrationFile(filepath.Join(reg, "gitdir"))
	if err != nil {
		return false, ctx.Err()
	}
	holds := want[absUnder(reg, strings.TrimSpace(string(raw)))]
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return holds, nil
}

var readRegistrationFile = os.ReadFile

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// registration reads the repository a linked worktree belongs to from its
// .git file, and the registration directory inside it, trusting them only
// when that registration's own record of the worktree points back at this
// .git file. Anything else gets "" and no git at all: git pointed at a
// guessed directory could find an unrelated repository around it.
func registration(worktree string) (common, reg string) {
	file := filepath.Join(worktree, ".git")
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return "", ""
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", ""
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir: ")
	if !ok || gitdir == "" {
		return "", ""
	}
	gitdir = absUnder(worktree, gitdir)
	common = filepath.Dir(filepath.Dir(gitdir))
	if raw, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
		common = absUnder(gitdir, strings.TrimSpace(string(raw)))
	}
	if filepath.Dir(gitdir) != filepath.Join(common, "worktrees") {
		return "", ""
	}
	raw, err = os.ReadFile(filepath.Join(gitdir, "gitdir"))
	if err != nil {
		return "", ""
	}
	back, err := os.Stat(absUnder(gitdir, strings.TrimSpace(string(raw))))
	if err != nil || !os.SameFile(back, info) {
		return "", ""
	}
	return common, gitdir
}

// absUnder resolves p against base when it is relative, as git does for the
// paths in a worktree's .git, commondir and gitdir files.
func absUnder(base, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}
