package refresh

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/charmbracelet/x/ansi"
)

type fakeReader struct {
	mu        sync.Mutex
	fetches   map[string]int
	updates   map[string]int
	prs       map[string][]domain.PR
	errs      map[string]error
	fetchErrs map[string]error
	spent     int
	started   chan struct{}
	release   chan struct{}
	// hang names repos whose read blocks until its context ends.
	hang map[string]bool
	hung chan struct{}
	// info and unreadable are what a repo's read reports besides its PRs.
	info       map[string]github.RepoInfo
	unreadable map[string][]int
	// refs are the targeted reads asked for, and readPRs answers them.
	refs      [][]github.Ref
	readPRs   func([]github.Ref) ([]domain.PR, []string, error)
	checkAsks []string
}

func newReader() *fakeReader {
	return &fakeReader{fetches: map[string]int{}, updates: map[string]int{}, prs: map[string][]domain.PR{}, errs: map[string]error{}, info: map[string]github.RepoInfo{}, unreadable: map[string][]int{}}
}

func (f *fakeReader) read(ctx context.Context, repo string, counts map[string]int) (github.Result, error) {
	f.mu.Lock()
	counts[repo]++
	prs, err, info, unreadable := f.prs[repo], f.errs[repo], f.info[repo], f.unreadable[repo]
	started, release, hang := f.started, f.release, f.hang[repo]
	f.mu.Unlock()
	if hang {
		f.hung <- struct{}{}
		<-ctx.Done()
		return github.Result{}, ctx.Err()
	}
	if started != nil {
		started <- struct{}{}
		<-release
	}
	if err != nil {
		return github.Result{}, err
	}
	return github.Result{PRs: prs, Repo: info, Unreadable: unreadable}, nil
}

func (f *fakeReader) Fetch(ctx context.Context, repo string) (github.Result, error) {
	res, err := f.read(ctx, repo, f.fetches)
	if err != nil {
		return res, err
	}
	return res, f.fetchErrs[repo]
}

func (f *fakeReader) Update(ctx context.Context, repo string) (github.Result, error) {
	return f.read(ctx, repo, f.updates)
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
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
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
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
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
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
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
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	for _, full := range []bool{false, true} {
		if _, err := p.Refresh(context.Background(), t0, full); err != nil {
			t.Fatal(err)
		}
	}
	if f, u := rd.counts("acme/a"); f != 2 || u != 0 {
		t.Fatalf("fetch=%d update=%d, want 2 and 0", f, u)
	}
}

func assertRefreshCalls(t *testing.T, rd *fakeReader, repos []string, run func() (Result, error), fullRepos string) Result {
	t.Helper()
	type counts struct{ fetch, update int }
	before := make([]counts, len(repos))
	for i, repo := range repos {
		before[i].fetch, before[i].update = rd.counts(repo)
	}
	res, err := run()
	if err != nil {
		t.Fatal(err)
	}
	for i, repo := range repos {
		f, u := rd.counts(repo)
		got := counts{f - before[i].fetch, u - before[i].update}
		want := counts{update: 1}
		if strings.ContainsRune(fullRepos, rune('a'+i)) {
			want = counts{fetch: 1}
		}
		if got != want {
			t.Errorf("%s at %s: fetch/update = %d/%d, want %d/%d", repo, res.At.Format("15:04"), got.fetch, got.update, want.fetch, want.update)
		}
	}
	return res
}

func TestRefreshStaggersFullScans(t *testing.T) {
	repos := []string{"acme/a", "acme/b", "acme/c"}
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config(repos...))
	for _, step := range []struct {
		minute time.Duration
		full   string
	}{{0, "abc"}, {5, "a"}, {10, "b"}, {15, "c"}, {20, "a"}, {25, "b"}, {30, "c"}} {
		assertRefreshCalls(t, rd, repos, func() (Result, error) {
			return p.Refresh(context.Background(), t0.Add(step.minute*time.Minute), false)
		}, step.full)
	}
}

