package ui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// leftColumn is each body row of the frame cut at the divider.
func leftColumn(m *Model, frame string) []string {
	rows := strings.Split(ansi.Strip(frame), "\n")
	y0, y1 := m.bodyYRange()
	var out []string
	for y := y0; y < y1 && y < len(rows); y++ {
		out = append(out, ansi.Truncate(rows[y], m.dividerX(), ""))
	}
	return out
}

func TestPRViewPaintsTheListInTheLeftColumn(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprintf("full=%t", full), func(t *testing.T) {
			m := prModel(t)
			m.prefs.fullLayout = full
			frame := preparedView(m)
			left := strings.Join(leftColumn(m, frame), "\n")
			if full {
				left = ansi.Strip(frame)
			}
			for _, want := range []string{"AWAITING (human)", "#101", "#103", "others' PRs"} {
				if !strings.Contains(left, want) {
					t.Errorf("the left column painted no %q:\n%s", want, left)
				}
			}
			if strings.Contains(ansi.Strip(frame), "db-migrations") {
				t.Errorf("the frame still paints a real rail row:\n%s", ansi.Strip(frame))
			}
		})
	}
}

func TestPRViewFullLayoutPaintsTheList(t *testing.T) {
	m := prModel(t)
	m.prefs.fullLayout = true
	if !strings.Contains(ansi.Strip(preparedView(m)), "#102") {
		t.Fatal("the full layout painted no PR row")
	}
	y := prRowY(t, m, "#103")
	m = leftClick(m, m.layout.width-10, y)
	if got := prSelected(t, m); got != 103 {
		t.Fatalf("a click across the full row selected #%d, want #103", got)
	}
	if strings.Contains(ansi.Strip(preparedView(m)), "resize") {
		t.Fatal("the full layout footer names resize, which has no divider to move")
	}
}

func TestPRViewFocusedSessionPaintsTheRealRail(t *testing.T) {
	m := prModel(t)
	m.push(newFocusSurface(m))
	if m.prActive() {
		t.Fatal("the PR view stays active over a focused session")
	}
	frame := ansi.Strip(preparedView(m))
	if !strings.Contains(frame, "db-migrations") || strings.Contains(frame, "#101") {
		t.Fatalf("a focused session should paint the real rail:\n%s", frame)
	}
	m.Pop()
	if !m.prActive() || !strings.Contains(ansi.Strip(preparedView(m)), "#101") {
		t.Fatal("leaving focus did not bring the PR view back")
	}
}

func TestPRViewDetailShowsTheSelectedPR(t *testing.T) {
	m := prModel(t)
	frame := ansi.Strip(preparedView(m))
	for _, want := range []string{"Fix the flaky login test", "https://github.com/acme/web/pull/101", "by someone", "AWAITING (human)"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the detail painted no %q", want)
		}
	}
	m.workspace.pr.list.SetData(list.Data{})
	if !strings.Contains(ansi.Strip(preparedView(m)), "Select a pull request") {
		t.Fatal("an empty list painted no hint")
	}
}

func TestPRViewFooterHeightMatchesNormalMode(t *testing.T) {
	for _, width := range []int{50, 80, 120} {
		for _, row := range []string{"notes", "backend"} {
			for _, pending := range []bool{false, true} {
				m := shotModel()
				m.layout.width = width
				m.release.FeedPending = pending
				if row == "backend" {
					m.selectGroupRow(t, row)
				} else {
					m.selectSessionRow(t, row)
				}
				preparedView(m)
				normal := lipgloss.Height(m.footer().Text)
				m.handleKey(prToggleKey(m))
				if !m.prActive() {
					t.Fatal("the PR toggle key did not enter the PR view")
				}
				preparedView(m)
				if got := lipgloss.Height(m.footer().Text); got != normal {
					t.Errorf("width %d, %s, pending %t: PR footer %d rows, normal %d", width, row, pending, got, normal)
				}
				refs := m.legendReference()
				for _, tiers := range m.prLegendRefs() {
					if !slices.ContainsFunc(refs, func(ref []legendSection) bool { return reflect.DeepEqual(ref, tiers) }) {
						t.Fatalf("width %d: the footer's height reference leaves out the PR tiers %+v", width, tiers)
					}
				}
				if !slices.ContainsFunc(m.prLegendRefs(), func(ref []legendSection) bool { return prTiersWithin(m.prTiers(), ref) }) {
					t.Fatalf("width %d, pending %t: no reference holds the painted PR tiers %+v", width, pending, m.prTiers())
				}
			}
		}
	}
}

