package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
)

type repoEnv struct {
	cfg, prr, home string
}

func isolateRepos(t *testing.T) repoEnv {
	t.Helper()
	e := repoEnv{cfg: t.TempDir(), prr: filepath.Join(t.TempDir(), "prr", "config.toml"), home: t.TempDir()}
	t.Setenv("AGENT_MANAGER_CONFIG_DIR", e.cfg)
	t.Setenv("PRR_CONFIG", e.prr)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", e.home)
	t.Setenv("USERPROFILE", e.home)
	t.Setenv("PRR_READ_ONLY", "")
	return e
}

func (e repoEnv) writePrr(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.prr), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.prr, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (e repoEnv) ours() string { return filepath.Join(e.cfg, "pr", "repos.toml") }

func (e repoEnv) readOurs(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(e.ours())
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func noGH(t *testing.T) *prexec.Fake {
	t.Helper()
	return &prexec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		t.Errorf("unexpected gh call: %s %v", name, args)
		return nil, errors.New("unexpected call")
	}}
}

func ghSays(out string) *prexec.Fake {
	return &prexec.Fake{Script: []prexec.Result{{Out: []byte(out)}}}
}

func runAdd(t *testing.T, runner prexec.Runner, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runPRRepoAdd(&out, runner, args)
	return out.String(), err
}

func TestRepoAddChecksWithGhAndStoresTheCanonicalName(t *testing.T) {
	e := isolateRepos(t)
	gh := ghSays(`{"nameWithOwner":"Acme/Web","isArchived":false}`)
	out, err := runAdd(t, gh, "acme/web")
	if err != nil {
		t.Fatal(err)
	}
	if len(gh.Calls) != 1 || gh.Calls[0].Name != "gh" || strings.Join(gh.Calls[0].Args, " ") != "repo view acme/web --json nameWithOwner,isArchived" {
		t.Fatalf("calls = %+v", gh.Calls)
	}
	want := "added Acme/Web (no clone path)\nrun r in the PR view to read it\n"
	if out != want {
		t.Fatalf("out = %q, want %q", out, want)
	}
	if body := e.readOurs(t); !strings.Contains(body, `"Acme/Web"`) || strings.Contains(body, "acme/web") {
		t.Fatalf("repos.toml = %q", body)
	}
}

func TestRepoAddNoCheckSkipsGh(t *testing.T) {
	e := isolateRepos(t)
	out, err := runAdd(t, noGH(t), "acme/web", "--no-check")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "added acme/web (no clone path)\n") {
		t.Fatalf("out = %q", out)
	}
	if !strings.Contains(e.readOurs(t), `"acme/web"`) {
		t.Fatalf("repos.toml = %q", e.readOurs(t))
	}
}

func TestRepoAddNoCheckStillValidatesTheName(t *testing.T) {
	e := isolateRepos(t)
	if _, err := runAdd(t, noGH(t), "nope", "--no-check"); err == nil {
		t.Fatal("a bad name was accepted with --no-check")
	}
	if e.readOurs(t) != "" {
		t.Fatal("something was written")
	}
}

func TestRepoAddRefusesAnArchivedRepo(t *testing.T) {
	e := isolateRepos(t)
	archived := `{"nameWithOwner":"acme/old","isArchived":true}`
	_, err := runAdd(t, ghSays(archived), "acme/old")
	if err == nil || !strings.Contains(err.Error(), "archived") {
		t.Fatalf("err = %v", err)
	}
	if e.readOurs(t) != "" {
		t.Fatal("an archived repo was written")
	}
	if _, err := runAdd(t, noGH(t), "acme/old", "--no-check"); err != nil {
		t.Fatalf("--no-check should add it: %v", err)
	}
}

func TestRepoAddRefusesABadName(t *testing.T) {
	e := isolateRepos(t)
	long := strings.Repeat("a", 5000) + "/b"
	for _, name := range []string{
		"", "acme", "-x/y", "x/-y", "a/b/c", "a/..", "../b", "./b", "a b/c", "a/b\n", "a/b\x00c",
		"a/\x1b[31mred", "a/b;rm", "/b", "a/", long, strings.Repeat("a", 40) + "/b", "a/" + strings.Repeat("b", 101),
	} {
		_, err := runAdd(t, noGH(t), name)
		if err == nil {
			t.Errorf("%q was accepted", name)
			continue
		}
		if len(err.Error()) > 400 || strings.ContainsAny(err.Error(), "\x00\x1b\n") {
			t.Errorf("%q: unsafe error text %q", name, err.Error())
		}
	}
	if e.readOurs(t) != "" {
		t.Fatal("something was written")
	}
}

