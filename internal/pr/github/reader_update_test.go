package github_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/github"
)

func withCost(page []byte, cost int) []byte {
	var m map[string]any
	_ = json.Unmarshal(page, &m)
	m["data"].(map[string]any)["rateLimit"] = map[string]any{"cost": cost}
	b, _ := json.Marshal(m)
	return b
}

func listPage(hasNext bool, cursor string, nodes ...any) []byte {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"search": conn(hasNext, cursor, nodes...)}})
	return b
}

func nodesPage(nodes ...any) []byte {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"nodes": nodes}})
	return b
}

type call struct{ kind, query string }

// route answers the search, list and nodes queries and counts them by kind.
type route struct {
	search, list []byte
	nodes        func(ids []string) []byte
	page         func(args []string) []byte
	calls        []call
	ids          [][]string
}

func idsOf(args []string) []string {
	var out []string
	for i, a := range args {
		if a == "-f" && i+1 < len(args) && strings.HasPrefix(args[i+1], "ids[]=") {
			out = append(out, strings.TrimPrefix(args[i+1], "ids[]="))
		}
	}
	return out
}

func (r *route) fake(t *testing.T) *exec.Fake {
	return &exec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		q, _ := argVar(args, "query")
		switch {
		case strings.Contains(q, "nodes(ids: $ids)"):
			r.calls = append(r.calls, call{"nodes", q})
			r.ids = append(r.ids, idsOf(args))
			return r.nodes(idsOf(args)), nil
		case strings.Contains(q, "repository(owner"):
			r.calls = append(r.calls, call{"search", q})
			return r.search, nil
		case strings.Contains(q, "search(query"):
			r.calls = append(r.calls, call{"list", q})
			return r.list, nil
		case r.page != nil:
			r.calls = append(r.calls, call{"page", q})
			return r.page(args), nil
		}
		t.Errorf("unexpected call %v", args)
		return nil, errors.New("unexpected")
	}}
}

func (r *route) kinds() []string {
	var out []string
	for _, c := range r.calls {
		out = append(out, c.kind)
	}
	return out
}

func numbers(res github.Result) []int {
	var out []int
	for _, pr := range res.PRs {
		out = append(out, pr.Number)
	}
	return out
}

func TestUpdate_FetchesInFullUntilOneFetch(t *testing.T) {
	r := &route{search: searchPage(false, "", prNode(1, nil))}
	rd := github.NewReader(r.fake(t))
	res, err := rd.Update(context.Background(), "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if got := r.kinds(); len(got) != 1 || got[0] != "search" || len(res.PRs) != 1 {
		t.Errorf("calls %v, PRs %v, want one full search", got, numbers(res))
	}
}

func TestUpdate_ReadsOnlyChangedAndNewPRs(t *testing.T) {
	ctx := context.Background()
	same := prNode(1, map[string]any{"title": "kept from the cache"})
	moved := prNode(2, nil)
	r := &route{search: searchPage(false, "", same, prNode(2, nil), prNode(3, nil))}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	moved = prNode(2, map[string]any{"headRefOid": "new-head", "title": "re-read"})
	added := prNode(4, nil)
	r.list = listPage(false, "", prNode(1, map[string]any{"title": "list title is ignored"}), moved, added)
	r.nodes = func(ids []string) []byte {
		var out []any
		for _, id := range ids {
			switch id {
			case moved["id"]:
				out = append(out, moved)
			case added["id"]:
				out = append(out, added)
			}
		}
		return nodesPage(out...)
	}
	r.calls = nil
	res, err := rd.Update(ctx, "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.kinds(), ","); got != "list,nodes" {
		t.Fatalf("calls %s, want list,nodes", got)
	}
	if ids := r.ids[0]; len(ids) != 2 || ids[0] != moved["id"] || ids[1] != added["id"] {
		t.Errorf("nodes asked %v, want only the moved #2 and the new #4", ids)
	}
	if got := numbers(res); len(got) != 3 || got[0] != 1 || got[1] != 2 || got[2] != 4 {
		t.Errorf("PRs %v, want 1 2 4 in list order, #3 gone", got)
	}
	if res.PRs[0].Title != "kept from the cache" || res.PRs[1].Title != "re-read" || res.PRs[1].HeadOID != "new-head" {
		t.Errorf("PRs %+v, want #1 from the cache and #2 re-read", res.PRs[:2])
	}
	if res.Repo.DefaultBranch != "trunk" {
		t.Errorf("repo info %+v, want the cached repo info", res.Repo)
	}
}

