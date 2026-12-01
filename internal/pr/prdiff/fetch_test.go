package prdiff

import (
	"context"
	"errors"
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

	refs, err := Fetch(context.Background(), f.clone, 7, "main")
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
	if _, err := Fetch(context.Background(), f.clone, 7, "main"); err != nil {
		t.Fatal(err)
	}
	gitIn(t, f.work, "checkout", "-q", "--orphan", "other")
	other := commitFile(t, f.work, "unrelated")
	gitIn(t, f.work, "push", "-q", "-f", "origin", other+":refs/pull/7/head")

	refs, err := Fetch(context.Background(), f.clone, 7, "main")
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
		number int
		base   string
		prefix string
	}{
		{0, "main", "invalid PR number"},
		{-3, "main", "invalid PR number"},
		{7, "-evil", "invalid base branch"},
		{7, "a b", "invalid base branch"},
		{7, "", "invalid base branch"},
	}
	for _, c := range cases {
		_, err := Fetch(context.Background(), f.clone, c.number, c.base)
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
	_, err := Fetch(context.Background(), f.clone, 99, "main")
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

	_, err := Fetch(ctx, f.clone, 7, "main")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context canceled", err)
	}
	if !strings.Contains(err.Error(), "7") {
		t.Fatalf("err = %v, want the PR number", err)
	}
}
