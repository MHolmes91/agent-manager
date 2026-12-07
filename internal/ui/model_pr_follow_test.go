package ui

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
	"github.com/YoanWai/agent-manager/internal/pr/github"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	uirail "github.com/YoanWai/agent-manager/internal/ui/rail"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	prFollowAgent = prLinkedID
	prKey103      = "acme/web#103"
	prKey201      = "acme/web#201"
)

func prFollowFetch(m *Model, data list.Data) {
	prFollowFetchRepos(m, data, "acme/web")
}

// prFollowFetchRepos is an accepted read that read these repos only: a repo
// that failed is in the result's warnings and not in its Repos.
func prFollowFetchRepos(m *Model, data list.Data, repos ...string) {
	read := map[string]github.RepoInfo{}
	for _, r := range repos {
		read[r] = github.RepoInfo{}
	}
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own, Repos: read}})
}

// prFollowHeads answers the latest heads request of the visit.
func prFollowHeads(m *Model, heads ...link.Head) {
	prFollowHeadsSeq(m, m.workspace.pr.headsSeq, heads...)
}

func prFollowHeadsSeq(m *Model, seq uint64, heads ...link.Head) {
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen, seq: seq, heads: heads})
}

func prFollowPress(t *testing.T, m *Model, agent string) {
	t.Helper()
	m.selectSessionRow(t, agent)
	preparedView(m)
	m.handleKey(prToggleKey(m))
	if !m.prActive() {
		t.Fatalf("P with %q selected did not enter the PR view", agent)
	}
}

func prFollowLeave(t *testing.T, m *Model) {
	t.Helper()
	m.handleKey(prToggleKey(m))
	if m.workspace.pr.on {
		t.Fatal("P in the PR view did not leave it")
	}
}

func prFollowType(m *Model, text string) {
	m.handleKey(runeKey("/"))
	for _, r := range text {
		m.handleKey(runeKey(string(r)))
	}
	m.handleKey(key("enter"))
}

func prFollowIdle(m *Model) bool { return reflect.DeepEqual(m.workspace.pr.follow, prFollow{}) }

func prFollowSelected(m *Model) int {
	item, _, ok := m.workspace.pr.list.Selected()
	if !ok {
		return 0
	}
	return item.PR.Number
}

func TestPressingPWithAnAgentSelectedSelectsItsPR(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
	prFollowPress(t, m, "notes")
	prFollowFetch(m, prTestData())
	if got := prFollowSelected(m); got != 101 {
		t.Fatalf("test setup: selected #%d, want the first row", got)
	}
	prFollowLeave(t, m)
	prFollowPress(t, m, prFollowAgent)
	if got := prFollowSelected(m); got != 103 {
		t.Fatalf("right after P the cursor is on #%d, want the agent's #103", got)
	}
	if m.workspace.pr.follow.waiting {
		t.Fatal("the follow still waits after it landed")
	}
	if got := prStatus(m); got != "" {
		t.Fatalf("a plain landing said %q", got)
	}
}

func TestFollowAppliesWhenTheFirstFetchLands(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
	prFollowPress(t, m, prFollowAgent)
	if _, _, ok := m.workspace.pr.list.Selected(); ok || !m.workspace.pr.follow.waiting {
		t.Fatalf("first visit: rows %t, waiting %t; want no rows and a waiting follow", ok, m.workspace.pr.follow.waiting)
	}
	prFollowFetch(m, prTestData())
	if got := prFollowSelected(m); got != 103 {
		t.Fatalf("after the first fetch the cursor is on #%d, want #103", got)
	}
	prFollowHeads(m)
	if got := prFollowSelected(m); got != 103 {
		t.Fatalf("the heads answer moved the cursor to #%d", got)
	}
}

func TestFollowWaitsForAHeadsAnswerThatLinksTheRow(t *testing.T) {
	m := shotModel()
	data := prTestData()
	data.Others[1].PR.HeadOID = prTestSHA
	prFollowPress(t, m, prFollowAgent)
	prFollowFetch(m, data)
	if got := prFollowSelected(m); got != 101 || !m.workspace.pr.follow.waiting {
		t.Fatalf("before the heads: #%d, waiting %t; want #101 and a waiting follow", got, m.workspace.pr.follow.waiting)
	}
	prFollowHeads(m, link.Head{SessionID: prFollowAgent, Repo: "acme/web", SHA: prTestSHA})
	if got := prFollowSelected(m); got != 102 || m.workspace.pr.follow.waiting {
		t.Fatalf("after the heads: #%d, waiting %t; want #102 and a landed follow", got, m.workspace.pr.follow.waiting)
	}
}

