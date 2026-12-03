package github_test

import (
	"context"
	"errors"
	osexec "os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
)

var ctx = context.Background()

func onlyCall(t *testing.T, f *exec.Fake) exec.Call {
	t.Helper()
	if len(f.Calls) != 1 {
		t.Fatalf("calls = %d, want 1: %+v", len(f.Calls), f.Calls)
	}
	return f.Calls[0]
}

func okFake() *exec.Fake {
	return &exec.Fake{Handler: func(string, []string) ([]byte, error) { return nil, nil }}
}

func TestApproveArgvAndHeadRequired(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{}}}
	if err := github.NewWriter(f).Approve(ctx, "acme/widgets", 42, "abcdef0123456789"); err != nil {
		t.Fatal(err)
	}
	c := onlyCall(t, f)
	want := []string{"api", "--method", "POST", "repos/acme/widgets/pulls/42/reviews", "-f", "event=APPROVE", "-f", "commit_id=abcdef0123456789"}
	if c.Name != "gh" || !slices.Equal(c.Args, want) {
		t.Errorf("call = %s %q\nwant gh %q", c.Name, c.Args, want)
	}
	if len(c.Stdin) != 0 {
		t.Errorf("stdin = %q, want none", c.Stdin)
	}

	f = &exec.Fake{}
	if err := github.NewWriter(f).Approve(ctx, "acme/widgets", 42, ""); err == nil {
		t.Fatal("expected an error for an empty head")
	}
	if len(f.Calls) != 0 {
		t.Errorf("calls = %+v", f.Calls)
	}
}

func TestRequestChangesPostsJSONBodyOnStdin(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{}}}
	if err := github.NewWriter(f).RequestChanges(ctx, "acme/widgets", 42, "abc123", "secret-changes-text"); err != nil {
		t.Fatal(err)
	}
	c := onlyCall(t, f)
	want := []string{"api", "--method", "POST", "repos/acme/widgets/pulls/42/reviews", "--input", "-"}
	if c.Name != "gh" || !slices.Equal(c.Args, want) {
		t.Errorf("call = %s %q\nwant gh %q", c.Name, c.Args, want)
	}
	wantJSON := `{"event":"REQUEST_CHANGES","commit_id":"abc123","body":"secret-changes-text"}`
	if string(c.Stdin) != wantJSON {
		t.Errorf("stdin = %s\nwant %s", c.Stdin, wantJSON)
	}
	for _, a := range c.Args {
		if strings.Contains(a, "secret-changes-text") {
			t.Errorf("body in argv: %q", c.Args)
		}
	}
}

func TestRequestChangesRefusesAnEmptyBody(t *testing.T) {
	for _, body := range []string{"", " ", " \n\t "} {
		f := &exec.Fake{}
		err := github.NewWriter(f).RequestChanges(ctx, "acme/widgets", 42, "abc", body)
		if err == nil || !strings.Contains(err.Error(), "message is empty") {
			t.Errorf("body %q: err = %v", body, err)
		}
		if len(f.Calls) != 0 {
			t.Errorf("body %q: calls = %+v", body, f.Calls)
		}
	}
}

func TestRequestChangesRejectedBy422(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Err: exec.Failure("HTTP 422: Unprocessable Entity")}}}
	err := github.NewWriter(f).RequestChanges(ctx, "acme/widgets", 42, "abc", "b")
	if !errors.Is(err, github.ErrRejected) || !strings.Contains(err.Error(), "HTTP 422") {
		t.Errorf("err = %v, want ErrRejected with gh's text", err)
	}
}

