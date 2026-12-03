package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
)

const (
	probePRCount         = 35
	probeTeamWebRequests = 8
	probeMergeCommits    = 106
	probeBotAuthored     = 1
	probeCommitOverflows = 2
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func argVar(args []string, key string) (string, bool) {
	for i, a := range args {
		if (a == "-f" || a == "-F") && i+1 < len(args) && strings.HasPrefix(args[i+1], key+"=") {
			return strings.TrimPrefix(args[i+1], key+"="), true
		}
	}
	return "", false
}

func conn(hasNext bool, cursor string, nodes ...any) map[string]any {
	if nodes == nil {
		nodes = []any{}
	}
	var cur any
	if cursor != "" {
		cur = cursor
	}
	return map[string]any{
		"pageInfo": map[string]any{"hasNextPage": hasNext, "endCursor": cur},
		"nodes":    nodes,
	}
}

func prNode(n int, over map[string]any) map[string]any {
	node := map[string]any{
		"id":               "PR_" + string(rune('A'+n)),
		"number":           n,
		"title":            "PR title",
		"url":              "https://github.com/acme/widgets/pull/" + string(rune('0'+n)),
		"isDraft":          false,
		"createdAt":        "2026-01-02T10:00:00Z",
		"updatedAt":        "2026-01-03T10:00:00Z",
		"headRefOid":       "head",
		"baseRefName":      "main",
		"reviewDecision":   nil,
		"mergeStateStatus": "CLEAN",
		"isInMergeQueue":   false,
		"author":           map[string]any{"__typename": "User", "login": "user-1"},
		"lastCommit":       map[string]any{"nodes": []any{}},
		"reviewRequests":   conn(false, ""),
		"reviews":          conn(false, ""),
		"comments":         conn(false, ""),
		"reviewThreads":    conn(false, ""),
		"commits":          conn(false, ""),
		"timelineItems":    conn(false, ""),
	}
	for k, v := range over {
		node[k] = v
	}
	return node
}

func searchPage(hasNext bool, cursor string, nodes ...any) []byte {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{
		"repository": map[string]any{
			"viewerDefaultMergeMethod": "SQUASH",
			"mergeCommitAllowed":       true,
			"squashMergeAllowed":       true,
			"rebaseMergeAllowed":       false,
			"mergeQueue":               map[string]any{"id": "MQ"},
			"defaultBranchRef":         map[string]any{"name": "trunk"},
		},
		"search": conn(hasNext, cursor, nodes...),
	}})
	return b
}

func nodePage(field string, c map[string]any) []byte {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"node": map[string]any{field: c}}})
	return b
}

func review(login string) map[string]any {
	return map[string]any{
		"author":      map[string]any{"__typename": "User", "login": login},
		"state":       "COMMENTED",
		"submittedAt": "2026-01-02T11:00:00Z",
		"body":        "",
		"commit":      map[string]any{"oid": "c1"},
	}
}

func tcomment(login string) map[string]any {
	return map[string]any{
		"author":    map[string]any{"__typename": "User", "login": login},
		"createdAt": "2026-01-02T15:00:00Z",
	}
}

func fetch(t *testing.T, f *exec.Fake) (github.Result, error) {
	t.Helper()
	return github.NewReader(f).Fetch(context.Background(), "acme/widgets")
}