func TestFollowSwitchesTabClearsTheSearchAndShowsHiddenAndSaysSo(t *testing.T) {
	for _, tc := range []struct {
		name, key, query, status string
		hidden                   bool
		own                      bool
	}{
		{"other tab", prKey201, "", "showing #201: tab switched", false, true},
		{"other tab, search and hidden", prKey201, "login", "showing #201: tab switched, search cleared, hidden shown", true, true},
		{"search only", prKey103, "login", "showing #103: search cleared", false, false},
		{"hidden only", prKey103, "", "showing #103: hidden shown", true, false},
		{"nothing in the way", prKey103, "", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := shotModel()
			m.workspace.pr.links = map[string]string{tc.key: prFollowAgent}
			prFollowPress(t, m, "notes")
			if tc.hidden {
				m.workspace.pr.hidden = map[string]bool{tc.key: true}
			}
			prFollowFetch(m, prTestData())
			if tc.query != "" {
				prFollowType(m, tc.query)
			}
			l := m.workspace.pr.list
			if l.Query() != tc.query || l.ShowHidden() || l.View() != list.Others {
				t.Fatalf("test setup: query %q, showHidden %t, view %v", l.Query(), l.ShowHidden(), l.View())
			}
			prFollowLeave(t, m)
			prFollowPress(t, m, prFollowAgent)
			wantNumber := 103
			wantView := list.Others
			if tc.own {
				wantNumber, wantView = 201, list.Own
			}
			if got := prFollowSelected(m); got != wantNumber || l.View() != wantView {
				t.Fatalf("selected #%d on view %v, want #%d on %v", got, l.View(), wantNumber, wantView)
			}
			if l.Query() != "" || l.ShowHidden() != tc.hidden {
				t.Fatalf("query %q, showHidden %t; want no query and showHidden %t", l.Query(), l.ShowHidden(), tc.hidden)
			}
			if got := prStatus(m); got != tc.status {
				t.Fatalf("status %q, want %q", got, tc.status)
			}
		})
	}
}

func prFollowPR(repo string, n int) domain.PR {
	p := dt.PR(repo, n, dt.Author("someone", "User"))
	p.Title = "PR " + repo
	return p
}

func TestFollowPicksExplicitBeforeNameBeforeHeadThenVisibleThenOwnThenHighestNumber(t *testing.T) {
	type pick struct {
		key string
		src link.Source
	}
	for _, tc := range []struct {
		name     string
		others   []string
		own      []string
		concealS []string
		picks    []pick
		showH    bool
		want     string
	}{
		{"explicit over name over head", []string{"acme/web#101", "acme/web#102", "acme/web#103"}, nil, nil,
			[]pick{{"acme/web#103", link.SourceHead}, {"acme/web#102", link.SourceName}, {"acme/web#101", link.SourceExplicit}}, false, "acme/web#101"},
		{"a lower-numbered name match over a higher-numbered head match", []string{"acme/web#101", "acme/web#103"}, nil, nil,
			[]pick{{"acme/web#103", link.SourceHead}, {"acme/web#101", link.SourceName}}, false, "acme/web#101"},
		{"visible Others over a concealed Own at equal source", []string{"acme/web#103"}, []string{"acme/web#201"}, []string{"acme/web#201"},
			[]pick{{"acme/web#103", link.SourceExplicit}, {"acme/web#201", link.SourceExplicit}}, false, "acme/web#103"},
		{"a concealed Own is a plain candidate once h shows it", []string{"acme/web#103"}, []string{"acme/web#201"}, []string{"acme/web#201"},
			[]pick{{"acme/web#103", link.SourceExplicit}, {"acme/web#201", link.SourceExplicit}}, true, "acme/web#201"},
		{"visible lower number over concealed higher number", []string{"acme/web#102", "acme/web#103"}, nil, []string{"acme/web#103"},
			[]pick{{"acme/web#103", link.SourceExplicit}, {"acme/web#102", link.SourceExplicit}}, false, "acme/web#102"},
		{"source over visibility", []string{"acme/web#102", "acme/web#103"}, nil, []string{"acme/web#103"},
			[]pick{{"acme/web#103", link.SourceExplicit}, {"acme/web#102", link.SourceHead}}, false, "acme/web#103"},
		{"a lower-numbered Own over a higher-numbered Others", []string{"acme/web#103"}, []string{"acme/web#90"}, nil,
			[]pick{{"acme/web#103", link.SourceExplicit}, {"acme/web#90", link.SourceExplicit}}, false, "acme/web#90"},
		{"highest number", []string{"acme/web#101", "acme/web#103", "acme/web#102"}, nil, nil,
			[]pick{{"acme/web#101", link.SourceExplicit}, {"acme/web#103", link.SourceExplicit}, {"acme/web#102", link.SourceExplicit}}, false, "acme/web#103"},
		{"equal numbers in different repos fall to the key", []string{"acme/web#103", "acme/api#103", "acme/zed#103"}, nil, nil,
			[]pick{{"acme/web#103", link.SourceExplicit}, {"acme/zed#103", link.SourceExplicit}, {"acme/api#103", link.SourceExplicit}}, false, "acme/api#103"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := prModel(t)
			pr := &m.workspace.pr
			build := func(keys []string, state classify.State) []classify.Item {
				var items []classify.Item
				for _, k := range keys {
					repo, num, _ := strings.Cut(k, "#")
					n, _ := strconv.Atoi(num)
					st := state
					if slices.Contains(tc.concealS, k) {
						st = classify.Handled
					}
					items = append(items, classify.Item{PR: prFollowPR(repo, n), State: st})
				}
				return items
			}
			pr.list.SetData(list.Data{Others: build(tc.others, classify.NewDirect), Own: build(tc.own, classify.Approved)})
			if tc.showH {
				pr.list.Key("h")
			}
			pr.resolved = map[string]link.Resolution{"acme/web#104": {SessionID: "someone-else", Source: link.SourceExplicit}}
			for _, c := range tc.picks {
				pr.resolved[c.key] = link.Resolution{SessionID: prFollowAgent, Source: c.src}
			}
			if key, _, ok := m.prFollowPick(prFollowAgent, ""); !ok || key != tc.want {
				t.Fatalf("pick %q (%t), want %q", key, ok, tc.want)
			}
		})
	}
}