func TestReRequestTargetsHumansAndBotsByMode(t *testing.T) {
	rules := classify.Rules{Login: "me", Bots: []string{"calm-minion"}}
	pr := dt.PR("acme/widgets", 5, dt.Author("me", "User"))
	for _, l := range []struct{ login, typ string }{{"bob", "User"}, {"me", "User"}, {"copilot-pull-request-reviewer", "Bot"}, {"alice", "User"}, {"calm-minion", "User"}} {
		dt.ReviewBy(l.login, l.typ, "COMMENTED", time.Time{}, "oid", "")(&pr)
	}
	for mode, want := range map[classify.ReReviewMode]string{
		classify.ReReviewHumans:        "api --method POST repos/acme/widgets/pulls/5/requested_reviewers -f reviewers[]=bob -f reviewers[]=alice",
		classify.ReReviewHumansAndBots: "api --method POST repos/acme/widgets/pulls/5/requested_reviewers -f reviewers[]=bob -f reviewers[]=copilot-pull-request-reviewer[bot] -f reviewers[]=alice -f reviewers[]=calm-minion",
		classify.ReReviewBots:          "api --method POST repos/acme/widgets/pulls/5/requested_reviewers -f reviewers[]=copilot-pull-request-reviewer[bot] -f reviewers[]=calm-minion",
	} {
		var logins []string
		for _, r := range classify.ReReviewTargets(pr, rules, mode) {
			logins = append(logins, r.SentLogin())
		}
		f := &exec.Fake{Script: []exec.Result{{}}}
		if err := github.NewWriter(f).ReRequest(ctx, "acme/widgets", 5, logins); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		c := onlyCall(t, f)
		if c.Name != "gh" || strings.Join(c.Args, " ") != want {
			t.Errorf("%s: call = %s %v\nwant gh %s", mode, c.Name, c.Args, want)
		}
	}
}

func TestReRequestRefusesNoLoginsAndOddLogins(t *testing.T) {
	for _, logins := range [][]string{nil, {}, {""}, {"bob", " "}, {"a b"}, {"-f"}, {"x\ny"}, {"a=b"}} {
		f := &exec.Fake{}
		if err := github.NewWriter(f).ReRequest(ctx, "acme/widgets", 5, logins); err == nil {
			t.Errorf("logins %q: expected an error", logins)
		}
		if len(f.Calls) != 0 {
			t.Errorf("logins %q: calls = %+v", logins, f.Calls)
		}
	}
}

func TestMergeArgvQueueMethodAndAuto(t *testing.T) {
	cases := []struct {
		name string
		plan github.MergePlan
		want []string
	}{
		{"queue", github.MergePlan{Queue: true}, nil},
		{"queue auto", github.MergePlan{Queue: true, Auto: true}, []string{"--auto"}},
		{"merge", github.MergePlan{Method: "merge"}, []string{"--merge"}},
		{"squash", github.MergePlan{Method: "squash"}, []string{"--squash"}},
		{"rebase", github.MergePlan{Method: "rebase"}, []string{"--rebase"}},
		{"squash auto", github.MergePlan{Method: "squash", Auto: true}, []string{"--auto", "--squash"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &exec.Fake{Script: []exec.Result{{}}}
			if err := github.NewWriter(f).Merge(ctx, "acme/widgets", 9, "abc123", tc.plan); err != nil {
				t.Fatal(err)
			}
			want := append([]string{"pr", "merge", "9", "--repo", "acme/widgets", "--match-head-commit", "abc123"}, tc.want...)
			c := onlyCall(t, f)
			if c.Name != "gh" || !slices.Equal(c.Args, want) {
				t.Errorf("call = %s %q\nwant gh %q", c.Name, c.Args, want)
			}
		})
	}
}