func TestRefreshFailedRepoStaysDue(t *testing.T) {
	repos := []string{"acme/a", "acme/b", "acme/c"}
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config(repos...))
	if _, err := p.Refresh(context.Background(), t0, false); err != nil {
		t.Fatal(err)
	}
	rd.errs[repos[0]] = github.ErrOffline
	res := assertRefreshCalls(t, rd, repos, func() (Result, error) {
		return p.Refresh(context.Background(), t0.Add(5*time.Minute), false)
	}, "a")
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], repos[0]) {
		t.Fatalf("warnings = %v, want one warning for %s", res.Warnings, repos[0])
	}
	delete(rd.errs, repos[0])
	assertRefreshCalls(t, rd, repos, func() (Result, error) {
		return p.Refresh(context.Background(), t0.Add(10*time.Minute), false)
	}, "ab")
}

func TestRefreshLateTickPreservesPhases(t *testing.T) {
	repos := []string{"acme/a", "acme/b", "acme/c"}
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config(repos...))
	if _, err := p.Refresh(context.Background(), t0, false); err != nil {
		t.Fatal(err)
	}
	assertRefreshCalls(t, rd, repos, func() (Result, error) {
		return p.Refresh(context.Background(), t0.Add(17*time.Minute), false)
	}, "abc")
	assertRefreshCalls(t, rd, repos, func() (Result, error) {
		return p.Refresh(context.Background(), t0.Add(20*time.Minute), false)
	}, "a")
}

func TestRefreshForcedFullRephases(t *testing.T) {
	repos := []string{"acme/a", "acme/b", "acme/c"}
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config(repos...))
	for _, minute := range []time.Duration{0, 5} {
		if _, err := p.Refresh(context.Background(), t0.Add(minute*time.Minute), false); err != nil {
			t.Fatal(err)
		}
	}
	assertRefreshCalls(t, rd, repos, func() (Result, error) {
		return p.Refresh(context.Background(), t0.Add(7*time.Minute), true)
	}, "abc")
	assertRefreshCalls(t, rd, repos, func() (Result, error) {
		return p.Refresh(context.Background(), t0.Add(12*time.Minute), false)
	}, "a")
}

func TestRefreshColdFailuresPreservePhases(t *testing.T) {
	repos := []string{"acme/a", "acme/b", "acme/c"}
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config(repos...))
	rd.errs[repos[0]], rd.errs[repos[1]] = github.ErrOffline, github.ErrOffline
	for _, step := range []struct {
		minute  time.Duration
		recover string
		full    string
	}{{0, "", "abc"}, {5, "acme/b", "ab"}, {10, "acme/a", "ab"}, {15, "", "c"}, {20, "", "a"}, {25, "", "b"}} {
		delete(rd.errs, step.recover)
		assertRefreshCalls(t, rd, repos, func() (Result, error) {
			return p.Refresh(context.Background(), t0.Add(step.minute*time.Minute), false)
		}, step.full)
	}
}

func TestRefreshFullFailureFallsBackToLightRead(t *testing.T) {
	repos := []string{"acme/a", "acme/b", "acme/c"}
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config(repos...))
	if _, err := p.Refresh(context.Background(), t0, false); err != nil {
		t.Fatal(err)
	}
	rd.prs[repos[0]] = []domain.PR{pr(repos[0], 1, "user-1")}
	rd.fetchErrs = map[string]error{repos[0]: errors.New("full query timed out")}
	res, err := p.Refresh(context.Background(), t0.Add(5*time.Minute), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Others) != 1 || res.Others[0].PR.Repo != repos[0] || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "full query timed out") {
		t.Fatalf("fallback result: rows = %+v, warnings = %v", res.Others, res.Warnings)
	}
	if f, u := rd.counts(repos[0]); f != 2 || u != 1 {
		t.Fatalf("fetch/update = %d/%d, want 2/1", f, u)
	}
	rd.fetchErrs[repos[0]] = github.ErrRateLimited
	assertRefreshCalls(t, rd, repos, func() (Result, error) {
		return p.Refresh(context.Background(), t0.Add(10*time.Minute), false)
	}, "ab")
}

