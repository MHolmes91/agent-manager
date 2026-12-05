package prconfig

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// isolate points every directory the package reads at temp ones and returns the
// agent-manager config dir.
func isolate(t *testing.T) string {
	t.Helper()
	cfg := t.TempDir()
	t.Setenv("AGENT_MANAGER_CONFIG_DIR", cfg)
	t.Setenv("PRR_CONFIG", filepath.Join(t.TempDir(), "prr", "config.toml"))
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PRR_READ_ONLY", "")
	return cfg
}

func writeAt(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReposPathIsUnderTheConfigDirAtCallTime(t *testing.T) {
	a := isolate(t)
	if got, want := ReposPath(), filepath.Join(a, "pr", "repos.toml"); got != want {
		t.Fatalf("ReposPath = %q, want %q", got, want)
	}
	b := t.TempDir()
	t.Setenv("AGENT_MANAGER_CONFIG_DIR", b)
	if got, want := ReposPath(), filepath.Join(b, "pr", "repos.toml"); got != want {
		t.Fatalf("ReposPath = %q, want %q", got, want)
	}
}

func TestLoadMergesBothFilesAndPrrWinsOnADuplicate(t *testing.T) {
	isolate(t)
	prr := writeConfig(t, "login = \"me\"\n[repos.\"acme/shared\"]\npath = \"/prr/shared\"\ngroup = \"g\"\n[repos.\"acme/only-prr\"]\npath = \"/prr/only\"\n")
	writeAt(t, ReposPath(), "[repos.\"ACME/Shared\"]\npath = \"/ours/shared\"\n[repos.\"acme/only-ours\"]\npath = \"/ours/only\"\n")
	c, err := Load(prr)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Repos) != 3 || c.Login != "me" {
		t.Fatalf("got %+v", c)
	}
	shared, ok := c.RepoByName("acme/shared")
	if !ok || shared.Path != "/prr/shared" || shared.Source != "prr" || shared.Group != "g" {
		t.Fatalf("shared = %+v", shared)
	}
	ours, ok := c.RepoByName("acme/only-ours")
	if !ok || ours.Path != "/ours/only" || ours.Source != "agent-manager" {
		t.Fatalf("ours = %+v", ours)
	}
	if r, _ := c.RepoByName("acme/only-prr"); r.Source != "prr" {
		t.Fatalf("only-prr = %+v", r)
	}
}

func TestNoPrrFileIsFineWhenOursHasRepos(t *testing.T) {
	isolate(t)
	writeAt(t, ReposPath(), "[repos.\"acme/a\"]\n")
	c, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Repos) != 1 || c.Repos[0].Name != "acme/a" || c.Repos[0].Source != "agent-manager" || c.RefreshMinutes != 1 {
		t.Fatalf("got %+v", c)
	}
}

func TestNoReposAnywhereIsErrNoRepos(t *testing.T) {
	isolate(t)
	writeAt(t, ReposPath(), "# nothing yet\n")
	_, err := Load(writeConfig(t, "login = \"x\"\n"))
	if !errors.Is(err, ErrNoRepos) {
		t.Fatalf("err = %v", err)
	}
}

func TestMissingPrrAndEmptyOursKeepsTheNotExistError(t *testing.T) {
	isolate(t)
	p := filepath.Join(t.TempDir(), "absent.toml")
	_, err := Load(p)
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), p) {
		t.Fatalf("err = %v", err)
	}
}

func TestCorruptPrrFileStillErrorsWhenOursHasRepos(t *testing.T) {
	isolate(t)
	writeAt(t, ReposPath(), "[repos.\"acme/a\"]\n")
	_, err := Load(writeConfig(t, "this is = = not toml"))
	if err == nil || strings.Contains(err.Error(), "repos.toml") {
		t.Fatalf("err = %v", err)
	}
}

