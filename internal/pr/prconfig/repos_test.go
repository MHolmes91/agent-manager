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
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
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
		got, err := AppendRepo(name, "")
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
	for _, name := range []string{"acme/web", "Acme_Co/web.app", "a-b/c_d.e-f", strings.Repeat("a", 39) + "/" + strings.Repeat("b", 100), "a/.github", "a/b..c"} {
		got, err := AppendRepo(name, "")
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
		if got, err := AppendRepo("acme/a", p); err == nil || got != "" {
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
	name, err := AppendRepo("acme/web", "~/src/web")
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
		if _, err := AppendRepo("acme/bad", p); err == nil {
			t.Errorf("path %q accepted", p)
		}
	}
	if _, err := AppendRepo("acme/nopath", ""); err != nil {
		t.Fatalf("an empty path is allowed: %v", err)
	}
}

func TestAppendRepoRefusesADuplicateCaseInsensitively(t *testing.T) {
	isolate(t)
	file := ReposPath()
	if _, err := AppendRepo("Acme/Web", ""); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(file)
	for _, n := range []string{"Acme/Web", "acme/web", "ACME/WEB"} {
		got, err := AppendRepo(n, "")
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
	got, err := AppendRepo("acme/new", dir)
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
	if _, err := appendRepoTo(file, "acme/a", ""); err != nil {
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
	if _, err := AppendRepo("acme/a", ""); err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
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

	if err := RemoveRepo("acme/shared"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a prr-only repo must be not found in our file: %v", err)
	}
	if err := RemoveRepo("acme/b"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRepo("acme/b"); !errors.Is(err, ErrNotFound) {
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
	if err := removeRepoFrom(prr, "acme/shared"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("removing from prr's file must be refused: %v", err)
	}
	if after, _ := os.ReadFile(prr); !bytes.Equal(prrBefore, after) {
		t.Fatalf("prr file changed")
	}
}

func TestRemoveRepoOnAMissingFileIsNotFound(t *testing.T) {
	isolate(t)
	if err := RemoveRepo("acme/a"); !errors.Is(err, ErrNotFound) {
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
	fi0, err := os.Stat(prr)
	if err != nil {
		t.Fatal(err)
	}
	roMode := fi0.Mode()
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(prr, old, old); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PRR_CONFIG", prr)
	before, _ := os.ReadFile(prr)
	check := func(step string) {
		t.Helper()
		fi, err := os.Stat(prr)
		if err != nil || !fi.ModTime().Equal(old) || fi.Mode() != roMode {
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
	if _, err := AppendRepo("acme/o", ""); err != nil {
		t.Fatal(err)
	}
	check("append to ours")
	if _, err := appendRepoTo(prr, "acme/x", ""); err == nil {
		t.Fatal("AppendRepo accepted prr's file")
	}
	if err := removeRepoFrom(prr, "acme/p"); err == nil {
		t.Fatal("RemoveRepo accepted prr's file")
	}
	check("refused writes")
	if runtime.GOOS != "windows" {
		link := filepath.Join(t.TempDir(), "repos.toml")
		if err := os.Symlink(prr, link); err != nil {
			t.Fatal(err)
		}
		if _, err := appendRepoTo(link, "acme/x", ""); err == nil {
			t.Fatal("AppendRepo followed a symlink onto prr's file")
		}
		check("symlink")
	}
}

func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("symlinks unavailable: %v", err)
		}
		t.Fatal(err)
	}
}

func TestWritersAreBoundToTheManagedFile(t *testing.T) {
	cfg := isolate(t)
	if _, err := AppendRepo("acme/a", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg, "pr", "repos.toml")); err != nil {
		t.Fatalf("not written to the managed file: %v", err)
	}
	if err := RemoveRepo("acme/a"); err != nil {
		t.Fatal(err)
	}
}

func TestWritersRefuseWhenTheConfigDirCannotBeResolved(t *testing.T) {
	isolate(t)
	t.Setenv("AGENT_MANAGER_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "relative")
	t.Setenv("HOME", "")
	t.Setenv("USERPROFILE", "")
	if ReposPath() != "" {
		t.Skip("the config dir still resolves here")
	}
	t.Chdir(t.TempDir())
	if _, err := AppendRepo("acme/a", ""); err == nil || !strings.Contains(err.Error(), "cannot be resolved") {
		t.Fatalf("AppendRepo err = %v, want the guard diagnostic", err)
	}
	if err := RemoveRepo("acme/a"); err == nil || !strings.Contains(err.Error(), "cannot be resolved") {
		t.Fatalf("RemoveRepo err = %v", err)
	}
}

func TestWritersRefuseANonRegularOrSymlinkedLeaf(t *testing.T) {
	cfg := isolate(t)
	leaf := filepath.Join(cfg, "pr", "repos.toml")

	if err := os.MkdirAll(leaf, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendRepo("acme/a", ""); err == nil {
		t.Fatal("wrote over a directory")
	}
	if err := RemoveRepo("acme/a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveRepo over a directory = %v", err)
	}
	if err := os.Remove(leaf); err != nil {
		t.Fatal(err)
	}

	elsewhere := filepath.Join(t.TempDir(), "other.toml")
	writeAt(t, elsewhere, "[repos.\"acme/x\"]\n")
	symlinkOrSkip(t, elsewhere, leaf)
	before, _ := os.ReadFile(elsewhere)
	if _, err := AppendRepo("acme/a", ""); err == nil {
		t.Fatal("wrote through a symlinked leaf")
	}
	if err := RemoveRepo("acme/x"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveRepo through a symlinked leaf = %v", err)
	}
	if after, _ := os.ReadFile(elsewhere); !bytes.Equal(before, after) {
		t.Fatal("the symlink target changed")
	}
	if fi, err := os.Lstat(leaf); err != nil || fi.Mode()&fs.ModeSymlink == 0 {
		t.Fatalf("the symlink was replaced: %v %v", fi, err)
	}
}

func TestAppendRepoStoresTheDirectoryItValidated(t *testing.T) {
	isolate(t)
	sep := string(filepath.Separator)
	base, other := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(other, "clone"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, filepath.Join(other, "sub"), filepath.Join(base, "link"))
	if got, err := AppendRepo("acme/a", base+sep+"link"+sep+".."+sep+"clone"); err == nil || got != "" {
		t.Fatalf("got %q, %v; base/clone does not exist", got, err)
	}
	if _, err := os.Stat(ReposPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("written: %v", err)
	}
}

func TestAppendRepoChecksTheExpandedPathForControlsAndEncoding(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX path names")
	}
	isolate(t)
	bad := filepath.Join(t.TempDir(), "home\nx")
	if err := os.MkdirAll(filepath.Join(bad, "src"), 0o755); err != nil {
		t.Skipf("cannot create the directory: %v", err)
	}
	t.Setenv("HOME", bad)
	t.Setenv("USERPROFILE", bad)
	if got, err := AppendRepo("acme/a", "~/src"); err == nil || got != "" {
		t.Fatalf("a home with a control character was accepted: %q, %v", got, err)
	}

	raw := filepath.Join(t.TempDir(), "bad\xff")
	if err := os.MkdirAll(raw, 0o755); err != nil {
		t.Skipf("cannot create a non-UTF-8 directory: %v", err)
	}
	if got, err := AppendRepo("acme/b", raw); err == nil || got != "" {
		t.Fatalf("a non-UTF-8 path was accepted: %q, %v", got, err)
	}
	if _, err := os.Stat(ReposPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("written: %v", err)
	}
}

func TestTildeWithTheNativeSeparatorExpands(t *testing.T) {
	isolate(t)
	home := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(home, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := AppendRepo("acme/a", "~"+string(filepath.Separator)+"src"); err != nil {
		t.Fatal(err)
	}
	if got, err := expandHome("~" + string(filepath.Separator) + "x"); err != nil || got != filepath.Join(home, "x") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestAnyOtherCaseOfTheReposTableIsRefusedEverywhere(t *testing.T) {
	isolate(t)
	file := ReposPath()
	body := "[Repos.\"acme/a\"]\npath = \"/a\"\n"
	writeAt(t, file, body)
	prr := writeConfig(t, "[repos.\"acme/p\"]\n")

	if _, err := Load(prr); err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
		t.Fatalf("Load err = %v", err)
	}
	if _, err := AppendRepo("acme/b", ""); err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
		t.Fatalf("AppendRepo err = %v", err)
	}
	if err := RemoveRepo("acme/a"); err == nil || errors.Is(err, ErrNotFound) || !strings.HasPrefix(err.Error(), "repos.toml: ") {
		t.Fatalf("RemoveRepo err = %v", err)
	}
	if data, _ := os.ReadFile(file); string(data) != body {
		t.Fatalf("the file was rewritten: %s", data)
	}
}

func TestCaseVariantRepoNamesInOneFileAreAnError(t *testing.T) {
	isolate(t)
	file := ReposPath()
	body := "[repos.\"acme/a\"]\npath = \"/one\"\n[repos.\"Acme/A\"]\npath = \"/two\"\n"
	writeAt(t, file, body)
	prr := writeConfig(t, "[repos.\"acme/p\"]\n")
	if _, err := Load(prr); err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
		t.Fatalf("Load err = %v", err)
	}
	if err := RemoveRepo("ACME/A"); err == nil || errors.Is(err, ErrNotFound) || !strings.HasPrefix(err.Error(), "repos.toml: ") {
		t.Fatalf("RemoveRepo err = %v", err)
	}
	if _, err := AppendRepo("acme/c", ""); err == nil {
		t.Fatal("AppendRepo accepted an ambiguous file")
	}
	if data, _ := os.ReadFile(file); string(data) != body {
		t.Fatalf("the file was rewritten: %s", data)
	}
}

func TestRemoveRepoIsDeterministicAndLoadReadsExactKeys(t *testing.T) {
	for range 20 {
		isolate(t)
		writeAt(t, ReposPath(), "[repos.\"acme/a\"]\npath = \"/a\"\nshow_all = true\n[repos.\"acme/b\"]\npath = \"/b\"\n[repos.\"acme/c\"]\ngroup = \"G\"\n")
		if err := RemoveRepo("ACME/B"); err != nil {
			t.Fatal(err)
		}
		c, err := Load(filepath.Join(t.TempDir(), "absent.toml"))
		if err != nil || len(c.Repos) != 2 || c.Repos[0].Name != "acme/a" || !c.Repos[0].ShowAll || c.Repos[1].Group != "G" {
			t.Fatalf("got %+v, %v", c, err)
		}
	}
}

func TestOursWithAWrongTypedKeyNamesTheFile(t *testing.T) {
	for _, body := range []string{
		"[repos.\"acme/a\"]\npath = 3\n",
		"[repos.\"acme/a\"]\nshow_all = \"yes\"\n",
		"repos = \"x\"\n",
		"[repos]\n\"acme/a\" = 1\n",
	} {
		isolate(t)
		writeAt(t, ReposPath(), body)
		_, err := Load(writeConfig(t, "[repos.\"acme/p\"]\n"))
		if err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") {
			t.Fatalf("%q: err = %v", body, err)
		}
	}
}

func TestWritersRefuseAHardlinkOntoPrrsFile(t *testing.T) {
	cfg := isolate(t)
	prr := writeConfig(t, "[repos.\"acme/p\"]\npath = \"/p\"\n")
	t.Setenv("PRR_CONFIG", prr)
	if err := os.MkdirAll(filepath.Join(cfg, "pr"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(prr, ReposPath()); err != nil {
		t.Skipf("hardlinks unavailable here: %v", err)
	}
	before, _ := os.ReadFile(prr)
	if _, err := AppendRepo("acme/a", ""); err == nil {
		t.Fatal("AppendRepo wrote a file that is prr's file")
	}
	if err := RemoveRepo("acme/p"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveRepo err = %v", err)
	}
	if after, _ := os.ReadFile(prr); !bytes.Equal(before, after) {
		t.Fatal("prr's file changed")
	}
}

// Accepted limit: a prr path that is deliberately aliased to the managed file
// before it exists (a dangling symlink, or ".." through a link) gets that
// file created by the first add. Only a file that did not exist is created,
// and it holds only [repos] tables; an existing prr file is caught by SameFile.

func assertUntouched(t *testing.T, path string, content []byte, mode fs.FileMode, mtime time.Time) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil || fi.Mode() != mode || !fi.ModTime().Equal(mtime) {
		t.Fatalf("%s touched: %v %v", path, fi, err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(content, after) {
		t.Fatalf("%s content changed", path)
	}
}

func pinPrr(t *testing.T, prr string) (content []byte, mode fs.FileMode, mtime time.Time) {
	t.Helper()
	old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	if err := os.Chtimes(prr, old, old); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(prr)
	if err != nil {
		t.Fatal(err)
	}
	content, _ = os.ReadFile(prr)
	return content, fi.Mode(), old
}

func TestAnExistingPrrFileElsewhereDoesNotBlockTheFirstAdd(t *testing.T) {
	isolate(t)
	prr := writeConfig(t, "[repos.\"acme/p\"]\npath = \"/p\"\n")
	t.Setenv("PRR_CONFIG", prr)
	content, mode, mtime := pinPrr(t, prr)
	if _, err := AppendRepo("acme/a", ""); err != nil {
		t.Fatal(err)
	}
	if err := RemoveRepo("acme/a"); err != nil {
		t.Fatal(err)
	}
	assertUntouched(t, prr, content, mode, mtime)
}

func TestAPrrFileNextToTheManagedOneIsNotBlocked(t *testing.T) {
	cfg := isolate(t)
	dir := filepath.Join(cfg, "pr")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	symlinkOrSkip(t, dir, alias)
	prr := filepath.Join(alias, "config.toml")
	writeAt(t, prr, "[repos.\"acme/p\"]\npath = \"/p\"\n")
	t.Setenv("PRR_CONFIG", prr)
	content, mode, mtime := pinPrr(t, prr)
	if _, err := AppendRepo("acme/a", ""); err != nil {
		t.Fatalf("a different leaf in the same directory was refused: %v", err)
	}
	assertUntouched(t, prr, content, mode, mtime)
	if _, err := os.Stat(ReposPath()); err != nil {
		t.Fatal(err)
	}
}

func TestASeparatePrrFileReachedThroughADotDotLinkIsNotBlocked(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("link/.. is resolved lexically on Windows")
	}
	cfg := isolate(t)
	prrDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(prrDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cfg, "pr"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(cfg, "pr", "link")
	symlinkOrSkip(t, filepath.Join(prrDir, "sub"), link)
	sep := string(filepath.Separator)
	writeAt(t, filepath.Join(prrDir, "repos.toml"), "[repos.\"acme/p\"]\n")
	prr := filepath.Join(prrDir, "config.toml")
	symlinkOrSkip(t, link+sep+".."+sep+"repos.toml", prr)
	t.Setenv("PRR_CONFIG", prr)
	real := filepath.Join(prrDir, "repos.toml")
	content, mode, mtime := pinPrr(t, real)
	if _, err := AppendRepo("acme/a", ""); err != nil {
		t.Fatalf("a separate prr file was refused: %v", err)
	}
	assertUntouched(t, real, content, mode, mtime)
}

func TestWritersRefuseASymlinkedPrDirectory(t *testing.T) {
	cfg := isolate(t)
	elsewhere := t.TempDir()
	symlinkOrSkip(t, elsewhere, filepath.Join(cfg, "pr"))
	if _, err := AppendRepo("acme/a", ""); err == nil {
		t.Fatal("AppendRepo wrote through a symlinked pr directory")
	}
	if err := RemoveRepo("acme/a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveRepo err = %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatalf("the link target was written to: %v", entries)
	}
}

func TestWritersRefuseAPrrFileThatIsTheManagedFileUnderAnotherSpelling(t *testing.T) {
	cfg := isolate(t)
	managed := ReposPath()
	writeAt(t, managed, "[repos.\"acme/x\"]\n")
	before, _ := os.ReadFile(managed)

	link := filepath.Join(t.TempDir(), "config.toml")
	symlinkOrSkip(t, managed, link)
	t.Setenv("PRR_CONFIG", link)
	if _, err := AppendRepo("acme/a", ""); err == nil {
		t.Fatal("AppendRepo wrote the file prr reads through a symlink")
	}

	alias := filepath.Join(t.TempDir(), "cfg")
	symlinkOrSkip(t, cfg, alias)
	t.Setenv("PRR_CONFIG", filepath.Join(alias, "pr", "repos.toml"))
	if _, err := AppendRepo("acme/a", ""); err == nil {
		t.Fatal("AppendRepo wrote the file prr reads through a directory alias")
	}
	if after, _ := os.ReadFile(managed); !bytes.Equal(before, after) {
		t.Fatal("the file changed")
	}
}

func TestTwoFilesDifferingOnlyInCaseAreNotTheSameFile(t *testing.T) {
	cfg := isolate(t)
	dir := filepath.Join(cfg, "pr")
	writeAt(t, filepath.Join(dir, "probe.x"), "a")
	writeAt(t, filepath.Join(dir, "PROBE.X"), "b")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 {
		t.Skip("case-insensitive filesystem: the two spellings are one file")
	}
	prr := filepath.Join(dir, "REPOS.TOML")
	writeAt(t, prr, "[repos.\"acme/p\"]\n")
	t.Setenv("PRR_CONFIG", prr)
	writeAt(t, ReposPath(), "[repos.\"acme/x\"]\n")
	content, mode, mtime := pinPrr(t, prr)
	if _, err := AppendRepo("acme/a", ""); err != nil {
		t.Fatalf("a distinct file differing only in case was refused: %v", err)
	}
	assertUntouched(t, prr, content, mode, mtime)
}

func TestAnUnreadableExistingPrrFileRefusesTheWrite(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not apply")
	}
	isolate(t)
	prr := writeConfig(t, "[repos.\"acme/p\"]\n")
	t.Setenv("PRR_CONFIG", prr)
	if err := os.Chmod(prr, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(prr, 0o600) })
	_, err := AppendRepo("acme/a", "")
	if err == nil || !strings.HasPrefix(err.Error(), "repos.toml: ") || strings.Contains(err.Error(), prr) {
		t.Fatalf("err = %v, want a repos.toml refusal that does not name the path", err)
	}
	if _, err := os.Lstat(ReposPath()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("written: %v", err)
	}
	if err := RemoveRepo("acme/a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("RemoveRepo err = %v", err)
	}
}

func TestCheckRepoName(t *testing.T) {
	for _, name := range []string{"acme/web", "a/b", "A_b.c-d/e.f_g-h", strings.Repeat("a", 39) + "/" + strings.Repeat("b", 100)} {
		if err := CheckRepoName(name); err != nil {
			t.Errorf("%q: %v", name, err)
		}
	}
	for _, name := range []string{"", "acme", "-x/y", "x/-y", "a/b/c", "a/..", "../b", "./b", "a b/c", "a/b\n", "a/b\x00", "a/\x1b[0m", "/b", "a/",
		strings.Repeat("a", 40) + "/b", "a/" + strings.Repeat("b", 101), strings.Repeat("a", 100000) + "/b"} {
		err := CheckRepoName(name)
		if err == nil {
			t.Errorf("%q accepted", name)
			continue
		}
		if len(err.Error()) > 300 {
			t.Errorf("error echoes the name: %d bytes", len(err.Error()))
		}
	}
}

func TestCanonicalRepoPath(t *testing.T) {
	isolate(t)
	root := t.TempDir()
	clone := filepath.Join(root, "clone")
	if err := os.Mkdir(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := CanonicalRepoPath(""); err != nil || got != "" {
		t.Fatalf("empty: %q %v", got, err)
	}
	spelled := root + string(filepath.Separator) + "missing" + string(filepath.Separator) + ".." + string(filepath.Separator) + "clone"
	if got, err := CanonicalRepoPath(spelled); err != nil || got != clone {
		t.Fatalf("dotdot: %q %v, want %q", got, err, clone)
	}
	home, _ := os.UserHomeDir()
	if err := os.Mkdir(filepath.Join(home, "proj"), 0o755); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	if got, err := CanonicalRepoPath("~" + sep + "proj"); err != nil || got != filepath.Join(home, "proj") {
		t.Fatalf("tilde: %q %v", got, err)
	}
	for _, bad := range []string{
		"relative/dir", filepath.Join(root, "missing"), root + sep + "a\nb", root + sep + "a\x00b", "~" + sep + "x\n" + sep + ".." + sep + "proj",
		"~" + sep + "x\x1b" + sep + ".." + sep + "proj", sep + strings.Repeat("d", 9000), "~" + sep + strings.Repeat("d", 9000) + sep + ".." + sep + "proj",
	} {
		got, err := CanonicalRepoPath(bad)
		if err == nil || got != "" {
			t.Errorf("%q accepted as %q", bad, got)
			continue
		}
		if len(err.Error()) > 12000 || strings.ContainsAny(err.Error(), "\x00\x1b\n") {
			t.Errorf("unsafe error text for %.40q", bad)
		}
	}
}

func TestCanonicalRepoPathChecksTheExpandedTextBeforeCleaningIt(t *testing.T) {
	isolate(t)
	sep := string(filepath.Separator)
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "clone"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Run("control character in the home directory", func(t *testing.T) {
		home := filepath.Join(root, "bad\n")
		if err := os.Mkdir(home, 0o755); err != nil {
			t.Skipf("filesystem refuses the fixture: %v", err)
		}
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		got, err := CanonicalRepoPath("~" + sep + ".." + sep + "clone")
		if err == nil || got != "" {
			t.Fatalf("accepted as %q", got)
		}
		if strings.ContainsAny(err.Error(), "\n\x00\x1b") {
			t.Fatalf("unsafe error text %q", err.Error())
		}
		if _, err := AppendRepo("acme/web", "~"+sep+".."+sep+"clone"); err == nil {
			t.Fatal("AppendRepo stored the cancelled path")
		}
		if _, err := os.Stat(ReposPath()); err == nil {
			t.Fatal("something was written")
		}
	})
	t.Run("expanded text over the limit", func(t *testing.T) {
		home := root
		for i := 0; i < 3; i++ {
			home = filepath.Join(home, strings.Repeat(string(rune('a'+i)), 90))
		}
		if err := os.MkdirAll(filepath.Join(home, "clone"), 0o755); err != nil {
			t.Skipf("long directory unavailable: %v", err)
		}
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)
		const k = 19
		raw := "~" + sep + strings.Repeat(strings.Repeat("d", 200)+sep, k) + strings.Repeat(".."+sep, k) + "clone"
		if len(raw) > 4096 || len(home)+len(raw) <= 4096 {
			t.Fatalf("fixture sizes: raw %d, home %d", len(raw), len(home))
		}
		if got, err := CanonicalRepoPath(raw); err == nil || got != "" {
			t.Fatalf("accepted as %q", got)
		}
	})
}