func TestMergeRefusesEmptyHeadAndBadTarget(t *testing.T) {
	ok := github.MergePlan{Method: "squash"}
	for name, tc := range map[string]struct {
		repo, head string
		n          int
		plan       github.MergePlan
	}{
		"empty head":      {"acme/widgets", "", 9, ok},
		"empty head q":    {"acme/widgets", "", 9, github.MergePlan{Queue: true}},
		"dash head":       {"acme/widgets", "--admin", 9, ok},
		"spaced head":     {"acme/widgets", "a b", 9, ok},
		"bad repo":        {"acme", "abc", 9, ok},
		"bad number":      {"acme/widgets", "abc", 0, ok},
		"no method":       {"acme/widgets", "abc", 9, github.MergePlan{}},
		"unknown method":  {"acme/widgets", "abc", 9, github.MergePlan{Method: "fast-forward"}},
		"admin as method": {"acme/widgets", "abc", 9, github.MergePlan{Method: "admin"}},
	} {
		f := &exec.Fake{}
		if err := github.NewWriter(f).Merge(ctx, tc.repo, tc.n, tc.head, tc.plan); err == nil {
			t.Errorf("%s: no error", name)
		}
		if len(f.Calls) != 0 {
			t.Errorf("%s: calls = %+v", name, f.Calls)
		}
	}
}

func TestMergeNoMethodAvailableIsAnError(t *testing.T) {
	_, err := github.PlanMerge(github.RepoInfo{Allowed: []string{"merge", "squash"}}, "main", "", "")
	if err == nil || !strings.Contains(err.Error(), "no merge method available") {
		t.Fatalf("err = %v", err)
	}
	f := &exec.Fake{}
	if err := github.NewWriter(f).Merge(ctx, "acme/widgets", 9, "abc", github.MergePlan{}); err == nil || len(f.Calls) != 0 {
		t.Errorf("a zero plan merged: err = %v, calls = %+v", err, f.Calls)
	}
}

func forbidden(a string) bool {
	return a == "--admin" || a == "--delete-branch" || a == "-d" || a == "-D" || strings.HasPrefix(a, "--admin=") || strings.HasPrefix(a, "--delete-branch=")
}

func TestMergeNeverAdminNeverDeleteBranch(t *testing.T) {
	f := okFake()
	w := github.NewWriter(f)
	for _, auto := range []bool{false, true} {
		for _, p := range []github.MergePlan{{Queue: true}, {Method: "merge"}, {Method: "squash"}, {Method: "rebase"}} {
			p.Auto = auto
			if err := w.Merge(ctx, "acme/widgets", 1, "abc123", p); err != nil {
				t.Fatal(err)
			}
		}
	}
	_ = w.Approve(ctx, "acme/widgets", 1, "abc123")
	_ = w.RequestChanges(ctx, "acme/widgets", 1, "abc123", "b")
	_ = w.ReRequest(ctx, "acme/widgets", 1, []string{"bob"})
	_ = w.RerunFailed(ctx, "acme/widgets", []int64{5})
	_ = w.RerunAll(ctx, "acme/widgets", []int64{5})
	_ = w.RerunJob(ctx, "acme/widgets", 5)
	_ = w.Close(ctx, "acme/widgets", 1)
	if len(f.Calls) != 15 {
		t.Fatalf("calls = %d, want 15", len(f.Calls))
	}
	for i, c := range f.Calls {
		for _, a := range c.Args {
			if forbidden(a) {
				t.Errorf("forbidden flag %q in %v", a, c.Args)
			}
		}
		if i < 8 && !slices.Contains(c.Args, "--match-head-commit") {
			t.Errorf("merge without --match-head-commit: %v", c.Args)
		}
		if i >= 8 && slices.Contains(c.Args, "--auto") {
			t.Errorf("--auto outside a merge: %v", c.Args)
		}
	}
}

