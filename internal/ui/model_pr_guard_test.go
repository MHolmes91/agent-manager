package ui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
)

// failingRunner stands in for exec.OS in every internal/ui test, so a test
// that reaches the production runner dies naming the command instead of
// calling gh or git for real.
type failingRunner struct{}

func (failingRunner) Run(_ context.Context, name string, args ...string) ([]byte, error) {
	panic(fmt.Sprintf("internal/ui test reached the production runner: %s", strings.TrimSpace(name+" "+strings.Join(args, " "))))
}

func init() { prNewRunner = func() exec.Runner { return failingRunner{} } }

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
