package link

import (
	"reflect"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/list"
)

const resolveSHA = "0123456789abcdef0123456789abcdef01234567"

func rs(id, name string) Session { return Session{ID: id, Name: name, Running: true, Status: "idle"} }

func prAt(n int) domain.PR { return domaintest.PR("acme/web", n) }

func TestExplicitLinkWins(t *testing.T) {
	pr := prAt(7)
	pr.HeadOID = resolveSHA
	sessions := []Session{rs("by-link", "x"), rs("by-name", Tag(pr)), rs("by-head", "y")}
	heads := []Head{{SessionID: "by-head", Repo: "acme/web", SHA: resolveSHA}}
	res, adopt, drops := Resolve([]domain.PR{pr}, map[string]string{"acme/web#7": "by-link"}, sessions, heads)
	got := res["acme/web#7"]
	if got.SessionID != "by-link" || got.Source != SourceExplicit || got.State != list.SessionIdle {
		t.Fatalf("got %+v, want the explicit link", got)
	}
	if len(adopt) != 0 || len(drops) != 0 {
		t.Fatalf("adoptions %v, drops %v; want none", adopt, drops)
	}
}

func TestTombstoneBlocksNameAndHeadMatch(t *testing.T) {
	pr := prAt(7)
	pr.HeadOID = resolveSHA
	sessions := []Session{rs("by-name", Tag(pr)), rs("by-head", "y")}
	heads := []Head{{SessionID: "by-head", Repo: "acme/web", SHA: resolveSHA}}
	res, adopt, _ := Resolve([]domain.PR{pr}, map[string]string{"acme/web#7": ""}, sessions, heads)
	if got := res["acme/web#7"]; got.SessionID != "" || got.Source != SourceNone {
		t.Fatalf("got %+v, want none", got)
	}
	if len(adopt) != 0 {
		t.Fatalf("a tombstone was adopted over: %v", adopt)
	}
}

func TestNameAdoptionOnlyWhenExactlyOneListedPRHasTheTag(t *testing.T) {
	a, b := prAt(7), domaintest.PR("other/web", 7)
	sessions := []Session{rs("s1", "pr-web-7")}
	res, adopt, _ := Resolve([]domain.PR{a, b}, nil, sessions, nil)
	if res["acme/web#7"].SessionID != "" || res["other/web#7"].SessionID != "" || len(adopt) != 0 {
		t.Fatalf("an ambiguous tag was adopted: %+v %v", res, adopt)
	}
	res, adopt, _ = Resolve([]domain.PR{a}, nil, sessions, nil)
	got := res["acme/web#7"]
	if got.SessionID != "s1" || got.Source != SourceName {
		t.Fatalf("got %+v, want the session adopted by name", got)
	}
	if !reflect.DeepEqual(adopt, Adoptions{{Key: "acme/web#7", SessionID: "s1"}}) {
		t.Fatalf("adoptions %v", adopt)
	}
}

func TestNameAdoptionPrefersNonArchivedThenLowestID(t *testing.T) {
	pr := prAt(7)
	sessions := []Session{
		{ID: "a1", Name: "pr-web-7", Archived: true},
		{ID: "b2", Name: "pr-web-7", Running: true, Status: "idle"},
		{ID: "b1", Name: "pr-web-7", Running: true, Status: "idle"},
	}
	res, _, _ := Resolve([]domain.PR{pr}, nil, sessions, nil)
	if got := res["acme/web#7"].SessionID; got != "b1" {
		t.Fatalf("adopted %q, want b1", got)
	}
	res, _, _ = Resolve([]domain.PR{pr}, nil, sessions[:1], nil)
	if got := res["acme/web#7"]; got.SessionID != "a1" || got.State != list.SessionArchived {
		t.Fatalf("an only-archived match: %+v", got)
	}
}

func TestHeadMatchIsAFallbackAndNeverPersisted(t *testing.T) {
	pr := prAt(7)
	pr.HeadOID = resolveSHA
	sessions := []Session{
		{ID: "child", Name: "t", ParentID: "agent", Running: true, Status: "working"},
		rs("agent", "a"),
		{ID: "gone", Name: "z", Archived: true},
	}
	heads := []Head{
		{SessionID: "gone", Repo: "acme/web", SHA: resolveSHA},
		{SessionID: "child", Repo: "acme/web", SHA: resolveSHA},
		{SessionID: "agent", Repo: "acme/web", SHA: resolveSHA},
		{SessionID: "unlisted", Repo: "acme/web", SHA: resolveSHA},
	}
	res, adopt, drops := Resolve([]domain.PR{pr}, nil, sessions, heads)
	got := res["acme/web#7"]
	if got.SessionID != "agent" || got.Source != SourceHead || got.State != list.SessionIdle {
		t.Fatalf("got %+v, want the parentless agent by head", got)
	}
	if len(adopt) != 0 || len(drops) != 0 {
		t.Fatalf("a head match was persisted: %v %v", adopt, drops)
	}
}