func TestInvalidReposFileNamesTheFile(t *testing.T) {
	for name, body := range map[string]string{
		"syntax":       "[repos.\"acme/a\"\npath =\n",
		"merge_method": "[repos.\"acme/a\"]\nmerge_method = \"x\"\n",
		"merge_mode":   "[repos.\"acme/a\"]\nmerge_mode = \"x\"\n",
		"prompt key":   "[repos.\"acme/a\".prompts]\nbogus = \"x\"\n",
		"bad name":     "[repos.\"../x\"]\n",
		"bad newline":  "[repos.\"acme/a\\nb\"]\n",
	} {
		t.Run(name, func(t *testing.T) {
			cfg := isolate(t)
			writeAt(t, ReposPath(), body)
			prr := writeConfig(t, "[repos.\"acme/p\"]\npath = \"/p\"\n")
			_, err := Load(prr)
			if err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
				t.Fatalf("err = %v", err)
			}
			if strings.ContainsAny(err.Error(), "\n\r\x00") || strings.Contains(err.Error(), cfg) {
				t.Fatalf("error leaks text or the full path: %q", err)
			}
		})
	}
}

func TestInvalidReposFileErrorsEvenWithoutAPrrFile(t *testing.T) {
	isolate(t)
	writeAt(t, ReposPath(), "not = = toml")
	_, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
		t.Fatalf("err = %v", err)
	}
}

func TestPathIsOptional(t *testing.T) {
	isolate(t)
	writeAt(t, ReposPath(), "[repos.\"acme/ours\"]\nshow_all = true\n")
	c, err := Load(writeConfig(t, "[repos.\"acme/prr\"]\nshow_all = true\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"acme/prr", "acme/ours"} {
		if r, ok := c.RepoByName(n); !ok || r.Path != "" || !r.ShowAll {
			t.Fatalf("%s = %+v", n, r)
		}
	}
}

func TestOursExpandsTildeAndKeepsPerRepoKeys(t *testing.T) {
	isolate(t)
	home := os.Getenv("HOME")
	writeAt(t, ReposPath(), "[repos.\"acme/a\"]\npath = \"~/src/a\"\ngroup = \"G\"\nmerge_method = \"squash\"\nmerge_mode = \"AUTO\"\n[repos.\"acme/a\".prompts]\nhandled = \"h\"\n")
	c, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	r := c.Repos[0]
	if r.Path != filepath.Join(home, "src/a") || r.Group != "G" || r.MergeMethod != "squash" || r.MergeMode != "auto" || r.Prompts["handled"] != "h" {
		t.Fatalf("got %+v", r)
	}
}

func TestAppendRepoValidatesTheName(t *testing.T) {
	cfg := isolate(t)
	file := ReposPath()
	for _, name := range []string{
		"../x/y", "a/b/c", "a/.", "./b", "a/..", "../b", "..", ".", "", "/", "a/", "/b", "ab",
		"a /b", "a/ b", "a/b ", " a/b", "a/b\n", "a\n/b", "\na/b", "a/b\r", "a/b\x00", "a\x00/b",
		`a/b"`, `a"/b`, "a/b]", "a]/b", "a/b[", `a/b"]` + "\n[repos.\"x/y\"]", "a/b\\c", "a/b#c", "a/b=c",
		"-a/b", "a/-b", "a/b?", "a/b:c", "é/b", "a/b\u202e",
		strings.Repeat("a", 40) + "/b", "a/" + strings.Repeat("b", 101), strings.Repeat("a", 5000) + "/b",
	} {
		got, err := AppendRepo(file, name, "")
		if err == nil || got != "" {
			t.Errorf("AppendRepo(%q) = %q, %v; want a refusal", name, got, err)
		}
	}
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused name must write nothing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cfg, "pr")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a refused name must create nothing: %v", err)
	}
}

func TestAppendRepoAcceptsGitHubStyleNames(t *testing.T) {
	isolate(t)
	file := ReposPath()
	for _, name := range []string{"acme/web", "Acme_Co/web.app", "a-b/c_d.e-f", strings.Repeat("a", 39) + "/" + strings.Repeat("b", 100), "a/.github", "a/b..c"} {
		got, err := AppendRepo(file, name, "")
		if err != nil || got != name {
			t.Errorf("AppendRepo(%q) = %q, %v", name, got, err)
		}
	}
}

