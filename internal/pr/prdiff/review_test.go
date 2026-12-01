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
			Info: func(context.Context, string, int) (Info, error) {
				return Info{BaseBranch: "main", HeadSHA: headSHA}, nil
			},
			Fetch: func(_ context.Context, repoRoot string, number int, _ string) (Refs, error) {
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
	f.deps.Fetch = func(_ context.Context, repoRoot string, number int, _ string) (Refs, error) {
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
	if got, want := f.mb.calls[1], "base s1 "+root+" refs/am-pr/12/base"; got != want {
		t.Fatalf("ReviewBase call = %q, want %q", got, want)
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
	if got, want := f.mb.calls[1], "base s1 "+root+" refs/am-pr/12/base"; got != want {
		t.Fatalf("ReviewBase call = %q, want %q", got, want)
	}
	if strings.Contains(msg, "force-pushed") {
		t.Fatalf("unexpected force-push text: %q", msg)
	}
}

func TestReviewHeadMismatchWritesNothing(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	f := newReviewFixture(t, strings.Repeat("a", 40))

	_, err := Review(context.Background(), f.deps, "s1", root, 12, "")
	if err == nil || !strings.Contains(err.Error(), "gh pr checkout 12") {
		t.Fatalf("err = %v, want mention of gh pr checkout 12", err)
	}
	if len(f.mb.calls) != 0 {
		t.Fatalf("mailbox calls = %q, want none", f.mb.calls)
	}
}

func TestReviewInfoErrorWritesNothing(t *testing.T) {
	root, commit := newRepo(t)
	commit("a")
	f := newReviewFixture(t, "")
	f.deps.Info = func(context.Context, string, int) (Info, error) { return Info{}, errors.New("gh blew up") }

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
			f.deps.Info = func(context.Context, string, int) (Info, error) { return info, nil }

			_, err := Review(context.Background(), f.deps, "s1", root, 12, "")
			if err == nil || !strings.Contains(err.Error(), "gh pr view 12") {
				t.Fatalf("err = %v, want mention of gh pr view 12", err)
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