func TestUpdate_NothingChangedIsOneListCall(t *testing.T) {
	ctx := context.Background()
	r := &route{search: searchPage(false, "", prNode(1, nil), prNode(2, nil))}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	r.list = listPage(false, "", prNode(1, nil), prNode(2, nil))
	r.calls = nil
	res, err := rd.Update(ctx, "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.kinds(), ","); got != "list" || len(res.PRs) != 2 || len(res.Warnings) != 0 {
		t.Errorf("calls %s, PRs %v, warnings %v, want one list call and both PRs", got, numbers(res), res.Warnings)
	}
}

func TestUpdate_SignatureCoversChecksAutoMergeAndQueue(t *testing.T) {
	rollup := func(state string) map[string]any {
		return map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{"state": state}}}}}
	}
	for name, over := range map[string]map[string]any{
		"checks":      {"lastCommit": rollup("SUCCESS")},
		"auto-merge":  {"autoMergeRequest": map[string]any{"enabledAt": "2026-01-03T11:00:00Z"}},
		"queue":       {"isInMergeQueue": true, "mergeQueueEntry": map[string]any{"position": 1, "state": "QUEUED"}},
		"merge state": {"mergeStateStatus": "BLOCKED"},
		"draft":       {"isDraft": true},
		"decision":    {"reviewDecision": "APPROVED"},
		"updated":     {"updatedAt": "2026-01-04T10:00:00Z"},
	} {
		ctx := context.Background()
		r := &route{search: searchPage(false, "", prNode(1, map[string]any{"lastCommit": rollup("PENDING")}))}
		rd := github.NewReader(r.fake(t))
		if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
			t.Fatal(err)
		}
		changed := prNode(1, map[string]any{"lastCommit": rollup("PENDING")})
		for k, v := range over {
			changed[k] = v
		}
		r.list = listPage(false, "", changed)
		r.nodes = func([]string) []byte { return nodesPage(changed) }
		r.calls = nil
		if _, err := rd.Update(ctx, "acme/widgets"); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(r.kinds(), ","); got != "list,nodes" {
			t.Errorf("%s: calls %s, want the changed PR read again", name, got)
		}
	}
}

func TestUpdate_DropsAPRWhoseNodeSaysClosed(t *testing.T) {
	ctx := context.Background()
	r := &route{search: searchPage(false, "", prNode(1, nil), prNode(2, nil))}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	closed := prNode(2, map[string]any{"state": "CLOSED", "updatedAt": "2026-01-05T10:00:00Z"})
	r.list = listPage(false, "", prNode(1, nil), closed)
	r.nodes = func([]string) []byte { return nodesPage(closed) }
	res, err := rd.Update(ctx, "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if got := numbers(res); len(got) != 1 || got[0] != 1 {
		t.Errorf("PRs %v, want the closed #2 dropped", got)
	}
}

func TestUpdate_RereadsAPRCachedWithAWarning(t *testing.T) {
	ctx := context.Background()
	many := make([]any, 0, 101)
	for i := 0; i < 100; i++ {
		many = append(many, map[string]any{"__typename": "CheckRun", "name": "c", "conclusion": "SUCCESS"})
	}
	overflow := map[string]any{"nodes": []any{map[string]any{"commit": map[string]any{"statusCheckRollup": map[string]any{
		"state": "SUCCESS", "contexts": map[string]any{"pageInfo": map[string]any{"hasNextPage": true}, "nodes": many},
	}}}}}
	pr := prNode(1, map[string]any{"lastCommit": overflow})
	r := &route{search: searchPage(false, "", pr)}
	rd := github.NewReader(r.fake(t))
	if res, err := rd.Fetch(ctx, "acme/widgets"); err != nil || len(res.Warnings) != 1 {
		t.Fatalf("fetch: %v, warnings %v, want the checks overflow warning", err, res.Warnings)
	}
	r.list = listPage(false, "", pr)
	r.nodes = func([]string) []byte { return nodesPage(pr) }
	r.calls = nil
	var res github.Result
	for tick := 1; tick <= 5; tick++ {
		var err error
		if res, err = rd.Update(ctx, "acme/widgets"); err != nil {
			t.Fatal(err)
		}
	}
	if got := strings.Join(r.kinds(), ","); got != "list,list,list,list,list,nodes" || len(res.Warnings) != 1 {
		t.Errorf("calls %s, warnings %v, want the warned PR read again on the fifth tick and its warning kept", got, res.Warnings)
	}
}