func TestRerunFailedOncePerDistinctRunStopsAtFirstError(t *testing.T) {
	f := okFake()
	if err := github.NewWriter(f).RerunFailed(ctx, "calm/evexia-web", []int64{7, 8, 7, 9}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range f.Calls {
		got = append(got, c.Name+" "+strings.Join(c.Args, " "))
	}
	want := []string{
		"gh run rerun 7 --failed --repo calm/evexia-web",
		"gh run rerun 8 --failed --repo calm/evexia-web",
		"gh run rerun 9 --failed --repo calm/evexia-web",
	}
	if !slices.Equal(got, want) {
		t.Errorf("calls %q, want one per distinct run, in order: %q", got, want)
	}

	boom := &exec.Error{Name: "gh", Args: []string{"run", "rerun", "8", "--failed", "--repo", "o/r"}, Stderr: "run 8 cannot be rerun\n", Err: errors.New("exit status 1")}
	f = &exec.Fake{Script: []exec.Result{{}, {Err: boom}, {}}}
	err := github.NewWriter(f).RerunFailed(ctx, "o/r", []int64{7, 8, 9})
	if len(f.Calls) != 2 {
		t.Errorf("calls = %d, want 2: stop at the first error", len(f.Calls))
	}
	if err == nil || !strings.HasPrefix(err.Error(), "re-run: run 8: ") || !strings.Contains(err.Error(), "cannot be rerun") || strings.Contains(err.Error(), "--repo") {
		t.Errorf("err = %v, want re-run, the run and gh's stderr without argv", err)
	}
}

func TestRerunAllSkipsRunningRuns(t *testing.T) {
	plan := domainPlanAll()
	f := okFake()
	if err := github.NewWriter(f).RerunAll(ctx, "o/r", plan); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range f.Calls {
		got = append(got, strings.Join(c.Args, " "))
		if slices.Contains(c.Args, "--failed") || slices.Contains(c.Args, "--job") {
			t.Errorf("RerunAll sent %q", c.Args)
		}
	}
	if want := []string{"run rerun 101 --repo o/r", "run rerun 102 --repo o/r"}; !slices.Equal(got, want) {
		t.Errorf("calls %q, want %q: running runs 103 and 104 skipped, duplicates collapsed", got, want)
	}
}

func TestRerunAllStopsAtFirstError(t *testing.T) {
	boom := &exec.Error{Name: "gh", Args: []string{"run", "rerun", "102", "--repo", "o/r"}, Stderr: "run 102 is in progress and cannot be rerun\n", Err: errors.New("exit status 1")}
	f := &exec.Fake{Script: []exec.Result{{}, {Err: boom}, {}}}
	err := github.NewWriter(f).RerunAll(ctx, "o/r", []int64{101, 102, 103})
	if len(f.Calls) != 2 {
		t.Errorf("calls = %d, want 2", len(f.Calls))
	}
	if err == nil || !strings.HasPrefix(err.Error(), "re-run: run 102: ") || strings.Contains(err.Error(), "--repo") {
		t.Errorf("err = %v", err)
	}
}

func TestRerunJobArgv(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{}}}
	if err := github.NewWriter(f).RerunJob(ctx, "o/r", 77); err != nil {
		t.Fatal(err)
	}
	c := onlyCall(t, f)
	if c.Name != "gh" || strings.Join(c.Args, " ") != "run rerun --job 77 --repo o/r" {
		t.Errorf("call %s %q, want gh run rerun --job 77 --repo o/r", c.Name, c.Args)
	}
	boom := &exec.Error{Name: "gh", Args: []string{"run", "rerun", "--job", "77", "--repo", "o/r"}, Stderr: "HTTP 403: already running\n", Err: errors.New("exit status 1")}
	err := github.NewWriter(&exec.Fake{Script: []exec.Result{{Err: boom}}}).RerunJob(ctx, "o/r", 77)
	if err == nil || err.Error() != "re-run: job 77: HTTP 403: already running" {
		t.Errorf("err = %v", err)
	}
}