func TestDeletedSessionDropsItsLinks(t *testing.T) {
	pr, other := prAt(7), prAt(8)
	pr.HeadOID = resolveSHA
	sessions := []Session{rs("h", "x")}
	heads := []Head{{SessionID: "h", Repo: "acme/web", SHA: resolveSHA}}
	links := map[string]string{"acme/web#7": "gone", "acme/web#8": "gone", "acme/web#9": "gone2", "acme/web#10": "", "acme/web#11": "h"}
	res, _, drops := Resolve([]domain.PR{pr, other}, links, sessions, heads)
	if !reflect.DeepEqual(drops, Drops{"gone", "gone2"}) {
		t.Fatalf("drops %v", drops)
	}
	if got := res["acme/web#7"]; got.SessionID != "h" || got.Source != SourceHead {
		t.Fatalf("a dropped link did not fall through: %+v", got)
	}
	if got := res["acme/web#8"]; got.SessionID != "" {
		t.Fatalf("got %+v", got)
	}
}

func TestStateOfMatchesPrrTable(t *testing.T) {
	for _, c := range []struct {
		s    Session
		want list.SessionState
	}{
		{Session{Archived: true, Running: true, Status: "working"}, list.SessionArchived},
		{Session{Status: "working"}, list.SessionDead},
		{Session{Running: true, Status: "working"}, list.SessionWorking},
		{Session{Running: true, Status: "starting"}, list.SessionWorking},
		{Session{Running: true, Status: "waiting"}, list.SessionWaiting},
		{Session{Running: true, Status: "errored"}, list.SessionWaiting},
		{Session{Running: true, Status: "idle"}, list.SessionIdle},
		{Session{Running: true, Status: "finished"}, list.SessionIdle},
		{Session{Running: true, Status: "something"}, list.SessionLive},
		{Session{Running: true}, list.SessionLive},
	} {
		if got := StateOf(c.s); got != c.want {
			t.Errorf("%+v: %v, want %v", c.s, got, c.want)
		}
	}
}

func TestOneSessionMayServeManyPRs(t *testing.T) {
	links := map[string]string{"acme/web#7": "stack", "acme/web#8": "stack"}
	res, _, _ := Resolve([]domain.PR{prAt(7), prAt(8)}, links, []Session{rs("stack", "s")}, nil)
	for _, k := range []string{"acme/web#7", "acme/web#8"} {
		if got := res[k]; got.SessionID != "stack" || got.Source != SourceExplicit {
			t.Errorf("%s: %+v", k, got)
		}
	}
}

func TestTwoPRsNeverAdoptTheSameSession(t *testing.T) {
	sessions := []Session{rs("s1", "pr-web-7"), rs("s2", "pr-web-8")}
	res, adopt, _ := Resolve([]domain.PR{prAt(7), prAt(8)}, map[string]string{}, sessions, nil)
	if res["acme/web#7"].SessionID != "s1" || res["acme/web#8"].SessionID != "s2" || len(adopt) != 2 {
		t.Fatalf("%+v %v", res, adopt)
	}
	// A session linked to another PR is not adopted by a second one.
	res, adopt, _ = Resolve([]domain.PR{prAt(7)}, map[string]string{"acme/web#99": "s1"}, sessions, nil)
	if got := res["acme/web#7"]; got.SessionID != "" || len(adopt) != 0 {
		t.Fatalf("a linked session was adopted: %+v %v", got, adopt)
	}
}

func TestTagUsesTheRepoNameWithoutTheOwner(t *testing.T) {
	if got := Tag(prAt(12)); got != "pr-web-12" {
		t.Fatalf("Tag = %q", got)
	}
}

func TestShortRefsNamesThisRepoFirstThenOthersWithoutTheOwner(t *testing.T) {
	got := ShortRefs([]string{"acme/api#4", "acme/web#3626", "acme/web#3625", "odd"}, "acme/web")
	if want := "#3625, #3626, odd, api#4"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestResolutionCarriesTheSessionNameAndWhetherItRuns(t *testing.T) {
	pr := prAt(7)
	dead := Session{ID: "d", Name: "my-name", Running: false, Archived: true}
	res, _, _ := Resolve([]domain.PR{pr}, map[string]string{"acme/web#7": "d"}, []Session{dead}, nil)
	if got := res["acme/web#7"]; got.Name != "my-name" || got.Running {
		t.Fatalf("got %+v, want name my-name and not running", got)
	}
	live := Session{ID: "l", Name: "other", Running: true, Archived: true}
	res, _, _ = Resolve([]domain.PR{pr}, map[string]string{"acme/web#7": "l"}, []Session{live}, nil)
	if got := res["acme/web#7"]; got.Name != "other" || !got.Running {
		t.Fatalf("got %+v, want name other and running", got)
	}
}
