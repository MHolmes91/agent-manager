package classify

import (
	"sort"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

var ownRank = map[State]int{
	ReplyHuman:     1,
	ReplyBot:       2,
	ApprovedInline: 3,
	Approved:       4,
	Replied:        5,
	Quiet:          6,
	Handled:        7,
}

func Own(prs []domain.PR, r Rules) []Item {
	var items []Item
	for _, pr := range prs {
		if r.IsMe(pr.Author) {
			items = append(items, classifyOwn(pr, r))
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return lessOwn(items[i], items[j]) })
	return items
}

// verdicts maps each human reviewer (lower-case login) to the state of their latest submitted
// APPROVED, CHANGES_REQUESTED or DISMISSED review. A COMMENTED review leaves an earlier
// verdict standing, as on GitHub. withMe decides whether my own reviews count.
func verdicts(pr domain.PR, r Rules, withMe bool) map[string]string {
	type verdict struct {
		state string
		at    time.Time
	}
	latest := map[string]verdict{}
	for _, rv := range pr.Reviews {
		if !submitted(rv) || r.IsBot(rv.Author) || (!withMe && r.IsMe(rv.Author)) {
			continue
		}
		switch rv.State {
		case "APPROVED", "CHANGES_REQUESTED", "DISMISSED":
		default:
			continue
		}
		k := strings.ToLower(rv.Author.Login)
		if v, ok := latest[k]; !ok || !rv.At.Before(v.at) {
			latest[k] = verdict{rv.State, rv.At}
		}
	}
	out := make(map[string]string, len(latest))
	for k, v := range latest {
		out[k] = v.state
	}
	return out
}

// approval returns the humans whose latest verdict is APPROVED, and whether any human's latest
// verdict is CHANGES_REQUESTED.
func approval(pr domain.PR, r Rules, withMe bool) (approvers map[string]bool, blocked bool) {
	approvers = map[string]bool{}
	for login, st := range verdicts(pr, r, withMe) {
		switch st {
		case "APPROVED":
			approvers[login] = true
		case "CHANGES_REQUESTED":
			blocked = true
		}
	}
	return approvers, blocked
}

func inline(pr domain.PR, approvers map[string]bool) bool {
	for _, th := range pr.Threads {
		if len(th.Comments) > 0 && approvers[strings.ToLower(th.Comments[0].Author.Login)] {
			return true
		}
	}
	for _, rv := range pr.Reviews {
		if submitted(rv) && rv.State == "APPROVED" && rv.InlineComments > 0 && approvers[strings.ToLower(rv.Author.Login)] {
			return true
		}
	}
	return false
}

func classifyOwn(pr domain.PR, r Rules) Item {
	it := Item{PR: pr}
	approvers, blocked := approval(pr, r, false)
	approved := len(approvers) > 0 && !blocked
	it.HumanApproved = approved
	it.Inline = approved && inline(pr, approvers)
	if at, ok := r.handled(pr); ok {
		it.State, it.Rank, it.HandledAt = Handled, ownRank[Handled], at
		return it
	}

	mark := r.mark(pr).At
	mine := mark
	later := func(t time.Time) {
		if t.After(mine) {
			mine = t
		}
	}
	for _, rv := range pr.Reviews {
		if submitted(rv) && r.IsMe(rv.Author) {
			later(rv.At)
		}
	}
	for _, c := range pr.Comments {
		if r.IsMe(c.Author) {
			later(c.At)
		}
	}
	for _, th := range pr.Threads {
		for _, c := range th.Comments {
			if r.IsMe(c.Author) {
				later(c.At)
			}
		}
	}
	for _, c := range NonMergeCommits(pr.Commits) {
		later(c.At)
	}

	var oldestHuman, oldestBot time.Time
	hasResponses := false
	// On an approved PR bots never block, and an approver's own top-level text never owes a
	// reply; a human thread still does.
	unreplied := func(a domain.Author, at time.Time, thread bool) bool {
		bot := r.IsBot(a)
		if approved && (bot || (!thread && approvers[strings.ToLower(a.Login)])) {
			return false
		}
		if bot {
			it.BotResponses++
			if oldestBot.IsZero() || at.Before(oldestBot) {
				oldestBot = at
			}
		} else {
			it.HumanResponses++
			if oldestHuman.IsZero() || at.Before(oldestHuman) {
				oldestHuman = at
			}
		}
		if at.After(it.LastResponse) {
			it.LastResponse = at
		}
		return true
	}

	for _, rv := range pr.Reviews {
		if !submitted(rv) || r.IsMe(rv.Author) {
			continue
		}
		if rv.Body == "" {
			if rv.State == "APPROVED" || rv.State == "CHANGES_REQUESTED" {
				hasResponses = true
			}
			continue
		}
		hasResponses = true
		if rv.At.After(mine) {
			unreplied(rv.Author, rv.At, false)
		}
	}
	for _, c := range pr.Comments {
		if r.IsMe(c.Author) {
			continue
		}
		hasResponses = true
		if c.At.After(mine) {
			unreplied(c.Author, c.At, false)
		}
	}
	for _, th := range pr.Threads {
		for _, c := range th.Comments {
			if !r.IsMe(c.Author) {
				hasResponses = true
			}
		}
		if th.Resolved || len(th.Comments) == 0 {
			continue
		}
		last := th.Comments[len(th.Comments)-1]
		if r.IsMe(last.Author) || !last.At.After(mark) {
			continue
		}
		if unreplied(last.Author, last.At, true) && th.Outdated {
			it.OutdatedUnreplied++
		}
	}

	switch {
	case it.HumanResponses > 0:
		it.State, it.OldestUnreplied = ReplyHuman, oldestHuman
	case it.BotResponses > 0:
		it.State, it.OldestUnreplied = ReplyBot, oldestBot
	case approved && it.Inline:
		it.State = ApprovedInline
	case approved:
		it.State = Approved
	case hasResponses:
		it.State = Replied
	default:
		it.State = Quiet
	}
	it.Rank = ownRank[it.State]
	return it
}

func lessOwn(a, b Item) bool {
	if a.Rank != b.Rank {
		return a.Rank < b.Rank
	}
	if a.Rank <= ownRank[ReplyBot] && !a.OldestUnreplied.Equal(b.OldestUnreplied) {
		return a.OldestUnreplied.Before(b.OldestUnreplied)
	}
	if a.Rank > ownRank[ReplyBot] && !a.PR.CreatedAt.Equal(b.PR.CreatedAt) {
		return a.PR.CreatedAt.Before(b.PR.CreatedAt)
	}
	return lessPR(a.PR, b.PR)
}