func TestFollowCandidateOrderIsDecidedByEachComparisonInTurn(t *testing.T) {
	base := prCandidate{key: "acme/web#103", source: link.SourceExplicit, number: 103}
	for _, tc := range []struct {
		name         string
		better, then func(c *prCandidate)
	}{
		{"source", func(c *prCandidate) { c.source = link.SourceName }, func(c *prCandidate) { c.source = link.SourceHead }},
		{"visibility", func(c *prCandidate) {}, func(c *prCandidate) { c.hidden = true }},
		{"own tab", func(c *prCandidate) { c.own = true }, func(c *prCandidate) {}},
		{"number", func(c *prCandidate) { c.number = 104 }, func(c *prCandidate) { c.number = 103 }},
		{"key", func(c *prCandidate) { c.key = "acme/api#103" }, func(c *prCandidate) { c.key = "acme/web#103" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := base, base
			tc.better(&a)
			tc.then(&b)
			if !a.before(b) || b.before(a) {
				t.Fatalf("%+v must come before %+v and not the reverse", a, b)
			}
		})
	}
}

func TestFollowPickIgnoresRowsThatAreNotListedAndEmptyIDs(t *testing.T) {
	m := prModel(t)
	m.workspace.pr.resolved = map[string]link.Resolution{"acme/web#999": {SessionID: prFollowAgent, Source: link.SourceExplicit}, "acme/web#101": {}}
	if key, _, ok := m.prFollowPick(prFollowAgent, ""); ok {
		t.Fatalf("picked %q, which is not listed", key)
	}
	if _, _, ok := m.prFollowPick("", ""); ok {
		t.Fatal("an empty agent id picked a row")
	}
}

func TestFollowUsesTheParentOfATerminalTab(t *testing.T) {
	m := shotModel()
	m.workspace.sessions[prSessionIndex(t, m, "notes")].ParentID = prFollowAgent
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
	prFollowPress(t, m, "notes")
	prFollowFetch(m, prTestData())
	if got := prFollowSelected(m); got != 103 {
		t.Fatalf("a terminal tab of the agent selected #%d, want its parent's #103", got)
	}
}