func TestRepoAddRefusesABadPathBeforeAnyGhCall(t *testing.T) {
	e := isolateRepos(t)
	for _, path := range []string{"relative/dir", filepath.Join(e.home, "missing"), "/tmp/a\nb", "/tmp/a\x00b", "/tmp/\x1b[31m", "/" + strings.Repeat("d", 9000)} {
		_, err := runAdd(t, noGH(t), "acme/web", "--path", path)
		if err == nil {
			t.Errorf("path %q accepted", path)
			continue
		}
		if len(err.Error()) > 400 || strings.ContainsAny(err.Error(), "\x00\x1b\n") {
			t.Errorf("unsafe error text %q", err.Error())
		}
	}
	if e.readOurs(t) != "" {
		t.Fatal("something was written")
	}
}

func TestRepoAddDuplicate(t *testing.T) {
	e := isolateRepos(t)
	if _, err := runAdd(t, noGH(t), "acme/web", "--no-check"); err != nil {
		t.Fatal(err)
	}
	before := e.readOurs(t)
	_, err := runAdd(t, noGH(t), "ACME/Web", "--no-check")
	if err == nil || err.Error() != "ACME/Web is already added" {
		t.Fatalf("err = %v", err)
	}
	gh := ghSays(`{"nameWithOwner":"acme/web","isArchived":false}`)
	if _, err := runAdd(t, gh, "acme/web"); err == nil || !strings.HasSuffix(err.Error(), "is already added") {
		t.Fatalf("checked add: err = %v", err)
	}
	if e.readOurs(t) != before {
		t.Fatal("a duplicate changed the file")
	}
}

func TestRepoAddRefusesANameAlreadyInPrrsFile(t *testing.T) {
	e := isolateRepos(t)
	e.writePrr(t, "[repos.\"Acme/Web\"]\npath = \""+e.home+"\"\n")
	for _, name := range []string{"acme/web", "Acme/Web"} {
		_, err := runAdd(t, noGH(t), name, "--no-check")
		want := name + " is already configured in " + e.prr + ": edit that file"
		if err == nil || err.Error() != want {
			t.Fatalf("err = %v, want %q", err, want)
		}
	}
	if e.readOurs(t) != "" {
		t.Fatal("repos.toml was written")
	}
}

