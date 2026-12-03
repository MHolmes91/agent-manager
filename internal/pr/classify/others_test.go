package classify

import (
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
)

var base = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func h(n int) time.Time { return base.Add(time.Duration(n) * time.Hour) }

var testRules = Rules{Login: "me", Teams: []string{"acme/web"}, Bots: []string{"bot-a"}}

func numbers(items []Item) []int {
	out := make([]int, len(items))
	for i, it := range items {
		out[i] = it.PR.Number
	}
	return out
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func wantOrder(t *testing.T, items []Item, want ...int) {
	t.Helper()
	if got := numbers(items); !equalInts(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func wantOne(t *testing.T, items []Item, state State, rank int) Item {
	t.Helper()
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1", len(items))
	}
	if items[0].State != state || items[0].Rank != rank {
		t.Fatalf("state/rank = %s/%d, want %s/%d", items[0].State, items[0].Rank, state, rank)
	}
	return items[0]
}

func TestOthers_NewDirectRank5(t *testing.T) {
	it := wantOne(t, Others([]domain.PR{dt.PR("o/r", 1, dt.RequestUser("me"))}, testRules), NewDirect, 5)
	if it.MyReview != "" {
		t.Fatalf("MyReview = %q, want empty", it.MyReview)
	}
}

func TestOthers_NewTeamRank6(t *testing.T) {
	wantOne(t, Others([]domain.PR{dt.PR("o/r", 1, dt.RequestTeam("acme", "web"))}, testRules), NewTeam, 6)
}

func TestOthers_NoRequestsRank6TeamFirst(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.CreatedAt(h(1))),
		dt.PR("o/r", 2, dt.CreatedAt(h(2)), dt.RequestTeam("acme", "web")),
	}
	items := Others(prs, testRules)
	wantOrder(t, items, 2, 1)
	for _, it := range items {
		if it.State != NewTeam || it.Rank != 6 {
			t.Fatalf("PR %d state/rank = %s/%d, want NewTeam/6", it.PR.Number, it.State, it.Rank)
		}
	}
}

func TestOthers_NewSeenRank7(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.ReviewBy("dev", "User", "COMMENTED", h(1), "a", "")),
		dt.PR("o/r", 2, dt.IssueCommentBy("bot-a", "User", h(1))),
		dt.PR("o/r", 3, dt.IssueCommentBy("author", "User", h(1))),
		dt.PR("o/r", 4, dt.IssueCommentBy("bot-e", "Bot", h(1))),
	}
	items := Others(prs, testRules)
	got := map[int]int{}
	for _, it := range items {
		got[it.PR.Number] = it.Rank
	}
	want := map[int]int{1: 7, 2: 6, 3: 6, 4: 6}
	for n, rank := range want {
		if got[n] != rank {
			t.Fatalf("PR %d rank = %d, want %d", n, got[n], rank)
		}
	}
	if items[len(items)-1].PR.Number != 1 || items[len(items)-1].State != NewSeen {
		t.Fatalf("PR 1 should be last and NewSeen, got %v", numbers(items))
	}
}

func TestOthers_RequestedOnlyToOthersHidden(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.RequestUser("other")),
		dt.PR("o/r", 2, dt.RequestTeam("acme", "mobile")),
		dt.PR("o/r", 3, dt.RequestUser("other"), dt.RequestTeam("acme", "mobile")),
	}
	if items := Others(prs, testRules); len(items) != 0 {
		t.Fatalf("got %v, want none", numbers(items))
	}
}

func TestOthers_AwaitingHumanReply(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(1), "a", "fix"),
		dt.IssueCommentBy("dev", "User", h(2)),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
	if it.HumanResponses != 1 || it.BotResponses != 0 || it.NewCommits != 0 {
		t.Fatalf("counts = %d/%d/%d", it.HumanResponses, it.BotResponses, it.NewCommits)
	}
	if it.MyReview != "CHANGES_REQUESTED" {
		t.Fatalf("MyReview = %q", it.MyReview)
	}
	if !it.LastResponse.Equal(h(2)) {
		t.Fatalf("LastResponse = %v, want %v", it.LastResponse, h(2))
	}
}

