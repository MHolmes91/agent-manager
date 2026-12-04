package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/prdiff"
)

// failingRunner stands in for exec.OS in every internal/ui test, so a test
// that reaches the production runner dies naming the command instead of
// calling gh or git for real.
type failingRunner struct{}

func (failingRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	panic(fmt.Sprintf("internal/ui test reached the production runner: %s", strings.TrimSpace(name+" "+strings.Join(args, " "))))
}

// init also keeps the review's PR read off GitHub and its git seam off the
// disk: a test that reaches either without its own deps dies naming the
// command.
func init() {
	prNewRunner = func() exec.Runner { return failingRunner{} }
	real := prReviewDeps
	prReviewDeps = func(configDir string) prdiff.Deps {
		d := real(configDir)
		d.Info = func(_ context.Context, _, _ string, number int) (prdiff.Info, error) {
			panic(fmt.Sprintf("internal/ui test reached the production gh pr view %d", number))
		}
		d.Git = failingRunner{}
		return d
	}
}

func TestTheGuardRunnerFailsAnUnscriptedCall(t *testing.T) {
	defer func() {
		got := fmt.Sprint(recover())
		if !strings.Contains(got, "production runner: gh api graphql") {
			t.Fatalf("recovered %q, want a panic naming the command", got)
		}
	}()
	_, _ = prNewRunner().Run(context.Background(), "gh", "api", "graphql")
	t.Fatal("the guard runner returned instead of panicking")
}

func TestPRDefaultPollerReadsThroughPrNewRunner(t *testing.T) {
	fake := &exec.Fake{Handler: func(string, []string) ([]byte, error) { return nil, exec.Failure("offline") }}
	old := prNewRunner
	prNewRunner = func() exec.Runner { return fake }
	t.Cleanup(func() { prNewRunner = old })
	cfg := prconfig.Config{Login: "me-login", RefreshMinutes: 1, Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}}}
	if _, err := prNewPoller(cfg, nil).Refresh(context.Background(), time.Now(), true); err == nil {
		t.Fatal("a read through a failing fake succeeded")
	}
	if len(fake.Calls) == 0 {
		t.Fatal("the default poller did not read through prNewRunner")
	}
}

func TestTheGuardReviewDepsNeverAskGitHub(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	// A cancelled context keeps the production gh from ever starting.
	cancel()
	defer func() {
		if got := fmt.Sprint(recover()); !strings.Contains(got, "gh pr view") {
			t.Fatalf("recovered %q, want a panic naming gh pr view", got)
		}
	}()
	_, _ = prReviewDeps("").Info(ctx, t.TempDir(), "", 1)
	t.Fatal("the guard review deps returned instead of panicking")
}

func TestTheGuardReviewDepsNeverRunGit(t *testing.T) {
	defer func() {
		if got := fmt.Sprint(recover()); !strings.Contains(got, "production runner: git -C") {
			t.Fatalf("recovered %q, want a panic naming git", got)
		}
	}()
	_, _ = prdiff.RepoRoot(context.Background(), prReviewDeps(""), t.TempDir())
	t.Fatal("the guard review deps ran git")
}

func TestTheGuardStopsTheWorktreePathBeforeAnyGit(t *testing.T) {
	m := prSpaceModel(t, nil)
	m.workspace.pr.heads = nil
	m.prSetData()
	m.services.configDir = t.TempDir()
	m.services.store = openTestStore(t, t.TempDir()+"/state.db")
	t.Cleanup(func() { m.services.store.Close() })
	prReviewScan(t, nil)
	_, scan := m.handleKey(prCtrlR)
	_, cmd := m.handleMsg(scan())
	defer func() {
		if got := fmt.Sprint(recover()); !strings.Contains(got, "production runner: git -C") {
			t.Fatalf("recovered %q, want the guard to stop the first git call", got)
		}
	}()
	cmd()
	t.Fatal("the worktree path ran without reaching the guard")
}
