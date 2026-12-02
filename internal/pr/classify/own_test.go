package classify

import (
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
)

func TestOwn_UnresolvedThreadLastNotMineIsReplyHuman(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.ThreadBy(false, false, dt.CommentBy("me", "User", h(1)), dt.CommentBy("dev", "User", h(2))))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
	if it.HumanResponses != 1 || it.BotResponses != 0 {
		t.Fatalf("counts = %d/%d", it.HumanResponses, it.BotResponses)
	}
	if !it.OldestUnreplied.Equal(h(2)) || !it.LastResponse.Equal(h(2)) {
		t.Fatalf("OldestUnreplied/LastResponse = %v/%v, want %v", it.OldestUnreplied, it.LastResponse, h(2))
	}
}

func TestOwn_ThreadLastMineIsReplied(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.ThreadBy(false, false, dt.CommentBy("dev", "User", h(1)), dt.CommentBy("me", "User", h(2))))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), Replied, 5)
	if it.HumanResponses != 0 || !it.OldestUnreplied.IsZero() {
		t.Fatalf("HumanResponses/OldestUnreplied = %d/%v", it.HumanResponses, it.OldestUnreplied)
	}
}

func TestOwn_ResolvedThreadIgnored(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.ThreadBy(true, false, dt.CommentBy("dev", "User", h(1))))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), Replied, 5)
	if it.HumanResponses != 0 {
		t.Fatalf("HumanResponses = %d, want 0", it.HumanResponses)
	}
}

func TestOwn_OutdatedUnresolvedCountsAndIsFlagged(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.ThreadBy(false, true, dt.CommentBy("dev", "User", h(1))),
		dt.ThreadBy(false, false, dt.CommentBy("dev", "User", h(2))))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
	if it.HumanResponses != 2 || it.OutdatedUnreplied != 1 {
		t.Fatalf("HumanResponses/OutdatedUnreplied = %d/%d, want 2/1", it.HumanResponses, it.OutdatedUnreplied)
	}
}

func TestOwn_TopLevelNewerThanMyLastCommentOrCommitIsUnreplied(t *testing.T) {
	byComment := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.IssueCommentBy("me", "User", h(1)),
		dt.CommitAt("a", h(2), 1),
		dt.IssueCommentBy("dev", "User", h(3)))
	byMergeCommit := dt.PR("o/r", 2, dt.Author("me", "User"),
		dt.CommitAt("a", h(1), 1),
		dt.IssueCommentBy("dev", "User", h(3)),
		dt.CommitAt("m", h(5), 2))
	for _, pr := range []domain.PR{byComment, byMergeCommit} {
		it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
		if it.HumanResponses != 1 || !it.OldestUnreplied.Equal(h(3)) {
			t.Fatalf("PR %d: HumanResponses/OldestUnreplied = %d/%v", pr.Number, it.HumanResponses, it.OldestUnreplied)
		}
	}
}

func TestOwn_TopLevelOlderThanMyCommitIsReplied(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.IssueCommentBy("dev", "User", h(1)),
		dt.CommitAt("a", h(2), 1))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), Replied, 5)
	if it.HumanResponses != 0 {
		t.Fatalf("HumanResponses = %d, want 0", it.HumanResponses)
	}
}

func TestOwn_BotOnlyIsReplyBot(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.IssueCommentBy("bot-a", "User", h(1)),
		dt.ThreadBy(false, false, dt.CommentBy("codecov", "Bot", h(2))))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyBot, 2)
	if it.BotResponses != 2 || it.HumanResponses != 0 || !it.OldestUnreplied.Equal(h(1)) {
		t.Fatalf("counts = %d/%d oldest %v", it.HumanResponses, it.BotResponses, it.OldestUnreplied)
	}
}

func TestOwn_HumanOutranksOlderBot(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.Author("me", "User"), dt.IssueCommentBy("bot-a", "User", h(1))),
		dt.PR("o/r", 2, dt.Author("me", "User"), dt.IssueCommentBy("dev", "User", h(9))),
	}
	items := Own(prs, testRules)
	wantOrder(t, items, 2, 1)
	if items[0].State != ReplyHuman || items[1].State != ReplyBot {
		t.Fatalf("states = %s, %s", items[0].State, items[1].State)
	}
}