func TestAppendRepoRefusesAHostilePathAndWritesNothing(t *testing.T) {
	isolate(t)
	file := ReposPath()
	dir := t.TempDir()
	for _, p := range []string{dir + "\n[repos.\"x/y\"]", dir + "\x00", "relative/dir", "./rel", filepath.Join(dir, "missing")} {
		if got, err := AppendRepo(file, "acme/a", p); err == nil || got != "" {
			t.Errorf("path %q = %q, %v; want a refusal", p, got, err)
		}
	}
	if _, err := os.Stat(file); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("written: %v", err)
	}
}

func TestAppendRepoExpandsTildeAndChecksTheDirectory(t *testing.T) {
	isolate(t)
	home := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(home, "src", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "afile"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	file := ReposPath()
	name, err := AppendRepo(file, "acme/web", "~/src/web")
	if err != nil || name != "acme/web" {
		t.Fatalf("got %q, %v", name, err)
	}
	c, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if r := c.Repos[0]; r.Path != filepath.Join(home, "src", "web") || r.Source != "agent-manager" {
		t.Fatalf("got %+v", r)
	}
	data, _ := os.ReadFile(file)
	if strings.Contains(string(data), "~") {
		t.Fatalf("the stored path must be expanded: %s", data)
	}
	for _, p := range []string{"~/src/nope", "~/afile", "~other/x", "relative"} {
		if _, err := AppendRepo(file, "acme/bad", p); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	if _, err := AppendRepo(file, "acme/nopath", ""); err != nil {
		t.Fatalf("an empty path is allowed: %v", err)
	}
}

func TestAppendRepoRefusesADuplicateCaseInsensitively(t *testing.T) {
	isolate(t)
	file := ReposPath()
	if _, err := AppendRepo(file, "Acme/Web", ""); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(file)
	for _, n := range []string{"Acme/Web", "acme/web", "ACME/WEB"} {
		got, err := AppendRepo(file, n, "")
		if !errors.Is(err, ErrDuplicate) || got != "" {
			t.Errorf("AppendRepo(%q) = %q, %v", n, got, err)
		}
	}
	after, _ := os.ReadFile(file)
	if !bytes.Equal(before, after) {
		t.Fatalf("a duplicate changed the file:\n%s\n%s", before, after)
	}
}

func TestAppendRepoIsAtomicAndKeepsOtherRepos(t *testing.T) {
	isolate(t)
	file := ReposPath()
	writeAt(t, file, "extra = 1\n[repos.\"acme/old\"]\npath = \"/old\"\nshow_all = true\ngroup = \"G\"\nmerge_mode = \"auto\"\nunknown = [1, 2]\n[repos.\"acme/old\".prompts]\nhandled = \"h\"\n")
	dir := t.TempDir()
	got, err := AppendRepo(file, "acme/new", dir)
	if err != nil || got != "acme/new" {
		t.Fatalf("got %q, %v", got, err)
	}
	c, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
	if err != nil {
		t.Fatal(err)
	}
	old, _ := c.RepoByName("acme/old")
	if old.Path != "/old" || !old.ShowAll || old.Group != "G" || old.MergeMode != "auto" || old.Prompts["handled"] != "h" {
		t.Fatalf("old = %+v", old)
	}
	if n, _ := c.RepoByName("acme/new"); n.Path != dir {
		t.Fatalf("new = %+v", n)
	}
	data, _ := os.ReadFile(file)
	for _, want := range []string{"extra = 1", "unknown"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("lost %q:\n%s", want, data)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(file))
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(file); fi.Mode().Perm() != 0o600 {
			t.Fatalf("file mode = %v", fi.Mode().Perm())
		}
	}
}

func TestAppendRepoCreatesTheDirectoryPrivately(t *testing.T) {
	file := filepath.Join(t.TempDir(), "state", "pr", "repos.toml")
	isolate(t)
	if _, err := AppendRepo(file, "acme/a", ""); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(file)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", fi, err)
	}
	di, err := os.Stat(filepath.Dir(file))
	if err != nil || di.Mode().Perm() != 0o700 {
		t.Fatalf("dir: %v %v", di, err)
	}
}