func TestFollowMissingSaysOneLineOnlyForAnAgentWithAnExplicitLinkOrTagName(t *testing.T) {
	const line = "no open PR in the list for "
	repos := func(names ...string) prconfig.Config {
		var cfg prconfig.Config
		for _, n := range names {
			cfg.Repos = append(cfg.Repos, prconfig.Repo{Name: n, Path: "/tmp/" + strings.ReplaceAll(n, "/", "-")})
		}
		return cfg
	}
	rename := func(name string) func(m *Model) {
		return func(m *Model) { m.workspace.sessions[prSessionIndex(t, m, "notes")].Name = name }
	}
	link999 := func(key string) func(m *Model) {
		return func(m *Model) { m.workspace.pr.links = map[string]string{key: prFollowAgent} }
	}
	for _, tc := range []struct {
		name   string
		cfg    prconfig.Config
		read   []string
		setup  func(m *Model)
		agent  string
		wanted string
		armed  bool
	}{
		{"explicit link to an unlisted PR", repos("acme/web"), []string{"acme/web"}, link999("acme/web#999"), prFollowAgent, line + prFollowAgent, false},
		{"explicit link to a repo that is not configured", repos("acme/web"), []string{"acme/web"}, link999("other/repo#5"), prFollowAgent, line + prFollowAgent, false},
		{"a tombstone is no link", repos("acme/web"), []string{"acme/web"}, func(m *Model) { m.workspace.pr.links = map[string]string{"acme/web#999": ""} }, prFollowAgent, "", false},
		{"a tag name of a configured repo", repos("acme/web"), []string{"acme/web"}, rename("pr-web-999"), "pr-web-999", line + "pr-web-999", false},
		{"a tag name of another repo", repos("acme/web"), []string{"acme/web"}, rename("pr-api-999"), "pr-api-999", "", false},
		{"a name that only starts like a tag", repos("acme/web"), []string{"acme/web"}, rename("pr-web-fix"), "pr-web-fix", "", false},
		{"a plain agent", repos("acme/web"), []string{"acme/web"}, func(*Model) {}, prFollowAgent, "", false},
		{"a partial read that missed the target's repo", repos("acme/web", "acme/api"), []string{"acme/api"}, link999("acme/web#999"), prFollowAgent, "", true},
		{"a partial read that missed a tag name's repo", repos("acme/web", "acme/api"), []string{"acme/api"}, rename("pr-web-999"), "pr-web-999", "", true},
		{"a partial read of other repos only", repos("acme/web", "acme/api"), []string{"acme/web"}, link999("acme/web#999"), prFollowAgent, line + prFollowAgent, false},
		{"a partial read where the configured spelling differs", repos("Acme/Web", "acme/api"), []string{"acme/api"}, link999("acme/web#999"), prFollowAgent, "", true},
		{"a full read under the configured spelling", repos("Acme/Web", "acme/api"), []string{"Acme/Web", "acme/api"}, link999("acme/web#999"), prFollowAgent, line + prFollowAgent, false},
		{"two spellings, the linked one failed", repos("Acme/Web", "acme/web"), []string{"Acme/Web"}, link999("acme/web#999"), prFollowAgent, "", true},
		{"two spellings, the other linked one failed", repos("Acme/Web", "acme/web"), []string{"acme/web"}, link999("Acme/Web#999"), prFollowAgent, "", true},
		{"two spellings, a plain agent with one failed", repos("Acme/Web", "acme/web"), []string{"Acme/Web"}, func(*Model) {}, prFollowAgent, "", true},
		{"two spellings, both read", repos("Acme/Web", "acme/web"), []string{"Acme/Web", "acme/web"}, link999("acme/web#999"), prFollowAgent, line + prFollowAgent, false},
		{"two spellings, a plain agent with both read", repos("Acme/Web", "acme/web"), []string{"Acme/Web", "acme/web"}, func(*Model) {}, prFollowAgent, "", false},
		{"a partial read leaves a plain agent armed", repos("acme/web", "acme/api"), []string{"acme/web"}, func(*Model) {}, prFollowAgent, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := shotModel()
			m.workspace.pr.cfg = tc.cfg
			tc.setup(m)
			prFollowPress(t, m, tc.agent)
			prFollowHeads(m)
			prFollowFetchRepos(m, prTestData(), tc.read...)
			anchored := prFollowSelected(m)
			if got := prStatus(m); got != "" || !m.workspace.pr.follow.waiting {
				t.Fatalf("before the heads that follow the fetch: status %q, waiting %t", got, m.workspace.pr.follow.waiting)
			}
			prFollowHeads(m)
			if got := prStatus(m); got != tc.wanted || m.workspace.pr.follow.waiting != tc.armed {
				t.Fatalf("status %q, waiting %t; want %q and waiting %t", got, m.workspace.pr.follow.waiting, tc.wanted, tc.armed)
			}
			if got := prFollowSelected(m); got != anchored {
				t.Fatalf("the cursor moved from #%d to #%d", anchored, got)
			}
			m.workspace.pr.list.SetStatus("")
			prFollowHeads(m)
			prFollowFetchRepos(m, prTestData(), tc.read...)
			prFollowHeads(m)
			if got := prStatus(m); got != "" || m.workspace.pr.follow.waiting != tc.armed {
				t.Fatalf("a later round: status %q, waiting %t; want no status and waiting %t", got, m.workspace.pr.follow.waiting, tc.armed)
			}
		})
	}
}