func TestOwn_NoResponsesIsQuiet(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"), dt.CommitAt("a", h(1), 1), dt.IssueCommentBy("me", "User", h(2)))
	wantOne(t, Own([]domain.PR{pr}, testRules), Quiet, 6)
}

func TestOwn_LongestWaitingFirst(t *testing.T) {
	mk := func(n, at int) domain.PR {
		return dt.PR("o/r", n, dt.Author("me", "User"), dt.IssueCommentBy("dev", "User", h(at)))
	}
	wantOrder(t, Own([]domain.PR{mk(1, 3), mk(2, 1), mk(3, 2)}, testRules), 2, 3, 1)
}

func TestOwn_DraftListedNotHidden(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"), dt.Draft(), dt.IssueCommentBy("dev", "User", h(1)))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
	if !it.PR.IsDraft {
		t.Fatal("draft flag lost")
	}
}

func TestOwn_OthersPRExcluded(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.IssueCommentBy("dev", "User", h(1)))
	if items := Own([]domain.PR{pr}, testRules); len(items) != 0 {
		t.Fatalf("got %v, want none", numbers(items))
	}
}

func TestOwn_GhostAuthorIsHuman(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.ThreadBy(false, false, dt.CommentBy("ghost", "", h(1))),
		dt.ReviewBy("ghost", "", "COMMENTED", h(2), "a", "looks off"))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
	if it.HumanResponses != 2 || it.BotResponses != 0 {
		t.Fatalf("counts = %d/%d, want 2/0", it.HumanResponses, it.BotResponses)
	}
}

func TestOwn_ReviewBodyUnrepliedBareVerdictOnlyReplied(t *testing.T) {
	prs := []domain.PR{
		dt.PR("o/r", 1, dt.Author("me", "User"), dt.ReviewBy("dev", "User", "COMMENTED", h(1), "a", "please change")),
		dt.PR("o/r", 2, dt.Author("me", "User"), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", "")),
		dt.PR("o/r", 3, dt.Author("me", "User"), dt.ReviewBy("dev", "User", "CHANGES_REQUESTED", h(1), "a", "")),
		dt.PR("o/r", 4, dt.Author("me", "User"), dt.ReviewBy("dev", "User", "COMMENTED", h(1), "a", "")),
	}
	items := Own(prs, testRules)
	wantOrder(t, items, 1, 2, 3, 4)
	wantStates := []State{ReplyHuman, Approved, Replied, Quiet}
	wantRanks := []int{1, 4, 5, 6}
	for i, it := range items {
		if it.State != wantStates[i] || it.Rank != wantRanks[i] {
			t.Fatalf("PR %d state/rank = %s/%d, want %s/%d", it.PR.Number, it.State, it.Rank, wantStates[i], wantRanks[i])
		}
	}
	if items[1].HumanResponses != 0 || items[2].HumanResponses != 0 {
		t.Fatalf("bare verdicts counted as unreplied: %d/%d", items[1].HumanResponses, items[2].HumanResponses)
	}
}

func TestOwn_PendingReviewByMeIgnored(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.Author("me", "User"),
		dt.IssueCommentBy("dev", "User", h(3)),
		dt.ReviewBy("me", "User", "PENDING", h(5), "a", "draft reply"),
		dt.ReviewBy("dev", "User", "PENDING", h(6), "a", "unsubmitted"),
		dt.ReviewBy("dev", "User", "COMMENTED", time.Time{}, "a", "no submittedAt"))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
	if it.HumanResponses != 1 || !it.OldestUnreplied.Equal(h(3)) {
		t.Fatalf("HumanResponses/OldestUnreplied = %d/%v, want 1/%v", it.HumanResponses, it.OldestUnreplied, h(3))
	}
}

func mine(n int, opts ...dt.Opt) domain.PR {
	return dt.PR("o/r", n, append([]dt.Opt{dt.Author("me", "User")}, opts...)...)
}

