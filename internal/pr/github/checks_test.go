package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
)

func checksResponse(t *testing.T, head string, hasNext bool, nodes ...any) []byte {
	t.Helper()
	if nodes == nil {
		nodes = []any{}
	}
	body := map[string]any{"data": map[string]any{
		"node": map[string]any{
			"headRefOid": head,
			"commits": map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{
				"oid": head,
				"statusCheckRollup": map[string]any{"contexts": map[string]any{
					"pageInfo": map[string]any{"hasNextPage": hasNext},
					"nodes":    nodes,
				}},
			}}}},
		},
		"rateLimit": map[string]any{"cost": 1, "resetAt": "2026-11-17T11:00:00Z"},
	}}
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestChecksReadsRunsContextsAndRateLimit(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: checksResponse(t, "abc123", false,
		map[string]any{"__typename": "CheckRun", "databaseId": 9001, "name": "lint", "status": "COMPLETED", "conclusion": "FAILURE",
			"startedAt": "2026-11-17T10:00:00Z", "completedAt": "2026-11-17T10:01:12Z", "detailsUrl": "https://example.test/lint", "url": "https://example.test/lint-permalink",
			"checkSuite": map[string]any{"workflowRun": map[string]any{"databaseId": 101, "url": "https://example.test/runs/101", "workflow": map[string]any{"name": "CI"}}}},
		map[string]any{"__typename": "CheckRun", "name": "e2e", "status": "IN_PROGRESS", "conclusion": nil,
			"startedAt": "2026-11-17T10:02:00Z", "completedAt": nil, "detailsUrl": "https://example.test/e2e",
			"checkSuite": map[string]any{"workflowRun": map[string]any{"databaseId": 102, "url": "https://example.test/runs/102", "workflow": map[string]any{"name": "E2E"}}}},
		map[string]any{"__typename": "CheckRun", "name": "Wiz IaC", "status": "COMPLETED", "conclusion": "SUCCESS",
			"startedAt": "2026-11-17T10:00:00Z", "completedAt": "2026-11-17T10:00:05Z", "checkSuite": map[string]any{"workflowRun": nil}},
		map[string]any{"__typename": "StatusContext", "context": "ci/legacy", "state": "PENDING", "targetUrl": "https://example.test/legacy", "createdAt": "2026-11-17T09:59:00Z"},
	)}}}
	rd := github.NewReader(f)
	set, err := rd.Checks(context.Background(), "o/r", "PR_kw1")
	if err != nil {
		t.Fatal(err)
	}
	c := onlyCall(t, f)
	if c.Name != "gh" || len(c.Args) < 2 || c.Args[0] != "api" || c.Args[1] != "graphql" {
		t.Fatalf("call %s %q, want gh api graphql", c.Name, c.Args)
	}
	if id, _ := argVar(c.Args, "id"); id != "PR_kw1" {
		t.Errorf("id %q, want PR_kw1", id)
	}
	q, _ := argVar(c.Args, "query")
	if strings.Contains(q, "PR_kw1") {
		t.Errorf("the node id is in the query text")
	}
	for _, want := range []string{"node(id: $id)", "contexts(first: 100)", "status", "startedAt", "completedAt", "detailsUrl", "url", "workflowRun", "workflow { name }", "databaseId", "targetUrl", "createdAt", "hasNextPage", "rateLimit { cost resetAt }"} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %q", want)
		}
	}
	if set.Head != "abc123" || len(set.Warnings) != 0 {
		t.Errorf("head %q warnings %v", set.Head, set.Warnings)
	}
	if want := time.Date(2026, 11, 17, 11, 0, 0, 0, time.UTC); !set.ResetAt.Equal(want) {
		t.Errorf("resetAt %v, want %v", set.ResetAt, want)
	}
	if got := rd.Spent(time.Hour); got != 1 {
		t.Errorf("spent %d points, want the 1 point the read cost", got)
	}
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	want := []domain.CheckDetail{
		{Check: domain.Check{Name: "lint", Kind: domain.CheckRun, Conclusion: "FAILURE", RunID: 101}, JobID: 9001, Status: "COMPLETED",
			StartedAt: at("2026-11-17T10:00:00Z"), CompletedAt: at("2026-11-17T10:01:12Z"), URL: "https://example.test/lint",
			RunURL: "https://example.test/runs/101", Workflow: "CI"},
		{Check: domain.Check{Name: "e2e", Kind: domain.CheckRun, RunID: 102}, Status: "IN_PROGRESS",
			StartedAt: at("2026-11-17T10:02:00Z"), URL: "https://example.test/e2e", RunURL: "https://example.test/runs/102", Workflow: "E2E"},
		{Check: domain.Check{Name: "Wiz IaC", Kind: domain.CheckRun, Conclusion: "SUCCESS"}, Status: "COMPLETED",
			StartedAt: at("2026-11-17T10:00:00Z"), CompletedAt: at("2026-11-17T10:00:05Z")},
		{Check: domain.Check{Name: "ci/legacy", Kind: domain.StatusContext, Conclusion: "PENDING"},
			CreatedAt: at("2026-11-17T09:59:00Z"), URL: "https://example.test/legacy"},
	}
	if len(set.Checks) != len(want) {
		t.Fatalf("checks %+v", set.Checks)
	}
	for i := range want {
		if set.Checks[i] != want[i] {
			t.Errorf("check %d = %+v, want %+v", i, set.Checks[i], want[i])
		}
	}
}

