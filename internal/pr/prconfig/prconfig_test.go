package prconfig

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadReadsReposLoginTeamsBots(t *testing.T) {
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
	want := []Repo{{Name: "acme/alpha", Path: "/src/alpha", ShowAll: true}, {Name: "acme/zeta", Path: "/src/zeta"}}
	if !reflect.DeepEqual(c.Repos, want) {
		t.Fatalf("repos = %+v, want %+v", c.Repos, want)
	}
	if c.RefreshMinutes != 3 {
		t.Fatalf("refresh = %d", c.RefreshMinutes)
	}
}

func TestLoadLeavesPersonalDefaultsEmpty(t *testing.T) {
	c, err := Load(writeConfig(t, "[repos.\"acme/a\"]\npath = \"/a\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Login != "" || len(c.Teams) != 0 || len(c.Bots) != 0 {
		t.Fatalf("got %+v", c)
	}
}

func TestLoadRepoWithoutPathIsAnError(t *testing.T) {
	_, err := Load(writeConfig(t, "[repos.\"acme/nopath\"]\nshow_all = true\n"))
	if err == nil || !strings.Contains(err.Error(), "acme/nopath") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadNoReposIsErrNoRepos(t *testing.T) {
	_, err := Load(writeConfig(t, "login = \"me-login\"\n"))
	if !errors.Is(err, ErrNoRepos) {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadMissingFileNamesThePath(t *testing.T) {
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
	if got, want := DefaultPath(), filepath.Join("/home/x", ".config", "prr", "config.toml"); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestRulesCarryShowAllPerRepo(t *testing.T) {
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