func TestRefreshSingleRepoKeepsMinimumFullInterval(t *testing.T) {
	repos := []string{"acme/a"}
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config(repos...))
	for _, step := range []struct {
		minute time.Duration
		full   string
	}{{0, "a"}, {7, ""}, {14, ""}, {21, "a"}, {28, ""}, {35, ""}, {42, "a"}} {
		assertRefreshCalls(t, rd, repos, func() (Result, error) {
			return p.Refresh(context.Background(), t0.Add(step.minute*time.Minute), false)
		}, step.full)
	}
}

func TestRefreshOneRepoFailsKeepsOthers(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	rd.errs["acme/b"] = github.ErrOffline
	p := NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b"))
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
	p := NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b"))
	_, err := p.Refresh(context.Background(), t0, false)
	if !errors.Is(err, github.ErrNotAuthenticated) {
		t.Fatalf("err = %v", err)
	}
}

// ghFailure fails the way gh does for an error mapError does not know: the
// argv carries the whole multi-line query and only stderr says why.
func ghFailure(stderr string) *exec.Fake {
	return &exec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		return nil, &exec.Error{Name: name, Args: args, Stderr: stderr, Err: errors.New("exit status 1")}
	}}
}

func TestRefreshErrorsNameGHsReasonNotItsQuery(t *testing.T) {
	const reason = "GraphQL: Could not resolve to a Repository with the name 'acme/x'. (repository)"
	p := NewPoller(github.NewReader(ghFailure("\n"+reason+"\n\n")), &exec.Fake{}, config("acme/x"))
	_, err := p.Refresh(context.Background(), t0, true)
	if err == nil {
		t.Fatal("no error")
	}
	if got := err.Error(); got != "acme/x: "+reason {
		t.Fatalf("err = %q, want the repo and gh's reason", got)
	}

	rd := newReader()
	rd.errs["acme/b"] = &exec.Error{Name: "gh", Args: []string{"api", "graphql", "-f", "query=query($q: String!) {\n  search\n}"}, Stderr: reason, Err: errors.New("exit status 1")}
	res, err := NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b")).Refresh(context.Background(), t0, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "acme/b: "+reason {
		t.Fatalf("warnings = %q, want the repo and gh's reason", res.Warnings)
	}
}

func TestRefreshErrorsKeepTheSentinel(t *testing.T) {
	p := NewPoller(github.NewReader(ghFailure("To get started with GitHub CLI, please run:  gh auth login")), &exec.Fake{}, config("acme/x"))
	_, err := p.Refresh(context.Background(), t0, true)
	if !errors.Is(err, github.ErrNotAuthenticated) || err.Error() != "acme/x: "+github.ErrNotAuthenticated.Error() {
		t.Fatalf("err = %q, want the repo and the sentinel", err)
	}
}

func TestRefreshErrorReasonStaysInertInTheBanner(t *testing.T) {
	hostile := "GraphQL: no access \x1b]8;;https://evil.example\x07here\x1b]8;;\x07 \x1b[2J\u202eevil"
	rd := newReader()
	rd.errs["acme/b"] = &exec.Error{Name: "gh", Args: []string{"api", "graphql"}, Stderr: hostile, Err: errors.New("exit status 1")}
	res, err := NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b")).Refresh(context.Background(), t0, false)
	if err != nil {
		t.Fatal(err)
	}
	l := list.New(list.Options{}, list.Palette{})
	l.SetData(list.Data{Banner: list.Banner{Warnings: res.Warnings}})
	var raw strings.Builder
	for _, line := range l.Lines(200, 10) {
		raw.WriteString(line.Text + "\n")
	}
	for _, bad := range []string{"\x1b]", "\x07", "\x1b[2J", "\u202e"} {
		if strings.Contains(raw.String(), bad) {
			t.Fatalf("the banner passes %q through:\n%q", bad, raw.String())
		}
	}
	if !strings.Contains(ansi.Strip(raw.String()), "warning: acme/b: GraphQL: no access here evil") {
		t.Fatalf("the banner lost gh's reason:\n%s", ansi.Strip(raw.String()))
	}
}

