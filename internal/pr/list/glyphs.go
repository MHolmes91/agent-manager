package list

import (
	"github.com/charmbracelet/x/ansi"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

// SessionState is the state of the session linked to a PR; the zero value means none.
type SessionState int

const (
	SessionNone SessionState = iota
	SessionLive
	SessionWorking
	SessionWaiting
	SessionIdle
	SessionDead
	SessionArchived
)

type badgeKind int

const (
	badgeBot badgeKind = iota
	badgeDraft
	badgeApproved
	badgeChanges
	badgeCommented
	badgeChecksOK
	badgeChecksBad
	badgeChecksRun
	badgeQueue
	badgeConflict
	badgeHidden
)

type glyph struct{ emoji, ascii string }

func (g glyph) pick(emoji bool) string {
	if emoji {
		return g.emoji
	}
	return g.ascii
}

var stateGlyphs = map[classify.State]glyph{
	classify.AwaitingHuman:    {"⏱️", "[W]"},
	classify.AwaitingBot:      {"⏱️🤖", "[Wb]"},
	classify.AwaitingApproved: {"⏱️✅", "[Wa]"},
	classify.Started:          {"🚧", "[S]"},
	classify.NewDirect:        {"❗", "[!]"},
	classify.NewTeam:          {"✨", "[*]"},
	classify.NewSeen:          {"👀", "[s]"},
	classify.NotRequested:     {"🌐", "[n]"},
	classify.ReplyHuman:       {"💬", "[r]"},
	classify.ReplyBot:         {"💬🤖", "[rb]"},
	classify.ApprovedInline:   {"✅💬", "[Ai]"},
	classify.Approved:         {"✅", "[A]"},
	classify.Replied:          {"🔁", "[ok]"},
	classify.Quiet:            {"🔇", "[-]"},
	classify.WaitingOnAuthor:  {"⏳", "[au]"},
	classify.Handled:          {"🏁", "[d]"},
}

var stateNames = map[classify.State]string{
	classify.AwaitingHuman:    "AWAITING (human)",
	classify.AwaitingBot:      "AWAITING (bot)",
	classify.AwaitingApproved: "AWAITING (approved)",
	classify.Started:          "STARTED",
	classify.NewDirect:        "NEW (direct)",
	classify.NewTeam:          "NEW (team or no requests)",
	classify.NewSeen:          "NEW (seen)",
	classify.NotRequested:     "NOT REQUESTED",
	classify.ReplyHuman:       "REPLY (human)",
	classify.ReplyBot:         "REPLY (bot)",
	classify.ApprovedInline:   "APPROVED WITH INLINE COMMENTS",
	classify.Approved:         "APPROVED",
	classify.Replied:          "REPLIED",
	classify.Quiet:            "QUIET",
	classify.WaitingOnAuthor:  "WAITING ON AUTHOR",
	classify.Handled:          "HANDLED",
}

var sessionGlyphs = map[SessionState]glyph{
	SessionLive:     {"🔧", "w"},
	SessionWorking:  {"🔧", "w"},
	SessionWaiting:  {"✋", "h"},
	SessionIdle:     {"💤", "z"},
	SessionDead:     {"🪦", "x"},
	SessionArchived: {"📁", "a"},
	SessionNone:     {"➕", "[+]"},
}

var badgeGlyphs = map[badgeKind]glyph{
	badgeBot:       {"🤖", "B"},
	badgeDraft:     {"📝", "D"},
	badgeApproved:  {"✅", "A"},
	badgeChanges:   {"❌", "X"},
	badgeCommented: {"💭", "C"},
	badgeChecksOK:  {"🟢", "+"},
	badgeChecksBad: {"🔴", "F"},
	badgeChecksRun: {"🟡", "~"},
	badgeQueue:     {"📦", "Q"},
	badgeConflict:  {"⚠", "M"},
	badgeHidden:    {"🔕", "H"},
}

func icon(state classify.State, emoji bool) string { return stateGlyphs[state].pick(emoji) }

// StateName is the state's group header name, its raw value for a state the table lacks.
func StateName(state classify.State) string {
	if name := stateNames[state]; name != "" {
		return name
	}
	return string(state)
}

func sessionIcon(s SessionState, emoji bool) string { return sessionGlyphs[s].pick(emoji) }

// SessionIcon is the session's glyph as the rows draw it.
func SessionIcon(s SessionState, emoji bool) string { return sessionIcon(s, emoji) }

// SessionWord is prr's word for the session's state.
func SessionWord(s SessionState) string {
	switch s {
	case SessionWorking:
		return "working"
	case SessionWaiting:
		return "waiting on you"
	case SessionIdle:
		return "idle"
	case SessionDead:
		return "dead"
	case SessionArchived:
		return "archived"
	case SessionNone:
		return "none"
	}
	return "running"
}

func badge(b badgeKind, emoji bool) string { return badgeGlyphs[b].pick(emoji) }

func stateColumnWidth(emoji bool) int {
	w := 0
	for _, g := range stateGlyphs {
		w = max(w, ansi.StringWidth(g.pick(emoji)))
	}
	return w
}

// checkBadges is a row's badges after its session glyph.
func checkBadges(it classify.Item, emoji bool) string {
	var out string
	add := func(b badgeKind) { out += badge(b, emoji) }
	if it.BotAuthored {
		add(badgeBot)
	}
	if it.PR.IsDraft {
		add(badgeDraft)
	}
	switch it.MyReview {
	case "APPROVED":
		add(badgeApproved)
	case "CHANGES_REQUESTED":
		add(badgeChanges)
	case "COMMENTED":
		add(badgeCommented)
	}
	if p := it.PR; p.InMergeQueue {
		// The merge group runs its own checks, so the head's rollup is stale here.
		add(badgeQueue)
		switch domain.QueueCI(p) {
		case "success":
			add(badgeChecksOK)
		case "pending":
			add(badgeChecksRun)
		default:
			add(badgeChecksBad)
		}
		return out
	}
	switch p := it.PR; p.ChecksState {
	case "SUCCESS":
		if p.ChecksWaiting() {
			add(badgeChecksRun)
		} else {
			add(badgeChecksOK)
		}
	case "FAILURE", "ERROR":
		add(badgeChecksBad)
	case "PENDING", "EXPECTED":
		add(badgeChecksRun)
	}
	return out
}

func rowChecks(r row, emoji bool) string {
	out := checkBadges(r.item, emoji)
	if hasMergeConflict(r.item.PR) {
		out += badge(badgeConflict, emoji)
	}
	if r.hidden {
		out += badge(badgeHidden, emoji)
	}
	return out
}

func rowBadges(r row, emoji bool) string {
	return sessionIcon(r.session, emoji) + rowChecks(r, emoji)
}
