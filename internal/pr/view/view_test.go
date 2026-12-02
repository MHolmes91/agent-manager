package view_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/view"
)

var updated = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)

func item(n int, state classify.State, rank int, opts ...domaintest.Opt) classify.Item {
	pr := domaintest.PR("acme/web", n, opts...)
	pr.UpdatedAt = updated
	return classify.Item{PR: pr, State: state, Rank: rank}
}

func names(r view.Rows) []string { return r.Snapshot.Groups }

func rowFor(t *testing.T, r view.Rows, n int) string {
	t.Helper()
	for _, s := range r.Snapshot.Sessions {
		if strings.HasPrefix(s.Name, "#"+itoa(n)+" ") {
			return s.PaneLine
		}
	}
	t.Fatalf("no row for #%d", n)
	return ""
}

func itoa(n int) string { return strconv.Itoa(n) }

func TestBuildGroupsFollowStateOrder(t *testing.T) {
	items := []classify.Item{
		item(1, classify.Approved, 9),
		item(2, classify.NewDirect, 5),
		item(3, classify.AwaitingHuman, 1),
	}
	got := names(view.Build(view.Options{Mode: view.Others}, items, nil, updated))
	want := []string{"AWAITING (human) (1)", "NEW (direct) (1)", "APPROVED (1)"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("groups = %q, want %q", got, want)
	}
	for _, g := range got {
		if strings.Contains(g, "/") {
			t.Errorf("group %q contains a slash", g)
		}
	}
}

func TestBuildPromotesLinkedSessionToStarted(t *testing.T) {
	dead, working, plain := item(7, classify.NewTeam, 6), item(8, classify.NewTeam, 6), item(9, classify.NewTeam, 6)
	sessions := map[string]view.SessionState{
		view.Key(dead.PR):    {ID: "s1", Status: "dead"},
		view.Key(working.PR): {ID: "s2", Status: "working"},
	}
	rows := view.Build(view.Options{Mode: view.Others}, []classify.Item{dead, working, plain}, sessions, updated)
	if got, want := strings.Join(names(rows), "|"), "STARTED (2)|NEW (team or no requests) (1)"; got != want {
		t.Fatalf("groups = %q, want %q", got, want)
	}
	var ids []string
	for _, s := range rows.Snapshot.Sessions {
		ids = append(ids, s.ID)
	}
	if got, want := strings.Join(ids, "|"), "pr:acme/web#8|pr:acme/web#7|pr:acme/web#9"; got != want {
		t.Errorf("row order = %q, want %q", got, want)
	}
}

func TestBuildEmojiOption(t *testing.T) {
	it := item(5, classify.NewDirect, 5, domaintest.Draft())
	it.BotAuthored = true
	sessions := map[string]view.SessionState{view.Key(it.PR): {ID: "s", Status: "working"}}
	ascii := view.Build(view.Options{Mode: view.Others}, []classify.Item{it}, sessions, updated).Snapshot.Sessions[0].PaneLine
	emoji := view.Build(view.Options{Mode: view.Others, Emoji: true}, []classify.Item{it}, sessions, updated).Snapshot.Sessions[0].PaneLine
	if ascii == emoji {
		t.Fatalf("emoji and ASCII pane lines are equal: %q", ascii)
	}
	for _, r := range ascii {
		if r > 126 {
			t.Fatalf("ASCII pane line %q has non-ASCII rune %q", ascii, r)
		}
	}
}

func TestBuildRowFields(t *testing.T) {
	it := item(12, classify.NewDirect, 5, domaintest.Author("dev-a", "User"))
	it.PR.Title = "Fix the rail"
	it.PR.Additions, it.PR.Deletions = 30, 4
	rows := view.Build(view.Options{Mode: view.Others}, []classify.Item{it}, nil, updated)
	s := rows.Snapshot.Sessions[0]
	if s.ID != "pr:acme/web#12" || view.Key(it.PR) != s.ID {
		t.Errorf("ID = %q", s.ID)
	}
	if !strings.Contains(s.Name, "#12") || !strings.Contains(s.Name, "Fix the rail") {
		t.Errorf("Name = %q", s.Name)
	}
	if s.Tool != "web" {
		t.Errorf("Tool = %q", s.Tool)
	}
	if !s.LastStatusAt.Equal(it.PR.UpdatedAt) {
		t.Errorf("LastStatusAt = %v", s.LastStatusAt)
	}
	if !strings.Contains(s.PaneLine, "dev-a") || !strings.Contains(s.PaneLine, "+30/-4") {
		t.Errorf("PaneLine = %q", s.PaneLine)
	}
	if s.Group != rows.Snapshot.Groups[0] {
		t.Errorf("Group = %q, groups = %q", s.Group, rows.Snapshot.Groups)
	}
	if rows.ByKey[s.ID].PR.Number != 12 {
		t.Errorf("ByKey missing the item")
	}
}