func TestOwn_ApprovedBodyWithoutMyReplyIsStillApproved(t *testing.T) {
	pr := mine(1, dt.IssueCommentBy("me", "User", h(1)),
		dt.ReviewBy("dev", "User", "APPROVED", h(2), "a", "Nice find"))
	wantOne(t, Own([]domain.PR{pr}, testRules), Approved, 4)
}

func TestOwn_ApproverTopLevelCommentNeverOwes(t *testing.T) {
	pr := mine(1, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.IssueCommentBy("dev", "User", h(2)))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), Approved, 4)
	if it.HumanResponses != 0 {
		t.Errorf("HumanResponses = %d, want 0", it.HumanResponses)
	}
}

func TestOwn_ApproverCommentedReviewBodyNeverOwes(t *testing.T) {
	pr := mine(1, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", "lgtm"),
		dt.ReviewBy("dev", "User", "COMMENTED", h(2), "a", "one more thought"))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), Approved, 4)
	if !it.HumanApproved {
		t.Error("a later COMMENTED review dropped the approval")
	}
}

func TestOwn_ApprovedWithInlineCountIsApprovedInline(t *testing.T) {
	pr := mine(1, dt.ReviewInline("dev", "User", "APPROVED", h(1), "a", "", 2))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), ApprovedInline, 3)
	if !it.HumanApproved || !it.Inline {
		t.Errorf("HumanApproved/Inline = %v/%v", it.HumanApproved, it.Inline)
	}
}

func TestOwn_ApprovedWithApproverThreadResolvedIsApprovedInline(t *testing.T) {
	pr := mine(1, dt.ReviewBy("dev", "User", "APPROVED", h(3), "a", ""),
		dt.ThreadBy(true, false, dt.CommentBy("dev", "User", h(1))))
	wantOne(t, Own([]domain.PR{pr}, testRules), ApprovedInline, 3)
	other := mine(2, dt.ReviewBy("dev", "User", "APPROVED", h(3), "a", ""),
		dt.ThreadBy(true, false, dt.CommentBy("carol", "User", h(1))))
	wantOne(t, Own([]domain.PR{other}, testRules), Approved, 4)
}

func TestOwn_ApprovedWithUnrepliedHumanThreadIsReplyHuman(t *testing.T) {
	for _, by := range []string{"dev", "carol"} {
		pr := mine(1, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
			dt.ThreadBy(false, false, dt.CommentBy(by, "User", h(2))))
		it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
		if !it.HumanApproved {
			t.Errorf("thread by %s: HumanApproved false", by)
		}
	}
}

func TestOwn_ApprovedAfterIRepliedToEveryThreadMovesToBucket(t *testing.T) {
	open := dt.ThreadBy(false, false, dt.CommentBy("dev", "User", h(1)))
	replied := dt.ThreadBy(false, false, dt.CommentBy("dev", "User", h(1)), dt.CommentBy("me", "User", h(3)))
	approve := dt.ReviewBy("dev", "User", "APPROVED", h(2), "a", "")
	wantOne(t, Own([]domain.PR{mine(1, approve, open)}, testRules), ReplyHuman, 1)
	wantOne(t, Own([]domain.PR{mine(1, approve, replied)}, testRules), ApprovedInline, 3)
}

func TestOwn_ApprovedNonApproverTopLevelUnrepliedIsReplyHuman(t *testing.T) {
	approve := dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", "")
	byComment := mine(1, approve, dt.IssueCommentBy("carol", "User", h(2)))
	byReview := mine(2, approve, dt.ReviewBy("carol", "User", "COMMENTED", h(2), "a", "why this?"))
	for _, pr := range []domain.PR{byComment, byReview} {
		it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
		if !it.HumanApproved || it.HumanResponses != 1 {
			t.Errorf("PR %d: HumanApproved/HumanResponses = %v/%d", pr.Number, it.HumanApproved, it.HumanResponses)
		}
	}
	answered := mine(3, approve, dt.IssueCommentBy("carol", "User", h(2)), dt.IssueCommentBy("me", "User", h(3)))
	wantOne(t, Own([]domain.PR{answered}, testRules), Approved, 4)
}

