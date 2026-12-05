package prdiff

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
)

func remoteConfig(lines ...string) []byte { return []byte(strings.Join(lines, "\n") + "\n") }

func TestRemoteForPicksTheRemoteByOwnerAndName(t *testing.T) {
	for _, c := range []struct {
		name, config, want string
	}{
		{"https", "remote.upstream.url https://github.com/Acme/Widgets.git", "upstream"},
		{"ssh", "remote.upstream.url git@github.com:acme/widgets.git", "upstream"},
		{"ssh url", "remote.upstream.url ssh://git@github.com/acme/widgets", "upstream"},
		{"dotted name", "remote.team.main.url https://github.com/acme/widgets", "team.main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fake := &prexec.Fake{Script: []prexec.Result{{Out: remoteConfig(
				"remote.origin.url git@github.com:me/widgets.git",
				c.config,
			)}}}

			got, err := RemoteFor(context.Background(), Deps{Git: fake}, "/repo", "acme/widgets")
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("remote = %q, want %q", got, c.want)
			}
			want := "git " + strings.Join(isolated([]string{"-C", "/repo"}, "config", "--get-regexp", `^remote\..*\.url$`), " ")
			if len(fake.Calls) != 1 || fake.Calls[0].Name+" "+strings.Join(fake.Calls[0].Args, " ") != want {
				t.Fatalf("calls = %+v, want one %q", fake.Calls, want)
			}
		})
	}
}

func TestRemoteForRefusesWhenNothingMatches(t *testing.T) {
	for name, res := range map[string]prexec.Result{
		"other repos": {Out: remoteConfig("remote.origin.url git@github.com:me/widgets.git", "remote.local.url /srv/acme/widgets.git")},
		"no remotes":  {Err: prexec.Failure("")},
	} {
		t.Run(name, func(t *testing.T) {
			fake := &prexec.Fake{Script: []prexec.Result{res}}
			_, err := RemoteFor(context.Background(), Deps{Git: fake}, "/repo", "acme/widgets")
			if err == nil || err.Error() != "no remote of /repo points at acme/widgets" {
				t.Fatalf("err = %v", err)
			}
		})
	}

	t.Run("hostile remote name", func(t *testing.T) {
		fake := &prexec.Fake{Script: []prexec.Result{{Out: remoteConfig("remote.--upload-pack=x.url https://github.com/acme/widgets")}}}
		if got, err := RemoteFor(context.Background(), Deps{Git: fake}, "/repo", "acme/widgets"); err == nil {
			t.Fatalf("remote = %q, want a refusal", got)
		}
	})

	t.Run("invalid repo", func(t *testing.T) {
		fake := &prexec.Fake{}
		if _, err := RemoteFor(context.Background(), Deps{Git: fake}, "/repo", "../x/y"); err == nil || !strings.Contains(err.Error(), "invalid repository") {
			t.Fatalf("err = %v, want invalid repository", err)
		}
		if len(fake.Calls) != 0 {
			t.Fatalf("calls = %+v, want none", fake.Calls)
		}
	})
}

func TestEmptyRepoKeepsTodaysBehavior(t *testing.T) {
	fake := &prexec.Fake{}
	got, err := RemoteFor(context.Background(), Deps{Git: fake}, "/repo", "")
	if err != nil || got != "origin" {
		t.Fatalf("RemoteFor = %q, %v; want origin", got, err)
	}
	if len(fake.Calls) != 0 {
		t.Fatalf("calls = %+v, want none", fake.Calls)
	}

	log := filepath.Join(t.TempDir(), "log")
	fakeGH(t, `echo "$@" > `+log+`
pwd >> `+log+`
echo '{"baseRefName":"main","headRefOid":"0123456789abcdef0123456789abcdef01234567"}'
`)
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GHInfo(context.Background(), repo, "", 12); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if lines[0] != "pr view 12 --json baseRefName,headRefOid" || lines[1] != repo {
		t.Fatalf("gh ran %q in %q", lines[0], lines[1])
	}
}

func TestRepoRootReadsTheTopLevelThroughDepsGit(t *testing.T) {
	fake := &prexec.Fake{Script: []prexec.Result{{Out: []byte("/repo/top\n")}}}
	got, err := RepoRoot(context.Background(), Deps{Git: fake}, "/repo/top/sub")
	if err != nil || got != "/repo/top" {
		t.Fatalf("RepoRoot = %q, %v", got, err)
	}
	if want := "git " + strings.Join(isolated([]string{"-C", "/repo/top/sub"}, "rev-parse", "--show-toplevel"), " "); len(fake.Calls) != 1 || fake.Calls[0].Name+" "+strings.Join(fake.Calls[0].Args, " ") != want {
		t.Fatalf("calls = %+v, want one %q", fake.Calls, want)
	}
}

func TestRepoRootRefusesARelativeDirAndANonRepository(t *testing.T) {
	for name, dir := range map[string]string{"empty": "", "relative": "sub"} {
		fake := &prexec.Fake{}
		if _, err := RepoRoot(context.Background(), Deps{Git: fake}, dir); err == nil || len(fake.Calls) != 0 {
			t.Errorf("%s: err %v after %d calls, want a refusal before git", name, err, len(fake.Calls))
		}
	}
	for name, res := range map[string]prexec.Result{
		"not a repo": {Err: prexec.Failure("fatal: not a git repository")},
		"no output":  {},
		"relative":   {Out: []byte("top\n")},
	} {
		fake := &prexec.Fake{Script: []prexec.Result{res}}
		if _, err := RepoRoot(context.Background(), Deps{Git: fake}, "/somewhere"); err == nil || err.Error() != "not inside a git repository: /somewhere" {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestValidRepoTakesOnlyAPlainOwnerAndName(t *testing.T) {
	for _, good := range []string{"acme/web", "Acme/web.go", "a-b/c_d"} {
		if err := ValidRepo(good); err != nil {
			t.Errorf("%q: %v", good, err)
		}
	}
	for _, bad := range []string{"", "acme", "acme/", "../web", "acme/..", "./web", "-acme/web", "acme/web/x", "acme/web#1", "a b/c"} {
		if err := ValidRepo(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