func TestFollowSettlesOnlyOnAHeadsReplyFromAfterTheAcceptedRead(t *testing.T) {
	data := prTestData()
	data.Others[1].PR.HeadOID = prTestSHA
	head := link.Head{SessionID: prFollowAgent, Repo: "acme/web", SHA: prTestSHA}
	m := shotModel()
	m.workspace.pr.cfg = prconfig.Config{Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}}}
	m.workspace.pr.links = map[string]string{"acme/web#999": prFollowAgent}
	prFollowPress(t, m, prFollowAgent)
	enterScan := m.workspace.pr.headsSeq
	prFollowFetch(m, data)
	afterScan := m.workspace.pr.headsSeq
	if afterScan <= enterScan {
		t.Fatalf("the accepted read issued no heads request after the enter scan (%d, %d)", enterScan, afterScan)
	}
	prFollowHeadsSeq(m, enterScan)
	if !m.workspace.pr.follow.waiting || prStatus(m) != "" || prFollowSelected(m) != 101 {
		t.Fatalf("the older scan settled the follow: waiting %t, status %q, #%d", m.workspace.pr.follow.waiting, prStatus(m), prFollowSelected(m))
	}
	prFollowHeadsSeq(m, afterScan, head)
	if got := prFollowSelected(m); got != 102 || m.workspace.pr.follow.waiting || prStatus(m) != "" {
		t.Fatalf("after the fresh scan: #%d, waiting %t, status %q; want #102, landed, no line", got, m.workspace.pr.follow.waiting, prStatus(m))
	}
}

func TestFollowOlderHeadsReplyStillUpdatesTheHeads(t *testing.T) {
	m := shotModel()
	prFollowPress(t, m, prFollowAgent)
	enterScan := m.workspace.pr.headsSeq
	prFollowFetch(m, prTestData())
	head := link.Head{SessionID: prFollowAgent, Repo: "acme/web", SHA: prTestSHA}
	prFollowHeadsSeq(m, enterScan, head)
	if len(m.workspace.pr.heads) != 1 {
		t.Fatalf("an older reply did not update the heads: %+v", m.workspace.pr.heads)
	}
}

func TestFollowLandsAfterANormalFetchAndHeadsRound(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
	prFollowPress(t, m, prFollowAgent)
	prFollowHeads(m)
	prFollowFetch(m, prTestData())
	prFollowHeads(m)
	if got := prFollowSelected(m); got != 103 || m.workspace.pr.follow.waiting {
		t.Fatalf("normal round: #%d, waiting %t", got, m.workspace.pr.follow.waiting)
	}
}

func TestFollowIsIgnoredWhileQuitting(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{prKey201: prFollowAgent}
	prFollowPress(t, m, prFollowAgent)
	m.queueRail([]uirail.Mutation{{Kind: uirail.SaveCollapsed, Collapsed: []string{"late"}}}, 0, false)
	m.requestQuit()
	if !m.effects.Quitting {
		t.Fatal("test setup: the quit was not accepted")
	}
	prFollowFetch(m, prTestData())
	l := m.workspace.pr.list
	if m.workspace.pr.follow.waiting || prFollowSelected(m) != 101 || l.View() != list.Others || l.ShowHidden() {
		t.Fatalf("a late fetch moved the list while quitting: #%d, view %v, waiting %t", prFollowSelected(m), l.View(), m.workspace.pr.follow.waiting)
	}
	if got := prStatus(m); got != "" {
		t.Fatalf("a late fetch said %q while quitting", got)
	}
}

func TestFollowSaysNothingWhileTheFetchFails(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{"acme/web#999": prFollowAgent}
	prFollowPress(t, m, prFollowAgent)
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, err: errors.New("down")})
	prFollowHeads(m)
	if got := prStatus(m); got != "" || !m.workspace.pr.follow.waiting {
		t.Fatalf("a failed read said %q or ended the follow (waiting %t)", got, m.workspace.pr.follow.waiting)
	}
}