func TestOthers_AwaitingNewCommitsOnlyRank1(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.CommitAt("b", h(2), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
	if it.NewCommits != 1 || it.HumanResponses != 0 {
		t.Fatalf("NewCommits/HumanResponses = %d/%d", it.NewCommits, it.HumanResponses)
	}
}

func TestOthers_AwaitingBotOnlyRank2(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(1), "a", ""),
		dt.IssueCommentBy("bot-a", "User", h(2)),
		dt.IssueCommentBy("bot-e", "Bot", h(3)),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingBot, 2)
	if it.BotResponses != 2 || it.HumanResponses != 0 || it.NewCommits != 0 {
		t.Fatalf("counts = %d/%d/%d", it.HumanResponses, it.BotResponses, it.NewCommits)
	}
}

func TestOthers_ApprovedWithReplyRank3(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "APPROVED", h(1), "a", ""),
		dt.IssueCommentBy("dev", "User", h(2)),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingApproved, 3)
	if it.MyReview != "APPROVED" || it.HumanResponses != 1 {
		t.Fatalf("MyReview/HumanResponses = %q/%d", it.MyReview, it.HumanResponses)
	}
}

func TestOthers_ApprovedNewCommitsOnlyRank3(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.CommitAt("b", h(2), 1),
		dt.ReviewBy("me", "User", "APPROVED", h(1), "a", ""),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingApproved, 3)
	if it.NewCommits != 1 {
		t.Fatalf("NewCommits = %d, want 1", it.NewCommits)
	}
}

func TestOthers_CommentOnlyTouchNotApproved(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.CommitAt("b", h(3), 1),
		dt.IssueCommentBy("me", "User", h(1)),
		dt.IssueCommentBy("dev", "User", h(2)),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
	if it.MyReview != "" {
		t.Fatalf("MyReview = %q, want empty", it.MyReview)
	}
	if it.NewCommits != 1 || it.HumanResponses != 1 {
		t.Fatalf("NewCommits/HumanResponses = %d/%d", it.NewCommits, it.HumanResponses)
	}
}

func TestOthers_QuietWaitsOnAuthor(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.IssueCommentBy("dev", "User", h(1)),
		dt.ReviewBy("me", "User", "COMMENTED", h(2), "a", ""),
	)
	wantOne(t, Others([]domain.PR{pr}, testRules), WaitingOnAuthor, 10)
}

// The #3679 shape: my CHANGES_REQUESTED is the last word and nobody else approved.
func TestOthers_MyChangesRequestedLastWaitsOnAuthor(t *testing.T) {
	pr := dt.PR("o/r", 3679, dt.RequestUser("me"),
		dt.CommitAt("a", h(0), 1),
		dt.IssueCommentBy("dev", "User", h(1)),
		dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(2), "a", "please fix"),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), WaitingOnAuthor, 10)
	if it.MyReview != "CHANGES_REQUESTED" {
		t.Errorf("MyReview %q, want CHANGES_REQUESTED", it.MyReview)
	}
}

func TestOthers_WaitingWithOthersApprovalIsApproved(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("me", "User", "COMMENTED", h(2), "a", ""))
	wantOne(t, Others([]domain.PR{pr}, testRules), Approved, 9)
}

func TestOthers_AuthorCommentEndsWaiting(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("alice", "User"), dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(1), "a", ""),
		dt.IssueCommentBy("alice", "User", h(2)))
	wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
}

func TestOthers_WaitingRanksAfterApproved(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.CommitAt("a", h(0), 1), dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(1), "a", "")),
		dt.PR("o/r", 2, dt.RequestUser("me"), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", "")),
		dt.PR("o/r", 3, dt.RequestUser("me")),
	}
	wantOrder(t, Others(prs, testRules), 3, 2, 1)
}