func TestBuildOwnModeOmitsSize(t *testing.T) {
	it := item(3, classify.ReplyHuman, 1)
	it.PR.Additions, it.PR.Deletions = 30, 4
	pl := view.Build(view.Options{Mode: view.Own}, []classify.Item{it}, nil, updated).Snapshot.Sessions[0].PaneLine
	if strings.Contains(pl, "+30/-4") {
		t.Errorf("own PaneLine %q has a size", pl)
	}
}

func TestBuildQuietStatesHiddenUnlessShown(t *testing.T) {
	items := []classify.Item{
		item(1, classify.NewDirect, 5),
		item(2, classify.WaitingOnAuthor, 10),
		item(3, classify.Handled, 11),
	}
	hidden := view.Build(view.Options{Mode: view.Others}, items, nil, updated)
	if len(hidden.Snapshot.Sessions) != 1 || len(hidden.Snapshot.Groups) != 1 {
		t.Fatalf("hidden: %d rows, groups %q", len(hidden.Snapshot.Sessions), hidden.Snapshot.Groups)
	}
	shown := view.Build(view.Options{Mode: view.Others, ShowQuiet: true}, items, nil, updated)
	if len(shown.Snapshot.Sessions) != 3 {
		t.Fatalf("shown: %d rows", len(shown.Snapshot.Sessions))
	}
	if got := strings.Join(shown.Snapshot.Groups, "|"); got != "NEW (direct) (1)|WAITING ON AUTHOR (1)|HANDLED (1)" {
		t.Errorf("groups = %q", got)
	}
}

func TestBuildStatusMapping(t *testing.T) {
	cases := map[classify.State]string{
		classify.AwaitingHuman:    "waiting",
		classify.AwaitingBot:      "waiting",
		classify.AwaitingApproved: "waiting",
		classify.ReplyHuman:       "waiting",
		classify.ReplyBot:         "waiting",
		classify.NewDirect:        "waiting",
		classify.NewTeam:          "waiting",
		classify.NewSeen:          "waiting",
		classify.Started:          "waiting",
		classify.Approved:         "finished",
		classify.ApprovedInline:   "finished",
		classify.Quiet:            "",
		classify.Replied:          "",
		classify.NotRequested:     "",
	}
	for state, want := range cases {
		rows := view.Build(view.Options{Mode: view.Own, ShowQuiet: true}, []classify.Item{item(1, state, 1)}, nil, updated)
		if got := rows.Snapshot.Sessions[0].Status; got != want {
			t.Errorf("%s: Status = %q, want %q", state, got, want)
		}
	}
}

func TestBuildSessionBadge(t *testing.T) {
	it := item(4, classify.NewDirect, 5)
	linked := map[string]view.SessionState{view.Key(it.PR): {ID: "s", Status: "working"}}
	with := view.Build(view.Options{Mode: view.Own}, []classify.Item{it}, linked, updated).Snapshot.Sessions[0].PaneLine
	without := view.Build(view.Options{Mode: view.Own}, []classify.Item{it}, nil, updated).Snapshot.Sessions[0].PaneLine
	if !strings.HasPrefix(with, "w") {
		t.Errorf("linked PaneLine %q lacks the working marker", with)
	}
	if strings.HasPrefix(without, "w") || without == with {
		t.Errorf("unlinked PaneLine %q carries a session marker", without)
	}
}

func TestBuildCheckBadges(t *testing.T) {
	it := item(9, classify.NewDirect, 5)
	it.PR.ChecksState = "FAILURE"
	it.MyReview = "APPROVED"
	pl := view.Build(view.Options{Mode: view.Own}, []classify.Item{it}, nil, updated).Snapshot.Sessions[0].PaneLine
	if !strings.Contains(pl, "AF") {
		t.Errorf("PaneLine %q lacks the review and checks badges", pl)
	}
	it.PR.InMergeQueue = true
	it.PR.QueueChecks = "SUCCESS"
	pl = view.Build(view.Options{Mode: view.Own}, []classify.Item{it}, nil, updated).Snapshot.Sessions[0].PaneLine
	if !strings.Contains(pl, "AQ+") || strings.Contains(pl, "F") {
		t.Errorf("queued PaneLine %q", pl)
	}
}