func TestFetch_ParsesProbeFixture(t *testing.T) {
	pages, err := filepath.Glob(filepath.Join("testdata", "acme-web-open-*.json"))
	if err != nil || len(pages) != 2 {
		t.Fatalf("probe fixture pages = %v, %v", pages, err)
	}
	first, second := readFixture(t, "acme-web-open-1.json"), readFixture(t, "acme-web-open-2.json")
	f := &exec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		if _, ok := argVar(args, "q"); !ok {
			return nodePage("commits", conn(false, "")), nil
		}
		if after, _ := argVar(args, "after"); after != "" {
			return second, nil
		}
		return first, nil
	}}
	res, err := github.NewReader(f).Fetch(context.Background(), "acme/web")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings = %v", res.Warnings)
	}
	if want := 2 + probeCommitOverflows; len(f.Calls) != want {
		t.Errorf("calls = %d, want %d (2 search pages + commit overflows)", len(f.Calls), want)
	}
	if got, want := len(res.PRs), probePRCount; got != want {
		t.Fatalf("PRs = %d, want %d", got, want)
	}
	if !res.Repo.MergeQueue || res.Repo.DefaultBranch != "main" || res.Repo.DefaultMergeMethod != "squash" ||
		strings.Join(res.Repo.Allowed, ",") != "merge,squash,rebase" {
		t.Errorf("repo info = %+v", res.Repo)
	}
	var teamWeb, mergeCommits, bots int
	for _, pr := range res.PRs {
		if pr.Repo != "acme/web" || pr.Number == 0 || pr.ID == "" || pr.URL == "" {
			t.Errorf("incomplete PR: %+v", pr)
		}
		if want := "PR " + itoa(pr.Number); pr.Title != want {
			t.Errorf("PR %d title = %q, want %q", pr.Number, pr.Title, want)
		}
		for _, r := range pr.Requests {
			if r.TeamOrg == "acme" && r.TeamSlug == "web" {
				teamWeb++
			}
		}
		for _, c := range pr.Commits {
			if c.Parents == 2 {
				mergeCommits++
			}
		}
		if pr.Author.Type == "Bot" {
			bots++
		}
	}
	if teamWeb != probeTeamWebRequests {
		t.Errorf("Team web requests = %d, want %d", teamWeb, probeTeamWebRequests)
	}
	if mergeCommits != probeMergeCommits {
		t.Errorf("merge commits (Parents == 2) = %d, want %d", mergeCommits, probeMergeCommits)
	}
	if bots != probeBotAuthored {
		t.Errorf("Bot-typed PR authors = %d, want %d", bots, probeBotAuthored)
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestFetch_NullAuthorBecomesGhost(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: readFixture(t, "edge-cases.json")}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.PRs) != 1 {
		t.Fatalf("PRs = %d", len(res.PRs))
	}
	pr := res.PRs[0]
	if pr.Author != domain.Ghost {
		t.Errorf("author = %+v, want ghost", pr.Author)
	}
	if pr.Reviews[0].Author != domain.Ghost {
		t.Errorf("review author = %+v, want ghost", pr.Reviews[0].Author)
	}
	if pr.Comments[1].Author != domain.Ghost {
		t.Errorf("comment author = %+v, want ghost", pr.Comments[1].Author)
	}
	if got := pr.Threads[0].Comments[2].Author; got != domain.Ghost {
		t.Errorf("thread comment author = %+v, want ghost", got)
	}
	if got := pr.Reviews[1].Author; got != (domain.Author{Login: "bot-d", Type: "Bot"}) {
		t.Errorf("bot review author = %+v", got)
	}
	pending := pr.Reviews[2]
	if pending.State != "PENDING" || !pending.At.IsZero() || pending.CommitOID != "" {
		t.Errorf("pending review = %+v", pending)
	}
	if pr.Reviews[0].At != time.Date(2026, 1, 2, 11, 0, 0, 0, time.UTC) || pr.Reviews[0].CommitOID != "c-a" {
		t.Errorf("review 0 = %+v", pr.Reviews[0])
	}
	if pr.MergeStateStatus != "UNKNOWN" || pr.ChecksState != "" || pr.ReviewDecision != "" {
		t.Errorf("merge/check/decision = %q %q %q", pr.MergeStateStatus, pr.ChecksState, pr.ReviewDecision)
	}
	wantReq := []domain.Request{
		{TeamOrg: "acme", TeamSlug: "web"},
		{User: "user-1"},
		{User: "bot-d"},
	}
	if len(pr.Requests) != 3 || pr.Requests[0] != wantReq[0] || pr.Requests[1] != wantReq[1] || pr.Requests[2] != wantReq[2] {
		t.Errorf("requests = %+v", pr.Requests)
	}
	th := pr.Threads[0]
	if th.Resolved || !th.Outdated || len(th.Comments) != 3 || th.Comments[1].Author.Login != "user-2" {
		t.Errorf("thread = %+v", th)
	}
	if len(pr.Commits) != 2 || pr.Commits[0].Parents != 1 || pr.Commits[1].Parents != 2 || pr.Commits[1].OID != "c-m" {
		t.Errorf("commits = %+v", pr.Commits)
	}
	if len(pr.ForcePushes) != 1 || pr.ForcePushes[0] != time.Date(2026, 1, 2, 9, 45, 0, 0, time.UTC) {
		t.Errorf("force pushes = %v", pr.ForcePushes)
	}
	if pr.HeadOID != "headoid7" || pr.BaseRef != "main" || pr.ID != "PR_ghost" || pr.IsDraft || pr.InMergeQueue {
		t.Errorf("scalars = %+v", pr)
	}
	if res.Repo.MergeQueue || res.Repo.DefaultBranch != "main" || res.Repo.DefaultMergeMethod != "merge" || strings.Join(res.Repo.Allowed, ",") != "merge,rebase" {
		t.Errorf("repo info = %+v", res.Repo)
	}
}