func TestOthers_DraftHidden(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Draft(), dt.RequestUser("me"))
	if items := Others([]domain.PR{pr}, testRules); len(items) != 0 {
		t.Fatalf("got %v, want none", numbers(items))
	}
}

func TestOthers_DraftAfterTouchHidden(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Draft(),
		dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""),
		dt.IssueCommentBy("dev", "User", h(2)),
	)
	if items := Others([]domain.PR{pr}, testRules); len(items) != 0 {
		t.Fatalf("got %v, want none", numbers(items))
	}
}

func TestOthers_OwnPRExcluded(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"), dt.RequestUser("me"))
	if items := Others([]domain.PR{pr}, testRules); len(items) != 0 {
		t.Fatalf("got %v, want none", numbers(items))
	}
}

func TestOthers_MergeCommitsIgnored(t *testing.T) {
	merged := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.CommitAt("m", h(2), 2),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""),
	)
	wantOne(t, Others([]domain.PR{merged}, testRules), WaitingOnAuthor, 10)
	mixed := dt.PR("o/r", 2,
		dt.CommitAt("a", h(0), 1),
		dt.CommitAt("m", h(2), 2),
		dt.CommitAt("b", h(3), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""),
	)
	it := wantOne(t, Others([]domain.PR{mixed}, testRules), AwaitingHuman, 1)
	if it.NewCommits != 1 {
		t.Fatalf("NewCommits = %d, want 1", it.NewCommits)
	}
}

func TestOthers_ForcePushAfterTouchCountsWhenOIDGone(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("x", h(0), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "gone", ""),
		dt.ForcePushAt(h(3)),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
	if it.NewCommits != 1 {
		t.Fatalf("NewCommits = %d, want 1", it.NewCommits)
	}
}

func TestOthers_ForcePushBeforeTouchIgnored(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("x", h(0), 1),
		dt.ForcePushAt(h(0)),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "gone", ""),
	)
	wantOne(t, Others([]domain.PR{pr}, testRules), WaitingOnAuthor, 10)
}

func TestOthers_ResolvedThreadReplyNewerThanTouchCounts(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.ThreadBy(true, false,
			dt.CommentBy("me", "User", h(1)),
			dt.CommentBy("dev", "User", h(2)),
		),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
	if it.HumanResponses != 1 {
		t.Fatalf("HumanResponses = %d, want 1", it.HumanResponses)
	}
}

func TestOthers_OutdatedThreadReplyCounts(t *testing.T) {
	pr := dt.PR("o/r", 1,
		dt.CommitAt("a", h(0), 1),
		dt.ThreadBy(false, true,
			dt.CommentBy("me", "User", h(1)),
			dt.CommentBy("bot-a", "User", h(2)),
		),
	)
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingBot, 2)
	if it.BotResponses != 1 {
		t.Fatalf("BotResponses = %d, want 1", it.BotResponses)
	}
}

func TestOthers_BotAuthoredSortsAfterHumanInRank(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.Author("bot-c", "Bot"), dt.CreatedAt(h(1)), dt.RequestUser("me")),
		dt.PR("o/r", 2, dt.CreatedAt(h(5)), dt.RequestUser("me")),
		dt.PR("o/r", 3, dt.Author("bot-a", "User"), dt.CreatedAt(h(0)), dt.RequestUser("me")),
	}
	items := Others(prs, testRules)
	wantOrder(t, items, 2, 3, 1)
	if items[0].BotAuthored || !items[1].BotAuthored || !items[2].BotAuthored {
		t.Fatalf("BotAuthored flags = %v %v %v", items[0].BotAuthored, items[1].BotAuthored, items[2].BotAuthored)
	}
}