func TestUpdate_ListErrorFailsTheRepo(t *testing.T) {
	ctx := context.Background()
	calls := 0
	f := &exec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		calls++
		if calls == 1 {
			return searchPage(false, "", prNode(1, nil)), nil
		}
		return nil, exec.Failure("dial tcp: lookup api.github.com: no such host")
	}}
	rd := github.NewReader(f)
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	if _, err := rd.Update(ctx, "acme/widgets"); !errors.Is(err, github.ErrOffline) {
		t.Errorf("err %v, want ErrOffline", err)
	}
}

func commitNode(oid string) map[string]any {
	return map[string]any{"commit": map[string]any{"oid": oid, "committedDate": "2026-01-02T12:00:00Z", "parents": map[string]any{"totalCount": 1}}}
}

func TestFetch_ReusesCommitsWhileTheHeadIsUnchanged(t *testing.T) {
	ctx := context.Background()
	head := "h1"
	pages := 0
	r := &route{page: func(args []string) []byte {
		pages++
		return nodePage("commits", conn(false, "", commitNode("c2")))
	}}
	setSearch := func() {
		r.search = searchPage(false, "", prNode(1, map[string]any{"headRefOid": head, "commits": conn(true, "CUR", commitNode("c1"))}))
	}
	setSearch()
	rd := github.NewReader(r.fake(t))
	for i, want := range []int{1, 1} {
		res, err := rd.Fetch(ctx, "acme/widgets")
		if err != nil {
			t.Fatal(err)
		}
		if pages != want || len(res.PRs[0].Commits) != 2 {
			t.Errorf("fetch %d: %d commits pages, %d commits, want %d pages and 2 commits", i+1, pages, len(res.PRs[0].Commits), want)
		}
	}
	head = "h2"
	setSearch()
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	if pages != 2 {
		t.Errorf("%d commits pages after the head moved, want the commits paged again", pages)
	}
}

