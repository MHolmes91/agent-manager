package classify

import (
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
)

type sessionInfo struct{ linked, live bool }

func sessions(m map[int]sessionInfo) func(domain.PR) (bool, bool) {
	return func(pr domain.PR) (bool, bool) {
		s := m[pr.Number]
		return s.linked, s.live
	}
}

func TestPromoteStarted_NewWithLinkBecomesStarted(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.RequestUser("me")),
		dt.PR("o/r", 2, dt.RequestTeam("calm", "web")),
		dt.PR("o/r", 3, dt.RequestUser("me"), dt.IssueCommentBy("dev", "User", h(1))),
	}
	items := Others(prs, testRules)
	for i, want := range []State{NewDirect, NewTeam, NewSeen} {
		if items[i].State != want {
			t.Fatalf("setup: PR %d is %s, want %s", items[i].PR.Number, items[i].State, want)
		}
	}
	got := PromoteStarted(items, sessions(map[int]sessionInfo{1: {true, true}, 2: {true, false}, 3: {true, true}}))
	for _, it := range got {
		if it.State != Started || it.Rank != 4 {
			t.Errorf("PR %d %s/%d, want started/4", it.PR.Number, it.State, it.Rank)
		}
	}
	live := map[int]bool{}
	for _, it := range got {
		live[it.PR.Number] = it.SessionLive
	}
	if !live[1] || live[2] || !live[3] {
		t.Errorf("SessionLive %v, want 1 and 3 live", live)
	}
}

func TestPromoteStarted_NoLinkStaysNew(t *testing.T) {
	items := Others([]domain.PR{dt.PR("o/r", 1, dt.RequestUser("me"))}, testRules)
	got := PromoteStarted(items, sessions(nil))
	if got[0].State != NewDirect || got[0].Rank != 5 || got[0].SessionLive {
		t.Errorf("got %s/%d live %v, want new_direct/5", got[0].State, got[0].Rank, got[0].SessionLive)
	}
}

func TestPromoteStarted_TouchedPRNeverStarted(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.CommitAt("a", h(0), 1), dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""), dt.IssueCommentBy("dev", "User", h(2))),
		dt.PR("o/r", 2, dt.CommitAt("a", h(0), 1), dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""), dt.IssueCommentBy("codecov", "Bot", h(2))),
		dt.PR("o/r", 3, dt.CommitAt("a", h(0), 1), dt.ReviewBy("me", "User", "APPROVED", h(1), "a", ""), dt.IssueCommentBy("dev", "User", h(2))),
	}
	items := Others(prs, testRules)
	all := map[int]sessionInfo{1: {true, true}, 2: {true, true}, 3: {true, true}}
	got := PromoteStarted(items, sessions(all))
	for i, it := range got {
		if it.State != items[i].State || it.Rank != items[i].Rank {
			t.Errorf("PR %d moved from %s to %s", it.PR.Number, items[i].State, it.State)
		}
	}
}

func TestPromoteStarted_ApprovedNotPromoted(t *testing.T) {
	items := Others([]domain.PR{dt.PR("o/r", 1, dt.RequestUser("me"), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""))}, testRules)
	got := PromoteStarted(items, sessions(map[int]sessionInfo{1: {true, true}}))
	if got[0].State != Approved || got[0].Rank != 9 {
		t.Errorf("got %s/%d, want approved/9", got[0].State, got[0].Rank)
	}
}

func TestPromoteStarted_WaitingNotPromoted(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.CommitAt("a", h(0), 1), dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(1), "a", ""))
	got := PromoteStarted(Others([]domain.PR{pr}, testRules), sessions(map[int]sessionInfo{1: {true, true}}))
	if got[0].State != WaitingOnAuthor || got[0].Rank != 10 {
		t.Errorf("got %s/%d, want waiting_on_author/10", got[0].State, got[0].Rank)
	}
}

func TestPromoteStarted_LiveFirstThenDeadThenOldest(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.CreatedAt(h(1)), dt.RequestUser("me")),
		dt.PR("o/r", 2, dt.CreatedAt(h(5)), dt.RequestUser("me")),
		dt.PR("o/r", 3, dt.CreatedAt(h(0)), dt.RequestUser("me")),
		dt.PR("o/r", 4, dt.CreatedAt(h(3)), dt.RequestUser("me")),
		dt.PR("o/r", 5, dt.CreatedAt(h(2)), dt.RequestUser("me")),
		dt.PR("o/r", 6, dt.CreatedAt(h(9)), dt.RequestUser("me")),
	}
	got := PromoteStarted(Others(prs, testRules), sessions(map[int]sessionInfo{
		1: {true, false}, 2: {true, true}, 3: {true, false}, 4: {true, true}, 5: {false, false},
	}))
	wantOrder(t, got, 4, 2, 3, 1, 5, 6)
}

func TestPromoteStarted_BotAuthoredLast(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.CreatedAt(h(0)), dt.Author("calm-renovate", "Bot"), dt.RequestUser("me")),
		dt.PR("o/r", 2, dt.CreatedAt(h(5)), dt.RequestUser("me")),
		dt.PR("o/r", 3, dt.CreatedAt(h(9)), dt.RequestUser("me")),
	}
	got := PromoteStarted(Others(prs, testRules), sessions(map[int]sessionInfo{1: {true, true}, 2: {true, false}, 3: {true, false}}))
	wantOrder(t, got, 2, 3, 1)
}

func TestPromoteStarted_DoesNotMutateInput(t *testing.T) {
	items := Others([]domain.PR{
		dt.PR("o/r", 1, dt.CreatedAt(h(5)), dt.RequestUser("me")),
		dt.PR("o/r", 2, dt.CreatedAt(h(1)), dt.RequestTeam("calm", "web")),
	}, testRules)
	before := slices.Clone(items)
	got := PromoteStarted(items, sessions(map[int]sessionInfo{2: {true, true}}))
	for i := range items {
		if items[i].State != before[i].State || items[i].Rank != before[i].Rank || items[i].PR.Number != before[i].PR.Number || items[i].SessionLive {
			t.Errorf("input item %d changed: %+v", i, items[i])
		}
	}
	if len(got) != 2 || got[0].PR.Number != 2 || got[0].State != Started {
		t.Errorf("got %v", numbers(got))
	}
	if &got[0] == &items[0] {
		t.Error("PromoteStarted returned the input slice")
	}
}

func TestClassify_ImportsNoUIOrStoreAndNoIO(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	banned := []string{
		"github.com/YoanWai/agent-manager/internal/ui",
		"github.com/YoanWai/agent-manager/internal/store",
		"os", "os/exec", "net", "net/http",
	}
	files := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		files++
		f, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			path, _ := strconv.Unquote(imp.Path.Value)
			if slices.Contains(banned, path) {
				t.Errorf("%s imports %s", name, path)
			}
		}
	}
	if files == 0 {
		t.Fatal("no package files parsed")
	}
}
