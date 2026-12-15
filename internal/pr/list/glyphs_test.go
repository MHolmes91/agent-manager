package list

import (
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

func TestIconsMatchSpecTable(t *testing.T) {
	states := map[classify.State]string{
		classify.AwaitingHuman:    "⏱️",
		classify.AwaitingBot:      "⏱️🤖",
		classify.AwaitingApproved: "⏱️✅",
		classify.Started:          "🚧",
		classify.NewDirect:        "❗",
		classify.NewTeam:          "✨",
		classify.NewSeen:          "👀",
		classify.NotRequested:     "🌐",
		classify.ReplyHuman:       "💬",
		classify.ReplyBot:         "💬🤖",
		classify.ApprovedInline:   "✅💬",
		classify.Approved:         "✅",
		classify.Replied:          "🔁",
		classify.Quiet:            "🔇",
		classify.WaitingOnAuthor:  "⏳",
		classify.Handled:          "🏁",
	}
	for st, want := range states {
		if got := icon(st, true); got != want {
			t.Errorf("icon(%s) = %q, want %q", st, got, want)
		}
	}
	if len(stateGlyphs) != len(states) || len(stateNames) != len(states) {
		t.Errorf("%d glyphs and %d names, the spec table has %d", len(stateGlyphs), len(stateNames), len(states))
	}
	for _, st := range classify.States() {
		if stateNames[st] == "" {
			t.Errorf("state %s has no name", st)
		}
	}
	for _, st := range []classify.State{classify.Started, classify.ApprovedInline, classify.Approved, classify.NotRequested, classify.WaitingOnAuthor, classify.Handled} {
		if strings.ContainsRune(icon(st, true), '️') {
			t.Errorf("round 4 glyph for %s contains U+FE0F", st)
		}
	}
	sessions := map[SessionState]string{
		SessionLive: "🔧", SessionWorking: "🔧", SessionWaiting: "✋", SessionIdle: "💤",
		SessionDead: "🪦", SessionArchived: "📁", SessionNone: "➕",
	}
	for st, want := range sessions {
		if got := sessionIcon(st, true); got != want {
			t.Errorf("sessionIcon(%v) = %q, want %q", st, got, want)
		}
	}
	badges := map[badgeKind]string{
		badgeBot: "🤖", badgeDraft: "📝", badgeApproved: "✅", badgeChanges: "❌", badgeCommented: "💭",
		badgeChecksOK: "🟢", badgeChecksBad: "🔴", badgeChecksRun: "🟡", badgeQueue: "📦",
	}
	for b, want := range badges {
		if got := badge(b, true); got != want {
			t.Errorf("badge(%d) = %q, want %q", b, got, want)
		}
	}
	for _, g := range badgeGlyphs {
		if strings.ContainsRune(g.emoji, '️') {
			t.Errorf("badge %q contains U+FE0F", g.emoji)
		}
	}

	full := row{
		item:    item(classify.Quiet, pr(1, "t", "a"), func(i *classify.Item) { i.BotAuthored, i.MyReview = true, "APPROVED" }),
		session: SessionWaiting,
	}
	full.item.PR.IsDraft, full.item.PR.ChecksState, full.item.PR.InMergeQueue = true, "SUCCESS", true
	if got := rowBadges(full, true); got != "✋🤖📝✅📦🟡" {
		t.Errorf("badge order %q, want session, bot, draft, review, then the queue and its checks", got)
	}
	if got := rowBadges(full, false); got != "hBDAQ~" {
		t.Errorf("ASCII badge order %q, want hBDAQ~", got)
	}
}

func TestEmojiFalseUsesASCII(t *testing.T) {
	states := map[classify.State]string{
		classify.AwaitingHuman: "[W]", classify.AwaitingBot: "[Wb]", classify.AwaitingApproved: "[Wa]",
		classify.Started: "[S]", classify.NewDirect: "[!]", classify.NewTeam: "[*]", classify.NewSeen: "[s]",
		classify.NotRequested: "[n]", classify.ReplyHuman: "[r]", classify.ReplyBot: "[rb]",
		classify.ApprovedInline: "[Ai]", classify.Approved: "[A]", classify.Replied: "[ok]", classify.Quiet: "[-]",
		classify.WaitingOnAuthor: "[au]", classify.Handled: "[d]",
	}
	for st, want := range states {
		if got := icon(st, false); got != want {
			t.Errorf("icon(%s, false) = %q, want %q", st, got, want)
		}
	}
	sessions := map[SessionState]string{
		SessionLive: "w", SessionWorking: "w", SessionWaiting: "h", SessionIdle: "z",
		SessionDead: "x", SessionArchived: "a", SessionNone: "[+]",
	}
	for st, want := range sessions {
		if got := sessionIcon(st, false); got != want {
			t.Errorf("sessionIcon(%v, false) = %q, want %q", st, got, want)
		}
	}
	badges := map[badgeKind]string{
		badgeBot: "B", badgeDraft: "D", badgeApproved: "A", badgeChanges: "X", badgeCommented: "C",
		badgeChecksOK: "+", badgeChecksBad: "F", badgeChecksRun: "~", badgeQueue: "Q",
	}
	for b, want := range badges {
		if got := badge(b, false); got != want {
			t.Errorf("badge(%d, false) = %q, want %q", b, got, want)
		}
	}
	if got := stateColumnWidth(false); got != 4 {
		t.Errorf("ASCII state column %d cells, want 4", got)
	}
	if got := stateColumnWidth(true); got != 4 {
		t.Errorf("emoji state column %d cells, want 4", got)
	}
}

func queuedRow(head, queueState, queueChecks string, position int) row {
	return row{item: item(classify.Quiet, pr(3702, "Queued change", "me", func(p *domain.PR) {
		p.InMergeQueue, p.ChecksState = true, head
		p.QueueState, p.QueueChecks, p.QueuePosition = queueState, queueChecks, position
	}))}
}

func blockedRow(checks, merge, review string) row {
	return row{item: item(classify.Quiet, pr(3565, "Blocked change", "me", func(p *domain.PR) {
		p.ChecksState, p.MergeStateStatus, p.ReviewDecision = checks, merge, review
	}))}
}

func TestRowBadges(t *testing.T) {
	notQueued := func(head string) row {
		r := queuedRow(head, "AWAITING_CHECKS", "FAILURE", 2)
		r.item.PR.InMergeQueue = false
		return r
	}
	draftBlocked := blockedRow("SUCCESS", "BLOCKED", "APPROVED")
	draftBlocked.item.PR.IsDraft = true
	for _, c := range []struct {
		name         string
		r            row
		emoji, ascii string
	}{
		{"queued pending", queuedRow("SUCCESS", "AWAITING_CHECKS", "PENDING", 2), "➕📦🟡", "[+]Q~"},
		{"queue checks fail", queuedRow("SUCCESS", "AWAITING_CHECKS", "FAILURE", 1), "➕📦🔴", "[+]QF"},
		{"queue checks error", queuedRow("SUCCESS", "AWAITING_CHECKS", "ERROR", 1), "➕📦🔴", "[+]QF"},
		{"queue checks pass over a red head", queuedRow("FAILURE", "MERGEABLE", "SUCCESS", 1), "➕📦🟢", "[+]Q+"},
		{"unmergeable is red", queuedRow("SUCCESS", "UNMERGEABLE", "SUCCESS", 1), "➕📦🔴", "[+]QF"},
		{"no rollup yet is yellow", queuedRow("FAILURE", "QUEUED", "", 3), "➕📦🟡", "[+]Q~"},
		{"empty entry is yellow", queuedRow("", "", "", 0), "➕📦🟡", "[+]Q~"},
		{"expected rollup is yellow", queuedRow("SUCCESS", "QUEUED", "EXPECTED", 1), "➕📦🟡", "[+]Q~"},
		{"unknown rollup is yellow", queuedRow("SUCCESS", "QUEUED", "SOMETHING_NEW", 1), "➕📦🟡", "[+]Q~"},
		{"stray queue fields are ignored", notQueued("SUCCESS"), "➕🟢", "[+]+"},
		{"checks pass", notQueued("SUCCESS"), "➕🟢", "[+]+"},
		{"checks fail", notQueued("FAILURE"), "➕🔴", "[+]F"},
		{"checks error", notQueued("ERROR"), "➕🔴", "[+]F"},
		{"checks pending", notQueued("PENDING"), "➕🟡", "[+]~"},
		{"checks expected", notQueued("EXPECTED"), "➕🟡", "[+]~"},
		{"no checks", notQueued(""), "➕", "[+]"},
		{"green but blocked is yellow", blockedRow("SUCCESS", "BLOCKED", "APPROVED"), "➕🟡", "[+]~"},
		{"green but blocked without a decision is yellow", blockedRow("SUCCESS", "BLOCKED", ""), "➕🟡", "[+]~"},
		{"conflict with passing checks", blockedRow("SUCCESS", "DIRTY", "APPROVED"), "➕🟢⚠", "[+]+M"},
		{"unknown merge state with failing checks", blockedRow("FAILURE", "UNKNOWN", "APPROVED"), "➕🔴", "[+]F"},
		{"red and blocked stays red", blockedRow("FAILURE", "BLOCKED", "APPROVED"), "➕🔴", "[+]F"},
		{"review required stays green", blockedRow("SUCCESS", "BLOCKED", "REVIEW_REQUIRED"), "➕🟢", "[+]+"},
		{"changes requested stays green", blockedRow("SUCCESS", "BLOCKED", "CHANGES_REQUESTED"), "➕🟢", "[+]+"},
		{"draft stays green", draftBlocked, "➕📝🟢", "[+]D+"},
	} {
		if got := rowBadges(c.r, true); got != c.emoji {
			t.Errorf("%s: badges %q, want %q", c.name, got, c.emoji)
		}
		if got := rowBadges(c.r, false); got != c.ascii {
			t.Errorf("%s: ASCII badges %q, want %q", c.name, got, c.ascii)
		}
		if strings.ContainsRune(rowBadges(c.r, true), '️') {
			t.Errorf("%s: badges contain U+FE0F", c.name)
		}
	}

	queuedGreen := queuedRow("SUCCESS", "AWAITING_CHECKS", "SUCCESS", 1)
	queuedGreen.item.PR.MergeStateStatus, queuedGreen.item.PR.ReviewDecision = "BLOCKED", "APPROVED"
	if got := rowBadges(queuedGreen, true); got != "➕📦🟢" {
		t.Errorf("a queued PR follows the queue's checks, not the blocked rule: %q", got)
	}
	if got := rowBadges(queuedRow("SUCCESS", "QUEUED", "PENDING", 1), true); strings.Contains(got, "🟢") {
		t.Errorf("badges %q show the head's stale green", got)
	}

	bot := row{item: item(classify.Quiet, pr(1, "t", "a"), func(i *classify.Item) { i.BotAuthored = true }), session: SessionDead}
	if got := rowBadges(bot, true); got != "🪦🤖" {
		t.Errorf("bot badges %q, want 🪦🤖", got)
	}
	for rv, want := range map[string]string{"APPROVED": "➕✅", "CHANGES_REQUESTED": "➕❌", "COMMENTED": "➕💭", "": "➕"} {
		r := row{item: item(classify.Quiet, pr(1, "t", "a"), review(rv))}
		if got := rowBadges(r, true); got != want {
			t.Errorf("review %q: badges %q, want %q", rv, got, want)
		}
	}
}

func TestStateNameFallsBackToTheRawState(t *testing.T) {
	if got := StateName(classify.AwaitingHuman); got != "AWAITING (human)" {
		t.Errorf("StateName(AwaitingHuman) = %q", got)
	}
	if got := StateName(classify.State("odd")); got != "odd" {
		t.Errorf("StateName(odd) = %q, want the raw state", got)
	}
}

func TestSessionIconAndWordArePrrs(t *testing.T) {
	for s, want := range map[SessionState][3]string{
		SessionLive:     {"🔧", "w", "running"},
		SessionWorking:  {"🔧", "w", "working"},
		SessionWaiting:  {"✋", "h", "waiting on you"},
		SessionIdle:     {"💤", "z", "idle"},
		SessionDead:     {"🪦", "x", "dead"},
		SessionArchived: {"📁", "a", "archived"},
		SessionNone:     {"➕", "[+]", "none"},
	} {
		if got := [3]string{SessionIcon(s, true), SessionIcon(s, false), SessionWord(s)}; got != want {
			t.Errorf("%d: %q, want %q", s, got, want)
		}
	}
}
