package prdiff

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fetchFixture struct {
	origin, work, clone string
	mainSHA, prSHA      string
}

func newFetchFixture(t *testing.T) fetchFixture {
	t.Helper()
	dir := t.TempDir()
	f := fetchFixture{
		origin: filepath.Join(dir, "origin.git"),
		work:   filepath.Join(dir, "work"),
		clone:  filepath.Join(dir, "clone"),
	}
	gitIn(t, dir, "init", "-q", "--bare", "-b", "main", f.origin)
	gitIn(t, dir, "init", "-q", "-b", "main", f.work)
	f.mainSHA = commitFile(t, f.work, "a")
	gitIn(t, f.work, "remote", "add", "origin", f.origin)
	gitIn(t, f.work, "push", "-q", "origin", "main")
	gitIn(t, f.work, "checkout", "-q", "-b", "feature")
	f.prSHA = commitFile(t, f.work, "b")
	gitIn(t, f.work, "push", "-q", "origin", f.prSHA+":refs/pull/7/head")
	gitIn(t, dir, "clone", "-q", f.origin, f.clone)
	return f
}

func commitFile(t *testing.T, root, msg string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "f.txt"), []byte(msg), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "commit", "-q", "-m", msg)
	return gitIn(t, root, "rev-parse", "HEAD")
}

func TestFetchWritesOnlyAmPrRefs(t *testing.T) {
	f := newFetchFixture(t)
	gitIn(t, f.work, "checkout", "-q", "main")
	f.mainSHA = commitFile(t, f.work, "advanced")
	gitIn(t, f.work, "push", "-q", "origin", "main")
	before := gitIn(t, f.clone, "for-each-ref")

	refs, err := Fetch(context.Background(), f.clone, "origin", 7, "main")
	if err != nil {
		t.Fatal(err)
	}
	if refs.Head != "refs/am-pr/7/head" || refs.Base != "refs/am-pr/7/base" {
		t.Fatalf("refs = %+v", refs)
	}
	if got := gitIn(t, f.clone, "rev-parse", refs.Head); got != f.prSHA {
		t.Fatalf("head = %s, want %s", got, f.prSHA)
	}
	if got := gitIn(t, f.clone, "rev-parse", refs.Base); got != f.mainSHA {
		t.Fatalf("base = %s, want %s", got, f.mainSHA)
	}
	changed := map[string]bool{}
	for _, line := range strings.Split(gitIn(t, f.clone, "for-each-ref"), "\n") {
		changed[line] = true
	}
	for _, line := range strings.Split(before, "\n") {
		delete(changed, line)
	}
	for line := range changed {
		if !strings.HasSuffix(line, "\trefs/am-pr/7/head") && !strings.HasSuffix(line, "\trefs/am-pr/7/base") {
			t.Errorf("unexpected ref change: %q", line)
		}
	}
	if len(changed) != 2 {
		t.Errorf("changed refs = %v, want only am-pr head and base", changed)
	}
}

func TestFetchRefetchAfterForcePush(t *testing.T) {
	f := newFetchFixture(t)
	if _, err := Fetch(context.Background(), f.clone, "origin", 7, "main"); err != nil {
		t.Fatal(err)
	}
	gitIn(t, f.work, "checkout", "-q", "--orphan", "other")
	other := commitFile(t, f.work, "unrelated")
	gitIn(t, f.work, "push", "-q", "-f", "origin", other+":refs/pull/7/head")

	refs, err := Fetch(context.Background(), f.clone, "origin", 7, "main")
	if err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, f.clone, "rev-parse", refs.Head); got != other {
		t.Fatalf("head = %s, want %s", got, other)
	}
}

func TestFetchRejectsBadInput(t *testing.T) {
	f := newFetchFixture(t)
	cases := []struct {
		remote string
		number int
		base   string
		prefix string
	}{
		{"origin", 0, "main", "invalid PR number"},
		{"origin", -3, "main", "invalid PR number"},
		{"origin", 7, "-evil", "invalid base branch"},
		{"origin", 7, "a b", "invalid base branch"},
		{"origin", 7, "", "invalid base branch"},
		{"", 7, "main", "invalid remote"},
		{"--upload-pack=x", 7, "main", "invalid remote"},
		{"a b", 7, "main", "invalid remote"},
	}
	for _, c := range cases {
		_, err := Fetch(context.Background(), f.clone, c.remote, c.number, c.base)
		if err == nil {
			t.Fatalf("Fetch(%d, %q) succeeded", c.number, c.base)
		}
		if !strings.HasPrefix(err.Error(), c.prefix) {
			t.Fatalf("Fetch(%d, %q) error = %v, want prefix %q", c.number, c.base, err, c.prefix)
		}
		if got := gitIn(t, f.clone, "for-each-ref", "refs/am-pr"); got != "" {
			t.Fatalf("Fetch(%d, %q) wrote refs:\n%s", c.number, c.base, got)
		}
	}
}