func TestFetch_PagesOverflowingThreads(t *testing.T) {
	t1 := map[string]any{
		"id": "T1", "isResolved": false, "isOutdated": false,
		"comments": conn(true, "CC1", tcomment("a"), tcomment("b")),
	}
	t2 := map[string]any{
		"id": "T2", "isResolved": true, "isOutdated": false,
		"comments": conn(false, "", tcomment("c")),
	}
	first := searchPage(false, "", prNode(1, map[string]any{
		"reviewThreads": conn(true, "TC1", t1),
	}))
	f := &exec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		if _, ok := argVar(args, "q"); ok {
			return first, nil
		}
		cursor, _ := argVar(args, "cursor")
		switch {
		case has(args, "threads") && cursor == "TC1":
			return nodePage("reviewThreads", conn(false, "", t2)), nil
		case has(args, "threadComments") && cursor == "CC1":
			if id, _ := argVar(args, "id"); id != "T1" {
				t.Errorf("thread comments id = %q", id)
			}
			return nodePage("threadComments", conn(false, "", tcomment("d"))), nil
		}
		t.Errorf("unexpected call %v", args)
		return nil, errors.New("unexpected")
	}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings = %v", res.Warnings)
	}
	th := res.PRs[0].Threads
	if len(th) != 2 {
		t.Fatalf("threads = %d, want 2", len(th))
	}
	var logins []string
	for _, c := range th[0].Comments {
		logins = append(logins, c.Author.Login)
	}
	if strings.Join(logins, ",") != "a,b,d" {
		t.Errorf("thread 1 comments = %v, want a,b,d in order", logins)
	}
	if !th[1].Resolved || len(th[1].Comments) != 1 || th[1].Comments[0].Author.Login != "c" {
		t.Errorf("thread 2 = %+v", th[1])
	}
	if len(f.Calls) != 3 {
		t.Errorf("calls = %d, want 3", len(f.Calls))
	}
}

func has(args []string, flag string) bool {
	v, ok := argVar(args, flag)
	return ok && v == "true"
}

func TestFetch_WarnsWhenPageCapHit(t *testing.T) {
	first := searchPage(false, "", prNode(7, map[string]any{
		"reviews": conn(true, "R0", review("u0")),
	}))
	f := &exec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		if _, ok := argVar(args, "q"); ok {
			return first, nil
		}
		if !has(args, "reviews") {
			t.Errorf("unexpected follow-up %v", args)
		}
		return nodePage("reviews", conn(true, "Rn", review("un"))), nil
	}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(res.PRs[0].Reviews); got != 5 {
		t.Errorf("reviews kept = %d, want 5 (the page cap)", got)
	}
	if len(f.Calls) != 5 {
		t.Errorf("calls = %d, want 1 search + 4 follow-ups", len(f.Calls))
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "acme/widgets#7") ||
		!strings.Contains(res.Warnings[0], "reviews") {
		t.Errorf("warnings = %q", res.Warnings)
	}
}