func TestRefreshLoginFallsBackToGHAPIUser(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "me-login"), pr("acme/a", 2, "user-1")}
	run := &exec.Fake{Script: []exec.Result{{Out: []byte("me-login\n")}}}
	cfg := config("acme/a")
	cfg.Login = ""
	p := NewPoller(rd, run, cfg)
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
	p := NewPoller(newReader(), run, cfg)
	_, err := p.Refresh(context.Background(), t0, false)
	if err == nil || !strings.Contains(err.Error(), "login") {
		t.Fatalf("err = %v", err)
	}
}

func TestIntervalThrottlesAbove1250Points(t *testing.T) {
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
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
	const waiters = 3
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	rd.started = make(chan struct{}, 4)
	rd.release = make(chan struct{})
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	waiting := make(chan struct{}, waiters)
	p.onWait = func() { waiting <- struct{}{} }

	type out struct {
		res Result
		err error
	}
	first := make(chan out, 1)
	go func() {
		r, err := p.Refresh(context.Background(), t0, false)
		first <- out{r, err}
	}()
	<-rd.started
	rest := make(chan out, waiters)
	for i := range waiters {
		go func() {
			r, err := p.Refresh(context.Background(), t0.Add(time.Duration(i+1)*time.Minute), false)
			rest <- out{r, err}
		}()
	}
	for range waiters {
		<-waiting
	}
	close(rd.release)
	a := <-first
	if a.err != nil {
		t.Fatal(a.err)
	}
	for range waiters {
		b := <-rest
		if b.err != nil || !b.res.At.Equal(a.res.At) || len(b.res.Others) != 1 {
			t.Fatalf("first %+v waiter %+v, %v", a.res, b.res, b.err)
		}
	}
	if f, u := rd.counts("acme/a"); f != 1 || u != 0 {
		t.Fatalf("fetch=%d update=%d, want one read", f, u)
	}

	rd.started = nil
	if _, err := p.Refresh(context.Background(), t0.Add(time.Minute), false); err != nil {
		t.Fatal(err)
	}
	if f, u := rd.counts("acme/a"); f != 1 || u != 1 {
		t.Fatalf("after the group: fetch=%d update=%d, want a fresh update", f, u)
	}
}

func TestRefreshWaiterLeavesOnItsOwnCancel(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	rd.started = make(chan struct{}, 4)
	rd.release = make(chan struct{})
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	waiting := make(chan struct{}, 1)
	p.onWait = func() { waiting <- struct{}{} }

	first := make(chan error, 1)
	go func() {
		_, err := p.Refresh(context.Background(), t0, false)
		first <- err
	}()
	<-rd.started
	ctx, cancel := context.WithCancel(context.Background())
	waiter := make(chan error, 1)
	go func() {
		_, err := p.Refresh(ctx, t0, false)
		waiter <- err
	}()
	<-waiting
	cancel()
	if err := <-waiter; !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter err = %v", err)
	}
	close(rd.release)
	if err := <-first; err != nil {
		t.Fatalf("first run err = %v", err)
	}
}

func TestRefreshCancelledRunIsAnErrorAndStaysFull(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	rd.hang = map[string]bool{"acme/b": true}
	rd.hung = make(chan struct{}, 1)
	p := NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b"))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var res Result
	var err error
	go func() {
		res, err = p.Refresh(ctx, t0, false)
		close(done)
	}()
	<-rd.hung
	cancel()
	<-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if len(res.Others) != 0 || len(res.Warnings) != 0 || !res.At.IsZero() {
		t.Fatalf("partial result = %+v", res)
	}

	rd.hang = nil
	if _, err := p.Refresh(context.Background(), t0.Add(time.Minute), false); err != nil {
		t.Fatal(err)
	}
	if f, u := rd.counts("acme/a"); f != 2 || u != 0 {
		t.Fatalf("fetch=%d update=%d, want the next call to be full again", f, u)
	}
}