func TestSpent_SumsQueryCosts(t *testing.T) {
	ctx := context.Background()
	r := &route{search: withCost(searchPage(false, "", prNode(1, nil)), 27)}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	r.list = withCost(listPage(false, "", prNode(1, nil)), 1)
	if _, err := rd.Update(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	if got := rd.Spent(time.Hour); got != 28 {
		t.Errorf("spent %d, want 28", got)
	}
}

func TestQueries_SizesAndFields(t *testing.T) {
	ctx := context.Background()
	r := &route{search: searchPage(false, "", prNode(1, map[string]any{"autoMergeRequest": map[string]any{"enabledAt": "2026-01-03T11:00:00Z"}}))}
	rd := github.NewReader(r.fake(t))
	res, err := rd.Fetch(ctx, "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if !res.PRs[0].AutoMerge {
		t.Error("AutoMerge not read from autoMergeRequest")
	}
	r.list = listPage(false, "", prNode(1, nil))
	r.nodes = func([]string) []byte { return nodesPage(prNode(1, nil)) }
	if _, err := rd.Update(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	for _, c := range r.calls {
		if strings.Contains(c.query, "mutation") || !strings.Contains(c.query, "rateLimit { cost }") {
			t.Errorf("%s query is a mutation or does not report its cost:\n%s", c.kind, c.query)
		}
		if c.kind == "list" {
			continue
		}
		for _, want := range []string{"reviews(first: 50)", "reviewThreads(first: 50)", "autoMergeRequest { enabledAt }", "fragment PRFields on PullRequest"} {
			if !strings.Contains(c.query, want) {
				t.Errorf("%s query lacks %q", c.kind, want)
			}
		}
		if strings.Contains(c.query, "conclusion status") {
			t.Errorf("%s query still asks CheckRun.status", c.kind)
		}
	}
}

// withErrors adds GraphQL errors, each a message and an optional path, to a response.
func withErrors(page []byte, errs ...[]any) []byte {
	var m map[string]any
	_ = json.Unmarshal(page, &m)
	var list []any
	for _, e := range errs {
		item := map[string]any{"message": e[0]}
		if len(e) > 1 {
			item["path"] = e[1:]
		}
		list = append(list, item)
	}
	m["errors"] = list
	b, _ := json.Marshal(m)
	return b
}

func nodesWith(nodes ...any) []byte {
	b, _ := json.Marshal(map[string]any{"data": map[string]any{"nodes": nodes}})
	return b
}

func titles(res github.Result) map[int]string {
	out := map[int]string{}
	for _, pr := range res.PRs {
		out[pr.Number] = pr.Title
	}
	return out
}

func TestUpdate_NullNodeKeepsTheRowAndRetriesNextTick(t *testing.T) {
	ctx := context.Background()
	r := &route{search: searchPage(false, "", prNode(1, nil), prNode(2, map[string]any{"title": "old"}))}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	r.list = listPage(false, "", prNode(1, nil), prNode(2, map[string]any{"headRefOid": "new-head"}))
	r.nodes = func([]string) []byte {
		return withErrors(nodesWith(nil), []any{"Something went wrong", "nodes", 0})
	}
	for tick := 1; tick <= 2; tick++ {
		r.calls, r.ids = nil, nil
		res, err := rd.Update(ctx, "acme/widgets")
		if err != nil {
			t.Fatal(err)
		}
		if got := titles(res); len(got) != 2 || got[2] != "old" {
			t.Errorf("tick %d: PRs %v, want #2 kept with its previous read", tick, got)
		}
		if len(res.Unread) != 1 || res.Unread[0] != 2 {
			t.Errorf("tick %d: unread %v, want #2", tick, res.Unread)
		}
		if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "acme/widgets#2: not re-read") || !strings.Contains(res.Warnings[0], "Something went wrong") {
			t.Errorf("tick %d: warnings %v, want one naming #2 and the error", tick, res.Warnings)
		}
		if len(r.ids) != 1 || len(r.ids[0]) != 1 || r.ids[0][0] != "PR_C" {
			t.Errorf("tick %d: nodes asked %v, want #2 alone once", tick, r.ids)
		}
	}
}

func TestUpdate_NullNodeAmongSeveral(t *testing.T) {
	ctx := context.Background()
	r := &route{search: searchPage(false, "", prNode(1, nil), prNode(2, map[string]any{"title": "old"}), prNode(3, nil))}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	moved := func(n int) map[string]any {
		return prNode(n, map[string]any{"headRefOid": "new-head", "title": "re-read"})
	}
	r.list = listPage(false, "", moved(1), moved(2), moved(3))
	r.nodes = func([]string) []byte {
		return withErrors(nodesWith(moved(1), nil, moved(3)), []any{"Could not resolve", "nodes", 1})
	}
	res, err := rd.Update(ctx, "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(res); got[1] != "re-read" || got[2] != "old" || got[3] != "re-read" {
		t.Errorf("PRs %v, want #1 and #3 re-read and #2 kept", got)
	}
	if len(res.Unread) != 1 || res.Unread[0] != 2 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "#2: not re-read") {
		t.Errorf("unread %v, warnings %v, want only #2 named", res.Unread, res.Warnings)
	}
	r.nodes = func([]string) []byte { return nodesWith(moved(2)) }
	r.ids = nil
	res, err = rd.Update(ctx, "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.ids) != 1 || len(r.ids[0]) != 1 || r.ids[0][0] != "PR_C" {
		t.Errorf("nodes asked %v, want only #2 again: #1 and #3 carry no warning", r.ids)
	}
	if got := titles(res); got[2] != "re-read" || len(res.Unread) != 0 || len(res.Warnings) != 0 {
		t.Errorf("PRs %v, unread %v, warnings %v, want #2 re-read and a clean result", got, res.Unread, res.Warnings)
	}
}