func TestOthers_AwaitingSortsByMostRecentResponse(t *testing.T) {
	mk := func(n, respAt int) domain.PR {
		return dt.PR("o/r", n,
			dt.CommitAt("a", h(0), 1),
			dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""),
			dt.IssueCommentBy("dev", "User", h(respAt)),
		)
	}
	items := Others([]domain.PR{mk(1, 3), mk(2, 6), mk(3, 4)}, testRules)
	wantOrder(t, items, 2, 3, 1)
}

func TestOthers_NewSortsByOldestPR(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.CreatedAt(h(5)), dt.RequestUser("me")),
		dt.PR("o/r", 2, dt.CreatedAt(h(1)), dt.RequestUser("me")),
		dt.PR("o/r", 3, dt.CreatedAt(h(3)), dt.RequestUser("me")),
	}
	wantOrder(t, Others(prs, testRules), 2, 3, 1)
}

func TestOthers_GhostAuthorNoPanic(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.RequestUser("me"),
			dt.ReviewBy("ghost", "", "COMMENTED", h(1), "a", "")),
		dt.PR("o/r", 2, dt.Author("ghost", ""), dt.RequestUser("me")),
		dt.PR("o/r", 3,
			dt.CommitAt("a", h(0), 1),
			dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""),
			dt.ThreadBy(false, false, dt.CommentBy("ghost", "", h(2)))),
	}
	got := map[int]Item{}
	for _, it := range Others(prs, testRules) {
		got[it.PR.Number] = it
	}
	if got[1].State != NewSeen || got[1].Rank != 7 {
		t.Fatalf("PR 1 state/rank = %s/%d, want NewSeen/7", got[1].State, got[1].Rank)
	}
	if got[2].State != NewDirect || got[2].BotAuthored {
		t.Fatalf("PR 2 state = %s botAuthored = %v, want NewDirect/false", got[2].State, got[2].BotAuthored)
	}
	if got[3].State != AwaitingHuman || got[3].HumanResponses != 1 {
		t.Fatalf("PR 3 state = %s humans = %d, want AwaitingHuman/1", got[3].State, got[3].HumanResponses)
	}
}

func TestOthers_PendingReviewByMeIsNotATouch(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.RequestUser("me"), dt.ReviewBy("me", "User", "PENDING", time.Time{}, "a", "")),
		dt.PR("o/r", 2, dt.RequestTeam("acme", "web"), dt.ReviewBy("me", "User", "PENDING", h(2), "a", "")),
		dt.PR("o/r", 3, dt.RequestUser("me"), dt.ReviewBy("me", "User", "COMMENTED", time.Time{}, "a", "")),
	}
	items := Others(prs, testRules)
	wantOrder(t, items, 1, 3, 2)
	wantStates := map[int]State{1: NewDirect, 2: NewTeam, 3: NewDirect}
	for _, it := range items {
		if it.State != wantStates[it.PR.Number] || it.MyReview != "" {
			t.Fatalf("PR %d state/MyReview = %s/%q, want %s/empty", it.PR.Number, it.State, it.MyReview, wantStates[it.PR.Number])
		}
	}
}

func TestOthers_ApprovedNewLandsRank9(t *testing.T) {
	byReview := dt.PR("o/r", 1, dt.RequestUser("me"), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""))
	byDecision := dt.PR("o/r", 2, dt.RequestTeam("acme", "web"))
	byDecision.ReviewDecision = "APPROVED"
	for _, pr := range []domain.PR{byReview, byDecision} {
		it := wantOne(t, Others([]domain.PR{pr}, testRules), Approved, 9)
		if it.MyReview != "" {
			t.Errorf("PR %d: MyReview %q", pr.Number, it.MyReview)
		}
	}
}