func TestRefreshFailedFullRunStaysFull(t *testing.T) {
	rd := newReader()
	rd.errs["acme/a"] = github.ErrOffline
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	if _, err := p.Refresh(context.Background(), t0, false); !errors.Is(err, github.ErrOffline) {
		t.Fatalf("err = %v", err)
	}
	delete(rd.errs, "acme/a")
	if _, err := p.Refresh(context.Background(), t0.Add(time.Minute), false); err != nil {
		t.Fatal(err)
	}
	if f, u := rd.counts("acme/a"); f != 2 || u != 0 {
		t.Fatalf("fetch=%d update=%d, want 2 and 0", f, u)
	}
}

func TestRefreshUsesTheHandledLookup(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1"), pr("acme/a", 2, "user-2")}
	marked := t0.Add(-time.Hour)
	lookup := func(p domain.PR) classify.Mark {
		if p.Number == 1 {
			return classify.Mark{At: marked}
		}
		return classify.Mark{}
	}
	res, err := NewPoller(rd, &exec.Fake{}, config("acme/a"), WithHandled(lookup)).Refresh(context.Background(), t0, false)
	if err != nil {
		t.Fatal(err)
	}
	states := map[int]classify.State{}
	for _, it := range res.Others {
		states[it.PR.Number] = it.State
	}
	if states[1] != classify.Handled || states[2] == classify.Handled {
		t.Fatalf("states = %v", states)
	}

	res, err = NewPoller(newReaderWith(rd.prs), &exec.Fake{}, config("acme/a")).Refresh(context.Background(), t0, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range res.Others {
		if it.State == classify.Handled {
			t.Fatalf("PR %d handled without a lookup", it.PR.Number)
		}
	}
}

func newReaderWith(prs map[string][]domain.PR) *fakeReader {
	rd := newReader()
	rd.prs = prs
	return rd
}

func TestReclassifyAppliesTheCurrentMarksWithoutAFetch(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1"), pr("acme/a", 2, "user-2")}
	var mu sync.Mutex
	marks := map[int]classify.Mark{}
	lookup := func(p domain.PR) classify.Mark {
		mu.Lock()
		defer mu.Unlock()
		return marks[p.Number]
	}
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"), WithHandled(lookup))
	if _, ok := p.Reclassify(t0); ok {
		t.Fatal("Reclassify answered before any refresh")
	}
	if _, err := p.Refresh(context.Background(), t0, false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	marks[1] = classify.Mark{At: t0}
	mu.Unlock()
	later := t0.Add(time.Minute)
	res, ok := p.Reclassify(later)
	if !ok || !res.At.Equal(later) {
		t.Fatalf("ok %t, at %v", ok, res.At)
	}
	states := map[int]classify.State{}
	for _, it := range res.Others {
		states[it.PR.Number] = it.State
	}
	if states[1] != classify.Handled || states[2] == classify.Handled {
		t.Fatalf("states = %v", states)
	}
	if f, u := rd.counts("acme/a"); f != 1 || u != 0 {
		t.Fatalf("Reclassify read GitHub: fetch=%d update=%d", f, u)
	}
}

func TestReclassifyKeepsTheLastGoodRead(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	if _, err := p.Refresh(context.Background(), t0, false); err != nil {
		t.Fatal(err)
	}
	rd.mu.Lock()
	rd.errs["acme/a"] = errors.New("offline")
	rd.mu.Unlock()
	if _, err := p.Refresh(context.Background(), t0.Add(time.Minute), false); err == nil {
		t.Fatal("a failing read succeeded")
	}
	if res, ok := p.Reclassify(t0); !ok || len(res.Others) != 1 {
		t.Fatalf("ok %t, others %d, want the last good read", ok, len(res.Others))
	}
}

func (f *fakeReader) OpenInBrowser(context.Context, string, int) error { return nil }

func (f *fakeReader) Checks(_ context.Context, repo, id string) (github.CheckSet, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checkAsks = append(f.checkAsks, repo+" "+id)
	return github.CheckSet{Head: "h-" + id}, nil
}

func (f *fakeReader) FetchPRs(_ context.Context, refs []github.Ref) ([]domain.PR, []string, error) {
	f.mu.Lock()
	f.refs = append(f.refs, refs)
	read := f.readPRs
	f.mu.Unlock()
	if read == nil {
		return nil, nil, nil
	}
	return read(refs)
}

// Reclassify classifies the read it already has: no gh call, no read.
func TestReclassifyMakesNoRunnerCall(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	run := &exec.Fake{Handler: func(string, []string) ([]byte, error) { return []byte("me-login\n"), nil }}
	cfg := config("acme/a")
	cfg.Login = ""
	p := NewPoller(rd, run, cfg)
	if _, err := p.Refresh(context.Background(), t0, false); err != nil {
		t.Fatal(err)
	}
	if len(run.Calls) != 1 {
		t.Fatalf("test setup: the login lookup made %d calls", len(run.Calls))
	}
	if _, ok := p.Reclassify(t0); !ok {
		t.Fatal("Reclassify after a read answered false")
	}
	if len(run.Calls) != 1 {
		t.Fatalf("Reclassify ran %+v", run.Calls[1:])
	}
	if f, u := rd.counts("acme/a"); f != 1 || u != 0 {
		t.Fatalf("Reclassify read GitHub: fetch=%d update=%d", f, u)
	}
}

func TestReclassifyAppliesMarksToMyPRs(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "me-login"), pr("acme/a", 2, "me-login")}
	var mu sync.Mutex
	marks := map[int]classify.Mark{}
	lookup := func(p domain.PR) classify.Mark {
		mu.Lock()
		defer mu.Unlock()
		return marks[p.Number]
	}
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"), WithHandled(lookup))
	if _, err := p.Refresh(context.Background(), t0, false); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	marks[1] = classify.Mark{At: t0}
	mu.Unlock()
	res, ok := p.Reclassify(t0)
	states := map[int]classify.State{}
	for _, it := range res.Own {
		states[it.PR.Number] = it.State
	}
	if !ok || states[1] != classify.Handled || states[2] == classify.Handled {
		t.Fatalf("ok %t, own states = %v", ok, states)
	}
}

