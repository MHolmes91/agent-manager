package prdiff

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// refsOutside lists every ref of root but the ones under refs/am-pr/.
func refsOutside(t *testing.T, root string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, line := range strings.Split(gitIn(t, root, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		name, sha, _ := strings.Cut(line, " ")
		if name != "" && !strings.HasPrefix(name, "refs/am-pr/") {
			got[name] = sha
		}
	}
	return got
}

func TestFetchLeavesEveryRefOutsideAmPrAloneWhateverTheConfigSays(t *testing.T) {
	f := newFetchFixture(t)
	gitIn(t, f.work, "tag", "on-remote", f.mainSHA)
	gitIn(t, f.work, "push", "-q", "origin", "on-remote")
	gitIn(t, f.clone, "tag", "local-only", f.mainSHA)
	gitIn(t, f.clone, "tag", "-a", "-m", "mine", "local-annotated", f.mainSHA)
	gitIn(t, f.clone, "update-ref", "refs/remotes/origin/gone", f.mainSHA)
	gitIn(t, f.clone, "update-ref", "refs/heads/local-branch", f.mainSHA)
	for _, kv := range [][2]string{
		{"fetch.prune", "true"}, {"fetch.pruneTags", "true"},
		{"remote.origin.prune", "true"}, {"remote.origin.pruneTags", "true"},
		{"fetch.recurseSubmodules", "true"}, {"gc.auto", "1"},
	} {
		gitIn(t, f.clone, "config", kv[0], kv[1])
	}
	before := refsOutside(t, f.clone)
	if _, ok := before["refs/tags/local-only"]; !ok {
		t.Fatalf("the fixture has no local-only tag: %v", before)
	}

	if _, err := Fetch(context.Background(), f.clone, "origin", 7, "main"); err != nil {
		t.Fatal(err)
	}
	after := refsOutside(t, f.clone)
	if fmt.Sprint(before) != fmt.Sprint(after) {
		t.Fatalf("refs outside refs/am-pr/ changed:\nbefore %v\nafter  %v", before, after)
	}
	if got := gitIn(t, f.clone, "rev-parse", "refs/am-pr/7/head"); got != f.prSHA {
		t.Fatalf("head = %s, want %s", got, f.prSHA)
	}
}

// FETCH_HEAD and the downloaded objects are writes a fetch cannot avoid.
func TestFetchStillWritesFetchHeadAndObjects(t *testing.T) {
	f := newFetchFixture(t)
	if _, err := Fetch(context.Background(), f.clone, "origin", 7, "main"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.clone, ".git", "FETCH_HEAD")); err != nil {
		t.Fatalf("FETCH_HEAD: %v", err)
	}
	if gitIn(t, f.clone, "cat-file", "-t", f.prSHA) != "commit" {
		t.Fatal("the PR head object was not downloaded")
	}
}

func isolationBlock() []string {
	return []string{
		"-c", "fetch.prune=false", "-c", "fetch.pruneTags=false", "-c", "fetch.recurseSubmodules=false",
		"-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "core.fsmonitor=false",
		"-c", "core.hooksPath=" + os.DevNull,
	}
}

func hasBlock(args []string) bool {
	for i := 0; i+len(isolationBlock()) <= len(args); i++ {
		if slices.Equal(args[i:i+len(isolationBlock())], isolationBlock()) {
			return true
		}
	}
	return false
}

func TestGitCommandCarriesTheIsolationBlockAndNoRoutingEnvironment(t *testing.T) {
	for _, k := range routingEnv {
		t.Setenv(k, "/poison/"+k)
	}
	t.Setenv("GIT_CONFIG_COUNT", "0")
	cmd := gitCommand(context.Background(), "/some/root", "fetch", "origin")
	if !hasBlock(cmd.Args) {
		t.Fatalf("argv = %v, lacks the isolation block", cmd.Args)
	}
	for _, e := range cmd.Env {
		for _, k := range routingEnv {
			if strings.HasPrefix(e, k+"=") {
				t.Errorf("environment still has %s", e)
			}
		}
	}
	if !slices.Contains(cmd.Env, "GIT_TERMINAL_PROMPT=0") || !slices.Contains(cmd.Env, "GIT_CONFIG_COUNT=0") {
		t.Fatalf("environment lost its other settings: %v", cmd.Env)
	}
}

