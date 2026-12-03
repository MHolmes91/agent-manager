package classify

import (
	"sort"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

type State string

const (
	AwaitingHuman    State = "awaiting_human"
	AwaitingBot      State = "awaiting_bot"
	AwaitingApproved State = "awaiting_approved"
	Started          State = "started"
	NewDirect        State = "new_direct"
	NewTeam          State = "new_team"
	NewSeen          State = "new_seen"
	NotRequested     State = "not_requested"
	ReplyHuman       State = "reply_human"
	ReplyBot         State = "reply_bot"
	ApprovedInline   State = "approved_inline"
	Approved         State = "approved"
	Replied          State = "replied"
	Quiet            State = "quiet"
	WaitingOnAuthor  State = "waiting_on_author"
	Handled          State = "handled"
)

// States lists every state either list shows, in display order: the others' states, then my own
// (Approved, shared by both, once), then WaitingOnAuthor, then Handled, which both lists show last.
func States() []State {
	return []State{
		AwaitingHuman, AwaitingBot, AwaitingApproved, Started,
		NewDirect, NewTeam, NewSeen, NotRequested,
		ReplyHuman, ReplyBot, ApprovedInline, Approved,
		Replied, Quiet, WaitingOnAuthor, Handled,
	}
}

type Item struct {
	PR                domain.PR
	State             State
	Rank              int
	HumanResponses    int
	BotResponses      int
	NewCommits        int
	LastResponse      time.Time
	MyReview          string
	BotAuthored       bool
	OldestUnreplied   time.Time
	OutdatedUnreplied int
	HumanApproved     bool
	Inline            bool
	SessionLive       bool
	// HandledAt is the PR's handled mark, set on a Handled item.
	HandledAt time.Time
}

var othersRank = map[State]int{
	AwaitingHuman:    1,
	AwaitingBot:      2,
	AwaitingApproved: 3,
	Started:          4,
	NewDirect:        5,
	NewTeam:          6,
	NewSeen:          7,
	NotRequested:     8,
	Approved:         9,
	WaitingOnAuthor:  10,
	Handled:          11,
}

func Others(prs []domain.PR, r Rules) []Item {
	var items []Item
	for _, pr := range prs {
		if it, ok := classifyOther(pr, r); ok {
			items = append(items, it)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return lessOthers(items[i], items[j]) })
	return items
}

func classifyOther(pr domain.PR, r Rules) (Item, bool) {
	if pr.IsDraft || r.IsMe(pr.Author) {
		return Item{}, false
	}
	it := Item{PR: pr, BotAuthored: r.IsBot(pr.Author)}

	touch, touched := lastTouch(pr, r)
	rev, hasRev := latestReview(pr, r)
	if hasRev {
		it.MyReview = rev.State
	}
	if at, ok := r.handled(pr); ok {
		it.State, it.Rank, it.HandledAt = Handled, othersRank[Handled], at
		return it, true
	}
	// A superseded mark still counts as a touch, so only what follows it is new.
	mark := r.mark(pr)
	markTouch := !mark.At.IsZero() && !mark.At.Before(touch)
	if mark.At.After(touch) {
		touch, touched = mark.At, true
	}
	approved := othersApproved(pr, r)

	if !touched {
		state, ok := newState(pr, r)
		switch {
		case !ok && !r.ShowAll[pr.Repo]:
			return Item{}, false
		case approved:
			state = Approved
		case !ok:
			state = NotRequested
		case anotherDev(pr, r):
			state = NewSeen
		}
		it.State, it.Rank = state, othersRank[state]
		return it, true
	}

	each := func(a domain.Author, at time.Time) {
		if r.IsMe(a) || !at.After(touch) {
			return
		}
		if r.IsBot(a) {
			it.BotResponses++
		} else {
			it.HumanResponses++
		}
		if at.After(it.LastResponse) {
			it.LastResponse = at
		}
	}
	for _, rv := range pr.Reviews {
		if submitted(rv) {
			each(rv.Author, rv.At)
		}
	}
	for _, c := range pr.Comments {
		each(c.Author, c.At)
	}
	for _, th := range pr.Threads {
		for _, c := range th.Comments {
			each(c.Author, c.At)
		}
	}

	var n int
	var last time.Time
	switch {
	case markTouch && mark.Head != "":
		n, last = sinceHead(pr, mark)
	case markTouch:
		n, last = newCommits(pr, rev, hasRev, touch, mark.At)
	default:
		n, last = newCommits(pr, rev, hasRev, touch, time.Time{})
	}
	it.NewCommits = n
	if last.After(it.LastResponse) {
		it.LastResponse = last
	}

	if it.HumanResponses+it.BotResponses+it.NewCommits == 0 {
		it.State = WaitingOnAuthor
		if approved {
			it.State = Approved
		}
		it.Rank = othersRank[it.State]
		return it, true
	}
	switch {
	case hasRev && rev.State == "APPROVED":
		it.State = AwaitingApproved
	case it.HumanResponses > 0 || it.NewCommits > 0:
		it.State = AwaitingHuman
	default:
		it.State = AwaitingBot
	}
	it.Rank = othersRank[it.State]
	return it, true
}

// othersApproved is the APPROVED reading: GitHub's decision or a human's latest verdict approves,
// and no human's latest verdict requests changes; here my own reviews count as a human's.
func othersApproved(pr domain.PR, r Rules) bool {
	approvers, blocked := approval(pr, r, true)
	return (len(approvers) > 0 || pr.ReviewDecision == "APPROVED") && !blocked
}

func newState(pr domain.PR, r Rules) (State, bool) {
	if len(pr.Requests) == 0 {
		return NewTeam, true
	}
	team := false
	for _, rq := range pr.Requests {
		if rq.User != "" && r.Login != "" && strings.EqualFold(rq.User, r.Login) {
			return NewDirect, true
		}
		if rq.TeamSlug != "" && r.teamMatches(rq) {
			team = true
		}
	}
	return NewTeam, team
}

func (r Rules) teamMatches(rq domain.Request) bool {
	full := rq.TeamOrg + "/" + rq.TeamSlug
	for _, t := range r.Teams {
		if strings.EqualFold(t, full) {
			return true
		}
	}
	return false
}

func lastTouch(pr domain.PR, r Rules) (time.Time, bool) {
	var at time.Time
	found := false
	note := func(t time.Time) {
		if !found || t.After(at) {
			at, found = t, true
		}
	}
	for _, rv := range pr.Reviews {
		if submitted(rv) && r.IsMe(rv.Author) {
			note(rv.At)
		}
	}
	for _, c := range pr.Comments {
		if r.IsMe(c.Author) {
			note(c.At)
		}
	}
	for _, th := range pr.Threads {
		for _, c := range th.Comments {
			if r.IsMe(c.Author) {
				note(c.At)
			}
		}
	}
	return at, found
}

func latestReview(pr domain.PR, r Rules) (domain.Review, bool) {
	var best domain.Review
	found := false
	for _, rv := range pr.Reviews {
		if submitted(rv) && r.IsMe(rv.Author) && (!found || rv.At.After(best.At)) {
			best, found = rv, true
		}
	}
	return best, found
}

// newCommits counts the commits since my touch; none at or before floor counts, which is the date
// of a mark saved without its head.
func newCommits(pr domain.PR, rev domain.Review, hasRev bool, touch, floor time.Time) (int, time.Time) {
	var n int
	var last time.Time
	count := func(t time.Time) {
		if !t.After(floor) {
			return
		}
		n++
		if t.After(last) {
			last = t
		}
	}
	idx := -1
	if hasRev {
		for i, c := range pr.Commits {
			if c.OID == rev.CommitOID {
				idx = i
				break
			}
		}
	}
	switch {
	case idx >= 0:
		for _, c := range NonMergeCommits(pr.Commits[idx+1:]) {
			count(c.At)
		}
	case hasRev:
		// A rebase's commits and its force push are one change: the push counts only when no
		// commit is dated after my touch.
		for _, c := range NonMergeCommits(pr.Commits) {
			if c.At.After(touch) {
				count(c.At)
			}
		}
		if n == 0 {
			for _, fp := range pr.ForcePushes {
				if fp.After(touch) {
					count(fp)
				}
			}
		}
	default:
		for _, c := range NonMergeCommits(pr.Commits) {
			if c.At.After(touch) {
				count(c.At)
			}
		}
	}
	return n, last
}

// sinceHead counts the commits pushed since the mark's head: those after it in the PR, or, when a
// force push rewrote it away, the non-merge commits dated after the last force push, else the
// force pushes since the mark. Commit dates alone miss a commit made before the mark and pushed
// after it.
func sinceHead(pr domain.PR, m Mark) (int, time.Time) {
	if !m.moved(pr) {
		return 0, time.Time{}
	}
	var n int
	var last time.Time
	count := func(t time.Time) {
		n++
		if t.After(last) {
			last = t
		}
	}
	for i, c := range pr.Commits {
		if c.OID == m.Head {
			for _, c := range NonMergeCommits(pr.Commits[i+1:]) {
				count(c.At)
			}
			return n, last
		}
	}
	var lastFP time.Time
	for _, fp := range pr.ForcePushes {
		if fp.After(lastFP) {
			lastFP = fp
		}
	}
	for _, c := range NonMergeCommits(pr.Commits) {
		if c.At.After(lastFP) {
			count(c.At)
		}
	}
	if n == 0 {
		for _, fp := range pr.ForcePushes {
			if fp.After(m.At) {
				count(fp)
			}
		}
	}
	return n, last
}

func anotherDev(pr domain.PR, r Rules) bool {
	other := func(a domain.Author) bool {
		return !r.IsMe(a) && !strings.EqualFold(a.Login, pr.Author.Login) && !r.IsBot(a)
	}
	for _, rv := range pr.Reviews {
		if submitted(rv) && other(rv.Author) {
			return true
		}
	}
	for _, c := range pr.Comments {
		if other(c.Author) {
			return true
		}
	}
	for _, th := range pr.Threads {
		for _, c := range th.Comments {
			if other(c.Author) {
				return true
			}
		}
	}
	return false
}

func submitted(rv domain.Review) bool {
	return rv.State != "PENDING" && !rv.At.IsZero()
}

func lessOthers(a, b Item) bool {
	if a.Rank != b.Rank {
		return a.Rank < b.Rank
	}
	if a.BotAuthored != b.BotAuthored {
		return !a.BotAuthored
	}
	switch a.State {
	case AwaitingApproved:
		ah, bh := a.HumanResponses+a.NewCommits > 0, b.HumanResponses+b.NewCommits > 0
		if ah != bh {
			return ah
		}
		fallthrough
	case AwaitingHuman, AwaitingBot:
		if !a.LastResponse.Equal(b.LastResponse) {
			return a.LastResponse.After(b.LastResponse)
		}
	case Started:
		if a.SessionLive != b.SessionLive {
			return a.SessionLive
		}
		fallthrough
	default:
		if a.State == NewTeam {
			ar, br := len(a.PR.Requests) > 0, len(b.PR.Requests) > 0
			if ar != br {
				return ar
			}
		}
		if !a.PR.CreatedAt.Equal(b.PR.CreatedAt) {
			return a.PR.CreatedAt.Before(b.PR.CreatedAt)
		}
	}
	return lessPR(a.PR, b.PR)
}

func lessPR(a, b domain.PR) bool {
	if a.Repo != b.Repo {
		return a.Repo < b.Repo
	}
	return a.Number < b.Number
}

type Reviewer struct {
	Login string
	Bot   bool
}

// SentLogin is the login as the re-request sends it: a Bot account takes the [bot] suffix.
func (r Reviewer) SentLogin() string {
	if r.Bot && !strings.HasSuffix(r.Login, "[bot]") {
		return r.Login + "[bot]"
	}
	return r.Login
}

type ReReviewMode int

const (
	ReReviewHumans ReReviewMode = iota
	ReReviewHumansAndBots
	ReReviewBots
)

func (m ReReviewMode) String() string {
	switch m {
	case ReReviewHumansAndBots:
		return "humans+bots"
	case ReReviewBots:
		return "bots only"
	}
	return "humans"
}

// ReReviewTargets are the reviewers who already left a review, without me, the author and ghost,
// filtered by mode.
func ReReviewTargets(pr domain.PR, rules Rules, mode ReReviewMode) []Reviewer {
	var out []Reviewer
	seen := map[string]bool{}
	for _, rv := range pr.Reviews {
		a := rv.Author
		key := strings.ToLower(a.Login)
		switch {
		case a.Login == "", key == "ghost", seen[key]:
			continue
		case rules.IsMe(a), strings.EqualFold(a.Login, pr.Author.Login):
			continue
		case rules.IsBot(a) && mode == ReReviewHumans, !rules.IsBot(a) && mode == ReReviewBots:
			continue
		}
		seen[key] = true
		out = append(out, Reviewer{Login: a.Login, Bot: a.Type == "Bot"})
	}
	return out
}
