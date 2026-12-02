package refresh_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
)

type fakeReader struct {
	mu      sync.Mutex
	fetches map[string]int
	updates map[string]int
	prs     map[string][]domain.PR
	errs    map[string]error
	spent   int
	started chan struct{}
	release chan struct{}
}

func newReader() *fakeReader {
	return &fakeReader{fetches: map[string]int{}, updates: map[string]int{}, prs: map[string][]domain.PR{}, errs: map[string]error{}}
}

func (f *fakeReader) read(repo string, counts map[string]int) (github.Result, error) {
	f.mu.Lock()
	counts[repo]++
	prs, err := f.prs[repo], f.errs[repo]
	started, release := f.started, f.release
	f.mu.Unlock()
	if started != nil {
		started <- struct{}{}
		<-release
	}
	if err != nil {
		return github.Result{}, err
	}
	return github.Result{PRs: prs}, nil
}

func (f *fakeReader) Fetch(_ context.Context, repo string) (github.Result, error) {
	return f.read(repo, f.fetches)
}

func (f *fakeReader) Update(_ context.Context, repo string) (github.Result, error) {
	return f.read(repo, f.updates)
}

func (f *fakeReader) Spent(time.Duration) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spent
}

func (f *fakeReader) counts(repo string) (fetch, update int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.fetches[repo], f.updates[repo]
}

func pr(repo string, n int, author string) domain.PR {
	return domain.PR{Repo: repo, Number: n, State: "OPEN", Author: domain.Author{Login: author}}
}

func config(repos ...string) prconfig.Config {
	c := prconfig.Config{Login: "me-login", RefreshMinutes: 2}
	for _, r := range repos {
		c.Repos = append(c.Repos, prconfig.Repo{Name: r})
	}
	return c
}

var t0 = time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

func TestRefreshFirstCallFetches(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	p := refresh.NewPoller(rd, &exec.Fake{}, config("acme/a"))
	res, err := p.Refresh(context.Background(), t0, false)
	if err != nil {
		t.Fatal(err)
	}
	if f, u := rd.counts("acme/a"); f != 1 || u != 0 {
		t.Fatalf("fetch=%d update=%d, want 1 and 0", f, u)
	}
	if len(res.Others) != 1 || !res.At.Equal(t0) {
		t.Fatalf("res = %+v", res)
	}
}

func TestRefreshLaterCallUpdates(t *testing.T) {
	rd := newReader()
	p := refresh.NewPoller(rd, &exec.Fake{}, config("acme/a"))
	for i := range 2 {
		if _, err := p.Refresh(context.Background(), t0.Add(time.Duration(i)*time.Minute), false); err != nil {
			t.Fatal(err)
		}
	}
	if f, u := rd.counts("acme/a"); f != 1 || u != 1 {
		t.Fatalf("fetch=%d update=%d, want 1 and 1", f, u)
	}
}

func TestRefreshFullAfter15Minutes(t *testing.T) {
	rd := newReader()
	p := refresh.NewPoller(rd, &exec.Fake{}, config("acme/a"))
	for _, at := range []time.Duration{0, 14 * time.Minute, 15 * time.Minute} {
		if _, err := p.Refresh(context.Background(), t0.Add(at), false); err != nil {
			t.Fatal(err)
		}
	}
	if f, u := rd.counts("acme/a"); f != 2 || u != 1 {
		t.Fatalf("fetch=%d update=%d, want 2 and 1", f, u)
	}
}

func TestRefreshForcedFull(t *testing.T) {
	rd := newReader()
	p := refresh.NewPoller(rd, &exec.Fake{}, config("acme/a"))
	for _, full := range []bool{false, true} {
		if _, err := p.Refresh(context.Background(), t0, full); err != nil {
			t.Fatal(err)
		}
	}
	if f, u := rd.counts("acme/a"); f != 2 || u != 0 {
		t.Fatalf("fetch=%d update=%d, want 2 and 0", f, u)
	}
}

