package prdiff

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Refs names the local refs a fetched PR lives under.
type Refs struct{ Head, Base string }

// A fetch stuck on a dead connection must not hang the command.
const fetchTimeout = 30 * time.Second

var branchPattern = regexp.MustCompile(`^[A-Za-z0-9._/@-]+$`)

// FetchFunc fetches PR number from remote; Fetch is the production one.
type FetchFunc func(ctx context.Context, repoRoot, remote string, number int, baseBranch string) (Refs, error)

// Fetch writes the PR head and its base branch, both read from remote, to
// refs/am-pr/<number>/head and refs/am-pr/<number>/base, touching no other
// ref and not the work tree.
func Fetch(ctx context.Context, repoRoot, remote string, number int, baseBranch string) (Refs, error) {
	if number <= 0 {
		return Refs{}, fmt.Errorf("invalid PR number %d", number)
	}
	if !validRemote(remote) {
		return Refs{}, fmt.Errorf("invalid remote %q", remote)
	}
	if !branchPattern.MatchString(baseBranch) || strings.HasPrefix(baseBranch, "-") {
		return Refs{}, fmt.Errorf("invalid base branch %q", baseBranch)
	}

	refs := Refs{
		Head: fmt.Sprintf("refs/am-pr/%d/head", number),
		Base: fmt.Sprintf("refs/am-pr/%d/base", number),
	}
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	// An empty refmap stops a configured remote.<remote>.fetch from also
	// updating refs/remotes/<remote>/<base>.
	_, stderr, code, err := runGitStderr(ctx, repoRoot, "fetch", "--no-tags", "--no-prune", "--no-prune-tags", "--refmap=", remote,
		fmt.Sprintf("+refs/pull/%d/head:%s", number, refs.Head),
		fmt.Sprintf("+refs/heads/%s:%s", baseBranch, refs.Base),
	)
	if err != nil {
		return Refs{}, fmt.Errorf("fetch PR %d: %w", number, err)
	}
	if code != 0 {
		return Refs{}, fmt.Errorf("fetch PR %d: git exited %d: %s", number, code, strings.TrimSpace(stderr))
	}
	return refs, nil
}