func TestOthers_ApprovedWithOwedReplyStaysAwaiting(t *testing.T) {
	iApproved := dt.PR("o/r", 1, dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "APPROVED", h(1), "a", ""),
		dt.IssueCommentBy("dev", "User", h(2)))
	wantOne(t, Others([]domain.PR{iApproved}, testRules), AwaitingApproved, 3)
	iCommented := dt.PR("o/r", 2, dt.CommitAt("a", h(0), 1),
		dt.IssueCommentBy("me", "User", h(1)),
		dt.ReviewBy("dev", "User", "APPROVED", h(2), "a", ""),
		dt.IssueCommentBy("dev", "User", h(3)))
	iCommented.ReviewDecision = "APPROVED"
	wantOne(t, Others([]domain.PR{iCommented}, testRules), AwaitingHuman, 1)
}

func TestOthers_ChangesRequestedBlocksApproved(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.RequestUser("me"),
		dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("carol", "User", "CHANGES_REQUESTED", h(2), "a", ""))
	wantOne(t, Others([]domain.PR{pr}, testRules), NewSeen, 7)
	decided := dt.PR("o/r", 2, dt.RequestUser("me"), dt.ReviewBy("carol", "User", "CHANGES_REQUESTED", h(2), "a", ""))
	decided.ReviewDecision = "APPROVED"
	wantOne(t, Others([]domain.PR{decided}, testRules), NewSeen, 7)
	mine := dt.PR("o/r", 3, dt.RequestUser("me"),
		dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""))
	mine.ReviewDecision = "APPROVED"
	mineBlocked := dt.PR("o/r", 4, dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(2), "a", ""))
	wantOne(t, Others([]domain.PR{mineBlocked}, testRules), WaitingOnAuthor, 10)
	wantOne(t, Others([]domain.PR{mine}, testRules), Approved, 9)
}

func TestOthers_ApprovedSortsOldestFirstBotLast(t *testing.T) {
	approve := dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", "")
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.CreatedAt(h(5)), approve),
		dt.PR("o/r", 2, dt.CreatedAt(h(0)), dt.Author("bot-c", "Bot"), approve),
		dt.PR("o/r", 3, dt.CreatedAt(h(1)), approve),
		dt.PR("o/r", 4, dt.CreatedAt(h(3)), approve),
	}
	items := Others(prs, testRules)
	wantOrder(t, items, 3, 4, 1, 2)
	for _, it := range items {
		if it.State != Approved || it.Rank != 9 {
			t.Errorf("PR %d %s/%d", it.PR.Number, it.State, it.Rank)
		}
	}
}

func TestOthers_ApprovedOverridesSeen(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.RequestUser("me"), dt.IssueCommentBy("carol", "User", h(1)),
		dt.ReviewBy("dev", "User", "APPROVED", h(2), "a", "lgtm"))
	wantOne(t, Others([]domain.PR{pr}, testRules), Approved, 9)
}

func TestOthers_QuietApprovedByMeShowsApproved(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.CommitAt("a", h(0), 1), dt.ReviewBy("me", "User", "APPROVED", h(1), "a", ""))
	it := wantOne(t, Others([]domain.PR{pr}, testRules), Approved, 9)
	if it.MyReview != "APPROVED" {
		t.Errorf("MyReview %q, want APPROVED", it.MyReview)
	}
}

func TestOthers_QuietNotApprovedWaitsOnAuthor(t *testing.T) {
	for _, st := range []string{"COMMENTED", "CHANGES_REQUESTED"} {
		pr := dt.PR("o/r", 1, dt.CommitAt("a", h(0), 1), dt.ReviewBy("me", "User", st, h(1), "a", ""))
		wantOne(t, Others([]domain.PR{pr}, testRules), WaitingOnAuthor, 10)
	}
}

func TestOthers_BotApprovalAloneNotApproved(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.ReviewBy("bot-d", "Bot", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("bot-a", "User", "APPROVED", h(1), "a", ""))
	wantOne(t, Others([]domain.PR{pr}, testRules), NewTeam, 6)
}

