package prdiff

import (
	"context"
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
	before := gitIn(t, f.clone, "for-each-ref", "refs/heads")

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
	if after := gitIn(t, f.clone, "for-each-ref", "refs/heads"); after != before {
		t.Fatalf("branches changed:\n%s\n--\n%s", before, after)
	}
	for _, line := range strings.Split(gitIn(t, f.clone, "for-each-ref", "--format=%(refname)"), "\n") {
		switch {
		case strings.HasPrefix(line, "refs/am-pr/7/"), strings.HasPrefix(line, "refs/heads/"), strings.HasPrefix(line, "refs/remotes/"):
		default:
			t.Fatalf("unexpected ref %q", line)
		}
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
	}{
		{0, "main"},
		{-3, "main"},
		{7, "-evil"},
		{7, "a b"},
		{7, ""},
	}
	for _, c := range cases {
		_, err := Fetch(context.Background(), f.clone, c.number, c.base)
		if err == nil {
			t.Fatalf("Fetch(%d, %q) succeeded", c.number, c.base)
		}
		if !strings.Contains(err.Error(), "invalid") {
			t.Fatalf("Fetch(%d, %q) error = %v, want an input error", c.number, c.base, err)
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
