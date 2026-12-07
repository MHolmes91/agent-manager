package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	prFollowAgent = prLinkedID
	prKey103      = "acme/web#103"
	prKey201      = "acme/web#201"
)

func prFollowFetch(m *Model, data list.Data) {
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
}

func prFollowHeads(m *Model, heads ...link.Head) {
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen, heads: heads})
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

func TestFollowPicksExplicitBeforeNameBeforeHeadThenVisibleThenOwnThenHighestNumber(t *testing.T) {
	type res struct {
		key string
		src link.Source
	}
	for _, tc := range []struct {
		name       string
		resolved   []res
		hidden     []string
		showHidden bool
		want       int
	}{
		{"explicit over name over head", []res{{"acme/web#101", link.SourceHead}, {"acme/web#102", link.SourceName}, {"acme/web#103", link.SourceExplicit}}, nil, false, 103},
		{"name over head", []res{{"acme/web#101", link.SourceHead}, {"acme/web#102", link.SourceName}}, nil, false, 102},
		{"a lower number wins by source", []res{{"acme/web#103", link.SourceHead}, {"acme/web#101", link.SourceExplicit}}, nil, false, 101},
		{"visible over concealed", []res{{"acme/web#103", link.SourceExplicit}, {"acme/web#102", link.SourceExplicit}}, []string{"acme/web#103"}, false, 102},
		{"both shown with h", []res{{"acme/web#103", link.SourceExplicit}, {"acme/web#102", link.SourceExplicit}}, []string{"acme/web#103"}, true, 103},
		{"source over visibility", []res{{"acme/web#103", link.SourceExplicit}, {"acme/web#102", link.SourceHead}}, []string{"acme/web#103"}, false, 103},
		{"own over others", []res{{"acme/web#103", link.SourceExplicit}, {prKey201, link.SourceExplicit}}, nil, false, 201},
		{"highest number", []res{{"acme/web#101", link.SourceExplicit}, {"acme/web#103", link.SourceExplicit}, {"acme/web#102", link.SourceExplicit}}, nil, false, 103},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := prModel(t)
			pr := &m.workspace.pr
			hidden := map[string]bool{}
			for _, k := range tc.hidden {
				hidden[k] = true
			}
			data := prTestData()
			data.Hidden = hidden
			pr.list.SetData(data)
			if tc.showHidden {
				pr.list.Key("h")
			}
			pr.resolved = map[string]link.Resolution{"acme/web#104": {SessionID: "someone-else", Source: link.SourceExplicit}}
			for _, r := range tc.resolved {
				pr.resolved[r.key] = link.Resolution{SessionID: prFollowAgent, Source: r.src}
			}
			_, number, ok := m.prFollowPick(prFollowAgent, "")
			if !ok || number != tc.want {
				t.Fatalf("pick #%d (%t), want #%d", number, ok, tc.want)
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
	prFollowLeave(t, m)
	if label := m.prViewLabel(); label != "PR #103" {
		t.Fatalf("the footer label for a terminal tab is %q, want PR #103", label)
	}
}

func TestFollowMissingSaysOneLineOnlyForAnAgentWithAnExplicitLinkOrTagName(t *testing.T) {
	const line = "no open PR in the list for "
	cfg := prconfig.Config{Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}}}
	for _, tc := range []struct {
		name   string
		setup  func(m *Model)
		agent  string
		wanted string
	}{
		{"explicit link to an unlisted PR", func(m *Model) { m.workspace.pr.links = map[string]string{"acme/web#999": prFollowAgent} }, prFollowAgent, line + prFollowAgent},
		{"a tombstone is no link", func(m *Model) { m.workspace.pr.links = map[string]string{"acme/web#999": ""} }, prFollowAgent, ""},
		{"a tag name of a configured repo", func(m *Model) { m.workspace.sessions[prSessionIndex(t, m, "notes")].Name = "pr-web-999" }, "pr-web-999", line + "pr-web-999"},
		{"a tag name of another repo", func(m *Model) { m.workspace.sessions[prSessionIndex(t, m, "notes")].Name = "pr-api-999" }, "pr-api-999", ""},
		{"a name that only starts like a tag", func(m *Model) { m.workspace.sessions[prSessionIndex(t, m, "notes")].Name = "pr-web-fix" }, "pr-web-fix", ""},
		{"a plain agent", func(*Model) {}, prFollowAgent, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := shotModel()
			m.workspace.pr.cfg = cfg
			tc.setup(m)
			prFollowPress(t, m, tc.agent)
			prFollowHeads(m)
			prFollowFetch(m, prTestData())
			if got := prStatus(m); got != "" || !m.workspace.pr.follow.waiting {
				t.Fatalf("before the heads that follow the fetch: status %q, waiting %t", got, m.workspace.pr.follow.waiting)
			}
			prFollowHeads(m)
			if got := prStatus(m); got != tc.wanted || m.workspace.pr.follow.waiting {
				t.Fatalf("status %q, waiting %t; want %q and a settled follow", got, m.workspace.pr.follow.waiting, tc.wanted)
			}
			m.workspace.pr.list.SetStatus("")
			prFollowHeads(m)
			prFollowFetch(m, prTestData())
			if got := prStatus(m); got != "" {
				t.Fatalf("the line came back: %q", got)
			}
		})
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
		if m.workspace.pr.follow != (prFollow{}) {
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
	m.handleMsg(prFetchMsg{gen: earlier, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	if _, _, ok := m.workspace.pr.list.Selected(); ok || !m.workspace.pr.follow.waiting {
		t.Fatal("a fetch of the earlier visit reached the list or ended the follow")
	}
	prFollowFetch(m, data)
	if got := prFollowSelected(m); got != 102 {
		t.Fatalf("the later visit landed on #%d, want auth-refresh's #102", got)
	}
}

func TestPrShowFailedAndEnterDoNotFollow(t *testing.T) {
	m := prLinkedModel(t)
	m.workspace.pr.links = map[string]string{prKey103: "notes"}
	i := prSessionIndex(t, m, prLinkedID)
	m.workspace.sessions[i].ID = "unlisted"
	prFollowHeads(m, link.Head{SessionID: "unlisted", Repo: "acme/web", SHA: prTestSHA})
	if got := prFollowSelected(m); got != 101 {
		t.Fatalf("test setup: selected #%d, want #101", got)
	}
	m.handleKey(key("enter"))
	if !m.prActive() {
		t.Fatal("a failed open left the PR view")
	}
	if got := prFollowSelected(m); got != 101 || m.workspace.pr.follow != (prFollow{}) {
		t.Fatalf("the failed open followed: selected #%d, follow %+v", got, m.workspace.pr.follow)
	}
}

func TestPREnterOnARowLeavesNoFollow(t *testing.T) {
	m := prLinkedModel(t)
	m.handleKey(key("enter"))
	if m.workspace.pr.on || m.workspace.pr.follow != (prFollow{}) {
		t.Fatalf("enter: PR view %t, follow %+v", m.workspace.pr.on, m.workspace.pr.follow)
	}
}

func TestPWithNoAgentSelectedOpensThePRViewAsToday(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
	prFollowPress(t, m, "notes")
	prFollowFetch(m, prTestData())
	prFollowLeave(t, m)
	m.selectGroupRow(t, "backend")
	preparedView(m)
	m.handleKey(prToggleKey(m))
	if !m.prActive() || m.workspace.pr.follow != (prFollow{}) {
		t.Fatalf("a group row: PR view %t, follow %+v", m.prActive(), m.workspace.pr.follow)
	}
	if got := prFollowSelected(m); got != 101 {
		t.Fatalf("a group row moved the cursor to #%d", got)
	}
}

func prFooterOf(m *Model) string {
	preparedView(m)
	return ansi.Strip(m.footer().Text)
}

func TestFooterShowsPRNumberOnlyWhenTheSelectedAgentMapsToAListedPR(t *testing.T) {
	m := shotModel()
	m.selectSessionRow(t, prFollowAgent)
	if footer := prFooterOf(m); !strings.Contains(footer, "PRs") || strings.Contains(footer, "PR #") {
		t.Fatalf("before any PR view the footer reads:\n%s", footer)
	}
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
	prFollowPress(t, m, "notes")
	prFollowFetch(m, prTestData())
	prFollowLeave(t, m)
	m.selectSessionRow(t, prFollowAgent)
	if footer := prFooterOf(m); !strings.Contains(footer, "PR #103") {
		t.Fatalf("the agent with a listed PR gets no PR #103:\n%s", footer)
	}
	for name, sel := range map[string]func(){
		"another agent": func() { m.selectSessionRow(t, "notes") },
		"a group":       func() { m.selectGroupRow(t, "backend") },
	} {
		sel()
		if footer := prFooterOf(m); !strings.Contains(footer, "PRs") || strings.Contains(footer, "PR #") {
			t.Fatalf("%s: the footer reads:\n%s", name, footer)
		}
	}
	m.selectSessionRow(t, prFollowAgent)
	m.workspace.pr.resolved = map[string]link.Resolution{"acme/web#999": {SessionID: prFollowAgent, Source: link.SourceExplicit}}
	if footer := prFooterOf(m); strings.Contains(footer, "PR #") {
		t.Fatalf("an unlisted PR got a number:\n%s", footer)
	}
}

func TestFooterLabelIsClickableAndEntersOnThatPR(t *testing.T) {
	m := shotModel()
	m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
	prFollowPress(t, m, "notes")
	prFollowFetch(m, prTestData())
	prFollowLeave(t, m)
	m.selectSessionRow(t, prFollowAgent)
	preparedView(m)
	m = clickLabel(t, m, "PR #103")
	if !m.prActive() || prFollowSelected(m) != 103 {
		t.Fatalf("clicking PR #103: PR view %t, selected #%d", m.prActive(), prFollowSelected(m))
	}
}

func TestFooterFitsAtWidths29And80(t *testing.T) {
	for _, width := range []int{29, 50, 80} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			m := shotModel()
			m.layout.width = width
			m.workspace.pr.links = map[string]string{prKey103: prFollowAgent}
			prFollowPress(t, m, "notes")
			data := prTestData()
			data.Others[2].PR.Number = 123456
			m.workspace.pr.links = map[string]string{"acme/web#123456": prFollowAgent}
			prFollowFetch(m, data)
			prFollowLeave(t, m)
			m.selectSessionRow(t, "notes")
			plain := prFooterOf(m)
			m.selectSessionRow(t, prFollowAgent)
			labelled := prFooterOf(m)
			if m.prViewLabel() != "PR #123456" {
				t.Fatalf("test setup: label %q", m.prViewLabel())
			}
			if lipgloss.Height(labelled) != lipgloss.Height(plain) {
				t.Fatalf("the label changed the footer height from %d to %d:\n%s", lipgloss.Height(plain), lipgloss.Height(labelled), labelled)
			}
			for _, row := range strings.Split(labelled, "\n") {
				if ansi.StringWidth(row) > width {
					t.Fatalf("a footer row is wider than %d: %q", width, row)
				}
			}
			if width == 80 && !strings.Contains(labelled, "PR #123456") {
				t.Fatalf("the label does not fit at %d columns:\n%s", width, labelled)
			}
		})
	}
}
