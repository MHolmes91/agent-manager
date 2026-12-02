package classify

import (
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
)

// marked marks each of prs at at, with the head each has: pass the PR as it was when it was marked.
func marked(at time.Time, prs ...domain.PR) Rules {
	r := testRules
	r.Handled = func(pr domain.PR) Mark {
		for _, p := range prs {
			if p.Repo == pr.Repo && p.Number == pr.Number {
				return Mark{At: at, Head: p.HeadOID}
			}
		}
		return Mark{}
	}
	return r
}

// suggested is an others' PR whose latest activity is a bot's "Suggest approval" comment at h(3).
func suggested(opts ...dt.Opt) domain.PR {
	base := []dt.Opt{dt.RequestUser("me"), dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", "nit"),
		dt.IssueCommentBy("alice", "User", h(2)),
		dt.IssueCommentBy("bot-a", "Bot", h(3))}
	return dt.PR("o/r", 1, append(base, opts...)...)
}

func TestLatestActivity_NewestOfReviewsCommentsThreadsAndCommits(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.CommitAt("a", h(1), 1), dt.CommitAt("m", h(9), 2),
		dt.ReviewBy("dev", "User", "COMMENTED", h(2), "a", ""),
		dt.IssueCommentBy("dev", "User", h(3)),
		dt.ThreadBy(false, false, dt.CommentBy("dev", "User", h(5))),
		dt.ReviewBy("me", "User", "PENDING", h(8), "a", ""))
	if got := LatestActivity(pr); !got.Equal(h(5)) {
		t.Errorf("LatestActivity %v, want the thread comment at %v (pending reviews and merge commits do not count)", got, h(5))
	}
}

func TestOthers_BotCommentMarkedIsHandled(t *testing.T) {
	pr := suggested()
	if got := LatestActivity(pr); !got.Equal(h(3)) {
		t.Fatalf("LatestActivity %v, want %v", got, h(3))
	}
	it := wantOne(t, Others([]domain.PR{pr}, marked(h(3), pr)), Handled, 11)
	if !it.HandledAt.Equal(h(3)) {
		t.Errorf("HandledAt %v, want %v", it.HandledAt, h(3))
	}
}

func TestOthers_NoMarkUnchanged(t *testing.T) {
	pr := suggested()
	wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
	other := dt.PR("o/r", 2, dt.RequestUser("me"))
	wantOne(t, Others([]domain.PR{pr}, marked(h(3), other)), AwaitingHuman, 1)
}

func TestOthers_ActivityAfterMarkEndsHandled(t *testing.T) {
	cases := []struct {
		name string
		opt  dt.Opt
		want State
	}{
		{"human comment", dt.IssueCommentBy("alice", "User", h(4)), AwaitingHuman},
		{"bot comment", dt.IssueCommentBy("bot-a", "Bot", h(4)), AwaitingBot},
		{"review", dt.ReviewBy("dev", "User", "COMMENTED", h(4), "a", ""), AwaitingHuman},
		{"thread comment", dt.ThreadBy(false, false, dt.CommentBy("bot-a", "Bot", h(4))), AwaitingBot},
		{"commit", dt.CommitAt("b", h(4), 1), AwaitingHuman},
		{"my comment", dt.IssueCommentBy("me", "User", h(4)), WaitingOnAuthor},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pr := suggested(c.opt)
			it := wantOne(t, Others([]domain.PR{pr}, marked(h(3), pr)), c.want, othersRank[c.want])
			if c.want == AwaitingHuman || c.want == AwaitingBot {
				if n := it.HumanResponses + it.BotResponses + it.NewCommits; n != 1 {
					t.Errorf("counted %d new, want only the one after the mark", n)
				}
			}
		})
	}
}

func TestOthers_UntouchedMarkedThenNewCommentAwaits(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.RequestUser("me"), dt.CommitAt("a", h(0), 1),
		dt.IssueCommentBy("bot-a", "Bot", h(1)))
	wantOne(t, Others([]domain.PR{pr}, marked(h(1), pr)), Handled, 11)
	pr = dt.PR("o/r", 1, dt.RequestUser("me"), dt.CommitAt("a", h(0), 1),
		dt.IssueCommentBy("bot-a", "Bot", h(1)), dt.IssueCommentBy("alice", "User", h(2)))
	wantOne(t, Others([]domain.PR{pr}, marked(h(1), pr)), AwaitingHuman, 1)
}