func TestCloseArgvOnly(t *testing.T) {
	f := okFake()
	w := github.NewWriter(f)
	for _, n := range []int{1, 7, 3631} {
		for _, repo := range []string{"o/r", "acme/widgets", "MHolmes91/prr-sandbox"} {
			if err := w.Close(ctx, repo, n); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(f.Calls) != 9 {
		t.Fatalf("calls = %d, want 9", len(f.Calls))
	}
	for _, c := range f.Calls {
		if c.Name != "gh" || len(c.Args) != 5 || c.Args[0] != "pr" || c.Args[1] != "close" || c.Args[3] != "--repo" {
			t.Errorf("call %s %q, want gh pr close <n> --repo <repo>", c.Name, c.Args)
		}
		for _, a := range c.Args {
			if forbidden(a) || a == "--comment" || a == "-c" || strings.HasPrefix(a, "--comment=") {
				t.Errorf("forbidden flag %q in %q", a, c.Args)
			}
		}
	}
}

func TestInvalidRepoOrIDIsRejectedBeforeAnyCall(t *testing.T) {
	badRepos := []string{"", "o", "o/", "/r", "o/r/x", "o /r", "-o/r", "o/-r", "o/r\n", "o/r --admin", "o/$(id)", "o/r;x"}
	for _, repo := range badRepos {
		f := &exec.Fake{}
		w := github.NewWriter(f)
		errs := map[string]error{
			"approve":  w.Approve(ctx, repo, 7, "abc"),
			"changes":  w.RequestChanges(ctx, repo, 7, "abc", "b"),
			"rerequst": w.ReRequest(ctx, repo, 7, []string{"bob"}),
			"merge":    w.Merge(ctx, repo, 7, "abc", github.MergePlan{Queue: true}),
			"failed":   w.RerunFailed(ctx, repo, []int64{5}),
			"all":      w.RerunAll(ctx, repo, []int64{5}),
			"job":      w.RerunJob(ctx, repo, 5),
			"close":    w.Close(ctx, repo, 7),
		}
		for name, err := range errs {
			if err == nil {
				t.Errorf("%s with repo %q: no error", name, repo)
			}
		}
		if len(f.Calls) != 0 {
			t.Errorf("repo %q made calls: %+v", repo, f.Calls)
		}
	}
	for _, n := range []int{0, -1} {
		f := &exec.Fake{}
		w := github.NewWriter(f)
		for name, err := range map[string]error{
			"approve": w.Approve(ctx, "o/r", n, "abc"),
			"changes": w.RequestChanges(ctx, "o/r", n, "abc", "b"),
			"rereq":   w.ReRequest(ctx, "o/r", n, []string{"bob"}),
			"merge":   w.Merge(ctx, "o/r", n, "abc", github.MergePlan{Queue: true}),
			"close":   w.Close(ctx, "o/r", n),
			"job":     w.RerunJob(ctx, "o/r", int64(n)),
			"failed":  w.RerunFailed(ctx, "o/r", []int64{5, int64(n)}),
			"all":     w.RerunAll(ctx, "o/r", []int64{5, int64(n)}),
		} {
			if err == nil {
				t.Errorf("%s with id %d: no error", name, n)
			}
		}
		if len(f.Calls) != 0 {
			t.Errorf("id %d made calls: %+v", n, f.Calls)
		}
	}
	f := &exec.Fake{}
	if github.NewWriter(f).RerunFailed(ctx, "o/r", nil) == nil || github.NewWriter(f).RerunAll(ctx, "o/r", nil) == nil || len(f.Calls) != 0 {
		t.Error("an empty run list must be an error with no call")
	}
}

func TestErrorsCarryStderrNotArgv(t *testing.T) {
	hostile := "evil-title-$(rm -rf)"
	mk := func(stderr string, args ...string) error {
		return &exec.Error{Name: "gh", Args: append(args, hostile), Stderr: stderr, Err: errors.New("exit status 1")}
	}
	w := func(err error) github.Writer { return github.NewWriter(&exec.Fake{Script: []exec.Result{{Err: err}}}) }
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"approve", w(mk("Can not approve your own pull request\n", "api")).Approve(ctx, "o/r", 1, "abc"), "Can not approve your own pull request"},
		{"changes", w(mk("HTTP 500\n", "api")).RequestChanges(ctx, "o/r", 1, "abc", "b"), "HTTP 500"},
		{"rereq", w(mk("not collaborator\n", "api")).ReRequest(ctx, "o/r", 1, []string{"bob"}), "not collaborator"},
		{"merge", w(mk("merge blocked\n", "pr", "merge")).Merge(ctx, "o/r", 1, "abc", github.MergePlan{Method: "squash"}), "merge blocked"},
		{"failed", w(mk("nope\n", "run")).RerunFailed(ctx, "o/r", []int64{4}), "nope"},
		{"all", w(mk("nope\n", "run")).RerunAll(ctx, "o/r", []int64{4}), "nope"},
		{"job", w(mk("nope\n", "run")).RerunJob(ctx, "o/r", 4), "nope"},
		{"close", w(mk("no permission\n", "pr", "close")).Close(ctx, "o/r", 1), "no permission"},
	}
	for _, c := range cases {
		if c.err == nil || !strings.Contains(c.err.Error(), c.want) {
			t.Errorf("%s: err = %v, want stderr %q", c.name, c.err, c.want)
			continue
		}
		for _, leak := range []string{hostile, "--repo", "gh api", "gh pr", "gh run"} {
			if strings.Contains(c.err.Error(), leak) {
				t.Errorf("%s: error carries argv (%q): %v", c.name, leak, c.err)
			}
		}
	}
}