func TestFetch_PagesSearchResults(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{
		{Out: searchPage(true, "S1", prNode(1, nil), prNode(2, nil))},
		{Out: searchPage(false, "S2", prNode(3, nil))},
	}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	var nums []int
	for _, pr := range res.PRs {
		nums = append(nums, pr.Number)
	}
	if len(nums) != 3 || nums[0] != 1 || nums[1] != 2 || nums[2] != 3 {
		t.Errorf("numbers = %v", nums)
	}
	if len(f.Calls) != 2 {
		t.Fatalf("calls = %d", len(f.Calls))
	}
	if v, _ := argVar(f.Calls[0].Args, "repoInfo"); v != "true" {
		t.Errorf("first call repoInfo = %q", v)
	}
	if _, ok := argVar(f.Calls[0].Args, "after"); ok {
		t.Errorf("first call has an after cursor")
	}
	if v, _ := argVar(f.Calls[1].Args, "after"); v != "S1" {
		t.Errorf("second call after = %q, want S1", v)
	}
	if v, _ := argVar(f.Calls[1].Args, "repoInfo"); v != "false" {
		t.Errorf("second call repoInfo = %q", v)
	}
	if v, _ := argVar(f.Calls[0].Args, "q"); v != "repo:acme/widgets is:pr is:open sort:updated-desc" {
		t.Errorf("q = %q", v)
	}
	if !res.Repo.MergeQueue || res.Repo.DefaultBranch != "trunk" || res.Repo.DefaultMergeMethod != "squash" {
		t.Errorf("repo info from first page lost: %+v", res.Repo)
	}
}

func TestFetch_MapsGhErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want error
	}{
		{"not installed (lookup)", &exec.Error{Name: "gh", Err: osexec.ErrNotFound}, github.ErrNotInstalled},
		{"not installed (shell)", exec.Failure("zsh: command not found: gh"), github.ErrNotInstalled},
		{"not authenticated", exec.Failure("To get started with GitHub CLI, please run:  gh auth login"), github.ErrNotAuthenticated},
		{"offline", exec.Failure("error connecting to api.github.com\ncheck your internet connection"), github.ErrOffline},
		{"offline dns", exec.Failure(`Post "https://api.github.com/graphql": dial tcp: lookup api.github.com: no such host`), github.ErrOffline},
		{"rate limited", exec.Failure("gh: API rate limit already exceeded for user ID 1."), github.ErrRateLimited},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &exec.Fake{Script: []exec.Result{{Err: tc.err}}}
			_, err := fetch(t, f)
			if !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
		})
	}

	t.Run("unknown error keeps stderr", func(t *testing.T) {
		f := &exec.Fake{Script: []exec.Result{{Err: exec.Failure("gh: Something odd (HTTP 500)")}}}
		_, err := fetch(t, f)
		if err == nil || !strings.Contains(err.Error(), "Something odd") {
			t.Fatalf("err = %v", err)
		}
		for _, s := range []error{github.ErrNotInstalled, github.ErrNotAuthenticated, github.ErrOffline, github.ErrRateLimited} {
			if errors.Is(err, s) {
				t.Errorf("unexpectedly matches %v", s)
			}
		}
	})

	t.Run("graphql rate limit in a 200 body", func(t *testing.T) {
		body := []byte(`{"data":null,"errors":[{"type":"RATE_LIMITED","message":"API rate limit exceeded"}]}`)
		f := &exec.Fake{Script: []exec.Result{{Out: body}}}
		_, err := fetch(t, f)
		if !errors.Is(err, github.ErrRateLimited) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestFetch_ArgsAreReadOnly(t *testing.T) {
	t1 := map[string]any{
		"id": "T1", "isResolved": false, "isOutdated": false,
		"comments": conn(true, "CC1", tcomment("a")),
	}
	first := searchPage(true, "S1", prNode(1, map[string]any{
		"reviewThreads": conn(true, "TC1", t1),
		"commits":       conn(true, "K1"),
	}))
	f := &exec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		_, isSearch := argVar(args, "q")
		switch {
		case isSearch:
			if a, _ := argVar(args, "after"); a == "S1" {
				return searchPage(false, "S2", prNode(2, nil)), nil
			}
			return first, nil
		case has(args, "threads"):
			return nodePage("reviewThreads", conn(false, "")), nil
		case has(args, "threadComments"):
			return nodePage("threadComments", conn(false, "")), nil
		case has(args, "commits"):
			return nodePage("commits", conn(false, "")), nil
		}
		return nil, errors.New("unexpected")
	}}
	if _, err := fetch(t, f); err != nil {
		t.Fatal(err)
	}
	if len(f.Calls) < 5 {
		t.Fatalf("calls = %d, want search x2 plus 3 follow-ups", len(f.Calls))
	}
	for _, c := range f.Calls {
		if c.Name != "gh" || len(c.Args) < 2 || c.Args[0] != "api" || c.Args[1] != "graphql" {
			t.Errorf("not gh api graphql: %v %v", c.Name, c.Args)
		}
		for _, a := range c.Args {
			l := strings.ToLower(a)
			if a == "-X" || strings.HasPrefix(l, "--method") || strings.Contains(l, "mutation") {
				t.Errorf("write-capable arg %q in %v", a, c.Args)
			}
		}
	}
}