func TestOthers_HandledBeatsApprovedAndWaiting(t *testing.T) {
	approved := dt.PR("o/r", 1, dt.RequestUser("me"), dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""))
	wantOne(t, Others([]domain.PR{approved}, testRules), Approved, 9)
	wantOne(t, Others([]domain.PR{approved}, marked(h(1), approved)), Handled, 11)

	waiting := dt.PR("o/r", 2, dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(1), "a", ""))
	wantOne(t, Others([]domain.PR{waiting}, testRules), WaitingOnAuthor, 10)
	wantOne(t, Others([]domain.PR{waiting}, marked(h(1), waiting)), Handled, 11)
}

func TestOthers_HandledRanksLast(t *testing.T) {
	handled := suggested()
	waiting := dt.PR("o/r", 2, dt.CommitAt("a", h(0), 1),
		dt.ReviewBy("me", "User", "CHANGES_REQUESTED", h(1), "a", ""))
	fresh := dt.PR("o/r", 3, dt.RequestUser("me"))
	wantOrder(t, Others([]domain.PR{handled, waiting, fresh}, marked(h(3), handled)), 3, 2, 1)
}

// ownSuggested is my PR whose latest activity is a bot's comment at h(3) after a human's thread.
func ownSuggested(opts ...dt.Opt) domain.PR {
	base := []dt.Opt{dt.CommitAt("a", h(0), 1),
		dt.ThreadBy(false, false, dt.CommentBy("dev", "User", h(1))),
		dt.IssueCommentBy("bot-a", "Bot", h(3))}
	return mine(1, append(base, opts...)...)
}

func TestOwn_BotCommentMarkedIsHandled(t *testing.T) {
	pr := ownSuggested()
	wantOne(t, Own([]domain.PR{pr}, testRules), ReplyHuman, 1)
	it := wantOne(t, Own([]domain.PR{pr}, marked(h(3), pr)), Handled, 7)
	if !it.HandledAt.Equal(h(3)) {
		t.Errorf("HandledAt %v, want %v", it.HandledAt, h(3))
	}
}

func TestOwn_ActivityAfterMarkEndsHandled(t *testing.T) {
	cases := []struct {
		name string
		opt  dt.Opt
		want State
	}{
		{"human comment", dt.IssueCommentBy("dev", "User", h(4)), ReplyHuman},
		{"bot comment", dt.IssueCommentBy("bot-a", "Bot", h(4)), ReplyBot},
		{"review", dt.ReviewBy("dev", "User", "COMMENTED", h(4), "a", "why?"), ReplyHuman},
		{"thread comment", dt.ThreadBy(false, false, dt.CommentBy("bot-a", "Bot", h(4))), ReplyBot},
		{"commit", dt.CommitAt("b", h(4), 1), Replied},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pr := ownSuggested(c.opt)
			it := wantOne(t, Own([]domain.PR{pr}, marked(h(3), pr)), c.want, ownRank[c.want])
			if n := it.HumanResponses + it.BotResponses; c.want != Replied && n != 1 {
				t.Errorf("counted %d unreplied, want only the one after the mark", n)
			}
		})
	}
}

func TestOwn_HandledBeatsApproved(t *testing.T) {
	pr := mine(1, dt.CommitAt("a", h(0), 1), dt.ReviewBy("dev", "User", "APPROVED", h(1), "a", ""))
	wantOne(t, Own([]domain.PR{pr}, testRules), Approved, 4)
	wantOne(t, Own([]domain.PR{pr}, marked(h(1), pr)), Handled, 7)
}

func TestOwn_NoMarkUnchangedAndHandledRanksLast(t *testing.T) {
	handled := ownSuggested()
	quiet := mine(2, dt.CommitAt("a", h(0), 1))
	wantOrder(t, Own([]domain.PR{handled, quiet}, testRules), 1, 2)
	wantOrder(t, Own([]domain.PR{handled, quiet}, marked(h(3), handled)), 2, 1)
}

func TestLatestActivity_CountsForcePushes(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.CommitAt("a", h(1), 1), dt.ForcePushAt(h(4)))
	if got := LatestActivity(pr); !got.Equal(h(4)) {
		t.Errorf("LatestActivity %v, want the force push at %v", got, h(4))
	}
}