func TestRefreshCarriesLoginRepoInfoAndUnreadablePRs(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1"), pr("acme/a", 2, "user-2")}
	rd.info["acme/a"] = github.RepoInfo{MergeQueue: true, DefaultBranch: "main", Allowed: []string{"squash"}}
	rd.unreadable["acme/a"] = []int{2}
	rd.prs["acme/b"] = []domain.PR{pr("acme/b", 3, "user-3")}
	p := NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b"))
	res, err := p.Refresh(context.Background(), t0, false)
	if err != nil {
		t.Fatal(err)
	}
	check := func(res Result) {
		t.Helper()
		if res.Login != "me-login" {
			t.Errorf("login %q", res.Login)
		}
		if got := res.Repos["acme/a"]; !got.MergeQueue || got.DefaultBranch != "main" {
			t.Errorf("repo info %+v", got)
		}
		if _, ok := res.Repos["acme/b"]; !ok {
			t.Error("a repo read without info is not marked as read")
		}
		if len(res.Unreadable) != 1 || !res.Unreadable["acme/a#2"] {
			t.Errorf("unreadable %v", res.Unreadable)
		}
	}
	check(res)
	again, ok := p.Reclassify(t0.Add(time.Minute))
	if !ok {
		t.Fatal("Reclassify had nothing")
	}
	check(again)
}

