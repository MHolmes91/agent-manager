package prdiff

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

type recordingMailbox struct{ calls []string }

func (m *recordingMailbox) ReviewRepo(sessionID, target string) (string, error) {
	m.calls = append(m.calls, fmt.Sprintf("repo %s %s", sessionID, target))
	return "repo ok", nil
}

func (m *recordingMailbox) ReviewBase(sessionID, cwd, ref string) (string, error) {
	m.calls = append(m.calls, fmt.Sprintf("base %s %s %s", sessionID, cwd, ref))
	return "base ok", nil
}

func (m *recordingMailbox) ReviewScope(sessionID, scope string) (string, error) {
	m.calls = append(m.calls, fmt.Sprintf("scope %s %s", sessionID, scope))
	return "scope ok", nil
}

type reviewFixture struct {
	deps Deps
	mb   *recordingMailbox
}

func newReviewFixture(t *testing.T, headSHA string) reviewFixture {
	t.Helper()
	mb := &recordingMailbox{}
	return reviewFixture{
		mb: mb,
		deps: Deps{
			Info: func(context.Context, string, string, int) (Info, error) {
				return Info{BaseBranch: "main", HeadSHA: headSHA}, nil
			},
			Fetch: func(_ context.Context, repoRoot, _ string, number int, _ string) (Refs, error) {
				refs := Refs{
					Head: fmt.Sprintf("refs/am-pr/%d/head", number),
					Base: fmt.Sprintf("refs/am-pr/%d/base", number),
				}
				gitIn(t, repoRoot, "update-ref", refs.Head, "HEAD")
				gitIn(t, repoRoot, "update-ref", refs.Base, "HEAD")
				return refs, nil
			},
			Mailbox: mb,
		},
	}
}

func TestReviewIncremental(t *testing.T) {
	root, commit := newRepo(t)
	last := commit("a")
	head := commit("b")
	f := newReviewFixture(t, head)
	f.deps.Fetch = func(_ context.Context, repoRoot, _ string, number int, _ string) (Refs, error) {
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/head", head)
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/base", last)
		return Refs{Head: "refs/am-pr/12/head", Base: "refs/am-pr/12/base"}, nil
	}

	msg, err := Review(context.Background(), f.deps, "s1", root, 12, last)
	if err != nil {
		t.Fatal(err)
	}
	top := gitIn(t, root, "rev-parse", "--show-toplevel")
	want := []string{
		"repo s1 " + top,
		"base s1 " + root + " " + last,
		"scope s1 branch",
	}
	if strings.Join(f.mb.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", f.mb.calls, want)
	}
	if !strings.Contains(msg, last[:7]) {
		t.Fatalf("message %q does not mention %s", msg, last[:7])
	}
	if strings.Contains(msg, "force-pushed") {
		t.Fatalf("unexpected force-push text: %q", msg)
	}
}

func TestReviewForcePushedMessage(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	old := commit("b")
	gitIn(t, root, "reset", "-q", "--hard", "HEAD~1")
	head := commit("b-amended")
	f := newReviewFixture(t, head)

	msg, err := Review(context.Background(), f.deps, "s1", root, 12, old)
	if err != nil {
		t.Fatal(err)
	}
	top := gitIn(t, root, "rev-parse", "--show-toplevel")
	wantCalls := []string{
		"repo s1 " + top,
		"base s1 " + root + " refs/am-pr/12/base",
		"scope s1 branch",
	}
	if strings.Join(f.mb.calls, "|") != strings.Join(wantCalls, "|") {
		t.Fatalf("calls = %q, want %q", f.mb.calls, wantCalls)
	}
	if !strings.Contains(msg, "force-pushed since your last review: showing the full PR diff") {
		t.Fatalf("message %q lacks force-push text", msg)
	}
}

func TestReviewNoLastShowsFullDiff(t *testing.T) {
	root, commit := newRepo(t)
	head := commit("a")
	f := newReviewFixture(t, head)

	msg, err := Review(context.Background(), f.deps, "s1", root, 12, "")
	if err != nil {
		t.Fatal(err)
	}
	top := gitIn(t, root, "rev-parse", "--show-toplevel")
	wantCalls := []string{
		"repo s1 " + top,
		"base s1 " + root + " refs/am-pr/12/base",
		"scope s1 branch",
	}
	if strings.Join(f.mb.calls, "|") != strings.Join(wantCalls, "|") {
		t.Fatalf("calls = %q, want %q", f.mb.calls, wantCalls)
	}
	if !strings.Contains(msg, "PR 12: showing the full PR diff") {
		t.Fatalf("message %q lacks full-diff text", msg)
	}
	if strings.Contains(msg, "force-pushed") {
		t.Fatalf("unexpected force-push text: %q", msg)
	}
}