func TestFollowIsClearedByTheFirstPRViewKeyAndByLeave(t *testing.T) {
	t.Run("a key", func(t *testing.T) {
		m := shotModel()
		m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
		prFollowPress(t, m, prFollowAgent)
		m.handleKey(runeKey("j"))
		if m.workspace.pr.follow.waiting {
			t.Fatal("a PR view key left the follow waiting")
		}
		prFollowFetch(m, prTestData())
		if got := prFollowSelected(m); got != 101 {
			t.Fatalf("the cursor is on #%d after the user took control, want the first row #101", got)
		}
	})
	t.Run("the wheel", func(t *testing.T) {
		m := shotModel()
		prFollowPress(t, m, prFollowAgent)
		m.handleMsg(tea.MouseMsg{X: 5, Y: 8, Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
		if m.workspace.pr.follow.waiting {
			t.Fatal("the wheel left the follow waiting")
		}
	})
	t.Run("a click", func(t *testing.T) {
		m := shotModel()
		prFollowPress(t, m, prFollowAgent)
		m.handleMsg(tea.MouseMsg{X: 5, Y: 8, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
		if m.workspace.pr.follow.waiting {
			t.Fatal("a click left the follow waiting")
		}
	})
	t.Run("leave", func(t *testing.T) {
		m := shotModel()
		prFollowPress(t, m, prFollowAgent)
		if !m.workspace.pr.follow.waiting {
			t.Fatal("test setup: no waiting follow")
		}
		m.prLeave()
		if !prFollowIdle(m) {
			t.Fatalf("leaving kept the follow %+v", m.workspace.pr.follow)
		}
	})
}

func TestAFollowFromAnEarlierVisitNeverLandsOnALaterOne(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent, "acme/web#102": "auth-refresh"}
	prFollowPress(t, m, prFollowAgent)
	earlier := m.workspace.pr.gen
	m.prLeave()
	prFollowPress(t, m, "auth-refresh")
	if got := m.workspace.pr.follow; !got.waiting || got.id != "auth-refresh" {
		t.Fatalf("the second visit follows %+v, want auth-refresh", got)
	}
	data := prTestData()
	m.handleMsg(prFetchMsg{gen: earlier, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own, Repos: map[string]github.RepoInfo{"acme/web": {}}}})
	m.handleMsg(prHeadsMsg{gen: earlier, seq: m.workspace.pr.headsSeq + 5, heads: []link.Head{{SessionID: "auth-refresh", Repo: "acme/web", SHA: prTestSHA}}})
	m.handleMsg(prConfigMsg{gen: earlier, seq: m.workspace.pr.cfgSeq, err: errors.New("stale")})
	pr := &m.workspace.pr
	if _, _, ok := pr.list.Selected(); ok || !pr.follow.waiting || pr.follow.fetched || len(pr.heads) != 0 || pr.cfgFailed {
		t.Fatalf("an answer of the earlier visit reached this one: rows %t, follow %+v, heads %d, cfgFailed %t", ok, pr.follow, len(pr.heads), pr.cfgFailed)
	}
	prFollowFetch(m, data)
	if got := prFollowSelected(m); got != 102 {
		t.Fatalf("the later visit landed on #%d, want auth-refresh's #102", got)
	}
}

func TestFollowKeepsTheAgentOfThePressWhenTheRailMovesAfterwards(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent, "acme/web#102": "auth-refresh"}
	prFollowPress(t, m, prFollowAgent)
	m.selectSessionRow(t, "auth-refresh")
	prFollowFetch(m, prTestData())
	if got := prFollowSelected(m); got != 103 {
		t.Fatalf("after the rail moved the cursor landed on #%d, want the original agent's #103", got)
	}
}

func TestFollowStaysPutWhenALaterReadHasAHigherRankedMatch(t *testing.T) {
	data := prTestData()
	data.Others[1].PR.HeadOID = prTestSHA
	m := shotModel()
	prFollowPress(t, m, prFollowAgent)
	prFollowFetch(m, data)
	prFollowHeads(m, link.Head{SessionID: prFollowAgent, Repo: "acme/web", SHA: prTestSHA})
	if got := prFollowSelected(m); got != 102 || m.workspace.pr.follow.waiting {
		t.Fatalf("test setup: #%d, waiting %t; want a landing on #102", got, m.workspace.pr.follow.waiting)
	}
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
	prFollowFetch(m, data)
	prFollowHeads(m, link.Head{SessionID: prFollowAgent, Repo: "acme/web", SHA: prTestSHA})
	if got := prFollowSelected(m); got != 102 {
		t.Fatalf("a later explicit link moved the cursor to #%d", got)
	}
}

func TestPrShowFailedAndEnterDoNotFollow(t *testing.T) {
	m := prLinkedModel(t)
	m.workspace.pr.follow = prFollow{}
	m.workspace.pr.links = map[string]string{prKey103: "notes"}
	i := prSessionIndex(t, m, prLinkedID)
	m.workspace.sessions[i].ID = "unlisted"
	prFollowHeads(m, link.Head{SessionID: "unlisted", Repo: "acme/web", SHA: prTestSHA})
	if got := prFollowSelected(m); got != 101 {
		t.Fatalf("test setup: selected #%d, want #101", got)
	}
	gen := m.workspace.pr.gen
	m.handleKey(key("enter"))
	if !m.prActive() {
		t.Fatal("a failed open left the PR view")
	}
	if m.workspace.pr.gen != gen+2 || !strings.Contains(m.errBar.text, "is not listed in the sidebar") {
		t.Fatalf("prShowFailed did not run: generation %d (was %d), notice %q", m.workspace.pr.gen, gen, m.errBar.text)
	}
	if got := prFollowSelected(m); got != 101 || !prFollowIdle(m) {
		t.Fatalf("the failed open followed: selected #%d, follow %+v", got, m.workspace.pr.follow)
	}
}

func TestPREnterOnARowLeavesNoFollow(t *testing.T) {
	m := prLinkedModel(t)
	m.handleKey(key("enter"))
	if m.workspace.pr.on || !prFollowIdle(m) {
		t.Fatalf("enter: PR view %t, follow %+v", m.workspace.pr.on, m.workspace.pr.follow)
	}
}

func TestPWithNoAgentSelectedOpensThePRViewAsToday(t *testing.T) {
	for _, tc := range []struct {
		name  string
		model func(t *testing.T) *Model
		pick  func(t *testing.T, m *Model)
	}{
		{"a group row", func(*testing.T) *Model { return shotModel() }, func(t *testing.T, m *Model) { m.selectGroupRow(t, "backend") }},
		{"the root row", func(*testing.T) *Model { return shotModel() }, func(t *testing.T, m *Model) {
			if !m.rail.Focus(uirail.Selection{Kind: uirail.GroupRow}) {
				t.Fatal("test setup: no root row")
			}
		}},
		{"an empty list reconciled to the root row", func(*testing.T) *Model {
			m := shotModel()
			m.workspace.sessions = nil
			m.rebuildRows()
			return m
		}, func(*testing.T, *Model) {}},
		{"a rail never reconciled, with no selection", func(*testing.T) *Model {
			m := shotModel()
			m.rail = uirail.New(nil)
			return m
		}, func(t *testing.T, m *Model) {
			if _, ok := m.rail.Selected(); ok {
				t.Fatal("test setup: the empty rail selects a row")
			}
		}},
		{"a remote connection row", func(t *testing.T) *Model { return connectedModel(t, &fakeSSH{}) }, func(t *testing.T, m *Model) {
			if !m.rail.Focus(boxRow) {
				t.Fatal("test setup: no connection row")
			}
		}},
		{"a remote session row", func(t *testing.T) *Model { return connectedModel(t, &fakeSSH{}) }, func(t *testing.T, m *Model) {
			for _, row := range m.rail.Rows() {
				if row.Kind == uirail.SessionRow && row.Remote() && m.rail.Focus(row.Selection) {
					return
				}
			}
			t.Fatal("test setup: no remote session row")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := tc.model(t)
			m.layout.width, m.layout.height = 120, 34
			tc.pick(t, m)
			if _, ok := m.selected(); ok {
				t.Fatal("test setup: an agent is selected")
			}
			m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
			preparedView(m)
			m.handleKey(prToggleKey(m))
			if !m.prActive() || !prFollowIdle(m) {
				t.Fatalf("PR view %t, follow %+v", m.prActive(), m.workspace.pr.follow)
			}
			prFollowFetch(m, prTestData())
			if got := prFollowSelected(m); got != 101 {
				t.Fatalf("with no agent the cursor moved to #%d", got)
			}
		})
	}
}

func TestFollowIgnoresAStalePositiveHeadsReplyAfterAFresherOne(t *testing.T) {
	data := prTestData()
	data.Others[1].PR.HeadOID = prTestSHA
	head := link.Head{SessionID: prFollowAgent, Repo: "acme/web", SHA: prTestSHA}
	setup := func(t *testing.T) (*Model, uint64, uint64) {
		m := shotModel()
		m.workspace.pr.cfg = prconfig.Config{Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}, {Name: "acme/api", Path: "/tmp/acme-api"}}}
		m.workspace.pr.links = map[string]string{"acme/api#999": prFollowAgent}
		prFollowPress(t, m, prFollowAgent)
		enterScan := m.workspace.pr.headsSeq
		prFollowFetchRepos(m, data, "acme/web")
		return m, enterScan, m.workspace.pr.headsSeq
	}
	t.Run("the fresh no-match reply first", func(t *testing.T) {
		m, enterScan, afterScan := setup(t)
		prFollowHeadsSeq(m, afterScan)
		if !m.workspace.pr.follow.waiting || prFollowSelected(m) != 101 {
			t.Fatalf("test setup: waiting %t, #%d", m.workspace.pr.follow.waiting, prFollowSelected(m))
		}
		prFollowHeadsSeq(m, enterScan, head)
		if len(m.workspace.pr.heads) != 0 || prFollowSelected(m) != 101 || !m.workspace.pr.follow.waiting || prStatus(m) != "" {
			t.Fatalf("the stale scan was applied: heads %d, #%d, waiting %t, status %q",
				len(m.workspace.pr.heads), prFollowSelected(m), m.workspace.pr.follow.waiting, prStatus(m))
		}
	})
	t.Run("in order both apply", func(t *testing.T) {
		m, enterScan, afterScan := setup(t)
		prFollowHeadsSeq(m, enterScan, head)
		if len(m.workspace.pr.heads) != 1 || prFollowSelected(m) != 102 {
			t.Fatalf("the older scan, first, did not apply: heads %d, #%d", len(m.workspace.pr.heads), prFollowSelected(m))
		}
		prFollowHeadsSeq(m, afterScan, head)
		if len(m.workspace.pr.heads) != 1 || prFollowSelected(m) != 102 {
			t.Fatalf("the newer scan did not apply: heads %d, #%d", len(m.workspace.pr.heads), prFollowSelected(m))
		}
	})
}