func TestPRViewFooterPairsAreClickable(t *testing.T) {
	m := shotModel()
	preparedView(m)
	m = clickLabel(t, m, "PRs")
	if !m.prActive() {
		t.Fatal("clicking the PRs pair did not enter the PR view")
	}
	data := prTestData()
	data.Others[2].State = classify.Handled
	m.workspace.pr.list.SetData(data)
	m = clickLabel(t, m, "show hidden (1)")
	if !m.workspace.pr.list.ShowHidden() {
		t.Fatal("clicking show hidden did not show the handled row")
	}
	m.workspace.pr.list.SetStatus("nothing hidden")
	m = clickLabel(t, m, "refresh")
	if got := m.workspace.pr.list.Status(); got == "nothing hidden" || len(m.surfaces) != 0 || !m.prActive() {
		t.Fatalf("clicking refresh did not reach the list: status %q, surfaces %d", got, len(m.surfaces))
	}
	m = clickLabel(t, m, "back")
	if m.workspace.pr.on {
		t.Fatal("clicking back did not leave the PR view")
	}
}

func TestPRViewDetailPaintsGitHubTextInert(t *testing.T) {
	m := prModel(t)
	hostile := prTestPR(101, "evil\x1b]52;c;aGk=\x07title\x1b[2J\rtail\u202e")
	hostile.URL = "https://github.com/acme/web/pull/101\x1b]8;;https://bad\x07\r"
	hostile.Author.Login = "some\x1b[31mone\u009b\r"
	hostile.HeadOID = "ab\x1b]52;c;aGk=\x07cdef0123456789"
	hostile.ChecksState = "FAIL\x1b[2JURE"
	hostile.ReviewDecision = "CHANGES\u202e_REQUESTED"
	hostile.Requests = []domain.Request{{User: "rev\x1b]8;;https://bad\x07iewer"}, {TeamOrg: "acme", TeamSlug: "plat\rform"}}
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen, heads: []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: hostile.HeadOID}}})
	m.workspace.sessions[prSessionIndex(t, m, prLinkedID)].Name = "sess\x1b]52;c;aGk=\x07ion\u009b"
	m.workspace.pr.others, m.workspace.pr.own = []classify.Item{{PR: hostile, State: classify.AwaitingHuman}}, nil
	m.prSetData()
	frame := preparedView(m)
	for _, bad := range []string{"\x1b]52", "\x1b[2J", "\x1b]8;;https://bad", "\x07", "\r", "\u202e", "\u009b", "\x1b[31mone"} {
		if strings.Contains(frame, bad) {
			t.Errorf("the frame carries %q from GitHub text", bad)
		}
	}
	plain := ansi.Strip(frame)
	for _, want := range []string{"eviltitle tail", "https://github.com/acme/web/pull/101", "by someone",
		"abcdef0", "failure", "changes requested", "reviewer, plat form", "session (working)"} {
		if !strings.Contains(plain, want) {
			t.Errorf("the detail lost %q:\n%s", want, plain)
		}
	}
}