func TestReviewHeadMismatchWritesNothing(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	b := commit("b")
	gitIn(t, root, "reset", "-q", "--hard", "HEAD~1")
	f := newReviewFixture(t, b)
	f.deps.Fetch = func(_ context.Context, repoRoot, _ string, _ int, _ string) (Refs, error) {
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/head", b)
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/base", b)
		return Refs{Head: "refs/am-pr/12/head", Base: "refs/am-pr/12/base"}, nil
	}

	_, err := Review(context.Background(), f.deps, "s1", root, 12, "")
	if err == nil || !strings.Contains(err.Error(), "gh pr checkout 12") {
		t.Fatalf("err = %v, want mention of gh pr checkout 12", err)
	}
	var notAt *NotAtHeadError
	if !errors.As(err, &notAt) || notAt.Number != 12 {
		t.Fatalf("err = %#v, want a NotAtHeadError for 12", err)
	}
	if len(f.mb.calls) != 0 {
		t.Fatalf("mailbox calls = %q, want none", f.mb.calls)
	}
}

func TestReviewFetchedHeadDiffersFromGH(t *testing.T) {
	root, commit := newRepo(t)
	a := commit("a")
	head := commit("b")
	f := newReviewFixture(t, head)
	f.deps.Fetch = func(_ context.Context, repoRoot, _ string, _ int, _ string) (Refs, error) {
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/head", a)
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/base", a)
		return Refs{Head: "refs/am-pr/12/head", Base: "refs/am-pr/12/base"}, nil
	}

	_, err := Review(context.Background(), f.deps, "s1", root, 12, a)
	if err == nil {
		t.Fatal("want an error")
	}
	for _, s := range []string{"pull/12/head", a[:7], head[:7], "gh reports", "origin is the PR's repository"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("err = %v, lacks %q", err, s)
		}
	}
	if len(f.mb.calls) != 0 {
		t.Fatalf("mailbox calls = %q, want none", f.mb.calls)
	}
}

func TestReviewComparesHeadsIgnoringCase(t *testing.T) {
	root, commit := newRepo(t)
	last := commit("a")
	head := commit("b")
	f := newReviewFixture(t, strings.ToUpper(head))
	f.deps.Fetch = func(_ context.Context, repoRoot, _ string, _ int, _ string) (Refs, error) {
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/head", head)
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/base", last)
		return Refs{Head: "refs/am-pr/12/head", Base: "refs/am-pr/12/base"}, nil
	}

	msg, err := Review(context.Background(), f.deps, "s1", root, 12, last)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg, "since your last review") || len(f.mb.calls) != 3 {
		t.Fatalf("msg = %q, calls = %q", msg, f.mb.calls)
	}
}

type failingMailbox struct {
	recordingMailbox
	failOn string
}

func (m *failingMailbox) ReviewBase(sessionID, cwd, ref string) (string, error) {
	m.recordingMailbox.calls = append(m.recordingMailbox.calls, "base")
	if m.failOn == "base" {
		return "", errors.New("mailbox down")
	}
	return "", nil
}

func TestReviewWrapsMailboxErrorWithStep(t *testing.T) {
	root, commit := newRepo(t)
	head := commit("a")
	f := newReviewFixture(t, head)
	mb := &failingMailbox{failOn: "base"}
	f.deps.Mailbox = mb

	_, err := Review(context.Background(), f.deps, "s1", root, 12, "")
	if err == nil || !strings.Contains(err.Error(), "review-base") || !strings.Contains(err.Error(), "mailbox down") {
		t.Fatalf("err = %v, want review-base wrapping mailbox down", err)
	}
	top := gitIn(t, root, "rev-parse", "--show-toplevel")
	want := []string{"repo s1 " + top, "base"}
	if strings.Join(mb.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", mb.calls, want)
	}
}

func TestReviewInfoErrorWritesNothing(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	f := newReviewFixture(t, "")
	f.deps.Info = func(context.Context, string, string, int) (Info, error) { return Info{}, errors.New("gh blew up") }

	_, err := Review(context.Background(), f.deps, "s1", root, 12, "")
	if err == nil || !strings.Contains(err.Error(), "gh blew up") {
		t.Fatalf("err = %v, want gh blew up", err)
	}
	if len(f.mb.calls) != 0 {
		t.Fatalf("mailbox calls = %q, want none", f.mb.calls)
	}
}