func TestFetchMissingPullRef(t *testing.T) {
	f := newFetchFixture(t)
	_, err := Fetch(context.Background(), f.clone, "origin", 99, "main")
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "99") || !strings.Contains(err.Error(), "refs/pull/99/head") {
		t.Fatalf("error = %v, want the number and git's stderr", err)
	}
}

func TestFetchCancelledContext(t *testing.T) {
	f := newFetchFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Fetch(ctx, f.clone, "origin", 7, "main")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context canceled", err)
	}
	if !strings.Contains(err.Error(), "7") {
		t.Fatalf("err = %v, want the PR number", err)
	}
}

func TestFetchAndGHInfoUseTheExplicitRepo(t *testing.T) {
	t.Run("fetch reads the named remote", func(t *testing.T) {
		f := newFetchFixture(t)
		fork := filepath.Join(t.TempDir(), "fork.git")
		gitIn(t, f.clone, "init", "-q", "--bare", "-b", "main", fork)
		gitIn(t, f.clone, "push", "-q", fork, "main")
		gitIn(t, f.clone, "remote", "rename", "origin", "upstream")
		gitIn(t, f.clone, "remote", "add", "origin", fork)

		if _, err := Fetch(context.Background(), f.clone, "origin", 7, "main"); err == nil {
			t.Fatal("the fork has no pull/7 but the fetch from origin succeeded")
		}
		refs, err := Fetch(context.Background(), f.clone, "upstream", 7, "main")
		if err != nil {
			t.Fatal(err)
		}
		if got := gitIn(t, f.clone, "rev-parse", refs.Head); got != f.prSHA {
			t.Fatalf("head = %s, want %s", got, f.prSHA)
		}
	})

	t.Run("gh pr view names the repo", func(t *testing.T) {
		log := filepath.Join(t.TempDir(), "log")
		fakeGH(t, `echo "$@" > `+log+`
echo '{"baseRefName":"main","headRefOid":"0123456789abcdef0123456789abcdef01234567"}'
`)
		if _, err := GHInfo(context.Background(), t.TempDir(), "acme/widgets", 12); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(string(raw)); got != "pr view 12 --repo acme/widgets --json baseRefName,headRefOid" {
			t.Fatalf("argv = %q", got)
		}
	})

	t.Run("gh pr view refuses an invalid repo", func(t *testing.T) {
		fakeGH(t, "echo ran >&2\nexit 1\n")
		_, err := GHInfo(context.Background(), t.TempDir(), "-R/x", 12)
		if err == nil || !strings.Contains(err.Error(), "invalid repository") {
			t.Fatalf("err = %v, want invalid repository", err)
		}
	})

	t.Run("review passes both on", func(t *testing.T) {
		root, commit := newRepo(t)
		head := commit("a")
		gitIn(t, root, "remote", "add", "origin", "git@github.com:me/widgets.git")
		gitIn(t, root, "remote", "add", "upstream", "https://github.com/acme/widgets.git")
		var calls []string
		mb := &recordingMailbox{}
		d := Deps{
			Info: func(_ context.Context, _, repo string, number int) (Info, error) {
				calls = append(calls, fmt.Sprintf("info %s %d", repo, number))
				return Info{BaseBranch: "main", HeadSHA: head}, nil
			},
			Fetch: func(_ context.Context, repoRoot, remote string, number int, base string) (Refs, error) {
				calls = append(calls, fmt.Sprintf("fetch %s %d %s", remote, number, base))
				gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/head", head)
				gitIn(t, repoRoot, "update-ref", "refs/am-pr/12/base", head)
				return Refs{Head: "refs/am-pr/12/head", Base: "refs/am-pr/12/base"}, nil
			},
			Mailbox: mb,
		}
		if _, err := ReviewFor(context.Background(), d, "s1", root, 12, "", ReviewOptions{Repo: "Acme/Widgets"}); err != nil {
			t.Fatal(err)
		}
		if want := "info Acme/Widgets 12|fetch upstream 12 main"; strings.Join(calls, "|") != want {
			t.Fatalf("calls = %q, want %q", calls, want)
		}
		if len(mb.calls) != 3 {
			t.Fatalf("mailbox calls = %q", mb.calls)
		}
	})
}