func TestRefreshLeavesAFailedReposInfoOut(t *testing.T) {
	rd := newReader()
	rd.prs["acme/a"] = []domain.PR{pr("acme/a", 1, "user-1")}
	rd.errs["acme/b"] = errors.New("offline")
	res, err := NewPoller(rd, &exec.Fake{}, config("acme/a", "acme/b")).Refresh(context.Background(), t0, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := res.Repos["acme/b"]; ok || len(res.Repos) != 1 {
		t.Fatalf("repos %v", res.Repos)
	}
}

func rereadPoller(t *testing.T, rd *fakeReader) *Poller {
	t.Helper()
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	if _, err := p.Refresh(context.Background(), t0, true); err != nil {
		t.Fatal(err)
	}
	return p
}

func numbersOf(items []classify.Item) []int {
	var out []int
	for _, it := range items {
		out = append(out, it.PR.Number)
	}
	return out
}

func TestRereadReplacesTheRereadPRAndKeepsTheRest(t *testing.T) {
	rd := newReader()
	one, two := pr("acme/a", 1, "user-1"), pr("acme/a", 2, "user-2")
	one.ID, two.ID = "PR_1", "PR_2"
	rd.prs["acme/a"] = []domain.PR{one, two}
	p := rereadPoller(t, rd)
	fresh := one
	fresh.Title = "after the write"
	rd.readPRs = func([]github.Ref) ([]domain.PR, []string, error) { return []domain.PR{fresh}, nil, nil }
	res, err := p.Reread(context.Background(), t0.Add(time.Second), []github.Ref{{Repo: "acme/a", ID: "PR_1"}})
	if err != nil {
		t.Fatal(err)
	}
	titles := map[int]string{}
	for _, it := range res.Others {
		titles[it.PR.Number] = it.PR.Title
	}
	if len(titles) != 2 || titles[1] != "after the write" {
		t.Fatalf("rows %v, want both PRs with #1 replaced", titles)
	}
	if f, u := rd.counts("acme/a"); f != 1 || u != 0 {
		t.Fatalf("a targeted read listed the repo: fetch=%d update=%d", f, u)
	}
	again, ok := p.Reclassify(t0)
	if !ok {
		t.Fatal("no read held")
	}
	for _, it := range again.Others {
		if it.PR.Number == 1 && it.PR.Title != "after the write" {
			t.Fatalf("the next reclassify lost the targeted read: %q", it.PR.Title)
		}
	}
}

func TestRereadDropsAMergedOrClosedPR(t *testing.T) {
	for _, state := range []string{"MERGED", "CLOSED"} {
		rd := newReader()
		one, two := pr("acme/a", 1, "user-1"), pr("acme/a", 2, "user-2")
		one.ID, two.ID = "PR_1", "PR_2"
		rd.prs["acme/a"] = []domain.PR{one, two}
		p := rereadPoller(t, rd)
		gone := two
		gone.State = state
		rd.readPRs = func([]github.Ref) ([]domain.PR, []string, error) { return []domain.PR{gone}, nil, nil }
		res, err := p.Reread(context.Background(), t0, []github.Ref{{Repo: "acme/a", ID: "PR_2"}})
		if err != nil || len(res.Others) != 1 || res.Others[0].PR.Number != 1 {
			t.Fatalf("%s: err %v, rows %v, want only #1", state, err, numbersOf(res.Others))
		}
		if again, _ := p.Reclassify(t0); len(again.Others) != 1 {
			t.Fatalf("%s: a later reclassify brought #2 back: %v", state, numbersOf(again.Others))
		}
	}
}

func TestRereadKeepsAPRItCouldNotReadAndSaysSo(t *testing.T) {
	rd := newReader()
	one := pr("acme/a", 1, "user-1")
	one.ID = "PR_1"
	rd.prs["acme/a"] = []domain.PR{one}
	rd.info["acme/a"] = github.RepoInfo{DefaultBranch: "main"}
	p := rereadPoller(t, rd)
	rd.readPRs = func([]github.Ref) ([]domain.PR, []string, error) {
		return nil, []string{"acme/a#1: not re-read: gone"}, nil
	}
	res, err := p.Reread(context.Background(), t0, []github.Ref{{Repo: "acme/a", ID: "PR_1"}})
	if err != nil || len(res.Others) != 1 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "not re-read") {
		t.Fatalf("err %v, rows %v, warnings %v, want the row kept and one warning", err, numbersOf(res.Others), res.Warnings)
	}
	if res.Repos["acme/a"].DefaultBranch != "main" {
		t.Fatalf("a targeted read lost the repo settings: %v", res.Repos)
	}
	if !res.Unreadable["acme/a#1"] {
		t.Fatalf("a PR the targeted read missed is not unreadable: %v", res.Unreadable)
	}
	if again, _ := p.Reclassify(t0); !again.Unreadable["acme/a#1"] {
		t.Fatalf("a reclassify forgot the miss: %v", again.Unreadable)
	}
	rd.readPRs = func([]github.Ref) ([]domain.PR, []string, error) { return []domain.PR{one}, nil, nil }
	if res, err = p.Reread(context.Background(), t0, []github.Ref{{Repo: "acme/a", ID: "PR_1"}}); err != nil || len(res.Warnings) != 0 || res.Unreadable["acme/a#1"] {
		t.Fatalf("a clean read still warns or blocks: %v %v %v", res.Warnings, res.Unreadable, err)
	}
}