func TestFetch_AttributesErrorsByPath(t *testing.T) {
	r := &route{search: withErrors(searchPage(false, "", prNode(1, nil), prNode(2, nil), prNode(3, nil)),
		[]any{"reviews timed out", "search", "nodes", 1, "reviews"})}
	rd := github.NewReader(r.fake(t))
	res, err := rd.Fetch(context.Background(), "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "acme/widgets#2") || !strings.Contains(res.Warnings[0], "reviews timed out") {
		t.Errorf("warnings %v, want one, naming #2", res.Warnings)
	}
	r.list = listPage(false, "", prNode(1, nil), prNode(2, nil), prNode(3, nil))
	r.nodes = func([]string) []byte { return nodesWith(prNode(2, nil)) }
	for tick := 1; tick <= 5; tick++ {
		if _, err := rd.Update(context.Background(), "acme/widgets"); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.ids) != 1 || len(r.ids[0]) != 1 || r.ids[0][0] != "PR_C" {
		t.Errorf("nodes asked %v over 5 ticks, want #2 alone once", r.ids)
	}
}

// A lasting error on one PR of a page of 25 costs one re-read of that PR every 5 ticks.
func TestUpdate_LastingErrorOnOnePRBacksOff(t *testing.T) {
	ctx := context.Background()
	var page []any
	for n := 1; n <= 25; n++ {
		page = append(page, prNode(n, nil))
	}
	r := &route{search: withErrors(searchPage(false, "", page...), []any{"commits timed out", "search", "nodes", 3, "commits"})}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	r.list = listPage(false, "", page...)
	r.nodes = func([]string) []byte {
		return withErrors(nodesWith(prNode(4, nil)), []any{"commits timed out", "nodes", 0, "commits"})
	}
	for tick := 1; tick <= 10; tick++ {
		res, err := rd.Update(ctx, "acme/widgets")
		if err != nil {
			t.Fatal(err)
		}
		if len(res.PRs) != 25 || len(res.Warnings) != 1 {
			t.Fatalf("tick %d: %d PRs, warnings %v, want 25 and the one warning kept", tick, len(res.PRs), res.Warnings)
		}
	}
	if len(r.ids) != 2 || len(r.ids[0]) != 1 || len(r.ids[1]) != 1 || r.ids[0][0] != prNode(4, nil)["id"] {
		t.Errorf("nodes asked %v over 10 ticks, want #4 alone twice", r.ids)
	}
}

func TestUpdate_UnattributedWarningBacksOff(t *testing.T) {
	ctx := context.Background()
	nodes := []any{prNode(1, nil), prNode(2, nil), prNode(3, nil)}
	r := &route{search: withErrors(searchPage(false, "", nodes...), []any{"something odd"})}
	rd := github.NewReader(r.fake(t))
	if res, err := rd.Fetch(ctx, "acme/widgets"); err != nil || len(res.Warnings) != 1 {
		t.Fatalf("fetch: %v, warnings %v, want the page warning once", err, res.Warnings)
	}
	r.list = listPage(false, "", nodes...)
	r.nodes = func([]string) []byte { return nodesWith(nodes...) }
	var asked []int
	for tick := 1; tick <= 7; tick++ {
		n := len(r.ids)
		res, err := rd.Update(ctx, "acme/widgets")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.ids) > n {
			asked = append(asked, tick)
			if len(r.ids[n]) != 3 {
				t.Errorf("tick %d: nodes asked %v, want the page's three PRs", tick, r.ids[n])
			}
		}
		if wantWarn := tick < 5; (len(res.Warnings) > 0) != wantWarn {
			t.Errorf("tick %d: warnings %v", tick, res.Warnings)
		}
	}
	if len(asked) != 1 || asked[0] != 5 {
		t.Errorf("re-read at ticks %v, want only the fifth: the warning cleared then", asked)
	}
}