func TestOthers_DraftApprovedHidden(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Draft(), dt.RequestUser("me"), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""))
	pr.ReviewDecision = "APPROVED"
	touched := dt.PR("o/r", 2, dt.Draft(), dt.CommitAt("a", h(0), 1), dt.ReviewBy("me", "User", "APPROVED", h(1), "a", ""))
	if items := Others([]domain.PR{pr, touched}, testRules); len(items) != 0 {
		t.Fatalf("got %v, want none", numbers(items))
	}
}

func TestOthers_ApprovedOutsideCandidateSetHidden(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.RequestUser("other"), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""))
	pr.ReviewDecision = "APPROVED"
	if items := Others([]domain.PR{pr}, testRules); len(items) != 0 {
		t.Fatalf("got %v, want none", numbers(items))
	}
}

var showAllRules = Rules{Login: "me", Teams: []string{"acme/web"}, Bots: []string{"bot-a"},
	ShowAll: map[string]bool{"acme/web": true}}

func TestOthers_ShowAllAdmitsOtherTeamRequestedPR(t *testing.T) {
	pr := dt.PR("acme/web", 3667, dt.RequestTeam("acme", "ops"))
	wantOne(t, Others([]domain.PR{pr}, showAllRules), NotRequested, 8)
	other := dt.PR("acme/web", 1, dt.RequestUser("carol"), dt.ReviewBy("dev", "User", "COMMENTED", h(1), "a", ""))
	wantOne(t, Others([]domain.PR{other}, showAllRules), NotRequested, 8)
}

func TestOthers_ShowAllOffStillHidesIt(t *testing.T) {
	pr := dt.PR("acme/web", 3667, dt.RequestTeam("acme", "ops"))
	if items := Others([]domain.PR{pr}, testRules); len(items) != 0 {
		t.Fatalf("show_all off: got %v, want none", numbers(items))
	}
	elsewhere := showAllRules
	elsewhere.ShowAll = map[string]bool{"acme/other": true}
	if items := Others([]domain.PR{pr}, elsewhere); len(items) != 0 {
		t.Fatalf("show_all on another repo: got %v, want none", numbers(items))
	}
}

func TestOthers_ShowAllDoesNotChangeQualifyingPRs(t *testing.T) {
	repo := "acme/web"
	prs := []domain.PR{
		dt.PR(repo, 1, dt.RequestTeam("acme", "web"), dt.RequestTeam("acme", "ops")),
		dt.PR(repo, 2, dt.RequestUser("me"), dt.RequestUser("carol")),
		dt.PR(repo, 3),
		dt.PR(repo, 4, dt.RequestUser("me"), dt.ReviewBy("dev", "User", "COMMENTED", h(1), "a", "")),
	}
	want := map[int]struct {
		state State
		rank  int
	}{1: {NewTeam, 6}, 2: {NewDirect, 5}, 3: {NewTeam, 6}, 4: {NewSeen, 7}}
	for _, rules := range []Rules{testRules, showAllRules} {
		items := Others(prs, rules)
		if len(items) != len(want) {
			t.Fatalf("got %v, want 4 items", numbers(items))
		}
		for _, it := range items {
			if w := want[it.PR.Number]; it.State != w.state || it.Rank != w.rank {
				t.Errorf("show_all %v: PR %d %s/%d, want %s/%d", rules.ShowAll != nil, it.PR.Number, it.State, it.Rank, w.state, w.rank)
			}
		}
	}
}

func TestOthers_ShowAllLinkedSessionIsStarted(t *testing.T) {
	items := Others([]domain.PR{dt.PR("acme/web", 3667, dt.RequestTeam("acme", "ops"))}, showAllRules)
	wantOne(t, items, NotRequested, 8)
	got := PromoteStarted(items, sessions(map[int]sessionInfo{3667: {true, false}}))
	wantOne(t, got, Started, 4)
	if items[0].State != NotRequested {
		t.Errorf("input mutated to %s", items[0].State)
	}
}