func TestRereadFailsBeforeAnyRefreshAndOnAReadError(t *testing.T) {
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	if _, err := p.Reread(context.Background(), t0, []github.Ref{{Repo: "acme/a", ID: "PR_1"}}); err == nil {
		t.Fatal("a targeted read before any refresh succeeded")
	}
	if len(rd.refs) != 0 {
		t.Fatalf("it read %v before there was anything to update", rd.refs)
	}
	one := pr("acme/a", 1, "user-1")
	rd.prs["acme/a"] = []domain.PR{one}
	p = rereadPoller(t, rd)
	rd.readPRs = func([]github.Ref) ([]domain.PR, []string, error) { return nil, nil, errors.New("offline") }
	if _, err := p.Reread(context.Background(), t0, []github.Ref{{Repo: "acme/a", ID: "PR_1"}}); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Fatalf("error %v, want the read's", err)
	}
	if res, ok := p.Reclassify(t0); !ok || len(res.Others) != 1 {
		t.Fatalf("a failed targeted read changed the held read: %v", res.Others)
	}
}

func TestRereadWaitsForARunningRefreshAndIsNotItsResult(t *testing.T) {
	rd := newReader()
	one := pr("acme/a", 1, "user-1")
	one.ID = "PR_1"
	rd.prs["acme/a"] = []domain.PR{one}
	p := rereadPoller(t, rd)
	rd.started, rd.release = make(chan struct{}, 1), make(chan struct{})
	done := make(chan error, 1)
	go func() { _, err := p.Refresh(context.Background(), t0, true); done <- err }()
	<-rd.started
	reread := make(chan Result, 1)
	go func() {
		res, _ := p.Reread(context.Background(), t0, []github.Ref{{Repo: "acme/a", ID: "PR_1"}})
		reread <- res
	}()
	select {
	case <-reread:
		t.Fatal("a targeted read overtook the refresh that was running")
	case <-time.After(50 * time.Millisecond):
	}
	rd.release <- struct{}{}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if res := <-reread; len(res.Others) != 1 {
		t.Fatalf("the targeted read after the refresh answered %v", numbersOf(res.Others))
	}
	if len(rd.refs) != 1 {
		t.Fatalf("targeted reads = %d, want 1", len(rd.refs))
	}
}

func TestChecksReadsThroughThePollersReader(t *testing.T) {
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	set, err := p.Checks(context.Background(), "acme/a", "PR_1")
	if err != nil || set.Head != "h-PR_1" || len(rd.checkAsks) != 1 || rd.checkAsks[0] != "acme/a PR_1" {
		t.Fatalf("set %+v err %v asks %v", set, err, rd.checkAsks)
	}
}

func TestChecksEveryStretchesBy5OnlyAbove1250Points(t *testing.T) {
	rd := newReader()
	p := NewPoller(rd, &exec.Fake{}, config("acme/a"))
	for _, spent := range []int{0, 1250} {
		rd.spent = spent
		if got := p.ChecksEvery(15 * time.Second); got != 15*time.Second {
			t.Errorf("%d points: %v, want 15s", spent, got)
		}
	}
	rd.spent = 1251
	if got := p.ChecksEvery(15 * time.Second); got != 75*time.Second {
		t.Errorf("1251 points: %v, want 75s", got)
	}
}