func TestFetch_DedupesAcrossPagesFirstWins(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{
		{Out: searchPage(true, "S1", prNode(1, map[string]any{"title": "first"}), prNode(2, nil))},
		{Out: searchPage(false, "S2", prNode(1, map[string]any{"title": "moved"}), prNode(3, nil))},
	}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, pr := range res.PRs {
		got = append(got, strconv.Itoa(pr.Number)+":"+pr.Title)
	}
	if strings.Join(got, ",") != "1:first,2:PR title,3:PR title" {
		t.Errorf("PRs = %v, want 1 once (first page wins), 2, 3", got)
	}
}

func TestFetch_ReviewInlineCommentCount(t *testing.T) {
	for name, want := range map[string]int{"own-approved-inline.json": 2, "own-approved-body-only.json": 0} {
		f := &exec.Fake{Script: []exec.Result{{Out: readFixture(t, name)}}}
		res, err := fetch(t, f)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.PRs) != 1 || len(res.PRs[0].Reviews) != 1 {
			t.Fatalf("%s: PRs %d", name, len(res.PRs))
		}
		if got := res.PRs[0].Reviews[0].InlineComments; got != want {
			t.Errorf("%s: InlineComments = %d, want %d", name, got, want)
		}
	}
	f := &exec.Fake{Script: []exec.Result{{Out: searchPage(false, "", prNode(1, map[string]any{
		"reviews": conn(false, "", review("dev")),
	}))}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if got := res.PRs[0].Reviews[0].InlineComments; got != 0 {
		t.Errorf("review without the field: InlineComments = %d, want 0", got)
	}
}

func TestFetch_PageQueryAsksInlineCount(t *testing.T) {
	withCount := review("dev")
	withCount["comments"] = map[string]any{"totalCount": 3}
	first := searchPage(false, "", prNode(1, map[string]any{"reviews": conn(true, "RC1", review("a"))}))
	var pageQuery, searchQuery string
	f := &exec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		q, _ := argVar(args, "query")
		if _, ok := argVar(args, "q"); ok {
			searchQuery = q
			return first, nil
		}
		if has(args, "reviews") {
			pageQuery = q
			return nodePage("reviews", conn(false, "", withCount)), nil
		}
		t.Errorf("unexpected call %v", args)
		return nil, errors.New("unexpected")
	}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	for name, q := range map[string]string{"search": searchQuery, "reviews page": pageQuery} {
		i := strings.Index(q, "reviews(first: ")
		if i < 0 || !strings.Contains(q[i:], "comments(first: 1) { totalCount }") {
			t.Errorf("%s query does not ask the review's inline comment count:\n%s", name, q)
		}
	}
	if rv := res.PRs[0].Reviews; len(rv) != 2 || rv[1].InlineComments != 3 {
		t.Errorf("paginated review lost its count: %+v", rv)
	}
}

func TestFetch_ParsesChecks(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: readFixture(t, "checks.json")}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.PRs) != 1 {
		t.Fatalf("PRs %d", len(res.PRs))
	}
	want := []domain.Check{
		{Name: "build", Kind: domain.CheckRun, Conclusion: "FAILURE", RunID: 101},
		{Name: "test", Kind: domain.CheckRun, Conclusion: "FAILURE", RunID: 101},
		{Name: "e2e", Kind: domain.CheckRun, Conclusion: "TIMED_OUT", RunID: 102},
		{Name: "IaC scan", Kind: domain.CheckRun, Conclusion: "FAILURE"},
		{Name: "ci/legacy", Kind: domain.StatusContext, Conclusion: "ERROR"},
		{Name: "lint", Kind: domain.CheckRun, Conclusion: "SUCCESS", RunID: 103},
		{Name: "deploy-preview", Kind: domain.CheckRun, Conclusion: "", RunID: 104},
	}
	got := res.PRs[0].Checks
	if len(got) != len(want) {
		t.Fatalf("checks = %+v, want %d", got, len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("check %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	if res.PRs[0].ChecksState != "FAILURE" {
		t.Errorf("ChecksState %q", res.PRs[0].ChecksState)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings %v", res.Warnings)
	}
}

func rollup(hasNext bool, nodes ...any) map[string]any {
	if nodes == nil {
		nodes = []any{}
	}
	return map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{
		"state":    "FAILURE",
		"contexts": map[string]any{"pageInfo": map[string]any{"hasNextPage": hasNext}, "nodes": nodes},
	}}}}}
}