// A PR whose read keeps coming back null is Unread for two updates, then Unreadable, and from
// then on asked once every 5 updates until a read lands.
func TestUpdate_PersistentNullNodeBecomesUnreadableAndBacksOff(t *testing.T) {
	ctx := context.Background()
	r := &route{search: searchPage(false, "", prNode(1, nil), prNode(2, nil))}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	r.list = listPage(false, "", prNode(1, nil), prNode(2, map[string]any{"headRefOid": "new-head"}))
	r.nodes = func([]string) []byte { return withErrors(nodesWith(nil), []any{"timeout", "nodes", 0}) }
	var asked []int
	for tick := 1; tick <= 8; tick++ {
		n := len(r.ids)
		res, err := rd.Update(ctx, "acme/widgets")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.ids) > n {
			asked = append(asked, tick)
		}
		wantUnread := tick <= 2
		if (len(res.Unread) == 1) != wantUnread || (len(res.Unreadable) == 1) == wantUnread || len(res.PRs) != 2 {
			t.Errorf("tick %d: unread %v, unreadable %v, %d PRs", tick, res.Unread, res.Unreadable, len(res.PRs))
		}
	}
	if got := fmtInts(asked); got != "1,2,3,8" {
		t.Errorf("read at ticks %s, want 1,2,3,8", got)
	}
	r.nodes = func([]string) []byte { return nodesWith(prNode(2, map[string]any{"headRefOid": "new-head"})) }
	for tick := 9; tick <= 13; tick++ {
		res, err := rd.Update(ctx, "acme/widgets")
		if err != nil {
			t.Fatal(err)
		}
		if tick == 13 && (len(res.Unread) != 0 || len(res.Unreadable) != 0 || len(res.Warnings) != 0) {
			t.Errorf("after the read landed: unread %v, unreadable %v, warnings %v", res.Unread, res.Unreadable, res.Warnings)
		}
	}
}

func fmtInts(ns []int) string {
	parts := make([]string, 0, len(ns))
	for _, n := range ns {
		parts = append(parts, strconv.Itoa(n))
	}
	return strings.Join(parts, ",")
}

func TestFetchPRsReadsByNodeID(t *testing.T) {
	ctx := context.Background()
	r := &route{search: searchPage(false, "", prNode(1, nil), prNode(2, nil))}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	merged := prNode(2, map[string]any{"state": "MERGED"})
	r.nodes = func([]string) []byte { return nodesPage(merged) }
	r.calls, r.ids = nil, nil
	prs, warns, err := rd.FetchPRs(ctx, []github.Ref{{Repo: "acme/widgets", ID: merged["id"].(string)}, {Repo: "acme/widgets"}})
	if err != nil || len(warns) != 0 {
		t.Fatal(err, warns)
	}
	if len(prs) != 1 || prs[0].State != "MERGED" || prs[0].Repo != "acme/widgets" {
		t.Fatalf("PRs %+v, want the merged #2", prs)
	}
	if got := strings.Join(r.kinds(), ","); got != "nodes" || len(r.ids) != 1 || len(r.ids[0]) != 1 || r.ids[0][0] != merged["id"] {
		t.Errorf("calls %s ids %v, want one nodes read of the one id: the empty id is not asked", got, r.ids)
	}
	r.list = listPage(false, "", prNode(1, nil), prNode(2, nil))
	r.nodes = func([]string) []byte { return nodesPage(merged) }
	r.calls = nil
	res, err := rd.Update(ctx, "acme/widgets")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.kinds(), ","); got != "list,nodes" || len(res.PRs) != 1 {
		t.Errorf("calls %s, PRs %v, want #2 read again (not cached) and dropped", got, numbers(res))
	}
}

func TestFetchPRsNullNodeWarns(t *testing.T) {
	ctx := context.Background()
	r := &route{search: searchPage(false, "", prNode(1, nil))}
	rd := github.NewReader(r.fake(t))
	if _, err := rd.Fetch(ctx, "acme/widgets"); err != nil {
		t.Fatal(err)
	}
	r.nodes = func([]string) []byte { return withErrors(nodesWith(nil), []any{"gone", "nodes", 0}) }
	prs, warns, err := rd.FetchPRs(ctx, []github.Ref{{Repo: "acme/widgets", ID: "PR_B"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(prs) != 0 || len(warns) != 1 || !strings.Contains(warns[0], "acme/widgets#1: not re-read: gone") {
		t.Errorf("PRs %v, warnings %v, want none and a warning naming #1", prs, warns)
	}
}

func TestFetchPRsRefusesABadRepoBeforeAnyCall(t *testing.T) {
	r := &route{}
	rd := github.NewReader(r.fake(t))
	for _, repo := range []string{"", "o", "-o/r", "o/r x"} {
		if _, _, err := rd.FetchPRs(context.Background(), []github.Ref{{Repo: repo, ID: "PR_B"}}); err == nil {
			t.Errorf("repo %q: no error", repo)
		}
	}
	if len(r.calls) != 0 {
		t.Errorf("calls = %v, want none", r.calls)
	}
}