func TestOwn_ApprovedBotOnlyResponsesDoNotBlock(t *testing.T) {
	pr := mine(1, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ThreadBy(false, false, dt.CommentBy("codecov", "Bot", h(2))),
		dt.ReviewBy("copilot-pull-request-reviewer", "Bot", "COMMENTED", h(3), "a", "suggestions"),
		dt.IssueCommentBy("bot-a", "User", h(4)))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), Approved, 4)
	if it.BotResponses != 0 {
		t.Errorf("BotResponses = %d on an approved PR", it.BotResponses)
	}
}

func TestOwn_MyRepliesNeverChangeApprovedBucket(t *testing.T) {
	approveInline := dt.ReviewInline("dev", "User", "APPROVED", h(2), "a", "", 1)
	approve := dt.ReviewBy("dev", "User", "APPROVED", h(2), "a", "lgtm")
	devThread := dt.ThreadBy(false, false, dt.CommentBy("dev", "User", h(1)), dt.CommentBy("me", "User", h(3)))
	devThreadMore := dt.ThreadBy(false, false, dt.CommentBy("dev", "User", h(1)), dt.CommentBy("me", "User", h(3)), dt.CommentBy("me", "User", h(8)))
	myComment := dt.IssueCommentBy("me", "User", h(5))
	myThread := dt.ThreadBy(false, false, dt.CommentBy("me", "User", h(6)))
	for _, c := range []struct {
		name  string
		opts  [][]dt.Opt
		state State
		rank  int
	}{
		{"inline", [][]dt.Opt{
			{approveInline, devThread},
			{approveInline, devThread, myComment},
			{approveInline, devThread, myComment, myThread},
			{approveInline, devThreadMore, myComment, myThread},
		}, ApprovedInline, 3},
		{"plain", [][]dt.Opt{
			{approve},
			{approve, myComment},
			{approve, myComment, myThread},
		}, Approved, 4},
	} {
		for i, opts := range c.opts {
			it := Own([]domain.PR{mine(1, opts...)}, testRules)[0]
			if it.State != c.state || it.Rank != c.rank {
				t.Errorf("%s step %d: %s/%d, want %s/%d", c.name, i, it.State, it.Rank, c.state, c.rank)
			}
		}
	}
}

func TestOwn_HumanChangesRequestedBlocksApproval(t *testing.T) {
	pr := mine(1, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", "lgtm"),
		dt.ReviewBy("carol", "User", "CHANGES_REQUESTED", h(2), "a", ""))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
	if it.HumanApproved {
		t.Error("HumanApproved with a human CHANGES_REQUESTED")
	}
	quietBody := mine(2, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("carol", "User", "CHANGES_REQUESTED", h(2), "a", ""))
	wantOne(t, Own([]domain.PR{quietBody}, testRules), Replied, 5)
	botBlock := mine(3, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("codecov", "Bot", "CHANGES_REQUESTED", h(2), "a", ""))
	wantOne(t, Own([]domain.PR{botBlock}, testRules), Approved, 4)
}

func TestOwn_SameHumanApprovedThenChangesRequestedIsNotApproved(t *testing.T) {
	pr := mine(1, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("dev", "User", "CHANGES_REQUESTED", h(2), "a", ""))
	it := wantOne(t, Own([]domain.PR{pr}, testRules), Replied, 5)
	if it.HumanApproved {
		t.Error("HumanApproved after the same human requested changes")
	}
	again := mine(2, dt.ReviewBy("dev", "User", "CHANGES_REQUESTED", h(1), "a", ""),
		dt.ReviewBy("dev", "User", "APPROVED", h(2), "a", ""))
	wantOne(t, Own([]domain.PR{again}, testRules), Approved, 4)
}

