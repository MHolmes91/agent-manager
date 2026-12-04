package prdiff

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Base is the ref the review screen diffs against.
type Base struct {
	Ref         string // ref to pass to ReviewBase
	Incremental bool   // Ref is the last reviewed commit
	ForcePushed bool   // last was given but is not an ancestor of head, or is not a commit in the clone
}

var shaPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

// Choose picks the last reviewed commit as the base when it is still an
// ancestor of headRef, and the full PR diff against baseRef otherwise.
func Choose(ctx context.Context, repoRoot, baseRef, headRef, last string) (Base, error) {
	if last == "" {
		return Base{Ref: baseRef}, nil
	}
	if !shaPattern.MatchString(last) {
		return Base{}, fmt.Errorf("invalid last reviewed commit %q", last)
	}

	full, code, err := runGit(ctx, repoRoot, "rev-parse", "--verify", "-q", last+"^{commit}")
	if err != nil {
		return Base{}, err
	}
	if code != 0 {
		return Base{Ref: baseRef, ForcePushed: true}, nil
	}

	_, code, err = runGit(ctx, repoRoot, "merge-base", "--is-ancestor", last, headRef)
	if err != nil {
		return Base{}, err
	}
	switch code {
	case 0:
		return Base{Ref: strings.TrimSpace(full), Incremental: true}, nil
	case 1:
		return Base{Ref: baseRef, ForcePushed: true}, nil
	default:
		return Base{}, fmt.Errorf("git merge-base --is-ancestor exited %d", code)
	}
}

// runGit returns a non-zero git exit as exitCode with a nil err; err is set
// only when git could not be run at all.
func runGit(ctx context.Context, root string, args ...string) (stdout string, exitCode int, err error) {
	stdout, _, exitCode, err = runGitStderr(ctx, root, args...)
	return stdout, exitCode, err
}

// runGitStderr is runGit that also returns what git wrote to stderr.
func runGitStderr(ctx context.Context, root string, args ...string) (stdout, stderr string, exitCode int, err error) {
	cmd := gitCommand(ctx, root, args...)
	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", "", -1, ctx.Err()
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return out.String(), errOut.String(), ee.ExitCode(), nil
		}
		return "", "", -1, err
	}
	return out.String(), errOut.String(), 0, nil
}

// gitCommand turns git's prompts off, since nothing can answer a
// credential or ssh prompt here, so git fails instead.
func gitCommand(ctx context.Context, root string, args ...string) *exec.Cmd {
	return promptless(exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...))
}

func promptless(cmd *exec.Cmd) *exec.Cmd {
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "SSH_ASKPASS_REQUIRE=never")
	cmd.WaitDelay = time.Second
	detachTerminal(cmd)
	return cmd
}