func TestAppendRepoNeverOverwritesACorruptFile(t *testing.T) {
	isolate(t)
	file := ReposPath()
	writeAt(t, file, "not = = toml")
	if _, err := AppendRepo(file, "acme/a", ""); err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
		t.Fatalf("err = %v", err)
	}
	if data, _ := os.ReadFile(file); string(data) != "not = = toml" {
		t.Fatalf("corrupt file rewritten: %s", data)
	}
}

func TestRemoveRepoOnlyTouchesOurFile(t *testing.T) {
	isolate(t)
	prr := writeConfig(t, "[repos.\"acme/shared\"]\npath = \"/p\"\n")
	t.Setenv("PRR_CONFIG", prr)
	file := ReposPath()
	writeAt(t, file, "[repos.\"acme/a\"]\npath = \"/a\"\n[repos.\"Acme/B\"]\nshow_all = true\n[repos.\"acme/c\"]\n")
	prrBefore, _ := os.ReadFile(prr)

	if err := RemoveRepo(file, "acme/shared"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a prr-only repo must be not found in our file: %v", err)
	}
	if err := RemoveRepo(file, "acme/b"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRepo(file, "acme/b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second remove = %v", err)
	}
	c, err := Load(prr)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range c.Repos {
		names = append(names, r.Name)
	}
	if strings.Join(names, ",") != "acme/a,acme/c,acme/shared" {
		t.Fatalf("names = %v", names)
	}
	if a, _ := c.RepoByName("acme/a"); a.Path != "/a" {
		t.Fatalf("a = %+v", a)
	}
	if after, _ := os.ReadFile(prr); !bytes.Equal(prrBefore, after) {
		t.Fatalf("prr file changed")
	}
	if err := RemoveRepo(prr, "acme/shared"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("removing from prr's file must be refused: %v", err)
	}
	if after, _ := os.ReadFile(prr); !bytes.Equal(prrBefore, after) {
		t.Fatalf("prr file changed")
	}
}

func TestRemoveRepoOnAMissingFileIsNotFound(t *testing.T) {
	isolate(t)
	if err := RemoveRepo(ReposPath(), "acme/a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(ReposPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("created a file: %v", err)
	}
}

func TestPrrFileIsNeverWritten(t *testing.T) {
	isolate(t)
	prr := writeConfig(t, "[repos.\"acme/p\"]\npath = \"/p\"\n")
	if err := os.Chmod(prr, 0o400); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(prr, old, old); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRR_CONFIG", prr)
	before, _ := os.ReadFile(prr)
	check := func(step string) {
		t.Helper()
		fi, err := os.Stat(prr)
		if err != nil || !fi.ModTime().Equal(old) || fi.Mode().Perm() != 0o400 {
			t.Fatalf("%s: prr file touched: %v %v", step, fi, err)
		}
		if after, _ := os.ReadFile(prr); !bytes.Equal(before, after) {
			t.Fatalf("%s: content changed", step)
		}
	}
	if _, err := Load(prr); err != nil {
		t.Fatal(err)
	}
	check("load")
	if _, err := AppendRepo(ReposPath(), "acme/o", ""); err != nil {
		t.Fatal(err)
	}
	check("append to ours")
	if _, err := AppendRepo(prr, "acme/x", ""); err == nil {
		t.Fatal("AppendRepo accepted prr's file")
	}
	if err := RemoveRepo(prr, "acme/p"); err == nil {
		t.Fatal("RemoveRepo accepted prr's file")
	}
	check("refused writes")
	if runtime.GOOS != "windows" {
		link := filepath.Join(t.TempDir(), "repos.toml")
		if err := os.Symlink(prr, link); err == nil {
			if _, err := AppendRepo(link, "acme/x", ""); err == nil {
				t.Fatal("AppendRepo followed a symlink onto prr's file")
			}
			check("symlink")
		}
	}
	missing := filepath.Join(t.TempDir(), "prr", "config.toml")
	t.Setenv("PRR_CONFIG", missing)
	if _, err := AppendRepo(missing, "acme/x", ""); err == nil {
		t.Fatal("AppendRepo accepted prr's default path before it exists")
	}
	if _, err := os.Stat(missing); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("created prr's file: %v", err)
	}
}