func TestOwn_PendingAndZeroTimeReviewsIgnoredForApproval(t *testing.T) {
	pending := mine(1, dt.ReviewBy("dev", "User", "PENDING", h(1), "a", ""))
	zero := mine(2, dt.ReviewBy("dev", "User", "APPROVED", time.Time{}, "a", ""))
	for _, pr := range []domain.PR{pending, zero} {
		it := wantOne(t, Own([]domain.PR{pr}, testRules), Quiet, 6)
		if it.HumanApproved {
			t.Errorf("PR %d: HumanApproved from an unsubmitted review", pr.Number)
		}
	}
	zeroBlock := mine(3, dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("carol", "User", "CHANGES_REQUESTED", time.Time{}, "a", ""),
		dt.ReviewBy("dev", "User", "PENDING", h(2), "a", ""))
	wantOne(t, Own([]domain.PR{zeroBlock}, testRules), Approved, 4)
}

func TestOwn_BotApprovalIsNotHumanApproved(t *testing.T) {
	for _, by := range []dt.Opt{
		dt.ReviewBy("copilot-pull-request-reviewer", "Bot", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("bot-a", "User", "APPROVED", h(1), "a", ""),
		dt.ReviewBy("me", "User", "APPROVED", h(1), "a", ""),
	} {
		it := Own([]domain.PR{mine(1, by)}, testRules)[0]
		if it.HumanApproved || it.State == Approved || it.State == ApprovedInline {
			t.Errorf("state %s HumanApproved %v from a non-human approval", it.State, it.HumanApproved)
		}
	}
}

func TestOwn_NotApprovedKeepsOldRules(t *testing.T) {
	prs := []domain.PR{
		mine(1, dt.IssueCommentBy("dev", "User", h(1))),
		mine(2, dt.IssueCommentBy("bot-a", "User", h(1))),
		mine(3, dt.IssueCommentBy("dev", "User", h(1)), dt.IssueCommentBy("me", "User", h(2))),
		mine(4),
	}
	items := Own(prs, testRules)
	wantOrder(t, items, 1, 2, 3, 4)
	for i, want := range []struct {
		st   State
		rank int
	}{{ReplyHuman, 1}, {ReplyBot, 2}, {Replied, 5}, {Quiet, 6}} {
		if items[i].State != want.st || items[i].Rank != want.rank || items[i].HumanApproved {
			t.Errorf("PR %d: %s/%d approved %v, want %s/%d", items[i].PR.Number, items[i].State, items[i].Rank, items[i].HumanApproved, want.st, want.rank)
		}
	}
}

func TestOwn_RankOrderAcrossBuckets(t *testing.T) {
	approve := dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", "")
	prs := []domain.PR{
		mine(6, dt.CreatedAt(h(1))),
		mine(5, dt.CreatedAt(h(1)), dt.IssueCommentBy("dev", "User", h(1)), dt.IssueCommentBy("me", "User", h(2))),
		mine(41, dt.CreatedAt(h(5)), approve),
		mine(40, dt.CreatedAt(h(2)), approve),
		mine(31, dt.CreatedAt(h(6)), dt.ReviewInline("dev", "User", "APPROVED", h(1), "a", "", 1)),
		mine(30, dt.CreatedAt(h(3)), dt.ReviewInline("dev", "User", "APPROVED", h(1), "a", "", 1)),
		mine(2, dt.CreatedAt(h(1)), dt.IssueCommentBy("bot-a", "User", h(1))),
		mine(1, dt.CreatedAt(h(1)), dt.IssueCommentBy("dev", "User", h(1))),
	}
	items := Own(prs, testRules)
	wantOrder(t, items, 1, 2, 30, 31, 40, 41, 5, 6)
	for i, want := range []int{1, 2, 3, 3, 4, 4, 5, 6} {
		if items[i].Rank != want {
			t.Errorf("PR %d rank %d, want %d", items[i].PR.Number, items[i].Rank, want)
		}
	}
	tie := Own([]domain.PR{mine(9, dt.CreatedAt(h(1)), approve), mine(8, dt.CreatedAt(h(4)), approve)}, testRules)
	wantOrder(t, tie, 9, 8)
}