func TestOthers_ShowAllApprovedGoesToApproved(t *testing.T) {
	byReview := dt.PR("acme/web", 1, dt.RequestTeam("acme", "ops"), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""))
	byDecision := dt.PR("acme/web", 2, dt.RequestUser("carol"))
	byDecision.ReviewDecision = "APPROVED"
	for _, pr := range []domain.PR{byReview, byDecision} {
		wantOne(t, Others([]domain.PR{pr}, showAllRules), Approved, 9)
	}
	blocked := dt.PR("acme/web", 3, dt.RequestTeam("acme", "ops"),
		dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("carol", "User", "CHANGES_REQUESTED", h(2), "a", ""))
	wantOne(t, Others([]domain.PR{blocked}, showAllRules), NotRequested, 8)
}

func TestOthers_ShowAllTouchedPRKeepsAwaiting(t *testing.T) {
	repo := "acme/web"
	replied := dt.PR(repo, 1, dt.RequestTeam("acme", "ops"), dt.CommitAt("a", h(0), 1),
		dt.IssueCommentBy("me", "User", h(1)), dt.IssueCommentBy("dev", "User", h(2)))
	wantOne(t, Others([]domain.PR{replied}, showAllRules), AwaitingHuman, 1)
	quiet := dt.PR(repo, 2, dt.RequestTeam("acme", "ops"), dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""))
	wantOne(t, Others([]domain.PR{quiet}, showAllRules), WaitingOnAuthor, 10)
	mergeOnly := dt.PR(repo, 3, dt.RequestTeam("acme", "ops"), dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""), dt.CommitAt("m", h(2), 2))
	wantOne(t, Others([]domain.PR{mergeOnly}, showAllRules), WaitingOnAuthor, 10)
	approvedByMe := dt.PR(repo, 4, dt.RequestTeam("acme", "ops"), dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "APPROVED", h(1), "a", ""))
	wantOne(t, Others([]domain.PR{approvedByMe}, showAllRules), Approved, 9)
}

func TestOthers_ShowAllNeverAdmitsDraftOwnOrUnconfigured(t *testing.T) {
	prs := []domain.PR{
		dt.PR("acme/web", 1, dt.Draft(), dt.RequestTeam("acme", "ops")),
		dt.PR("acme/web", 2, dt.Author("me", "User"), dt.RequestTeam("acme", "ops")),
		dt.PR("acme/unlisted", 3, dt.RequestTeam("acme", "ops")),
	}
	if items := Others(prs, showAllRules); len(items) != 0 {
		t.Fatalf("got %v, want none", numbers(items))
	}
}

func TestOthers_NotRequestedSortsOldestFirstBotsLast(t *testing.T) {
	ops := dt.RequestTeam("acme", "ops")
	repo := "acme/web"
	prs := []domain.PR{
		dt.PR(repo, 1, dt.CreatedAt(h(5)), ops),
		dt.PR(repo, 2, dt.CreatedAt(h(0)), dt.Author("bot-c", "Bot"), ops),
		dt.PR(repo, 3, dt.CreatedAt(h(1)), ops),
		dt.PR(repo, 4, dt.CreatedAt(h(3)), dt.RequestUser("carol")),
	}
	items := Others(prs, showAllRules)
	wantOrder(t, items, 3, 4, 1, 2)
	for _, it := range items {
		if it.State != NotRequested || it.Rank != 8 {
			t.Errorf("PR %d %s/%d", it.PR.Number, it.State, it.Rank)
		}
	}
}