func TestFetch_ChecksOverflowWarns(t *testing.T) {
	run := map[string]any{"__typename": "CheckRun", "name": "build", "conclusion": "FAILURE", "status": "COMPLETED",
		"checkSuite": map[string]any{"workflowRun": map[string]any{"databaseId": 5}}}
	f := &exec.Fake{Script: []exec.Result{{Out: searchPage(false, "", prNode(4, map[string]any{"lastCommit": rollup(true, run)}))}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if want := "acme/widgets#4: more than 100 checks, showing the first 100"; len(res.Warnings) != 1 || res.Warnings[0] != want {
		t.Errorf("warnings %q, want %q", res.Warnings, want)
	}
	if len(res.PRs[0].Checks) != 1 || res.PRs[0].Checks[0].RunID != 5 {
		t.Errorf("checks %+v", res.PRs[0].Checks)
	}
	if len(f.Calls) != 1 {
		t.Errorf("calls %d, want no follow-up page for checks", len(f.Calls))
	}
}

func TestFetch_NullRollupHasNoChecks(t *testing.T) {
	nullRollup := map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": nil}}}}
	f := &exec.Fake{Script: []exec.Result{{Out: searchPage(false, "",
		prNode(1, map[string]any{"lastCommit": nullRollup}),
		prNode(2, nil),
		prNode(3, map[string]any{"lastCommit": rollup(false)}),
	)}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range res.PRs {
		if len(pr.Checks) != 0 {
			t.Errorf("#%d checks %+v, want none", pr.Number, pr.Checks)
		}
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings %v", res.Warnings)
	}
}

func queuedPRs(t *testing.T) map[int]domain.PR {
	t.Helper()
	f := &exec.Fake{Script: []exec.Result{{Out: readFixture(t, "queued.json")}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 0 {
		t.Errorf("warnings %v", res.Warnings)
	}
	out := map[int]domain.PR{}
	for _, pr := range res.PRs {
		out[pr.Number] = pr
	}
	if len(out) != 4 {
		t.Fatalf("PRs %d, want 4", len(out))
	}
	return out
}

func TestReader_QueueEntryParsed(t *testing.T) {
	pr := queuedPRs(t)[20]
	if !pr.InMergeQueue || pr.QueueState != "AWAITING_CHECKS" || pr.QueuePosition != 2 || pr.QueueChecks != "PENDING" {
		t.Errorf("queue = %v %q %d %q, want true AWAITING_CHECKS 2 PENDING", pr.InMergeQueue, pr.QueueState, pr.QueuePosition, pr.QueueChecks)
	}
	if pr.ChecksState != "SUCCESS" {
		t.Errorf("ChecksState %q: the head's own rollup must stay separate from the queue's", pr.ChecksState)
	}
}

func TestReader_QueueEntryAbsentWhenNotQueued(t *testing.T) {
	pr := queuedPRs(t)[21]
	if pr.InMergeQueue || pr.QueueState != "" || pr.QueuePosition != 0 || pr.QueueChecks != "" {
		t.Errorf("queue = %v %q %d %q, want all zero", pr.InMergeQueue, pr.QueueState, pr.QueuePosition, pr.QueueChecks)
	}
}

func TestReader_QueueEntryNullHeadCommit(t *testing.T) {
	prs := queuedPRs(t)
	for n, state := range map[int]string{22: "QUEUED", 23: "QUEUED"} {
		pr := prs[n]
		if pr.QueueState != state || pr.QueuePosition == 0 || pr.QueueChecks != "" {
			t.Errorf("#%d queue = %q %d %q, want state %s, a position and no checks", n, pr.QueueState, pr.QueuePosition, pr.QueueChecks, state)
		}
	}
}

func TestFetch_QueryAsksMergeQueueEntry(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: readFixture(t, "queued.json")}}}
	if _, err := fetch(t, f); err != nil {
		t.Fatal(err)
	}
	q, _ := argVar(f.Calls[0].Args, "query")
	if !strings.Contains(q, "mergeQueueEntry { position state headCommit { statusCheckRollup { state } } }") {
		t.Errorf("search query does not ask the merge queue entry:\n%s", q)
	}
}

// The open search can lag behind a close or a merge, so a PR the search still lists but whose
// state says CLOSED or MERGED leaves the result at once.
func TestFetch_DropsClosedAndMergedPRs(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: searchPage(false, "",
		prNode(1, map[string]any{"state": "OPEN"}), prNode(2, map[string]any{"state": "CLOSED"}), prNode(3, map[string]any{"state": "MERGED"}))}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.PRs) != 1 || res.PRs[0].Number != 1 || res.PRs[0].State != "OPEN" {
		t.Errorf("PRs %+v, want only the OPEN #1", res.PRs)
	}
	if q, _ := argVar(f.Calls[0].Args, "query"); !strings.Contains(q, "\n  state\n") {
		t.Errorf("query does not ask for the PR state:\n%s", q)
	}
}

func TestReader_ReadsAdditionsDeletions(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: searchPage(false, "", prNode(1, map[string]any{"additions": 120, "deletions": 45}))}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.PRs) != 1 || res.PRs[0].Additions != 120 || res.PRs[0].Deletions != 45 {
		t.Errorf("PRs %+v, want +120/-45", res.PRs)
	}
	q, _ := argVar(f.Calls[0].Args, "query")
	for _, field := range []string{"\n  additions\n", "\n  deletions\n"} {
		if !strings.Contains(q, field) {
			t.Errorf("query does not ask for %q:\n%s", strings.TrimSpace(field), q)
		}
	}
}