func TestChecksCapsAt100WithWarning(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: checksResponse(t, "abc", true,
		map[string]any{"__typename": "CheckRun", "name": "a", "status": "COMPLETED", "conclusion": "SUCCESS"})}}}
	set, err := github.NewReader(f).Checks(context.Background(), "o/r", "PR_x")
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Warnings) != 1 || set.Warnings[0] != "showing the first 100 checks" {
		t.Errorf("warnings %q, want the truncation warning", set.Warnings)
	}
	f = &exec.Fake{Script: []exec.Result{{Out: checksResponse(t, "abc", false)}}}
	set, err = github.NewReader(f).Checks(context.Background(), "o/r", "PR_x")
	if err != nil || len(set.Warnings) != 0 {
		t.Errorf("no next page: warnings %q err %v, want none", set.Warnings, err)
	}
}

func TestChecksToleratesNullNodesAndMissingRollups(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: checksResponse(t, "abc", false, nil,
		map[string]any{"__typename": "CheckRun", "name": "a", "status": "COMPLETED", "conclusion": "SUCCESS", "checkSuite": nil}, nil)}}}
	set, err := github.NewReader(f).Checks(context.Background(), "o/r", "PR_x")
	if err != nil {
		t.Fatal(err)
	}
	if len(set.Checks) != 1 || set.Checks[0].Name != "a" || set.Checks[0].RunID != 0 {
		t.Errorf("checks %+v, want only a, without a run id", set.Checks)
	}
	for name, body := range map[string]string{
		"no rollup":  `{"data":{"node":{"headRefOid":"abc","commits":{"nodes":[{"commit":{"oid":"abc","statusCheckRollup":null}}]}}}}`,
		"no commits": `{"data":{"node":{"headRefOid":"abc","commits":{"nodes":[null]}}}}`,
		"empty":      `{"data":{"node":{"headRefOid":"abc","commits":{"nodes":[]}}}}`,
	} {
		f := &exec.Fake{Script: []exec.Result{{Out: []byte(body)}}}
		set, err := github.NewReader(f).Checks(context.Background(), "o/r", "PR_x")
		if err != nil || set.Head != "abc" || len(set.Checks) != 0 {
			t.Errorf("%s: set %+v err %v, want head abc and no checks", name, set, err)
		}
	}
	f = &exec.Fake{Script: []exec.Result{{Out: []byte(`{"data":{"node":null}}`)}}}
	if _, err := github.NewReader(f).Checks(context.Background(), "o/r", "PR_x"); err == nil {
		t.Error("null node: want an error")
	}
}

func TestChecksJobURLFallsBackToTheCheckRunURL(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Out: checksResponse(t, "abc", false,
		map[string]any{"__typename": "CheckRun", "name": "app", "status": "COMPLETED", "conclusion": "SUCCESS",
			"url": "https://example.test/app-permalink", "checkSuite": map[string]any{"workflowRun": nil}})}}}
	set, err := github.NewReader(f).Checks(context.Background(), "o/r", "PR_x")
	if err != nil || len(set.Checks) != 1 {
		t.Fatalf("set %+v err %v", set, err)
	}
	if c := set.Checks[0]; c.URL != "https://example.test/app-permalink" || c.RunURL != "" || c.Workflow != "" {
		t.Errorf("check %+v, want the permalink as URL and no run", c)
	}
}

func TestChecksValidatesTheRepoAndTheNodeIDBeforeAnyCall(t *testing.T) {
	for _, tc := range []struct{ repo, id string }{
		{"o/r", ""}, {"o/r", "has space"}, {"o/r", "PR_x\n"}, {"o/r", "PR_x\x1b[31m"}, {"o/r", "x\"}) { viewer { login } }"},
		{"o/r", strings.Repeat("A", 300)}, {"o/r", "PR_$x"},
		{"o", "PR_x"}, {"o/", "PR_x"}, {"-o/r", "PR_x"}, {"o/r/x", "PR_x"}, {"o/r ", "PR_x"}, {"./..", "PR_x"}, {"", "PR_x"},
	} {
		f := &exec.Fake{}
		if _, err := github.NewReader(f).Checks(context.Background(), tc.repo, tc.id); err == nil || len(f.Calls) != 0 {
			t.Errorf("%q %q: err %v calls %d, want an error and no call", tc.repo, tc.id, err, len(f.Calls))
		}
	}
	for _, id := range []string{"PR_kwDOABCD1234", "MDExOlB1bGxSZXF1ZXN0MQ==", "PR_a-b_c"} {
		f := &exec.Fake{Script: []exec.Result{{Out: checksResponse(t, "abc", false)}}}
		if _, err := github.NewReader(f).Checks(context.Background(), "o/r", id); err != nil {
			t.Errorf("id %q refused: %v", id, err)
		}
	}
}