func TestReviewRejectsEmptyInfo(t *testing.T) {
	for name, info := range map[string]Info{
		"empty base branch": {HeadSHA: strings.Repeat("a", 40)},
		"empty head sha":    {BaseBranch: "main"},
	} {
		t.Run(name, func(t *testing.T) {
			root, commit := newRepo(t)
			commit("a")
			f := newReviewFixture(t, "")
			f.deps.Info = func(context.Context, string, string, int) (Info, error) { return info, nil }
			fetched := false
			f.deps.Fetch = func(context.Context, string, string, int, string) (Refs, error) {
				fetched = true
				return Refs{}, nil
			}

			_, err := Review(context.Background(), f.deps, "s1", root, 12, "")
			if err == nil || !strings.Contains(err.Error(), "gh pr view 12") {
				t.Fatalf("err = %v, want mention of gh pr view 12", err)
			}
			if fetched {
				t.Fatal("Fetch was called")
			}
			if len(f.mb.calls) != 0 {
				t.Fatalf("mailbox calls = %q, want none", f.mb.calls)
			}
		})
	}
}

func TestReviewOutsideRepo(t *testing.T) {
	f := newReviewFixture(t, "")
	_, err := Review(context.Background(), f.deps, "s1", t.TempDir(), 12, "")
	if err == nil || !strings.Contains(err.Error(), "not inside a git repository") {
		t.Fatalf("err = %v", err)
	}
	if len(f.mb.calls) != 0 {
		t.Fatalf("mailbox calls = %q, want none", f.mb.calls)
	}
}

func TestPhase1DiffCommandUnchanged(t *testing.T) {
	f := newFetchFixture(t)
	gitIn(t, f.clone, "fetch", "-q", "origin", "refs/pull/7/head")
	gitIn(t, f.clone, "checkout", "-q", "--detach", "FETCH_HEAD")
	var asked []string
	mb := &recordingMailbox{}
	d := Deps{
		Info: func(_ context.Context, _, repo string, number int) (Info, error) {
			asked = append(asked, fmt.Sprintf("%q %d", repo, number))
			return Info{BaseBranch: "main", HeadSHA: f.prSHA}, nil
		},
		Fetch:   Fetch,
		Mailbox: mb,
	}

	msg, err := Review(context.Background(), d, "s1", f.clone, 7, "")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{`"" 7`}; strings.Join(asked, "|") != strings.Join(want, "|") {
		t.Fatalf("gh asked %q, want %q (no --repo)", asked, want)
	}
	if got := gitIn(t, f.clone, "rev-parse", "refs/am-pr/7/head"); got != f.prSHA {
		t.Fatalf("refs/am-pr/7/head = %s, want %s from origin", got, f.prSHA)
	}
	top := gitIn(t, f.clone, "rev-parse", "--show-toplevel")
	want := []string{"repo s1 " + top, "base s1 " + f.clone + " refs/am-pr/7/base", "scope s1 branch"}
	if strings.Join(mb.calls, "|") != strings.Join(want, "|") {
		t.Fatalf("calls = %q, want %q", mb.calls, want)
	}
	if !strings.HasPrefix(msg, "PR 7: showing the full PR diff") {
		t.Fatalf("message = %q", msg)
	}
}

func TestReviewForReportsTheRootAndTheBaseCommitItPointedAt(t *testing.T) {
	root, commit := newRepo(t)
	first := commit("a")
	head := commit("b")
	f := newReviewFixture(t, head)
	f.deps.Fetch = func(_ context.Context, repoRoot, _ string, number int, _ string) (Refs, error) {
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/head", head)
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/base", first)
		return Refs{Head: "refs/am-pr/12/head", Base: "refs/am-pr/12/base"}, nil
	}
	var got ReviewResult
	if _, err := ReviewFor(context.Background(), f.deps, "s1", root, 12, "", ReviewOptions{Result: &got}); err != nil {
		t.Fatal(err)
	}
	if want := (ReviewResult{Root: gitIn(t, root, "rev-parse", "--show-toplevel"), BaseSHA: first}); got != want {
		t.Fatalf("result = %+v, want %+v", got, want)
	}
}

func TestReviewForWithAResultWritesNothingToTheMailbox(t *testing.T) {
	root, commit := newRepo(t)
	first := commit("a")
	head := commit("b")
	f := newReviewFixture(t, head)
	f.deps.Fetch = func(_ context.Context, repoRoot, _ string, number int, _ string) (Refs, error) {
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/head", head)
		gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/base", first)
		return Refs{Head: "refs/am-pr/12/head", Base: "refs/am-pr/12/base"}, nil
	}
	var got ReviewResult
	msg, err := ReviewFor(context.Background(), f.deps, "s1", root, 12, "", ReviewOptions{Result: &got})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.mb.calls) != 0 {
		t.Fatalf("mailbox calls = %q, want none: the caller stores the base itself", f.mb.calls)
	}
	if got.BaseSHA != first || !strings.HasPrefix(msg, "PR 12: showing the full PR diff") {
		t.Fatalf("result %+v, message %q", got, msg)
	}
}
