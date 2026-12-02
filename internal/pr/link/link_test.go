package link

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/testenv"
)

func gitIn(t *testing.T, root string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRepo makes a one-commit repo and returns its dir and HEAD sha. An empty
// remote leaves it without an origin.
func newRepo(t *testing.T, remote string) (dir, sha string) {
	t.Helper()
	dir = t.TempDir()
	gitIn(t, dir, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, dir, "add", "-A")
	gitIn(t, dir, "commit", "-q", "-m", "a")
	if remote != "" {
		gitIn(t, dir, "remote", "add", "origin", remote)
	}
	return dir, gitIn(t, dir, "rev-parse", "HEAD")
}

func TestHeadsReadsShaAndRepoFromSSHRemote(t *testing.T) {
	dir, sha := newRepo(t, "git@github.com:Acme/Widgets.git")
	got := Heads(t.Context(), []Dir{{SessionID: "s1", Dir: dir}})
	want := []Head{{SessionID: "s1", Repo: "Acme/Widgets", SHA: sha}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("Heads = %+v, want %+v", got, want)
	}
}

func TestHeadsReadsHTTPSRemote(t *testing.T) {
	for _, remote := range []string{
		"https://github.com/acme/widgets",
		"https://github.com/acme/widgets.git",
		"https://github.com/acme/widgets/",
		"ssh://git@github.com/acme/widgets.git",
	} {
		dir, sha := newRepo(t, remote)
		got := Heads(t.Context(), []Dir{{SessionID: "s1", Dir: dir}})
		if len(got) != 1 || got[0].Repo != "acme/widgets" || got[0].SHA != sha {
			t.Errorf("remote %q: Heads = %+v", remote, got)
		}
	}
}

func TestHeadsSkipsNonRepoAndNoOrigin(t *testing.T) {
	noOrigin, _ := newRepo(t, "")
	odd, _ := newRepo(t, "/srv/git/widgets.git")
	good, sha := newRepo(t, "https://github.com/acme/widgets")
	got := Heads(t.Context(), []Dir{
		{SessionID: "nonrepo", Dir: t.TempDir()},
		{SessionID: "missing", Dir: filepath.Join(t.TempDir(), "gone")},
		{SessionID: "noorigin", Dir: noOrigin},
		{SessionID: "local", Dir: odd},
		{SessionID: "good", Dir: good},
	})
	want := Head{SessionID: "good", Repo: "acme/widgets", SHA: sha}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("Heads = %+v, want only %+v", got, want)
	}
}

func TestHeadsKeepsInputOrder(t *testing.T) {
	var dirs []Dir
	for _, id := range []string{"a", "b", "c", "d"} {
		dir, _ := newRepo(t, "https://github.com/acme/widgets")
		dirs = append(dirs, Dir{SessionID: id, Dir: dir})
	}
	got := Heads(t.Context(), dirs)
	for i, h := range got {
		if h.SessionID != dirs[i].SessionID {
			t.Fatalf("order = %+v", got)
		}
	}
	if len(got) != len(dirs) {
		t.Fatalf("len = %d", len(got))
	}
}