func TestFollowAnAcceptedReadReplacesTheRepoSetAndTheThreshold(t *testing.T) {
	cfg := prconfig.Config{Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}, {Name: "acme/api", Path: "/tmp/acme-api"}}}
	setup := func(t *testing.T) *Model {
		m := shotModel()
		m.workspace.pr.cfg = cfg
		m.workspace.pr.links = map[string]string{"acme/web#999": prFollowAgent}
		prFollowPress(t, m, prFollowAgent)
		return m
	}
	t.Run("partial then full", func(t *testing.T) {
		m := setup(t)
		prFollowFetchRepos(m, prTestData(), "acme/api")
		first := m.workspace.pr.headsSeq
		prFollowFetchRepos(m, prTestData(), "acme/web", "acme/api")
		second := m.workspace.pr.headsSeq
		prFollowHeadsSeq(m, first)
		if !m.workspace.pr.follow.waiting || prStatus(m) != "" {
			t.Fatalf("the scan of the first read settled the second: waiting %t, status %q", m.workspace.pr.follow.waiting, prStatus(m))
		}
		prFollowHeadsSeq(m, second)
		if m.workspace.pr.follow.waiting || prStatus(m) != "no open PR in the list for "+prFollowAgent {
			t.Fatalf("the scan of the full read: waiting %t, status %q", m.workspace.pr.follow.waiting, prStatus(m))
		}
	})
	t.Run("full then partial", func(t *testing.T) {
		m := setup(t)
		prFollowFetchRepos(m, prTestData(), "acme/web", "acme/api")
		first := m.workspace.pr.headsSeq
		prFollowFetchRepos(m, prTestData(), "acme/api")
		second := m.workspace.pr.headsSeq
		prFollowHeadsSeq(m, second)
		if !m.workspace.pr.follow.waiting || prStatus(m) != "" {
			t.Fatalf("the first, full read still counted: waiting %t, status %q", m.workspace.pr.follow.waiting, prStatus(m))
		}
		prFollowHeadsSeq(m, first)
		if !m.workspace.pr.follow.waiting || prStatus(m) != "" {
			t.Fatalf("the older scan settled: waiting %t, status %q", m.workspace.pr.follow.waiting, prStatus(m))
		}
	})
}