func TestChecksErrorsKeepStderrMapAndNeverCarryArgv(t *testing.T) {
	boom := func(stderr string) error {
		return &exec.Error{Name: "gh", Args: []string{"api", "graphql", "-f", "query=SECRETQUERY", "-f", "id=PR_x"}, Stderr: stderr, Err: errors.New("exit status 1")}
	}
	cases := []struct {
		name   string
		err    error
		is     error
		stderr string
	}{
		{"rate limited", boom("API rate limit exceeded"), github.ErrRateLimited, "API rate limit exceeded"},
		{"offline", boom("error connecting to api.github.com"), github.ErrOffline, ""},
		{"unauthenticated", boom("To get started with GitHub CLI, please run:  gh auth login"), github.ErrNotAuthenticated, ""},
		{"plain", boom("HTTP 502: bad gateway"), nil, "HTTP 502: bad gateway"},
	}
	for _, c := range cases {
		f := &exec.Fake{Script: []exec.Result{{Err: c.err}}}
		_, err := github.NewReader(f).Checks(context.Background(), "o/r", "PR_x")
		if err == nil {
			t.Fatalf("%s: no error", c.name)
		}
		if c.is != nil && !errors.Is(err, c.is) {
			t.Errorf("%s: %v is not %v", c.name, err, c.is)
		}
		if strings.Contains(err.Error(), "SECRETQUERY") || strings.Contains(err.Error(), "id=PR_x") || strings.Contains(err.Error(), "graphql -f") {
			t.Errorf("%s: the error carries argv: %v", c.name, err)
		}
		if c.stderr != "" && !strings.Contains(err.Error(), c.stderr) {
			t.Errorf("%s: %v lost gh's stderr %q", c.name, err, c.stderr)
		}
	}
}

func TestOpenURLRunsTheOpenerWithTheURLAsTheOnlyArgument(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{}}}
	if err := github.OpenURL(context.Background(), f, "https://github.com/acme/web/actions/runs/7/job/9"); err != nil {
		t.Fatal(err)
	}
	c := onlyCall(t, f)
	if c.Name != "open" && c.Name != "xdg-open" {
		t.Errorf("opener %q", c.Name)
	}
	if len(c.Args) != 1 || c.Args[0] != "https://github.com/acme/web/actions/runs/7/job/9" {
		t.Errorf("args %q, want the URL alone", c.Args)
	}
}

func TestOpenURLRefusesWhatIsNotAnHTTPSURLBeforeAnyCall(t *testing.T) {
	for _, u := range []string{
		"", "file:///etc/passwd", "javascript:alert(1)", "http://github.com/x", "ftp://github.com/x", "data:text/html,x",
		"https:github.com/x", "https://", "https:///x", "//github.com/x", "-https://github.com/x", "--help", "-a https://x.test",
		"https://github.com/x\n", "https://github.com/x\x1b[0m", "https://github.com/ x", "https://github.com/x\x00", "https://github.com/\x7f",
		"https://git hub.com/x", "https://github.com\\@evil/x", "https://" + strings.Repeat("a", 5000) + ".test/", " https://github.com/x", "HTTPS://github.com/x\t",
		"https://%zz.test/x",
	} {
		f := &exec.Fake{}
		if err := github.OpenURL(context.Background(), f, u); !errors.Is(err, github.ErrNotHTTPS) || len(f.Calls) != 0 {
			t.Errorf("%q: err %v calls %d, want ErrNotHTTPS and no call", u, err, len(f.Calls))
		}
		if github.OpenableURL(u) {
			t.Errorf("%q is openable", u)
		}
	}
	if !github.OpenableURL("https://github.com/acme/web/actions/runs/7?pr=1#x") {
		t.Error("a plain https URL is not openable")
	}
}

func TestOpenURLFailureCarriesNoArgv(t *testing.T) {
	f := &exec.Fake{Script: []exec.Result{{Err: &exec.Error{Name: "open", Args: []string{"https://github.com/x"}, Stderr: "no browser", Err: errors.New("exit status 1")}}}}
	err := github.OpenURL(context.Background(), f, "https://github.com/x")
	if err == nil || strings.Contains(err.Error(), "https://github.com/x") || !strings.Contains(err.Error(), "no browser") {
		t.Errorf("err %v, want gh's stderr without the argv", err)
	}
}
