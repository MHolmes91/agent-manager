package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
)

// ErrRejected marks a write GitHub refused as unprocessable (HTTP 422).
var ErrRejected = errors.New("rejected by GitHub")

// Writer sends the PR actions to GitHub as the user. Every method checks its inputs and refuses
// before any call; none of them ever passes --admin or --delete-branch.
type Writer interface {
	Approve(ctx context.Context, repo string, n int, head string) error
	RequestChanges(ctx context.Context, repo string, n int, head, body string) error
	// ReRequest takes the logins as they are sent, a Bot account with its [bot] suffix.
	ReRequest(ctx context.Context, repo string, n int, logins []string) error
	Merge(ctx context.Context, repo string, n int, head string, plan MergePlan) error
	RerunFailed(ctx context.Context, repo string, runs []int64) error
	// RerunAll re-runs every job of each run; the caller leaves the running runs out.
	RerunAll(ctx context.Context, repo string, runs []int64) error
	RerunJob(ctx context.Context, repo string, job int64) error
	Close(ctx context.Context, repo string, n int) error
}

func NewWriter(r exec.Runner) Writer { return &writer{run: r} }

type writer struct{ run exec.Runner }

func (w *writer) Approve(ctx context.Context, repo string, n int, head string) error {
	if err := checkTarget("approve", repo, n, head); err != nil {
		return err
	}
	_, err := w.run.Run(ctx, "gh", "api", "--method", "POST", fmt.Sprintf("repos/%s/pulls/%d/reviews", repo, n),
		"-f", "event=APPROVE", "-f", "commit_id="+head)
	return fail("approve", err)
}

func (w *writer) RequestChanges(ctx context.Context, repo string, n int, head, body string) error {
	if err := checkTarget("request changes", repo, n, head); err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" {
		return errors.New("request changes: message is empty")
	}
	sr, ok := w.run.(exec.StdinRunner)
	if !ok {
		return errors.New("request changes: runner cannot send stdin")
	}
	in, err := json.Marshal(struct {
		Event    string `json:"event"`
		CommitID string `json:"commit_id"`
		Body     string `json:"body"`
	}{"REQUEST_CHANGES", head, body})
	if err != nil {
		return fmt.Errorf("request changes: %w", err)
	}
	_, err = sr.RunStdin(ctx, in, "gh", "api", "--method", "POST", fmt.Sprintf("repos/%s/pulls/%d/reviews", repo, n), "--input", "-")
	if err != nil && strings.Contains(exec.Stderr(err), "HTTP 422") {
		return fmt.Errorf("request changes: %w: %w", ErrRejected, scrub(err))
	}
	return fail("request changes", err)
}

func (w *writer) ReRequest(ctx context.Context, repo string, n int, logins []string) error {
	if err := checkRepoNumber("re-request review", repo, n); err != nil {
		return err
	}
	if len(logins) == 0 {
		return errors.New("no reviewers to re-request")
	}
	args := []string{"api", "--method", "POST", fmt.Sprintf("repos/%s/pulls/%d/requested_reviewers", repo, n)}
	for _, l := range logins {
		if !validLogin(l) {
			return fmt.Errorf("re-request review: login %q is not a GitHub login", l)
		}
		args = append(args, "-f", "reviewers[]="+l)
	}
	_, err := w.run.Run(ctx, "gh", args...)
	return fail("re-request review", err)
}

func (w *writer) Merge(ctx context.Context, repo string, n int, head string, plan MergePlan) error {
	if err := checkTarget("merge", repo, n, head); err != nil {
		return err
	}
	if !plan.Queue && !validMethod(plan.Method) {
		return fmt.Errorf("merge: plan has no queue and no valid method (%q)", plan.Method)
	}
	args := []string{"pr", "merge", strconv.Itoa(n), "--repo", repo, "--match-head-commit", head}
	if plan.Auto {
		args = append(args, "--auto")
	}
	if !plan.Queue {
		args = append(args, "--"+plan.Method)
	}
	_, err := w.run.Run(ctx, "gh", args...)
	return fail("merge", err)
}

// RerunFailed runs one `gh run rerun --failed` per distinct run, in order, and stops at the first error.
func (w *writer) RerunFailed(ctx context.Context, repo string, runs []int64) error {
	ids, err := checkRuns(repo, runs)
	if err != nil {
		return err
	}
	return w.rerun(ctx, repo, ids, "--failed")
}

