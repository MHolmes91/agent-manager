package classify

import (
	"reflect"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
)

var rules = Rules{
	Login: "me-login",
	Teams: []string{"calm/web"},
	Bots:  []string{"bot-a", "bot-b"},
}

func TestIsBot_TypeBot(t *testing.T) {
	if !rules.IsBot(domain.Author{Login: "codecov", Type: "Bot"}) {
		t.Error("Type Bot should be a bot")
	}
}

func TestIsBot_ConfiguredUser(t *testing.T) {
	for _, login := range []string{"bot-a", "Bot-A", "BOT-B"} {
		if !rules.IsBot(domain.Author{Login: login, Type: "User"}) {
			t.Errorf("%s should be a bot", login)
		}
	}
}

func TestIsBot_Human(t *testing.T) {
	if rules.IsBot(domain.Author{Login: "alice", Type: "User"}) {
		t.Error("alice should not be a bot")
	}
}

func TestIsBot_Ghost(t *testing.T) {
	for _, g := range []domain.Author{{}, domain.Ghost} {
		if rules.IsBot(g) {
			t.Errorf("%+v should not be a bot", g)
		}
		if rules.IsMe(g) {
			t.Errorf("%+v should not be me", g)
		}
	}
	if domain.Ghost.Login != "ghost" || domain.Ghost.Type != "" {
		t.Errorf("Ghost = %+v", domain.Ghost)
	}
}

func TestIsMe(t *testing.T) {
	if !rules.IsMe(domain.Author{Login: "ME-LOGIN", Type: "User"}) {
		t.Error("login match should be case-insensitive")
	}
	if rules.IsMe(domain.Author{Login: "alice", Type: "User"}) {
		t.Error("alice is not me")
	}
	if (Rules{}).IsMe(domain.Author{}) {
		t.Error("empty login must never match an empty Rules.Login")
	}
}

func TestNonMergeCommits_DropsParentsOver1(t *testing.T) {
	cs := []domain.Commit{
		{OID: "a", Parents: 1},
		{OID: "m", Parents: 2},
		{OID: "r", Parents: 0},
		{OID: "o", Parents: 3},
		{OID: "b", Parents: 1},
	}
	got := NonMergeCommits(cs)
	var oids []string
	for _, c := range got {
		oids = append(oids, c.OID)
	}
	if want := []string{"a", "r", "b"}; !reflect.DeepEqual(oids, want) {
		t.Errorf("got %v, want %v", oids, want)
	}
	if len(cs) != 5 {
		t.Error("input must not be modified")
	}
}

func TestCommentBy_BuildsComment(t *testing.T) {
	at := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	c := domaintest.CommentBy("alice", "User", at)
	want := domain.Comment{Author: domain.Author{Login: "alice", Type: "User"}, At: at}
	if c != want {
		t.Errorf("got %+v, want %+v", c, want)
	}
}

func TestBuilders_PRAndOptions(t *testing.T) {
	at := time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)
	pr := domaintest.PR("calm/evexia-web", 7,
		domaintest.Author("alice", "User"),
		domaintest.Draft(),
		domaintest.RequestUser("me-login"),
		domaintest.RequestTeam("calm", "web"),
		domaintest.ReviewBy("bob", "User", "APPROVED", at, "abc123", "looks good"),
		domaintest.IssueCommentBy("codecov", "Bot", at),
		domaintest.CommitAt("abc123", at, 1),
		domaintest.CommitAt("def456", at.Add(time.Minute), 2),
		domaintest.ForcePushAt(at),
		domaintest.ThreadBy(true, false,
			domaintest.CommentBy("alice", "User", at),
			domaintest.CommentBy("bob", "User", at.Add(time.Hour))),
	)
	if pr.Repo != "calm/evexia-web" || pr.Number != 7 || !pr.IsDraft {
		t.Errorf("basic fields: %+v", pr)
	}
	if pr.Author != (domain.Author{Login: "alice", Type: "User"}) {
		t.Errorf("Author = %+v", pr.Author)
	}
	wantReqs := []domain.Request{{User: "me-login"}, {TeamOrg: "calm", TeamSlug: "web"}}
	if !reflect.DeepEqual(pr.Requests, wantReqs) {
		t.Errorf("Requests = %+v", pr.Requests)
	}
	if len(pr.Reviews) != 1 || pr.Reviews[0].State != "APPROVED" || pr.Reviews[0].Author.Login != "bob" ||
		pr.Reviews[0].CommitOID != "abc123" || pr.Reviews[0].Body != "looks good" {
		t.Errorf("Reviews = %+v", pr.Reviews)
	}
	if len(pr.Comments) != 1 || pr.Comments[0].Author.Type != "Bot" {
		t.Errorf("Comments = %+v", pr.Comments)
	}
	if len(pr.Commits) != 2 || pr.Commits[0].OID != "abc123" || pr.Commits[1].OID != "def456" || pr.Commits[1].Parents != 2 {
		t.Errorf("Commits = %+v", pr.Commits)
	}
	if len(pr.ForcePushes) != 1 || !pr.ForcePushes[0].Equal(at) {
		t.Errorf("ForcePushes = %+v", pr.ForcePushes)
	}
	if len(pr.Threads) != 1 || !pr.Threads[0].Resolved || pr.Threads[0].Outdated || len(pr.Threads[0].Comments) != 2 {
		t.Errorf("Threads = %+v", pr.Threads)
	}
}