func TestPRDetailPaneNamesTheLinkedSession(t *testing.T) {
	m := prLinkedModel(t)
	m.prefs.fullLayout = false
	frame := ansi.Strip(preparedView(m))
	for _, want := range []string{"head", "0123456", "session", prLinkedID + " (working)"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the detail painted no %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "01234567") {
		t.Error("the head SHA is longer than 7 characters")
	}
	m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen})
	if frame := ansi.Strip(preparedView(m)); strings.Contains(frame, prLinkedID+" (working)") || !strings.Contains(frame, "none checked out") {
		t.Fatalf("an unlinked PR still names a session:\n%s", frame)
	}
}

func TestPRDetailPaneWrapsToThePaneWidth(t *testing.T) {
	m := prModel(t)
	long := prTestPR(101, strings.Repeat("wrapping title words ", 12)+"END")
	long.Requests = []domain.Request{{User: "alice"}, {User: "bob"}, {TeamSlug: "a-very-long-team-slug"}}
	m.workspace.pr.list.SetData(list.Data{Others: []classify.Item{{PR: long, State: classify.AwaitingHuman}}})
	width := m.layout.width - m.dividerX() - 1
	lines, _ := m.prContentLines(width, 40)
	var text []string
	for _, line := range lines {
		plain := ansi.Strip(line.Text)
		if ansi.StringWidth(plain) > width {
			t.Errorf("line %q is wider than %d", plain, width)
		}
		text = append(text, plain)
	}
	if joined := strings.Join(text, "\n"); !strings.Contains(joined, "END") || strings.Contains(joined, "…") {
		t.Fatalf("the title was cut instead of wrapped:\n%s", joined)
	}
}

func TestPRViewFooterOpenPairFocusesTheLinkedSession(t *testing.T) {
	m := prLinkedModel(t)
	// The probe is left queued: shotModel has no store for it to read.
	x, y := paintedCell(t, m, "focus")
	m = leftClick(m, x, y)
	if id, ok := prProbeFor(m); m.workspace.pr.on || !ok || id != prLinkedID || railSelectedSession(m).ID != prLinkedID {
		t.Fatalf("clicking focus: PR view %t, selected %q", m.workspace.pr.on, railSelectedSession(m).ID)
	}
}

func TestPRViewDetailPaintsTheListStatus(t *testing.T) {
	m := prModel(t)
	if strings.Contains(ansi.Strip(preparedView(m)), "nothing hidden") {
		t.Fatal("test setup: the status shows before h")
	}
	m.handleKey(runeKey("h"))
	if !strings.Contains(ansi.Strip(preparedView(m)), "nothing hidden") {
		t.Fatalf("h with nothing concealed painted no status:\n%s", ansi.Strip(preparedView(m)))
	}
	data := prTestData()
	data.Others[0].PR.InMergeQueue, data.Others[0].PR.QueuePosition = true, 2
	m.workspace.pr.list.SetData(data)
	m.handleKey(runeKey("g"))
	m.handleKey(runeKey("g"))
	if prSelected(t, m) != 101 {
		t.Fatalf("test setup: selected #%d, want #101", prSelected(t, m))
	}
	if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "queued #2 of acme/web") {
		t.Fatalf("the merge queue status is not painted:\n%s", frame)
	}
}

// prTiersWithin is whether every painted pair is in the reference tier,
// in order, at a label no wider: such a tier never wraps to more rows.
func prTiersWithin(painted, ref []legendSection) bool {
	if len(painted) != len(ref) {
		return false
	}
	for i, tier := range painted {
		pairs, at := ref[i].Pairs, 0
		for _, pair := range tier.Pairs {
			for at < len(pairs) && (pairs[at][0] != pair[0] || ansi.StringWidth(pairs[at][1]) < ansi.StringWidth(pair[1])) {
				at++
			}
			if at == len(pairs) {
				return false
			}
			at++
		}
		for _, alert := range tier.Alerts {
			if !slices.ContainsFunc(ref[i].Alerts, func(a [2]string) bool {
				return a[0] == alert[0] && ansi.StringWidth(a[1]) >= ansi.StringWidth(alert[1])
			}) {
				return false
			}
		}
	}
	return true
}