func (w *writer) RerunAll(ctx context.Context, repo string, runs []int64) error {
	ids, err := checkRuns(repo, runs)
	if err != nil {
		return err
	}
	return w.rerun(ctx, repo, ids)
}

func (w *writer) RerunJob(ctx context.Context, repo string, job int64) error {
	if !validRepo(repo) {
		return fmt.Errorf("re-run: repo %q is not owner/name", repo)
	}
	if job <= 0 {
		return fmt.Errorf("re-run: job id %d is not positive", job)
	}
	_, err := w.run.Run(ctx, "gh", "run", "rerun", "--job", strconv.FormatInt(job, 10), "--repo", repo)
	return failText(fmt.Sprintf("re-run: job %d: ", job), err)
}

// rerun puts flags before --repo and stops at the first error.
func (w *writer) rerun(ctx context.Context, repo string, ids []int64, flags ...string) error {
	for _, id := range ids {
		args := append(append([]string{"run", "rerun", strconv.FormatInt(id, 10)}, flags...), "--repo", repo)
		if _, err := w.run.Run(ctx, "gh", args...); err != nil {
			return failText(fmt.Sprintf("re-run: run %d: ", id), err)
		}
	}
	return nil
}

// Close closes the PR and nothing more: no comment, and the branch is never deleted.
func (w *writer) Close(ctx context.Context, repo string, n int) error {
	if err := checkRepoNumber("close", repo, n); err != nil {
		return err
	}
	_, err := w.run.Run(ctx, "gh", "pr", "close", strconv.Itoa(n), "--repo", repo)
	return fail("close", err)
}

func checkRepoNumber(action, repo string, n int) error {
	switch {
	case !validRepo(repo):
		return fmt.Errorf("%s: repo %q is not owner/name", action, repo)
	case n <= 0:
		return fmt.Errorf("%s: PR number %d is not positive", action, n)
	}
	return nil
}

func checkTarget(action, repo string, n int, head string) error {
	if err := checkRepoNumber(action, repo, n); err != nil {
		return err
	}
	if head == "" {
		return fmt.Errorf("%s: head commit unknown, refresh first", action)
	}
	if head[0] == '-' || strings.ContainsFunc(head, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return fmt.Errorf("%s: head commit %q is not a commit id", action, head)
	}
	return nil
}

// checkRuns validates the repo and every run id before any call and drops repeated ids.
func checkRuns(repo string, runs []int64) ([]int64, error) {
	if !validRepo(repo) {
		return nil, fmt.Errorf("re-run: repo %q is not owner/name", repo)
	}
	if len(runs) == 0 {
		return nil, errors.New("re-run: no workflow runs to re-run")
	}
	var ids []int64
	for _, id := range runs {
		if id <= 0 {
			return nil, fmt.Errorf("re-run: run id %d is not positive", id)
		}
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// validLogin keeps a login one reviewers[] value: letters, digits, - _ . and the [bot] suffix.
func validLogin(l string) bool {
	if l == "" || l[0] == '-' {
		return false
	}
	for _, c := range l {
		if !(c == '-' || c == '_' || c == '.' || c == '[' || c == ']' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			return false
		}
	}
	return true
}

// scrub drops the argv from an exec.Error, which would otherwise be in its text; the stderr and
// the cause stay reachable through errors.Is and exec.Stderr.
func scrub(err error) error {
	var ee *exec.Error
	if errors.As(err, &ee) {
		return &exec.Error{Stderr: ee.Stderr, Err: ee.Err}
	}
	return err
}

// fail is the action's error: mapped like a read's, with gh's stderr and without the argv.
func fail(action string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", action, mapError(scrub(err)))
}

// failText is fail for the re-runs, whose text is gh's stderr alone unless mapError recognises it.
func failText(prefix string, err error) error {
	if err == nil {
		return nil
	}
	clean := scrub(err)
	if mapped := mapError(clean); mapped != clean {
		return fmt.Errorf("%s%w", prefix, mapped)
	}
	var ee *exec.Error
	if errors.As(clean, &ee) {
		if s := strings.TrimSpace(ee.Stderr); s != "" {
			return fmt.Errorf("%s%s", prefix, s)
		}
		if ee.Err != nil {
			return fmt.Errorf("%s%s", prefix, ee.Err)
		}
	}
	return fmt.Errorf("%s%w", prefix, clean)
}