type recordingGit struct {
	mu    sync.Mutex
	calls [][]string
}

func (r *recordingGit) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	r.mu.Lock()
	r.calls = append(r.calls, append([]string{name}, args...))
	r.mu.Unlock()
	return promptlessGit{}.Run(ctx, name, args...)
}

func TestEveryGitCallOfAPreparedWorktreeCarriesTheIsolationBlock(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	dir := wtDir(t)
	rec := &recordingGit{}
	var asked []string
	d := Deps{Git: rec, Info: ghSays(&asked, map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}
	if _, err := RepoRoot(context.Background(), d, r.clone); err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7); err != nil {
		t.Fatal(err)
	}
	if err := SweepWorktrees(context.Background(), d, dir); err != nil {
		t.Fatal(err)
	}
	var verbs []string
	for _, c := range rec.calls {
		if !hasBlock(c) {
			t.Errorf("git call without the isolation block: %v", c)
		}
		verbs = append(verbs, strings.Join(c, " "))
	}
	all := strings.Join(verbs, "\n")
	for _, want := range []string{"rev-parse --show-toplevel", "config --get-regexp", "worktree add", "worktree remove"} {
		if !strings.Contains(all, want) {
			t.Errorf("no recorded call runs %q:\n%s", want, all)
		}
	}
}

func TestAPoisonedGitEnvironmentRedirectsNoCommand(t *testing.T) {
	r := newPRRepo(t, "acme/widgets", 7)
	decoy := t.TempDir()
	gitIn(t, decoy, "init", "-q", "-b", "main")
	decoyBefore := gitIn(t, decoy, "for-each-ref")
	other := t.TempDir()
	poison := map[string]string{
		"GIT_DIR":                          filepath.Join(decoy, ".git"),
		"GIT_WORK_TREE":                    decoy,
		"GIT_INDEX_FILE":                   filepath.Join(decoy, "poison-index"),
		"GIT_COMMON_DIR":                   filepath.Join(decoy, ".git"),
		"GIT_OBJECT_DIRECTORY":             filepath.Join(decoy, ".git", "objects"),
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": other,
		"GIT_NAMESPACE":                    "poison",
		"GIT_PREFIX":                       "poison/",
	}
	dir := wtDir(t)
	var asked []string
	d := Deps{Info: ghSays(&asked, map[string]string{"acme/widgets": r.prSHA}), Fetch: Fetch}

	var p Prepared
	var err error
	func() {
		for k, v := range poison {
			old, had := os.LookupEnv(k)
			os.Setenv(k, v)
			defer func() {
				if had {
					os.Setenv(k, old)
				} else {
					os.Unsetenv(k)
				}
			}()
		}
		p, err = PrepareWorktree(context.Background(), d, dir, r.clone, "acme/widgets", 7)
	}()
	if err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, r.clone, "rev-parse", "refs/am-pr/7/head"); got != r.prSHA {
		t.Fatalf("the clone's PR head = %s, want %s", got, r.prSHA)
	}
	if got := gitIn(t, p.Path, "rev-parse", "HEAD"); got != r.prSHA {
		t.Fatalf("worktree HEAD = %s", got)
	}
	if got := gitIn(t, decoy, "for-each-ref"); got != decoyBefore {
		t.Fatalf("the decoy repository was written: %q", got)
	}
	if _, err := os.Stat(filepath.Join(decoy, "poison-index")); err == nil {
		t.Fatal("the decoy index was written")
	}
}
