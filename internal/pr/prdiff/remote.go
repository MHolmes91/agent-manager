package prdiff

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/link"
)

var (
	repoPattern   = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	remotePattern = regexp.MustCompile(`^[A-Za-z0-9._/-]+$`)
)

// splitRepo checks that repo is "owner/name" safe to put in a path or argv.
func splitRepo(repo string) (owner, name string, err error) {
	owner, name, _ = strings.Cut(repo, "/")
	if !repoPattern.MatchString(repo) || strings.HasPrefix(repo, "-") ||
		owner == "." || owner == ".." || name == "." || name == ".." {
		return "", "", fmt.Errorf("invalid repository %q", repo)
	}
	return owner, name, nil
}

// ValidRepo refuses any repository name but a plain owner/name, before it
// reaches an id, a path or an argv.
func ValidRepo(repo string) error {
	_, _, err := splitRepo(repo)
	return err
}

func validRemote(name string) bool {
	return remotePattern.MatchString(name) && !strings.HasPrefix(name, "-")
}

// RemoteFor names the remote of root whose URL points at repo ("owner/name",
// compared ignoring case). An empty repo is origin, as phase 1 always used.
func RemoteFor(ctx context.Context, d Deps, root, repo string) (string, error) {
	if repo == "" {
		return "origin", nil
	}
	if _, _, err := splitRepo(repo); err != nil {
		return "", err
	}
	out, err := d.git().Run(ctx, "git", isolated([]string{"-C", root}, "config", "--get-regexp", `^remote\..*\.url$`)...)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		// git config exits 1 with nothing on stderr when no key matches.
		if strings.TrimSpace(prexec.Stderr(err)) != "" {
			return "", fmt.Errorf("read the remotes of %s: %w", root, err)
		}
	}
	for _, line := range strings.Split(string(out), "\n") {
		key, url, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
		if !validRemote(name) {
			continue
		}
		if got, ok := link.ParseRepo(url); ok && strings.EqualFold(got, repo) {
			return name, nil
		}
	}
	return "", fmt.Errorf("no remote of %s points at %s", root, repo)
}

// RepoRoot is the top of the git repository holding dir, read through
// Deps.Git.
func RepoRoot(ctx context.Context, d Deps, dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("not inside a git repository: %q is not absolute", dir)
	}
	out, err := d.git().Run(ctx, "git", isolated([]string{"-C", dir}, "rev-parse", "--show-toplevel")...)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	root := strings.TrimSpace(string(out))
	if err != nil || !filepath.IsAbs(root) {
		return "", fmt.Errorf("not inside a git repository: %s", dir)
	}
	return filepath.Clean(root), nil
}

func (d Deps) git() prexec.Runner {
	if d.Git != nil {
		return d.Git
	}
	return promptlessGit{}
}

// promptlessGit is the production Deps.Git: git with its prompts off, as
// gitCommand runs it.
type promptlessGit struct{}

func (promptlessGit) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := promptless(exec.CommandContext(ctx, name, args...))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.Bytes(), &prexec.Error{Name: name, Args: args, Stderr: stderr.String(), Err: err}
	}
	return stdout.Bytes(), nil
}
