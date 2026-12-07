package prdiff

import (
	"context"
	"fmt"
	"strings"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
)

// Mailbox is the part of sessioncmd.Mailbox that points the review screen.
type Mailbox interface {
	ReviewRepo(sessionID, target string) (string, error)
	ReviewBase(sessionID, cwd, ref string) (string, error)
	ReviewScope(sessionID, scope string) (string, error)
}

type Deps struct {
	Info    InfoFunc
	Fetch   FetchFunc
	Mailbox Mailbox
	// Git runs the git calls of RemoteFor, PrepareWorktree and
	// SweepWorktrees; nil runs git with its prompts off.
	Git prexec.Runner
}

// ReviewOptions are Review's optional inputs.
type ReviewOptions struct {
	// Repo is the PR's "owner/name". Empty fetches from origin and lets gh
	// pick the repository, as phase 1 did.
	Repo string
	// Result, when set, receives what the review was pointed at and the
	// mailbox is not written: the caller stores the repository, the base
	// commit and the scope itself, so a ref that moves before the first
	// load cannot replace the commit it stored.
	Result *ReviewResult
}

// ReviewResult is the repository root a review was pointed at and the
// commit its diff is taken from.
type ReviewResult struct{ Root, BaseSHA string }

// Review points the session's review screen at PR number, diffing from last
// when it is still an ancestor of the PR head. Nothing is written to the
// mailbox unless the worktree is checked out at the PR head.
func Review(ctx context.Context, d Deps, sessionID, cwd string, number int, last string) (string, error) {
	return ReviewFor(ctx, d, sessionID, cwd, number, last, ReviewOptions{})
}

// ReviewFor is Review for the PR of o.Repo, fetched from the remote that
// points at it.
func ReviewFor(ctx context.Context, d Deps, sessionID, cwd string, number int, last string, o ReviewOptions) (string, error) {
	out, code, err := runGit(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(out)
	if code != 0 || root == "" {
		return "", fmt.Errorf("not inside a git repository: %s", cwd)
	}

	remote, err := RemoteFor(ctx, d, root, o.Repo)
	if err != nil {
		return "", err
	}
	refs, head, err := fetchPR(ctx, d, root, o.Repo, remote, number)
	if err != nil {
		return "", err
	}

	out, code, err = runGit(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if got := strings.TrimSpace(out); code != 0 || !strings.EqualFold(got, head) {
		return "", &NotAtHeadError{Number: number, Root: root}
	}

	base, err := Choose(ctx, root, refs.Base, "HEAD", last)
	if err != nil {
		return "", err
	}

	if o.Result != nil {
		baseSHA, err := revParse(ctx, root, base.Ref)
		if err != nil {
			return "", err
		}
		*o.Result = ReviewResult{Root: root, BaseSHA: baseSHA}
	}

	var lines []string
	switch {
	case base.Incremental:
		lines = append(lines, fmt.Sprintf("PR %d: showing changes since your last review at %s", number, shortSHA(last)))
	case base.ForcePushed:
		lines = append(lines, "force-pushed since your last review: showing the full PR diff")
	default:
		lines = append(lines, fmt.Sprintf("PR %d: showing the full PR diff", number))
	}

	if o.Result != nil {
		return lines[0], nil
	}

	for _, step := range []struct {
		name string
		call func() (string, error)
	}{
		{"review-repo", func() (string, error) { return d.Mailbox.ReviewRepo(sessionID, root) }},
		{"review-base", func() (string, error) { return d.Mailbox.ReviewBase(sessionID, cwd, base.Ref) }},
		{"review-scope", func() (string, error) { return d.Mailbox.ReviewScope(sessionID, "branch") }},
	} {
		line, err := step.call()
		if err != nil {
			return "", fmt.Errorf("%s: %w", step.name, err)
		}
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n"), nil
}

// NotAtHeadError is Review finding root's HEAD somewhere other than the PR
// head, which a caller can answer with a PR worktree instead.
type NotAtHeadError struct {
	Number int
	Root   string
}

func (e *NotAtHeadError) Error() string {
	return fmt.Sprintf("worktree is not at the head of PR %d; run `gh pr checkout %d` in %s first", e.Number, e.Number, e.Root)
}

// fetchPR asks gh about PR number of repo, fetches it from remote, and
// fails closed unless the fetched head is the commit gh reported.
func fetchPR(ctx context.Context, d Deps, root, repo, remote string, number int) (Refs, string, error) {
	info, err := d.Info(ctx, root, repo, number)
	if err != nil {
		return Refs{}, "", err
	}
	if info.BaseBranch == "" || info.HeadSHA == "" {
		return Refs{}, "", fmt.Errorf("gh pr view %d returned no base branch or head commit", number)
	}
	refs, err := d.Fetch(ctx, root, remote, number, info.BaseBranch)
	if err != nil {
		return Refs{}, "", err
	}
	fetched, err := revParse(ctx, root, refs.Head)
	if err != nil {
		return Refs{}, "", err
	}
	if !strings.EqualFold(fetched, info.HeadSHA) {
		return Refs{}, "", fmt.Errorf("%s's pull/%d/head is %s but gh reports %s; re-run, or check that %s is the PR's repository", remote, number, shortSHA(fetched), shortSHA(info.HeadSHA), remote)
	}
	return refs, fetched, nil
}

func revParse(ctx context.Context, root, ref string) (string, error) {
	out, code, err := runGit(ctx, root, "rev-parse", "--verify", "-q", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("cannot resolve %s in %s", ref, root)
	}
	return strings.TrimSpace(out), nil
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}