func TestRefreshOneRepoFailsKeepsOthers(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	rd.errs["acme/b"] = github.ErrOffline
	p := refresh.NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b"))
	res, err := p.Refresh(context.Background(), t0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Others) != 1 || res.Others[0].PR.Repo != "acme/a" {
		t.Fatalf("others = %+v", res.Others)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "acme/b") {
		t.Fatalf("warnings = %v", res.Warnings)
	}
}

func TestRefreshAllFailReturnsError(t *testing.T) {
	rd := newReader()
	rd.errs["acme/a"] = github.ErrNotAuthenticated
	rd.errs["acme/b"] = github.ErrNotAuthenticated
	p := refresh.NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b"))
	_, err := p.Refresh(context.Background(), t0, false)
	if !errors.Is(err, github.ErrNotAuthenticated) {
		t.Fatalf("err = %v", err)
	}
}

func TestRefreshLoginFallsBackToGHAPIUser(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "me-login"), pr("acme/a", 2, "user-1")}
	run := &exec.Fake{Script: []exec.Result{{Out: []byte("me-login\n")}}}
	cfg := config("acme/a")
	cfg.Login = ""
	p := refresh.NewPoller(rd, run, cfg)
	for range 2 {
		res, err := p.Refresh(context.Background(), t0, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Own) != 1 || res.Own[0].PR.Number != 1 {
			t.Fatalf("own = %+v", res.Own)
		}
	}
	if len(run.Calls) != 1 || run.Calls[0].Name != "gh" || strings.Join(run.Calls[0].Args, " ") != "api user --jq .login" {
		t.Fatalf("calls = %+v", run.Calls)
	}
}

func TestRefreshLoginLookupFailureIsAnError(t *testing.T) {
	run := &exec.Fake{Script: []exec.Result{{Err: exec.Failure("boom")}}}
	cfg := config("acme/a")
	cfg.Login = ""
	p := refresh.NewPoller(newReader(), run, cfg)
	_, err := p.Refresh(context.Background(), t0, false)
	if err == nil || !strings.Contains(err.Error(), "login") {
		t.Fatalf("err = %v", err)
	}
}

func TestIntervalThrottlesAbove1250Points(t *testing.T) {
	rd := newReader()
	p := refresh.NewPoller(rd, &exec.Fake{}, config("acme/a"))
	if got := p.Interval(); got != 2*time.Minute {
		t.Fatalf("interval = %v", got)
	}
	rd.spent = 1250
	if got := p.Interval(); got != 2*time.Minute {
		t.Fatalf("at 1250 interval = %v", got)
	}
	rd.spent = 1251
	if got := p.Interval(); got != 5*time.Minute {
		t.Fatalf("above 1250 interval = %v", got)
	}
}

func TestRefreshCoalescesConcurrentCalls(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	rd.started = make(chan struct{}, 4)
	rd.release = make(chan struct{})
	p := refresh.NewPoller(rd, &exec.Fake{}, config("acme/a"))

	type out struct {
		res refresh.Result
		err error
	}
	first := make(chan out, 1)
	go func() {
		r, err := p.Refresh(context.Background(), t0, false)
		first <- out{r, err}
	}()
	<-rd.started
	second := make(chan out, 1)
	go func() {
		r, err := p.Refresh(context.Background(), t0.Add(time.Minute), false)
		second <- out{r, err}
	}()
	time.Sleep(10 * time.Millisecond)
	close(rd.release)
	a, b := <-first, <-second
	if a.err != nil || b.err != nil {
		t.Fatalf("errs = %v, %v", a.err, b.err)
	}
	if f, u := rd.counts("acme/a"); f != 1 || u != 0 {
		t.Fatalf("fetch=%d update=%d, want one read", f, u)
	}
	if !b.res.At.Equal(a.res.At) || len(b.res.Others) != 1 {
		t.Fatalf("first %+v second %+v", a.res, b.res)
	}
}
