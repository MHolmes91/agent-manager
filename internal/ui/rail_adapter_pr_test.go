package ui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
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
				m.handleKey(runeKey("p"))
				if !m.prActive() {
					t.Fatal("p did not enter the PR view")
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
				if !slices.ContainsFunc(refs, func(ref []legendSection) bool { return reflect.DeepEqual(ref, m.prTiers()) }) {
					t.Fatalf("width %d, pending %t: the painted PR tiers are not a reference", width, pending)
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
	m.workspace.pr.list.SetData(prTestData())
	m = clickLabel(t, m, "quiet")
	if got := m.workspace.pr.list.Status(); got != "nothing hidden" {
		t.Fatalf("clicking quiet: status %q, want nothing hidden", got)
	}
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
	m.workspace.pr.list.SetData(list.Data{Others: []classify.Item{{PR: hostile, State: classify.AwaitingHuman}}})
	frame := preparedView(m)
	for _, bad := range []string{"\x1b]52", "\x1b[2J", "\x1b]8;;https://bad", "\x07", "\r", "\u202e", "\u009b", "\x1b[31mone"} {
		if strings.Contains(frame, bad) {
			t.Errorf("the frame carries %q from GitHub text", bad)
		}
	}
	plain := ansi.Strip(frame)
	for _, want := range []string{"eviltitle tail", "https://github.com/acme/web/pull/101", "by someone"} {
		if !strings.Contains(plain, want) {
			t.Errorf("the detail lost %q:\n%s", want, plain)
		}
	}
}
