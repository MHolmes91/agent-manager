package prdiff

import (
	"context"
	"fmt"
	"strings"
)

// Mailbox is the part of sessioncmd.Mailbox that points the review screen.
type Mailbox interface {
	ReviewRepo(sessionID, target string) (string, error)
	ReviewBase(sessionID, cwd, ref string) (string, error)
	ReviewScope(sessionID, scope string) (string, error)
}

type Deps struct {
	Info    InfoFunc
	Fetch   func(ctx context.Context, repoRoot string, number int, baseBranch string) (Refs, error)
	Mailbox Mailbox
}

// Review points the session's review screen at PR number, diffing from last
// when it is still an ancestor of the PR head. Nothing is written to the
// mailbox unless the worktree is checked out at the PR head.
func Review(ctx context.Context, d Deps, sessionID, cwd string, number int, last string) (string, error) {
	out, code, err := runGit(ctx, cwd, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	root := strings.TrimSpace(out)
	if code != 0 || root == "" {
		return "", fmt.Errorf("not inside a git repository: %s", cwd)
	}

	info, err := d.Info(ctx, root, number)
	if err != nil {
		return "", err
	}
	if info.BaseBranch == "" || info.HeadSHA == "" {
		return "", fmt.Errorf("gh pr view %d returned no base branch or head commit", number)
	}

	refs, err := d.Fetch(ctx, root, number, info.BaseBranch)
	if err != nil {
		return "", err
	}

	out, code, err = runGit(ctx, root, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	if head := strings.TrimSpace(out); code != 0 || !strings.EqualFold(head, info.HeadSHA) {
		return "", fmt.Errorf("worktree is not at the head of PR %d; run `gh pr checkout %d` in %s first", number, number, root)
	}

	base, err := Choose(ctx, root, refs.Base, refs.Head, last)
	if err != nil {
		return "", err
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

	for _, call := range []func() (string, error){
		func() (string, error) { return d.Mailbox.ReviewRepo(sessionID, root) },
		func() (string, error) { return d.Mailbox.ReviewBase(sessionID, cwd, base.Ref) },
		func() (string, error) { return d.Mailbox.ReviewScope(sessionID, "branch") },
	} {
		line, err := call()
		if err != nil {
			return "", err
		}
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n"), nil
}

func shortSHA(s string) string {
	if len(s) > 7 {
		return s[:7]
	}
	return s
}