func TestRepoAddRefusesAnAnswerForAnotherRepository(t *testing.T) {
	e := isolateRepos(t)
	_, err := runAdd(t, ghSays(`{"nameWithOwner":"other/new","isArchived":false}`), "acme/old")
	if err == nil || !strings.Contains(err.Error(), "other/new") || !strings.Contains(err.Error(), "acme/old") {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(e.ours()); statErr == nil {
		t.Fatal("a managed file was created")
	}
}

func TestRepoAddRefusesAnIncompleteAnswer(t *testing.T) {
	e := isolateRepos(t)
	for label, answer := range map[string]string{
		"no isArchived":   `{"nameWithOwner":"acme/web"}`,
		"null isArchived": `{"nameWithOwner":"acme/web","isArchived":null}`,
		"string archived": `{"nameWithOwner":"acme/web","isArchived":"false"}`,
		"no name":         `{"isArchived":false}`,
		"empty":           `{}`,
		"null":            `null`,
	} {
		if _, err := runAdd(t, ghSays(answer), "acme/web"); err == nil {
			t.Errorf("%s: accepted", label)
		}
		if _, statErr := os.Stat(e.ours()); statErr == nil {
			t.Fatalf("%s: a managed file was created", label)
		}
	}
}

func TestRepoAddKeepsGitHubsCasing(t *testing.T) {
	e := isolateRepos(t)
	if _, err := runAdd(t, ghSays(`{"nameWithOwner":"ACME/Web","isArchived":false}`), "acme/web"); err != nil {
		t.Fatal(err)
	}
	if body := e.readOurs(t); !strings.Contains(body, `"ACME/Web"`) {
		t.Fatalf("repos.toml = %q", body)
	}
}

func TestRepoAddUnknownFlagAfterAKnownOneIsSanitized(t *testing.T) {
	e := isolateRepos(t)
	for _, flag := range []string{"--bad\x1b[31mred\x00\r", "--" + strings.Repeat("z", 100000)} {
		_, err := runAdd(t, noGH(t), "acme/web", "--no-check", flag)
		if err == nil {
			t.Fatal("unknown flag accepted")
		}
		text := err.Error()
		if strings.ContainsAny(text, "\x00\x1b\r\n") || len(text) > 600 || !strings.HasSuffix(text, "usage: agent-manager "+usagePRRepoAdd) || errors.Is(err, ErrUsageShown) {
			t.Errorf("err = %.300q (%d bytes)", text, len(text))
		}
	}
	if e.readOurs(t) != "" {
		t.Fatal("something was written")
	}
}

func TestRepoAddAcceptsAPathTheWriterWouldStore(t *testing.T) {
	e := isolateRepos(t)
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	if err := os.Mkdir(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	if err := os.Mkdir(filepath.Join(e.home, "clone"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runAdd(t, noGH(t), "acme/web", "--no-check", "--path", root+sep+"missing"+sep+".."+sep+"clone")
	if err != nil || !strings.HasPrefix(out, "added acme/web ("+clone+")\n") {
		t.Fatalf("out = %q err = %v", out, err)
	}
	for _, bad := range []string{"~" + sep + "bad\n" + sep + ".." + sep + "clone", "~" + sep + strings.Repeat("d", 5000) + sep + ".." + sep + "clone"} {
		if _, err := runAdd(t, noGH(t), "acme/api", "--path", bad); err == nil {
			t.Errorf("%.40q accepted", bad)
		}
	}
	if strings.Contains(e.readOurs(t), "acme/api") {
		t.Fatal("a bad path was written")
	}
}

func TestPrrConfigWithBadGlobalsStopsListAndAdd(t *testing.T) {
	e := isolateRepos(t)
	e.writePrr(t, "merge_mode = \"bogus\"\n")
	if _, err := runList(t); err == nil || !strings.Contains(err.Error(), "merge_mode") || !strings.Contains(err.Error(), e.prr) {
		t.Fatalf("list err = %v", err)
	}
	if _, err := runAdd(t, noGH(t), "acme/web"); err == nil || !strings.Contains(err.Error(), "merge_mode") {
		t.Fatalf("add err = %v", err)
	}
	if _, err := runAdd(t, noGH(t), "acme/web", "--no-check"); err == nil || !strings.Contains(err.Error(), "merge_mode") {
		t.Fatalf("add --no-check err = %v", err)
	}
	if _, statErr := os.Stat(e.ours()); statErr == nil {
		t.Fatal("a managed file was created")
	}
}

func longDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < 3; i++ {
		dir = filepath.Join(dir, strings.Repeat(string(rune('a'+i)), 90))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Skipf("long directory unavailable: %v", err)
	}
	return dir
}

func TestLongValidPathsAreNeverCut(t *testing.T) {
	e := isolateRepos(t)
	clone := longDir(t)
	if len(clone) < 300 {
		t.Skip("temp dir too short for the fixture")
	}
	out, err := runAdd(t, noGH(t), "acme/web", "--no-check", "--path", clone)
	if err != nil || !strings.HasPrefix(out, "added acme/web ("+clone+")\n") {
		t.Fatalf("add: out = %q err = %v", out, err)
	}
	list, err := runList(t)
	if err != nil || !strings.Contains(list, clone+"\n") {
		t.Fatalf("list: %q %v", list, err)
	}
	longPrr := filepath.Join(clone, "prr.toml")
	if err := os.WriteFile(longPrr, []byte("[repos.\"prr/one\"]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRR_CONFIG", longPrr)
	_, err = runAdd(t, noGH(t), "prr/one", "--no-check")
	if want := "prr/one is already configured in " + longPrr + ": edit that file"; err == nil || err.Error() != want {
		t.Fatalf("duplicate: err = %v", err)
	}
	_, err = runRemove(t, "prr/one")
	if want := "prr/one comes from " + longPrr + ": edit that file"; err == nil || err.Error() != want {
		t.Fatalf("remove: err = %v", err)
	}
	_ = e
}

func TestRepoAddWithPathExpandsTilde(t *testing.T) {
	e := isolateRepos(t)
	if err := os.Mkdir(filepath.Join(e.home, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runAdd(t, noGH(t), "acme/web", "--no-check", "--path", "~"+string(filepath.Separator)+"proj")
	if err != nil {
		t.Fatal(err)
	}
	stored := filepath.Join(e.home, "proj")
	if !strings.HasPrefix(out, "added acme/web ("+stored+")\n") {
		t.Fatalf("out = %q", out)
	}
	cfg, err := prconfig.Load(prconfig.DefaultPath())
	if err != nil {
		t.Fatal(err)
	}
	r, ok := cfg.RepoByName("acme/web")
	if !ok || r.Path != stored || r.Source != prconfig.SourceOurs {
		t.Fatalf("repo = %+v", r)
	}
}

func TestGhFailureWritesNothing(t *testing.T) {
	e := isolateRepos(t)
	cases := map[string]prexec.Runner{
		"not found": &prexec.Fake{Script: []prexec.Result{{Err: prexec.Failure("GraphQL: Could not resolve to a Repository with the name 'acme/web'.\nsecond line")}}},
		"no gh":     &prexec.Fake{Script: []prexec.Result{{Err: &prexec.Error{Name: "gh", Args: []string{"repo", "view"}, Err: exec.ErrNotFound}}}},
		"hostile":   &prexec.Fake{Script: []prexec.Result{{Err: prexec.Failure("bad\x1b[31m token\x00\r\nnext")}}},
		"bad json":  ghSays("not json"),
		"bad name":  ghSays(`{"nameWithOwner":"../../etc","isArchived":false}`),
		"empty":     ghSays(`{}`),
	}
	for label, runner := range cases {
		_, err := runAdd(t, runner, "acme/web")
		if err == nil {
			t.Errorf("%s: no error", label)
			continue
		}
		text := err.Error()
		if strings.ContainsAny(text, "\x00\x1b\r\n") || strings.Contains(text, "nameWithOwner,isArchived") || strings.Contains(text, "--json") {
			t.Errorf("%s: unsafe or argv-led text %q", label, text)
		}
		if e.readOurs(t) != "" {
			t.Fatalf("%s: something was written", label)
		}
	}
	_, err := runAdd(t, &prexec.Fake{Script: []prexec.Result{{Err: prexec.Failure("GraphQL: Could not resolve")}}}, "acme/web")
	if err == nil || !strings.Contains(err.Error(), "GraphQL: Could not resolve") {
		t.Fatalf("the gh cause should lead: %v", err)
	}
}

func TestGhCallHasATimeout(t *testing.T) {
	if prRepoGHTimeout != 30*time.Second {
		t.Fatalf("timeout = %v", prRepoGHTimeout)
	}
}

func runList(t *testing.T) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runPRRepoList(&out, nil)
	return out.String(), err
}

func TestRepoListShowsSources(t *testing.T) {
	e := isolateRepos(t)
	dir := filepath.Join(e.home, "web")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e.writePrr(t, "[repos.\"zed/last\"]\npath = \"/x/last\"\n[repos.\"acme/api\"]\n")
	if _, err := runAdd(t, noGH(t), "mid/web", "--no-check", "--path", dir); err != nil {
		t.Fatal(err)
	}
	if _, err := runAdd(t, noGH(t), "beta/none", "--no-check"); err != nil {
		t.Fatal(err)
	}
	out, err := runList(t)
	if err != nil {
		t.Fatal(err)
	}
	var rows [][]string
	for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		rows = append(rows, strings.Fields(line))
	}
	want := [][]string{
		{"acme/api", "prr", "-"},
		{"beta/none", "agent-manager", "-"},
		{"mid/web", "agent-manager", dir},
		{"zed/last", "prr", "/x/last"},
	}
	if len(rows) != len(want) {
		t.Fatalf("out = %q", out)
	}
	for i := range want {
		if strings.Join(rows[i], "|") != strings.Join(want[i], "|") {
			t.Errorf("row %d = %v, want %v", i, rows[i], want[i])
		}
	}
}

func TestRepoListWithNoReposPrintsTheHint(t *testing.T) {
	e := isolateRepos(t)
	want := `no PR repos configured: add [repos."owner/name"] with a path to ` + e.prr + "\n"
	out, err := runList(t)
	if err != nil || out != want {
		t.Fatalf("missing file: out = %q err = %v", out, err)
	}
	e.writePrr(t, "login = \"me\"\n")
	out, err = runList(t)
	if err != nil || out != want {
		t.Fatalf("empty file: out = %q err = %v", out, err)
	}
}

func TestRepoListInvalidConfigNamesTheFile(t *testing.T) {
	e := isolateRepos(t)
	e.writePrr(t, "this is = = not toml")
	_, err := runList(t)
	if err == nil || !strings.Contains(err.Error(), e.prr) {
		t.Fatalf("err = %v", err)
	}
	e.writePrr(t, "[repos.\"a/b\"]\n")
	if err := os.MkdirAll(filepath.Dir(e.ours()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.ours(), []byte("[repos\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = runList(t)
	if err == nil || !strings.Contains(err.Error(), "repos.toml") {
		t.Fatalf("err = %v", err)
	}
}

func runRemove(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	err := runPRRepoRemove(&out, args)
	return out.String(), err
}

func TestRepoRemoveOursOnly(t *testing.T) {
	e := isolateRepos(t)
	e.writePrr(t, "[repos.\"prr/one\"]\n")
	if _, err := runAdd(t, noGH(t), "mine/two", "--no-check"); err != nil {
		t.Fatal(err)
	}
	prrBefore, _ := os.ReadFile(e.prr)

	_, err := runRemove(t, "prr/one")
	if want := "prr/one comes from " + e.prr + ": edit that file"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	_, err = runRemove(t, "nobody/home")
	if want := "nobody/home is not in " + e.ours(); err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	out, err := runRemove(t, "MINE/two")
	if err != nil || out != "removed MINE/two\n" {
		t.Fatalf("out = %q err = %v", out, err)
	}
	if strings.Contains(e.readOurs(t), "mine/two") {
		t.Fatalf("still there: %q", e.readOurs(t))
	}
	if prrAfter, _ := os.ReadFile(e.prr); string(prrAfter) != string(prrBefore) {
		t.Fatal("prr's file changed")
	}
}

func TestRepoRemoveHostileNames(t *testing.T) {
	isolateRepos(t)
	for _, name := range []string{"a\x1b[31m/b", "x\ny/z", strings.Repeat("a", 5000)} {
		_, err := runRemove(t, name)
		if err == nil || len(err.Error()) > 600 || strings.ContainsAny(err.Error(), "\x00\x1b\n") {
			t.Errorf("%q: err = %q", name, err)
		}
	}
}

func TestRepoRemoveFromABrokenOursFileStillWorksForOursOnly(t *testing.T) {
	e := isolateRepos(t)
	if _, err := runAdd(t, noGH(t), "mine/two", "--no-check"); err != nil {
		t.Fatal(err)
	}
	e.writePrr(t, "this is = = not toml")
	if _, err := runRemove(t, "mine/two"); err != nil {
		t.Fatalf("remove should not need prr's file to parse: %v", err)
	}
	_, err := runRemove(t, "mine/two")
	if err == nil || !strings.Contains(err.Error(), e.prr) {
		t.Fatalf("a missing name with a broken prr file should say why: %v", err)
	}
}

type fileState struct {
	body string
	mode os.FileMode
	mod  time.Time
}

func stateOf(t *testing.T, path string) fileState {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fileState{string(data), fi.Mode(), fi.ModTime()}
}

func TestRepoNeverTouchesThePrrFile(t *testing.T) {
	e := isolateRepos(t)
	e.writePrr(t, "# my comment\nlogin = \"me\"\n[repos.\"prr/one\"]\n")
	past := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(e.prr, past, past); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(e.prr, 0o400); err != nil {
		t.Fatal(err)
	}
	before := stateOf(t, e.prr)
	gh := &prexec.Fake{Handler: func(string, []string) ([]byte, error) {
		return []byte(`{"nameWithOwner":"mine/two","isArchived":false}`), nil
	}}
	steps := []func(){
		func() { _, _ = runAdd(t, gh, "mine/two") },
		func() { _, _ = runAdd(t, noGH(t), "prr/one", "--no-check") },
		func() { _, _ = runAdd(t, noGH(t), "mine/two", "--no-check") },
		func() { _, _ = runList(t) },
		func() { _, _ = runRemove(t, "prr/one") },
		func() { _, _ = runRemove(t, "mine/two") },
		func() { _, _ = runRemove(t, "mine/two") },
	}
	for i, step := range steps {
		step()
		if after := stateOf(t, e.prr); after != before {
			t.Fatalf("step %d changed prr's file: %+v -> %+v", i, before, after)
		}
	}
}

func TestRepoNeverWritesPrrsFileWhenOursIsTheSameFile(t *testing.T) {
	e := isolateRepos(t)
	e.writePrr(t, "[repos.\"prr/one\"]\n")
	if err := os.MkdirAll(filepath.Dir(e.ours()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(e.prr, e.ours()); err != nil {
		t.Skip("hard links unavailable")
	}
	before := stateOf(t, e.prr)
	if _, err := runAdd(t, noGH(t), "mine/two", "--no-check"); err == nil {
		t.Fatal("add wrote through a hard link to prr's file")
	}
	if _, err := runRemove(t, "mine/two"); err == nil {
		t.Fatal("remove wrote through a hard link to prr's file")
	}
	if stateOf(t, e.prr) != before {
		t.Fatal("prr's file changed")
	}
}

func TestUsageErrorsExitNonZero(t *testing.T) {
	isolateRepos(t)
	real := prRepoRunner
	prRepoRunner = noGH(t)
	t.Cleanup(func() { prRepoRunner = real })
	pr := Commands("test", nil)["pr"]
	caller := func() string {
		t.Fatal("the caller was resolved")
		return ""
	}
	cases := map[string][]string{
		"no verb":            {"repo"},
		"unknown verb":       {"repo", "bogus"},
		"add no name":        {"repo", "add"},
		"add two names":      {"repo", "add", "a/b", "c/d"},
		"add path no value":  {"repo", "add", "a/b", "--path"},
		"add empty path":     {"repo", "add", "a/b", "--path="},
		"add unknown flag":   {"repo", "add", "a/b", "--bogus=1"},
		"list with operand":  {"repo", "list", "x"},
		"remove no name":     {"repo", "remove"},
		"remove two names":   {"repo", "remove", "a/b", "c/d"},
		"remove with a flag": {"repo", "remove", "a/b", "--path", "/x"},
	}
	for label, args := range cases {
		err := pr(args, caller, t.TempDir())
		if err == nil {
			t.Errorf("%s: no error", label)
			continue
		}
		if !strings.HasPrefix(err.Error(), "usage: agent-manager pr repo") && !strings.Contains(err.Error(), "pr repo") {
			t.Errorf("%s: err = %v", label, err)
		}
		if errors.Is(err, ErrUsageShown) {
			t.Errorf("%s: reported as shown", label)
		}
	}
	for _, args := range [][]string{{"repo", "-h"}, {"repo", "add", "-h"}, {"repo", "list", "--help"}, {"repo", "remove", "-h"}} {
		if err := pr(args, caller, t.TempDir()); !errors.Is(err, ErrUsageShown) {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

func TestHelpListsThePRRepoVerbs(t *testing.T) {
	help := Help("dev", false)
	for _, line := range []string{usagePRRepo, usagePRRepoAdd, usagePRRepoList, usagePRRepoRemove, "pr <diff|repo>"} {
		if !strings.Contains(help, "agent-manager "+line+"\n") {
			t.Errorf("help lacks %q", line)
		}
	}
}

func TestHostileGhAndConfigTextIsBoundedPerField(t *testing.T) {
	e := isolateRepos(t)
	huge := strings.Repeat("x", 100000)
	_, err := runAdd(t, &prexec.Fake{Script: []prexec.Result{{Err: prexec.Failure(huge + "\nnext")}}}, "acme/web")
	if err == nil || len(err.Error()) > 700 || !strings.Contains(err.Error(), "cannot check acme/web with gh: ") || !strings.Contains(err.Error(), "--no-check") {
		t.Fatalf("gh stderr: err = %.200v (%d bytes)", err, len(err.Error()))
	}
	e.writePrr(t, "[repos.\""+huge+"/y\"]\n[repos.\"acme/api\"]\npath = \"/x/api\"\n")
	out, err := runList(t)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("lines = %d", len(lines))
	}
	for _, line := range lines {
		if len(line) > 400 || !strings.Contains(line, "prr") {
			t.Errorf("line of %d bytes: %.120q", len(line), line)
		}
	}
	if !strings.HasSuffix(lines[0], "/x/api") && !strings.HasSuffix(lines[1], "/x/api") {
		t.Fatalf("the valid path was cut: %q", out)
	}
	if strings.Index(lines[0], "prr") > 400 {
		t.Fatal("the name column widened the table")
	}
}

func TestAMaximumLengthValidNameIsNeverCut(t *testing.T) {
	isolateRepos(t)
	name := strings.Repeat("o", 39) + "/" + strings.Repeat("r", 100)
	out, err := runAdd(t, noGH(t), name, "--no-check")
	if err != nil || !strings.HasPrefix(out, "added "+name+" (") {
		t.Fatalf("add: %q %v", out, err)
	}
	if _, err := runAdd(t, noGH(t), name, "--no-check"); err == nil || err.Error() != name+" is already added" {
		t.Fatalf("duplicate: %v", err)
	}
	if out, err := runRemove(t, name); err != nil || out != "removed "+name+"\n" {
		t.Fatalf("remove: %q %v", out, err)
	}
}
