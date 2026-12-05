package prconfig

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func isolateConfigDir(t *testing.T) {
	t.Helper()
	t.Setenv("AGENT_MANAGER_CONFIG_DIR", t.TempDir())
}

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadReadsReposLoginTeamsBots(t *testing.T) {
	isolateConfigDir(t)
	p := writeConfig(t, `
login = "me-login"
teams = ["acme/web"]
bots = ["bot-a", "bot-b"]
refresh_minutes = 3

[repos."acme/zeta"]
path = "/src/zeta"

[repos."acme/alpha"]
path = "/src/alpha"
show_all = true
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.Login != "me-login" || !reflect.DeepEqual(c.Teams, []string{"acme/web"}) || !reflect.DeepEqual(c.Bots, []string{"bot-a", "bot-b"}) {
		t.Fatalf("got %+v", c)
	}
	want := []Repo{{Name: "acme/alpha", Path: "/src/alpha", ShowAll: true, Source: "prr"}, {Name: "acme/zeta", Path: "/src/zeta", Source: "prr"}}
	if !reflect.DeepEqual(c.Repos, want) {
		t.Fatalf("repos = %+v, want %+v", c.Repos, want)
	}
	if c.RefreshMinutes != 3 {
		t.Fatalf("refresh = %d", c.RefreshMinutes)
	}
}

func TestLoadLeavesPersonalDefaultsEmpty(t *testing.T) {
	isolateConfigDir(t)
	c, err := Load(writeConfig(t, "[repos.\"acme/a\"]\npath = \"/a\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Login != "" || len(c.Teams) != 0 || len(c.Bots) != 0 {
		t.Fatalf("got %+v", c)
	}
}

func TestLoadNoReposIsErrNoRepos(t *testing.T) {
	isolateConfigDir(t)
	_, err := Load(writeConfig(t, "login = \"me-login\"\n"))
	if !errors.Is(err, ErrNoRepos) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadMissingFileNamesThePath(t *testing.T) {
	isolateConfigDir(t)
	p := filepath.Join(t.TempDir(), "absent.toml")
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), p) {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultPathHonoursPRRConfigThenXDG(t *testing.T) {
	t.Setenv("PRR_CONFIG", "/custom/prr.toml")
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	if got := DefaultPath(); got != "/custom/prr.toml" {
		t.Fatalf("got %q", got)
	}
	t.Setenv("PRR_CONFIG", "")
	if got, want := DefaultPath(), filepath.Join("/xdg", "prr", "config.toml"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/x")
	t.Setenv("USERPROFILE", "/home/x")
	if got, want := DefaultPath(), filepath.Join("/home/x", ".config", "prr", "config.toml"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRulesCarryShowAllPerRepo(t *testing.T) {
	isolateConfigDir(t)
	c, err := Load(writeConfig(t, `
login = "me-login"
teams = ["acme/web"]
bots = ["bot-a"]

[repos."acme/a"]
path = "/a"
show_all = true

[repos."acme/b"]
path = "/b"
`))
	if err != nil {
		t.Fatal(err)
	}
	r := c.Rules()
	if r.Login != "me-login" || !reflect.DeepEqual(r.Teams, []string{"acme/web"}) || !reflect.DeepEqual(r.Bots, []string{"bot-a"}) {
		t.Fatalf("rules = %+v", r)
	}
	if !reflect.DeepEqual(r.ShowAll, map[string]bool{"acme/a": true}) {
		t.Fatalf("show_all = %v", r.ShowAll)
	}
	if r.Handled != nil {
		t.Fatal("Handled must stay nil")
	}
}

func TestRefreshMinutesFloorsAtOne(t *testing.T) {
	isolateConfigDir(t)
	for _, v := range []string{"", "refresh_minutes = 0\n", "refresh_minutes = -4\n"} {
		c, err := Load(writeConfig(t, v+"[repos.\"acme/a\"]\npath = \"/a\"\n"))
		if err != nil {
			t.Fatal(err)
		}
		if c.RefreshMinutes != 1 {
			t.Fatalf("%q: refresh = %d", v, c.RefreshMinutes)
		}
	}
}

func TestLoadReadsReadOnlyMergeAndGroup(t *testing.T) {
	isolateConfigDir(t)
	t.Setenv("PRR_READ_ONLY", "")
	p := writeConfig(t, `
read_only = true
merge_mode = "auto"

[repos."acme/alpha"]
path = "/src/alpha"
group = "custom/Group"
merge_method = "squash"
merge_mode = "default"

[repos."acme/beta"]
path = "/src/beta"
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !c.ReadOnly || c.MergeMode != "auto" {
		t.Fatalf("got %+v", c)
	}
	a, ok := c.RepoByName("acme/alpha")
	if !ok || a.Group != "custom/Group" || a.MergeMethod != "squash" || a.MergeMode != "default" {
		t.Fatalf("alpha = %+v", a)
	}
	b, _ := c.RepoByName("acme/beta")
	if b.Group != "" || b.MergeMethod != "" || b.MergeMode != "" {
		t.Fatalf("beta = %+v", b)
	}
}

func TestLoadExpandsTildePaths(t *testing.T) {
	isolateConfigDir(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	p := writeConfig(t, `
[repos."acme/a"]
path = "~/src/a"
[repos."acme/b"]
path = "~"
[repos."acme/c"]
path = "/abs/~/c"
[repos."acme/d"]
path = "~other/d"
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"acme/a": filepath.Join(home, "src/a"),
		"acme/b": home,
		"acme/c": "/abs/~/c",
		"acme/d": "~other/d",
	}
	for name, path := range want {
		r, ok := c.RepoByName(name)
		if !ok || r.Path != path {
			t.Fatalf("%s path = %q, want %q", name, r.Path, path)
		}
	}
}

func TestPRRReadOnlyEnvForcesReadOnly(t *testing.T) {
	isolateConfigDir(t)
	body := "[repos.\"acme/a\"]\npath = \"/a\"\n"
	t.Setenv("PRR_READ_ONLY", "1")
	c, err := Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if !c.ReadOnly {
		t.Fatal("PRR_READ_ONLY=1 must force ReadOnly")
	}
	t.Setenv("PRR_READ_ONLY", "true")
	c, err = Load(writeConfig(t, body))
	if err != nil {
		t.Fatal(err)
	}
	if c.ReadOnly {
		t.Fatal("only the exact value 1 forces ReadOnly")
	}
	t.Setenv("PRR_READ_ONLY", "")
	c, _ = Load(writeConfig(t, body))
	if c.ReadOnly {
		t.Fatal("ReadOnly must default to false")
	}
}

func TestLoadRejectsUnknownPromptKey(t *testing.T) {
	isolateConfigDir(t)
	cases := map[string]string{
		"global":   "[prompts]\nown_respnse = \"x\"\n[repos.\"acme/a\"]\npath = \"/a\"\n",
		"per-repo": "[repos.\"acme/a\"]\npath = \"/a\"\n[repos.\"acme/a\".prompts]\nbogus = \"x\"\n",
	}
	for name, body := range cases {
		p := writeConfig(t, body)
		_, err := Load(p)
		if err == nil {
			t.Fatalf("%s: want error", name)
		}
		key := "own_respnse"
		if name == "per-repo" {
			key = "bogus"
		}
		if !strings.Contains(err.Error(), key) || !strings.Contains(err.Error(), p) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
}

func TestLoadRejectsBadMergeModeAndMethod(t *testing.T) {
	isolateConfigDir(t)
	cases := []struct{ body, key, val string }{
		{"merge_mode = \"fast\"\n[repos.\"acme/a\"]\npath = \"/a\"\n", "merge_mode", "fast"},
		{"[repos.\"acme/a\"]\npath = \"/a\"\nmerge_mode = \"nope\"\n", "merge_mode", "nope"},
		{"[repos.\"acme/a\"]\npath = \"/a\"\nmerge_method = \"ff\"\n", "merge_method", "ff"},
	}
	for _, tc := range cases {
		p := writeConfig(t, tc.body)
		_, err := Load(p)
		if err == nil {
			t.Fatalf("%s=%s: want error", tc.key, tc.val)
		}
		for _, s := range []string{tc.key, tc.val, p} {
			if !strings.Contains(err.Error(), s) {
				t.Fatalf("err %v lacks %q", err, s)
			}
		}
	}
	for _, m := range []string{"merge", "squash", "rebase"} {
		if _, err := Load(writeConfig(t, "[repos.\"acme/a\"]\npath = \"/a\"\nmerge_method = \""+m+"\"\n")); err != nil {
			t.Fatalf("%s: %v", m, err)
		}
	}
}

func TestRepoGroupDefaultsToReposGroup(t *testing.T) {
	isolateConfigDir(t)
	c, err := Load(writeConfig(t, `
[repos."acme/web-app"]
path = "/w"
[repos."acme/api"]
path = "/a"
group = "Mine"
`))
	if err != nil {
		t.Fatal(err)
	}
	if g := c.RepoGroup("acme/web-app"); g != "web-app/Reviews" {
		t.Fatalf("got %q", g)
	}
	if g := c.RepoGroup("ACME/API"); g != "Mine" {
		t.Fatalf("got %q", g)
	}
	if g := c.RepoGroup("other/unknown"); g != "unknown/Reviews" {
		t.Fatalf("got %q", g)
	}
}

func TestEffectiveMergeModeRepoBeatsGlobal(t *testing.T) {
	isolateConfigDir(t)
	c, err := Load(writeConfig(t, `
merge_mode = "auto"
[repos."acme/a"]
path = "/a"
merge_mode = "default"
[repos."acme/b"]
path = "/b"
`))
	if err != nil {
		t.Fatal(err)
	}
	if m := c.EffectiveMergeMode("acme/a"); m != "default" {
		t.Fatalf("a = %q", m)
	}
	if m := c.EffectiveMergeMode("acme/b"); m != "auto" {
		t.Fatalf("b = %q", m)
	}
	if m := c.EffectiveMergeMode("acme/missing"); m != "auto" {
		t.Fatalf("missing = %q", m)
	}
	c2, _ := Load(writeConfig(t, "[repos.\"acme/a\"]\npath = \"/a\"\n"))
	if m := c2.EffectiveMergeMode("acme/a"); m != "default" {
		t.Fatalf("unset = %q", m)
	}
}

func TestLoadReadsPerRepoAndGlobalPrompts(t *testing.T) {
	isolateConfigDir(t)
	c, err := Load(writeConfig(t, `
[prompts]
own_response = "global own"
request_changes = "global rc"

[repos."acme/a"]
path = "/a"

[repos."acme/a".prompts]
handled = "repo handled"
`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Prompts, map[string]string{"own_response": "global own", "request_changes": "global rc"}) {
		t.Fatalf("global = %+v", c.Prompts)
	}
	r, _ := c.RepoByName("acme/a")
	if !reflect.DeepEqual(r.Prompts, map[string]string{"handled": "repo handled"}) {
		t.Fatalf("repo = %+v", r.Prompts)
	}
}

func TestMergeModeIsReadWithoutCaseOrSpaces(t *testing.T) {
	isolateConfigDir(t)
	path := writeConfig(t, "merge_mode = \" Auto \"\n[repos.\"acme/a\"]\npath = \"/a\"\nmerge_mode = \"DEFAULT\"\n[repos.\"acme/b\"]\npath = \"/b\"\n")
	c, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.MergeMode != "auto" || c.EffectiveMergeMode("acme/a") != "default" || c.EffectiveMergeMode("acme/b") != "auto" {
		t.Fatalf("merge modes: global %q, a %q, b %q", c.MergeMode, c.EffectiveMergeMode("acme/a"), c.EffectiveMergeMode("acme/b"))
	}
}

func TestTheFirstBadRepoByNameIsTheOneNamed(t *testing.T) {
	isolateConfigDir(t)
	path := writeConfig(t, "[repos.\"zed/z\"]\nmerge_method = \"x\"\n[repos.\"acme/m\"]\nmerge_method = \"y\"\n[repos.\"beta/b\"]\npath = \"/b\"\n")
	for range 20 {
		_, err := Load(path)
		if err == nil || !strings.Contains(err.Error(), `"acme/m"`) {
			t.Fatalf("err = %v, want the first bad repo by name", err)
		}
	}
}

func TestLoadValidatesGlobalsBeforeReportingNoRepos(t *testing.T) {
	isolateConfigDir(t)
	cases := map[string]string{
		"merge_mode": "merge_mode = \"bogus\"\n",
		"prompts":    "[prompts]\nbogus = \"x\"\n",
	}
	for want, body := range cases {
		p := writeConfig(t, body)
		_, err := Load(p)
		if err == nil || errors.Is(err, ErrNoRepos) || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v", want, err)
		}
	}
	if _, err := Load(writeConfig(t, "merge_mode = \"auto\"\n")); !errors.Is(err, ErrNoRepos) {
		t.Fatalf("valid globals and no repos: err = %v", err)
	}
}
