package list

import (
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

const longStatus = "approving acme/web#3631 at abcdef1 now, waiting for GitHub to answer the request before anything else happens"

func TestStatusLineReservesTwoLinesAndWraps(t *testing.T) {
	l := newList(fixture(), Options{})
	if got := l.Lines(40, 18); len(got) != 13 || strings.TrimSpace(plain(got)[len(got)-1]) == "" {
		t.Fatalf("nothing to show: %d lines, want the 13 of the frame and no reserved line:\n%s", len(got), strings.Join(plain(got), "\n"))
	}

	l.SetStatus("merged acme/web#3631")
	got := frame(l, 40, 18)
	if len(got) != 18 || got[17] != "merged acme/web#3631" || strings.TrimSpace(got[16]) != "" {
		t.Errorf("one line status: want it on the last of 18 lines with one line reserved:\n%s", strings.Join(got, "\n"))
	}
	if l.bodyH != 16 {
		t.Errorf("body height %d, want 16 (18 less the tab line and the status line)", l.bodyH)
	}

	l.SetStatus("approving acme/web#3631 now, waiting for GitHub")
	got = frame(l, 40, 18)
	if got[16] != "approving acme/web#3631 now, waiting for" || got[17] != "GitHub" {
		t.Errorf("wrapped status:\n%s", strings.Join(got[14:], "\n"))
	}
	if l.bodyH != 15 {
		t.Errorf("body height %d, want 15 with two status lines", l.bodyH)
	}

	l.SetStatus(longStatus)
	got = frame(l, 40, 18)
	if !strings.HasSuffix(got[17], "…") || strings.HasSuffix(got[16], "…") {
		t.Errorf("cut status: want only the second line to end with an ellipsis:\n%s", strings.Join(got[15:], "\n"))
	}
	if got[16] != "approving acme/web#3631 at abcdef1 now," {
		t.Errorf("first status line %q", got[16])
	}
}

func TestStatusLineKeepsRowGeometry(t *testing.T) {
	l := newList(fixture(), Options{Emoji: true})
	l.SetStatus(longStatus)
	lines := frame(l, 40, 16)
	rows := 0
	for y := range lines {
		if _, ok := l.RowAt(y); ok {
			rows++
			if !strings.Contains(lines[y], "#3") {
				t.Errorf("line %d %q maps to a row", y, lines[y])
			}
		}
	}
	if rows != 6 {
		t.Errorf("%d row lines map to a key, want 6", rows)
	}
	for _, y := range []int{len(lines) - 1, len(lines) - 2} {
		if _, ok := l.RowAt(y); ok {
			t.Errorf("status line %d maps to a row", y)
		}
	}
	press(l, "G")
	lines = frame(l, 40, 8)
	if len(lines) != 8 {
		t.Fatalf("%d lines at height 8", len(lines))
	}
	found := false
	for y, text := range lines {
		if k, ok := l.RowAt(y); ok && k == "acme/web#3670" {
			found = strings.Contains(text, "#3670")
		}
	}
	if !found {
		t.Errorf("the cursor row left the window with a status reserved:\n%s", strings.Join(lines, "\n"))
	}
}

func TestStatusLineGivesWayToTheBody(t *testing.T) {
	for h := 0; h <= 8; h++ {
		l := newList(fixture(), Options{})
		l.SetStatus(longStatus)
		l.SetClock("*")
		got := l.Lines(40, h)
		if len(got) > h {
			t.Errorf("height %d: %d lines", h, len(got))
		}
		if h >= 3 && l.bodyH < 1 {
			t.Errorf("height %d: the status took the whole body", h)
		}
	}
}

func TestClockPrefixesTheStatusLine(t *testing.T) {
	l := newList(fixture(), Options{})
	l.SetStatus("approving acme/web#3631")
	l.SetClock("⠋")
	got := frame(l, 40, 14)
	if got[13] != "⠋ approving acme/web#3631" {
		t.Errorf("status line %q, want the clock face before the status", got[13])
	}
	l.SetClock("")
	if got := frame(l, 40, 14); got[13] != "approving acme/web#3631" {
		t.Errorf("status line %q after the clock stopped", got[13])
	}
}

func TestClockWithEmptyStatusStillShows(t *testing.T) {
	l := newList(fixture(), Options{})
	l.SetClock("⠋")
	got := frame(l, 40, 14)
	if got[13] != "⠋" || l.bodyH != 12 {
		t.Errorf("clock alone: last line %q body %d, want the bare face on one reserved line", got[13], l.bodyH)
	}
	l.SetClock("")
	if got := l.Lines(40, 14); len(got) != 13 {
		t.Errorf("%d lines once the clock stopped, want no reserved line", len(got))
	}
}

func TestClockSharesTheReservedLinesWithTheStatus(t *testing.T) {
	l := newList(fixture(), Options{})
	l.SetClock("⠋")
	l.SetStatus(longStatus)
	got := frame(l, 40, 14)
	if !strings.HasPrefix(got[12], "⠋ approving") || !strings.HasSuffix(got[13], "…") || l.bodyH != 11 {
		t.Errorf("clock and status:\n%s\nbody %d", strings.Join(got[11:], "\n"), l.bodyH)
	}
}

func TestStatusAndClockNeverExceedWidth(t *testing.T) {
	statuses := []string{
		"", "ok", longStatus, "error: " + longStatus, "keycap 1️⃣ " + strings.Repeat("1️⃣ ", 40),
		strings.Repeat("x", 90), "line one\nline two\ttabbed \x1b[31mred\x1b[0m", "日本語のステータス " + strings.Repeat("日本語", 20),
	}
	for _, w := range []int{20, 29, 40, 70, 110} {
		for _, st := range statuses {
			for _, face := range []string{"", "⠋", "keycap 1️⃣", "日本", strings.Repeat("c", 40)} {
				for _, d := range []Data{fixture(), keycapFixture()} {
					l := newList(d, Options{Emoji: true})
					l.SetStatus(st)
					l.SetClock(face)
					for _, h := range []int{6, 14, 30} {
						lines := l.Lines(w, h)
						if len(lines) > h {
							t.Fatalf("width %d status %q face %q: %d lines at height %d", w, st, face, len(lines), h)
						}
						for _, line := range lines {
							if got := ansi.StringWidth(line.Text); got > w {
								t.Fatalf("width %d status %q face %q: line is %d cells: %q", w, st, face, got, ansi.Strip(line.Text))
							}
							if ansi.Strip(line.Text) != OneLine(ansi.Strip(line.Text)) {
								t.Fatalf("width %d: control characters in %q", w, line.Text)
							}
						}
					}
				}
			}
		}
	}
}

func TestStatusAndClockUsePaletteForegrounds(t *testing.T) {
	l := newList(fixture(), Options{})
	l.SetStatus("merged")
	l.SetClock("⠋")
	lines := l.Lines(40, 14)
	last := lines[len(lines)-1].Text
	if !strings.Contains(last, hexSeq(testPalette.Accent)) || !strings.Contains(last, hexSeq(testPalette.Text)) {
		t.Errorf("status line %q: want the face in accent and the status in text", last)
	}
	l.SetStatus("error: boom")
	last = l.Lines(40, 14)[13].Text
	if !strings.Contains(last, hexSeq(testPalette.Errored)) || strings.Contains(last, hexSeq(testPalette.Text)) {
		t.Errorf("error status %q: want errored, not text", last)
	}
	for _, line := range l.Lines(40, 14) {
		if bg := backgrounds(line.Text); len(bg) > 0 {
			t.Errorf("background %q in %q", bg, line.Text)
		}
	}
}

func TestSetStatusMakesTextInert(t *testing.T) {
	l := newList(fixture(), Options{})
	l.SetStatus("a\nb\x1b[31m\tc")
	if got := l.Status(); got != "a bc" && got != "a b c" {
		t.Errorf("Status() = %q", got)
	}
	for _, s := range plain(l.Lines(40, 14)) {
		if strings.ContainsAny(s, "\x1b\t") {
			t.Errorf("control character in %q", s)
		}
	}
}

func TestTransientIsTheStatusWithoutTheRowFallback(t *testing.T) {
	d := concealedFixture()
	l := newList(d, Options{})
	press(l, "h", "G")
	if l.Status() == "" || l.Transient() != "" {
		t.Fatalf("with only a row status: Status %q, Transient %q; want the row's text and \"\"", l.Status(), l.Transient())
	}
	l.SetStatus("merged\nnow")
	if got := l.Transient(); got != "merged now" {
		t.Fatalf("Transient %q, want the sanitised status", got)
	}
}

func TestKeyClearsTheTransientStatus(t *testing.T) {
	l := newList(fixture(), Options{})
	l.SetStatus("merged")
	press(l, "j")
	if got := l.Status(); got != "" {
		t.Errorf("status %q after a key, want it cleared", got)
	}
}

func TestRowStatusShowsWhenNoTransientStatus(t *testing.T) {
	d := concealedFixture()
	l := newList(d, Options{})
	press(l, "h", "G")
	if got := l.Status(); !strings.HasPrefix(got, "handled 2026-11-14") {
		t.Fatalf("status %q, want the handled row's own", got)
	}
	lines := frame(l, 60, 30)
	if len(lines) != 30 || !strings.HasPrefix(lines[29], "handled 2026-11-14") {
		t.Errorf("selected row status not on the last line:\n%s", strings.Join(lines, "\n"))
	}
	l.SetStatus("merged")
	if got := l.Status(); got != "merged" {
		t.Errorf("status %q, want the transient one over the row status", got)
	}
	if lines := frame(l, 60, 30); lines[29] != "merged" || strings.Contains(strings.Join(lines, "\n"), "handled 2026") {
		t.Errorf("transient status did not replace the row status:\n%s", strings.Join(lines, "\n"))
	}

	q := newList(fixture(), Options{})
	press(q, "2", "G", "k")
	if got := frame(q, 70, 20); got[len(got)-1] != "queued #2 of acme/web: awaiting checks" {
		t.Errorf("queued row status:\n%s", strings.Join(got, "\n"))
	}

	none := newList(fixture(), Options{})
	if got := none.Lines(60, 20); len(got) != 13 {
		t.Errorf("row without a status reserved lines: %d lines", len(got))
	}
}

func TestMergeConflictStatusFollowsRefresh(t *testing.T) {
	d := fixture()
	l := newList(d, Options{})
	const key = "acme/web#3631"
	for _, step := range []struct {
		mergeState, badge, status string
	}{
		{"CLEAN", "X+", ""},
		{"DIRTY", "X+M", "merge conflict"},
		{"CLEAN", "X+", ""},
	} {
		d.Others[0].PR.MergeStateStatus = step.mergeState
		l.SetData(d)
		if got := l.Visible(); got != len(d.Others) {
			t.Errorf("%s: %d visible rows, want %d", step.mergeState, got, len(d.Others))
		}
		if got := l.Key("ctrl+r"); got != (Action{Intent: Review, Key: key}) {
			t.Errorf("%s: review action %+v, want review of %s", step.mergeState, got, key)
		}
		if got := l.Status(); got != step.status {
			t.Errorf("%s: selected status %q, want %q", step.mergeState, got, step.status)
		}
		lines := frame(l, 80, 20)
		if got := strings.Contains(strings.Join(lines, "\n"), "merge conflict"); got != (step.status != "") {
			t.Errorf("%s: conflict status visibility is %v:\n%s", step.mergeState, got, strings.Join(lines, "\n"))
		}
		for y, line := range lines {
			if rowKey, _ := l.RowAt(y); rowKey == key && !strings.HasSuffix(strings.TrimSpace(line), step.badge) {
				t.Errorf("%s: row %q does not end in badges %q", step.mergeState, line, step.badge)
			}
		}
	}
}

func TestEmptyListStillShowsTheStatusAtTheBottom(t *testing.T) {
	l := New(Options{}, testPalette)
	l.SetStatus("refreshing")
	got := frame(l, 40, 6)
	if len(got) != 6 || got[5] != "refreshing" || got[1] != "no PRs in this view" {
		t.Errorf("frame:\n%s", strings.Join(got, "\n"))
	}
}

func TestCursorStaysVisibleBelowTheStatusLines(t *testing.T) {
	d := manyRows(30)
	l := newList(d, Options{})
	for i := 0; i < 29; i++ {
		l.Key("j")
		l.SetStatus(longStatus)
		lines := frame(l, 40, 10)
		want := "#" + strconv.Itoa(100+i+1)
		seen := false
		for y, s := range lines {
			if k, ok := l.RowAt(y); ok && strings.Contains(s, want) {
				seen = k != ""
			}
		}
		if !seen {
			t.Fatalf("step %d: %s not in the window:\n%s", i, want, strings.Join(lines, "\n"))
		}
	}
}
