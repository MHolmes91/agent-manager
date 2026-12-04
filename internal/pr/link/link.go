// Package link decides which session has which pull request checked out.
package link

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

// Dir is a session's working directory.
type Dir struct{ SessionID, Dir string }

// Head is what a directory has checked out. Repo is "owner/name".
type Head struct{ SessionID, Repo, SHA string }

// Both git calls for one directory share this budget.
var dirTimeout = 5 * time.Second

// Heads reads the live HEAD and origin of each directory. A directory that is
// not a repo, has no usable origin or times out is left out. Results keep the
// order of dirs. Callers must check ctx.Err() afterwards: a cancelled call
// returns a partial list.
//
// The branch name is not used: a branch recorded at session creation goes
// stale after `gh pr checkout`, while the commit does not.
func Heads(ctx context.Context, dirs []Dir) []Head {
	found := make([]*Head, len(dirs))
	var wg sync.WaitGroup
	for i, d := range dirs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			found[i] = head(ctx, d)
		}()
	}
	wg.Wait()

	var heads []Head
	for _, h := range found {
		if h != nil {
			heads = append(heads, *h)
		}
	}
	return heads
}

func head(ctx context.Context, d Dir) *Head {
	// git -C "" and a relative path resolve against our own cwd, which would
	// credit that checkout to this session.
	if !filepath.IsAbs(d.Dir) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, dirTimeout)
	defer cancel()

	sha, ok := git(ctx, d.Dir, "rev-parse", "HEAD")
	if !ok || sha == "" {
		return nil
	}
	remote, ok := git(ctx, d.Dir, "config", "--get", "remote.origin.url")
	if !ok {
		return nil
	}
	repo, ok := ParseRepo(remote)
	if !ok {
		return nil
	}
	return &Head{SessionID: d.SessionID, Repo: repo, SHA: sha}
}

// Match returns the first session whose checked-out commit is the PR's head in
// the PR's repo. Comparing the commit also finds fork PRs, whose branch name
// can collide with an unrelated local branch.
func Match(heads []Head, pr domain.PR) (sessionID string, ok bool) {
	if pr.HeadOID == "" {
		return "", false
	}
	for _, h := range heads {
		if h.SHA == pr.HeadOID && strings.EqualFold(h.Repo, pr.Repo) {
			return h.SessionID, true
		}
	}
	return "", false
}

// ParseRepo extracts "owner/name" from a GitHub-style remote URL.
func ParseRepo(remote string) (string, bool) {
	remote = strings.TrimSpace(remote)
	var path string
	if strings.Contains(remote, "://") {
		u, err := url.Parse(remote)
		if err != nil || u.Host == "" {
			return "", false
		}
		path = u.Path
	} else {
		host, rest, found := strings.Cut(remote, ":")
		if !found || len(host) < 2 || strings.ContainsAny(host, `/\`) || strings.HasPrefix(rest, "/") {
			return "", false
		}
		path = rest
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	owner, name, found := strings.Cut(path, "/")
	if !found || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", false
	}
	return owner + "/" + name, true
}

func git(ctx context.Context, dir string, args ...string) (string, bool) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	// Nothing can answer a credential or ssh prompt here, so git fails instead.
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never")
	cmd.WaitDelay = time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return strings.TrimSpace(out.String()), true
}