func TestOthers_NotRequestedRankBetweenSeenAndApproved(t *testing.T) {
	repo := "acme/web"
	prs := []domain.PR{
		dt.PR(repo, 1, dt.CreatedAt(h(0)), dt.RequestTeam("acme", "ops"), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", "")),
		dt.PR(repo, 2, dt.CreatedAt(h(1)), dt.RequestTeam("acme", "ops")),
		dt.PR(repo, 3, dt.CreatedAt(h(2)), dt.RequestUser("me"), dt.IssueCommentBy("dev", "User", h(1))),
	}
	items := Others(prs, showAllRules)
	wantOrder(t, items, 3, 2, 1)
	for i, w := range []struct {
		state State
		rank  int
	}{{NewSeen, 7}, {NotRequested, 8}, {Approved, 9}} {
		if items[i].State != w.state || items[i].Rank != w.rank {
			t.Errorf("item %d %s/%d, want %s/%d", i, items[i].State, items[i].Rank, w.state, w.rank)
		}
	}
}

func reviewedBy(pr *domain.PR, login, typ string) {
	dt.ReviewBy(login, typ, "COMMENTED", base, "oid", "")(pr)
}

func reviewTargetsPR() domain.PR {
	pr := dt.PR("acme/widgets", 5, dt.Author("me", "User"))
	reviewedBy(&pr, "bob", "User")
	reviewedBy(&pr, "me", "User")
	reviewedBy(&pr, "copilot-pull-request-reviewer", "Bot")
	reviewedBy(&pr, "alice", "User")
	reviewedBy(&pr, "calm-minion", "User")
	return pr
}

func targetLogins(rs []Reviewer) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Login)
	}
	return strings.Join(out, ",")
}

func TestReReviewTargetsByMode(t *testing.T) {
	rules := Rules{Login: "me", Bots: []string{"calm-minion"}}
	pr := reviewTargetsPR()
	for mode, want := range map[ReReviewMode]string{
		ReReviewHumans:        "bob,alice",
		ReReviewHumansAndBots: "bob,copilot-pull-request-reviewer,alice,calm-minion",
		ReReviewBots:          "copilot-pull-request-reviewer,calm-minion",
	} {
		if got := targetLogins(ReReviewTargets(pr, rules, mode)); got != want {
			t.Errorf("%s: %q, want %q", mode, got, want)
		}
	}
}

func TestReReviewTargetsDedupeAndExclusions(t *testing.T) {
	rules := Rules{Login: "me"}
	pr := dt.PR("acme/widgets", 5, dt.Author("pr-author", "User"), dt.RequestTeam("calm", "web"), dt.RequestUser("zed"))
	for _, l := range []string{"bob", "Bob", "alice", "bob", "pr-author", "me", "ghost", ""} {
		reviewedBy(&pr, l, "User")
	}
	if got := targetLogins(ReReviewTargets(pr, rules, ReReviewHumansAndBots)); got != "bob,alice" {
		t.Errorf("targets %q, want bob,alice once each: no author, me, ghost, empty login, team or pending request", got)
	}
}

func TestReReviewTargetsMarkBotsAndSuffixOnlyThem(t *testing.T) {
	rules := Rules{Login: "me", Bots: []string{"calm-minion"}}
	got := ReReviewTargets(reviewTargetsPR(), rules, ReReviewHumansAndBots)
	sent := map[string]string{}
	for _, r := range got {
		sent[r.Login] = r.SentLogin()
	}
	want := map[string]string{"bob": "bob", "alice": "alice", "calm-minion": "calm-minion", "copilot-pull-request-reviewer": "copilot-pull-request-reviewer[bot]"}
	for k, v := range want {
		if sent[k] != v {
			t.Errorf("%s sent as %q, want %q", k, sent[k], v)
		}
	}
	if (Reviewer{Login: "x[bot]", Bot: true}).SentLogin() != "x[bot]" {
		t.Error("a login that has the suffix got it twice")
	}
}

func TestReReviewModeString(t *testing.T) {
	for m, want := range map[ReReviewMode]string{ReReviewHumans: "humans", ReReviewHumansAndBots: "humans+bots", ReReviewBots: "bots only"} {
		if m.String() != want {
			t.Errorf("%d: %q, want %q", m, m.String(), want)
		}
	}
	var zero ReReviewMode
	if zero != ReReviewHumans {
		t.Error("the zero mode is not humans")
	}
}