func TestReader_MissingAdditionsDeletionsAreZero(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: searchPage(false, "", prNode(1, nil), prNode(2, map[string]any{"additions": nil, "deletions": nil}))}}}
	res, err := fetch(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.PRs) != 2 {
		t.Fatalf("PRs %d, want 2", len(res.PRs))
	}
	for _, pr := range res.PRs {
		if pr.Additions != 0 || pr.Deletions != 0 || len(res.Warnings) != 0 {
			t.Errorf("#%d +%d/-%d warnings %v, want zeros and no warning for an absent or null count", pr.Number, pr.Additions, pr.Deletions, res.Warnings)
		}
	}
}

func TestOpenInBrowserRunsGHPRViewWebWithArgvOnly(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{}}}
	if err := github.NewReader(f).OpenInBrowser(context.Background(), "acme/web", 12); err != nil {
		t.Fatal(err)
	}
	want := []string{"pr", "view", "12", "--repo", "acme/web", "--web"}
	if len(f.Calls) != 1 || f.Calls[0].Name != "gh" || strings.Join(f.Calls[0].Args, " ") != strings.Join(want, " ") {
		t.Fatalf("calls %+v", f.Calls)
	}
}

func TestOpenInBrowserRefusesABadRepoOrNumberBeforeAnyCall(t *testing.T) {
	for _, tc := range []struct {
		repo string
		n    int
	}{
		{"acme", 1}, {"acme/", 1}, {"/web", 1}, {"acme/web/x", 1}, {"-x/web", 1}, {"acme/web extra", 1},
		{"acme/web\n", 1}, {"acme/web", 0}, {"acme/web", -3},
	} {
		f := &exec.Fake{}
		if err := github.NewReader(f).OpenInBrowser(context.Background(), tc.repo, tc.n); err == nil {
			t.Errorf("%q #%d: opened", tc.repo, tc.n)
		}
		if len(f.Calls) != 0 {
			t.Errorf("%q #%d: ran %+v", tc.repo, tc.n, f.Calls)
		}
	}
}

func TestOpenInBrowserMapsGhErrors(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Err: &exec.Error{Name: "gh", Err: osexec.ErrNotFound}}}}
	if err := github.NewReader(f).OpenInBrowser(context.Background(), "acme/web", 12); !errors.Is(err, github.ErrNotInstalled) {
		t.Fatalf("err = %v", err)
	}
}