func TestErrorsMapThroughMapError(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want error
	}{
		"rate limit": {&exec.Error{Name: "gh", Args: []string{"pr", "close"}, Stderr: "API rate limit exceeded", Err: errors.New("exit status 1")}, github.ErrRateLimited},
		"not authed": {&exec.Error{Name: "gh", Args: []string{"pr", "close"}, Stderr: "gh auth login required", Err: errors.New("exit status 1")}, github.ErrNotAuthenticated},
		"offline":    {&exec.Error{Name: "gh", Args: []string{"pr", "close"}, Stderr: "error connecting to api.github.com", Err: errors.New("exit status 1")}, github.ErrOffline},
		"missing gh": {&exec.Error{Name: "gh", Args: []string{"pr", "close"}, Err: osexec.ErrNotFound}, github.ErrNotInstalled},
	} {
		for op, call := range map[string]func(github.Writer) error{
			"close":   func(w github.Writer) error { return w.Close(ctx, "o/r", 1) },
			"rerun":   func(w github.Writer) error { return w.RerunFailed(ctx, "o/r", []int64{3}) },
			"merge":   func(w github.Writer) error { return w.Merge(ctx, "o/r", 1, "abc", github.MergePlan{Queue: true}) },
			"approve": func(w github.Writer) error { return w.Approve(ctx, "o/r", 1, "abc") },
		} {
			err := call(github.NewWriter(&exec.Fake{Script: []exec.Result{{Err: tc.err}}}))
			if !errors.Is(err, tc.want) {
				t.Errorf("%s/%s: err = %v, want %v", name, op, err, tc.want)
			}
			if err != nil && strings.Contains(err.Error(), "--repo") {
				t.Errorf("%s/%s: argv in %v", name, op, err)
			}
		}
	}
}

func TestErrorsKeepStderrReachable(t *testing.T) {
	refusal := "GraphQL: does not have the correct permissions"
	f := &exec.Fake{Script: []exec.Result{{Err: exec.Failure(refusal)}}}
	err := github.NewWriter(f).Close(ctx, "o/r", 7)
	if err == nil || !strings.HasPrefix(err.Error(), "close: ") || exec.Stderr(err) != refusal {
		t.Errorf("err = %v, stderr %q", err, exec.Stderr(err))
	}
	if len(f.Calls) != 1 {
		t.Errorf("calls = %d, want 1: no retry", len(f.Calls))
	}
}