// rebased is an others' PR I reviewed at a, rewritten to b: b is committed at h(2), before the mark
// at h(3) on the bot's comment, and force pushed at h(4), after it.
func TestOthers_ForcePushAfterMarkEndsHandled(t *testing.T) {
	before := suggested(dt.Head("a"))
	after := dt.PR("o/r", 1, dt.RequestUser("me"), dt.Head("b"), dt.CommitAt("b", h(2), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", "nit"),
		dt.IssueCommentBy("alice", "User", h(2)),
		dt.IssueCommentBy("bot-a", "Bot", h(3)),
		dt.ForcePushAt(h(4)))
	wantOne(t, Others([]domain.PR{before}, marked(h(3), before)), Handled, 11)
	it := wantOne(t, Others([]domain.PR{after}, marked(h(3), before)), AwaitingHuman, 1)
	if it.NewCommits != 1 {
		t.Errorf("NewCommits %d, want 1 for the force push", it.NewCommits)
	}
}

func TestOthers_CommitDatedBeforeMarkPushedAfterEndsHandled(t *testing.T) {
	before := suggested(dt.Head("a"))
	after := suggested(dt.Head("b"), dt.CommitAt("b", h(2), 1))
	if got := LatestActivity(after); got.After(h(3)) {
		t.Fatalf("LatestActivity %v: the commit must be dated before the mark", got)
	}
	it := wantOne(t, Others([]domain.PR{after}, marked(h(3), before)), AwaitingHuman, 1)
	if it.NewCommits != 1 {
		t.Errorf("NewCommits %d, want 1 for b", it.NewCommits)
	}
}

func TestOthers_ForcePushBeforeMarkThenPushAfterAwaits(t *testing.T) {
	opts := []dt.Opt{dt.RequestUser("me"), dt.CommitAt("b", h(2), 1), dt.ForcePushAt(h(2)),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", "nit"),
		dt.IssueCommentBy("bot-a", "Bot", h(3))}
	before := dt.PR("o/r", 1, append(opts, dt.Head("b"))...)
	after := dt.PR("o/r", 1, append(opts, dt.Head("c"), dt.CommitAt("c", h(4), 1))...)
	wantOne(t, Others([]domain.PR{before}, marked(h(3), before)), Handled, 11)
	it := wantOne(t, Others([]domain.PR{after}, marked(h(3), before)), AwaitingHuman, 1)
	if it.NewCommits != 1 {
		t.Errorf("NewCommits %d, want 1 for c", it.NewCommits)
	}
}

func TestOthers_PushAfterAForcePushBeforeMyTouchCounts(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.CommitAt("b", h(0), 1), dt.ForcePushAt(h(0)),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "gone", ""),
		dt.CommitAt("c", h(2), 1))
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
	if it.NewCommits != 1 {
		t.Errorf("NewCommits %d, want 1 for c", it.NewCommits)
	}
}

func TestOwn_HeadMovedAfterMarkEndsHandled(t *testing.T) {
	before := ownSuggested(dt.Head("a"))
	after := ownSuggested(dt.Head("b"), dt.CommitAt("b", h(2), 1))
	wantOne(t, Own([]domain.PR{before}, marked(h(3), before)), Handled, 7)
	wantOne(t, Own([]domain.PR{after}, marked(h(3), before)), Replied, 5)
}

func TestHandled_MarkWithoutHeadKeepsTheDateRule(t *testing.T) {
	legacy := suggested()
	moved := suggested(dt.Head("b"), dt.CommitAt("b", h(2), 1))
	wantOne(t, Others([]domain.PR{moved}, marked(h(3), legacy)), Handled, 11)
}

func TestOthers_RebaseAfterMyReviewCountsItsCommitsOnce(t *testing.T) {
	pr := dt.PR("o/r", 1, dt.CommitAt("b1", h(2), 1), dt.CommitAt("b2", h(2), 1), dt.CommitAt("b3", h(2), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""),
		dt.ForcePushAt(h(3)))
	it := wantOne(t, Others([]domain.PR{pr}, testRules), AwaitingHuman, 1)
	if it.NewCommits != 3 {
		t.Errorf("NewCommits %d, want 3: the rebased commits, not the force push on top", it.NewCommits)
	}
	old := dt.PR("o/r", 2, dt.CommitAt("b1", h(0), 1),
		dt.ReviewBy("me", "User", "COMMENTED", h(1), "a", ""),
		dt.ForcePushAt(h(3)))
	if it := wantOne(t, Others([]domain.PR{old}, testRules), AwaitingHuman, 1); it.NewCommits != 1 {
		t.Errorf("NewCommits %d, want 1 for the force push when no commit is dated after my touch", it.NewCommits)
	}
}

func TestOthers_ForcePushBackToTheMarkedHeadStaysHandled(t *testing.T) {
	before := suggested(dt.Head("a"))
	back := suggested(dt.Head("a"), dt.ForcePushAt(h(4)), dt.ForcePushAt(h(5)))
	wantOne(t, Others([]domain.PR{back}, marked(h(3), before)), Handled, 11)
	commented := suggested(dt.Head("a"), dt.ForcePushAt(h(4)), dt.IssueCommentBy("alice", "User", h(5)))
	wantOne(t, Others([]domain.PR{commented}, marked(h(3), before)), AwaitingHuman, 1)
}