func TestHeadsBoundedByTimeout(t *testing.T) {
	testenv.SkipPOSIXShell(t)
	fake := t.TempDir()
	script := "#!/bin/sh\nexec sleep 30\n"
	if err := os.WriteFile(filepath.Join(fake, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	dir, _ := newRepo(t, "https://github.com/acme/widgets")
	t.Setenv("PATH", fake+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := dirTimeout
	dirTimeout = 200 * time.Millisecond
	t.Cleanup(func() { dirTimeout = old })

	start := time.Now()
	got := Heads(t.Context(), []Dir{{SessionID: "slow", Dir: dir}})
	if len(got) != 0 {
		t.Fatalf("Heads = %+v, want none", got)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("Heads took %v", d)
	}
}

func TestMatchOnRepoAndHeadSHA(t *testing.T) {
	heads := []Head{
		{SessionID: "other", Repo: "acme/other", SHA: "abc"},
		{SessionID: "hit", Repo: "Acme/Widgets", SHA: "abc"},
	}
	id, ok := Match(heads, domain.PR{Repo: "acme/widgets", HeadOID: "abc"})
	if !ok || id != "hit" {
		t.Fatalf("Match = %q, %v", id, ok)
	}
}

func TestMatchIgnoresSameBranchNameOnOtherSHA(t *testing.T) {
	heads := []Head{{SessionID: "s1", Repo: "acme/widgets", SHA: "old"}}
	if id, ok := Match(heads, domain.PR{Repo: "acme/widgets", HeadOID: "new"}); ok {
		t.Fatalf("Match = %q, want none", id)
	}
}

func TestMatchTwoSessionsReturnsFirst(t *testing.T) {
	heads := []Head{
		{SessionID: "first", Repo: "acme/widgets", SHA: "abc"},
		{SessionID: "second", Repo: "acme/widgets", SHA: "abc"},
	}
	id, ok := Match(heads, domain.PR{Repo: "acme/widgets", HeadOID: "abc"})
	if !ok || id != "first" {
		t.Fatalf("Match = %q, %v", id, ok)
	}
}

func TestMatchForkPRByHeadSHA(t *testing.T) {
	heads := []Head{{SessionID: "fork", Repo: "acme/widgets", SHA: "f00"}}
	pr := domain.PR{Repo: "acme/widgets", HeadOID: "f00"}
	if id, ok := Match(heads, pr); !ok || id != "fork" {
		t.Fatalf("Match = %q, %v", id, ok)
	}
}

func TestMatchEmptyHeadOIDNeverMatches(t *testing.T) {
	heads := []Head{{SessionID: "s1", Repo: "acme/widgets", SHA: ""}}
	if id, ok := Match(heads, domain.PR{Repo: "acme/widgets"}); ok {
		t.Fatalf("Match = %q, want none", id)
	}
}

func TestHeadsSkipsEmptyAndRelativeDir(t *testing.T) {
	cwdRepo, _ := newRepo(t, "https://github.com/acme/ambient")
	if err := os.MkdirAll(filepath.Join(cwdRepo, "sub", "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	good, sha := newRepo(t, "https://github.com/acme/widgets")
	t.Chdir(cwdRepo)

	got := Heads(t.Context(), []Dir{
		{SessionID: "empty", Dir: ""},
		{SessionID: "dot", Dir: "."},
		{SessionID: "rel", Dir: "sub/dir"},
		{SessionID: "good", Dir: good},
	})
	want := Head{SessionID: "good", Repo: "acme/widgets", SHA: sha}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("Heads = %+v, want only %+v", got, want)
	}
}

func TestParseRepo(t *testing.T) {
	for _, tc := range []struct {
		remote, want string
		ok           bool
	}{
		{"git@github.com:acme/web.git", "acme/web", true},
		{"ssh://git@github.com/acme/web.git", "acme/web", true},
		{"ssh://git@github.com:22/acme/web.git", "acme/web", true},
		{"https://github.com/acme/web", "acme/web", true},
		{"https://github.com/acme/web.git/", "acme/web", true},
		{"https://user:token@github.com/acme/web", "acme/web", true},
		{"file:///srv/acme/web.git", "", false},
		{"/srv/git/web.git", "", false},
		{`C:\repos\web`, "", false},
		{"https://github.com/acme/web/extra", "", false},
		{"", "", false},
	} {
		got, ok := parseRepo(tc.remote)
		if got != tc.want || ok != tc.ok {
			t.Errorf("parseRepo(%q) = %q, %t; want %q, %t", tc.remote, got, ok, tc.want, tc.ok)
		}
		if strings.Contains(got, "token") || strings.Contains(got, "user") {
			t.Errorf("parseRepo(%q) = %q carries the credentials", tc.remote, got)
		}
	}
}
