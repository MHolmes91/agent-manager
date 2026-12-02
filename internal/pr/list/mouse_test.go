package list

import (
	"strings"
	"testing"
	"time"
)

var clock = time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

func TestRowAtMatchesLines(t *testing.T) {
	d := concealedFixture()
	d.Banner = Banner{Err: "boom", Stale: true}
	for _, view := range []string{"1", "2"} {
		l := newList(d, Options{Emoji: true})
		press(l, view, "h")
		lines := frame(l, 80, 40)
		rows := 0
		for y, text := range lines {
			key, ok := l.RowAt(y)
			isRow := strings.Contains(text, "#3") && !strings.HasPrefix(text, "warning") && y > 2
			if ok != isRow {
				t.Errorf("view %s line %d %q: RowAt ok = %v, want %v", view, y, text, ok, isRow)
			}
			if ok {
				rows++
				if !strings.Contains(text, key[strings.Index(key, "#"):]) {
					t.Errorf("view %s line %d %q maps to %q", view, y, text, key)
				}
			}
		}
		if want := len(l.visible(l.view)); rows != want {
			t.Errorf("view %s: %d row lines map to a key, want %d", view, rows, want)
		}
		for y := 0; y < 3; y++ {
			if _, ok := l.RowAt(y); ok {
				t.Errorf("view %s: the tab or banner line %d maps to a row", view, y)
			}
		}
		for _, y := range []int{-1, len(lines), 99} {
			if _, ok := l.RowAt(y); ok {
				t.Errorf("RowAt(%d) found a row outside the frame", y)
			}
		}
	}
	scrolled := newList(manyRows(40), Options{})
	press(scrolled, "G")
	lines := frame(scrolled, 60, 10)
	for y, text := range lines {
		if key, ok := scrolled.RowAt(y); ok && !strings.Contains(text, key[strings.Index(key, "#"):]) {
			t.Errorf("scrolled line %d %q maps to %q", y, text, key)
		}
	}
	if key, ok := scrolled.RowAt(9); !ok || key != "acme/web#139" {
		t.Errorf("last line maps to %q %v, want the cursor row #139", key, ok)
	}
}

func rowLine(t *testing.T, l *List, number string) int {
	t.Helper()
	for y := 0; y < 60; y++ {
		if key, ok := l.RowAt(y); ok && strings.HasSuffix(key, "#"+number) {
			return y
		}
	}
	t.Fatalf("no line for #%s", number)
	return 0
}

func TestClickSelectsRow(t *testing.T) {
	l := newList(fixture(), Options{Emoji: true})
	frame(l, 80, 30)
	y := rowLine(t, l, "3602")
	if got := l.Click(5, y, clock); got.Intent != Redraw {
		t.Errorf("click on a row: intent %v, want redraw", got.Intent)
	}
	if got := selectedNumber(t, l); got != 3602 {
		t.Errorf("selected #%d, want #3602", got)
	}
	for _, y := range []int{1, 28} {
		before := selectedNumber(t, l)
		if got := l.Click(5, y, clock.Add(time.Hour)); got.Intent != None {
			t.Errorf("click on line %d (%q): intent %v, want none", y, frame(l, 80, 30)[y], got.Intent)
		}
		if selectedNumber(t, l) != before {
			t.Errorf("click on line %d moved the selection", y)
		}
	}
	if got := l.Click(5, 29, clock); got.Intent != None {
		t.Errorf("click below the rows: intent %v, want none", got.Intent)
	}
}

func unmarked(lines []string) string {
	return strings.ReplaceAll(strings.Join(lines, "\n"), "▌", " ")
}

func TestClickDoesNotMoveTheWindow(t *testing.T) {
	l := newList(manyRows(40), Options{})
	press(l, "G")
	first := frame(l, 60, 10)
	if got := l.Click(3, 2, clock); got.Intent != Redraw {
		t.Fatalf("click: %+v", got)
	}
	if n := selectedNumber(t, l); n != 132 {
		t.Errorf("the click on line 2 selected #%d, want #132", n)
	}
	got := frame(l, 60, 10)
	if unmarked(got) != unmarked(first) {
		t.Errorf("a click rescrolled the list:\n%s\nwas\n%s", strings.Join(got, "\n"), strings.Join(first, "\n"))
	}
	if !strings.HasPrefix(got[2], "▌") {
		t.Errorf("the clicked row is not marked: %q", got[2])
	}
}

func queuedRows(n int, queued ...int) Data {
	d := manyRows(n)
	for _, q := range queued {
		p := &d.Others[q-100].PR
		p.InMergeQueue, p.QueueState, p.QueuePosition = true, "AWAITING_CHECKS", 1
	}
	return d
}

func TestClickDoesNotMoveTheWindowWithAQueuedRow(t *testing.T) {
	l := newList(queuedRows(40, 131, 132), Options{})
	press(l, "G")
	first := frame(l, 60, 10)
	if got := l.Click(3, 2, clock); got.Intent != Redraw {
		t.Fatalf("click: %+v", got)
	}
	if n := selectedNumber(t, l); n != 132 {
		t.Fatalf("the click on line 2 selected #%d, want #132", n)
	}
	got := frame(l, 60, 10)
	if unmarked(got) != unmarked(first) || len(got) != len(first) {
		t.Errorf("a click on a queued row rescrolled the list:\n%s\nwas\n%s", strings.Join(got, "\n"), strings.Join(first, "\n"))
	}
}

func TestClickOnTheBottomRowOfAQueuedRowKeepsTheGeometryAndDoubleClicks(t *testing.T) {
	l := newList(queuedRows(40, 107), Options{})
	first := frame(l, 60, 10)
	top, bodyH := l.top[Others], l.bodyH
	if _, ok := l.RowAt(9); !ok || !strings.Contains(first[9], "#107") {
		t.Fatalf("setup: #107 is not on line 9:\n%s", strings.Join(first, "\n"))
	}
	if got := l.Click(3, 9, clock); got.Intent != Redraw {
		t.Fatalf("click: %+v", got)
	}
	got := frame(l, 60, 10)
	if l.top[Others] != top || l.bodyH != bodyH {
		t.Errorf("selecting the queued row moved the window: top %d body %d, was %d and %d", l.top[Others], l.bodyH, top, bodyH)
	}
	if unmarked(got) != unmarked(first) || !strings.Contains(got[9], "#107") {
		t.Errorf("the clicked row moved:\n%s\nwas\n%s", strings.Join(got, "\n"), strings.Join(first, "\n"))
	}
	if k, ok := l.RowAt(9); !ok || k != "acme/web#107" {
		t.Errorf("line 9 maps to %q %v after the click", k, ok)
	}
	if got := l.Click(3, 9, clock.Add(100*time.Millisecond)); got.Intent != Open || got.Key != "acme/web#107" {
		t.Errorf("second click: %+v, want open acme/web#107", got)
	}
}

func TestKeyOntoAQueuedRowAtTheBottomKeepsTheGeometry(t *testing.T) {
	l := newList(queuedRows(40, 107), Options{})
	l.Lines(60, 10)
	top, bodyH := l.top[Others], l.bodyH
	for i := 0; i < 7; i++ {
		l.Key("j")
		l.Lines(60, 10)
	}
	if n := selectedNumber(t, l); n != 107 {
		t.Fatalf("selected #%d, want #107", n)
	}
	got := frame(l, 60, 10)
	if l.top[Others] != top || l.bodyH != bodyH || !strings.Contains(got[9], "#107") {
		t.Errorf("moving onto the queued row moved the window: top %d body %d, was %d and %d:\n%s", l.top[Others], l.bodyH, top, bodyH, strings.Join(got, "\n"))
	}
}

func TestRowStatusIsDrawnOnlyInFreeLines(t *testing.T) {
	l := newList(queuedRows(3, 101), Options{})
	press(l, "j")
	got := frame(l, 60, 10)
	if len(got) != 10 || got[9] != "queued #1 of acme/web: awaiting checks" || l.bodyH != 9 {
		t.Errorf("short body: row status not on the last free line:\n%s", strings.Join(got, "\n"))
	}
	l = newList(queuedRows(40, 100), Options{})
	if got := frame(l, 60, 10); len(got) != 10 || strings.Contains(strings.Join(got, "\n"), "queued") {
		t.Errorf("full body: the row status took a body line:\n%s", strings.Join(got, "\n"))
	}
}

func TestDoubleClickOpensWithinWindow(t *testing.T) {
	l := newList(fixture(), Options{})
	frame(l, 80, 30)
	y := rowLine(t, l, "3640")
	l.Click(5, y, clock)
	if got := l.Click(5, y, clock.Add(399*time.Millisecond)); got.Intent != Open || got.Key != "acme/web#3640" {
		t.Errorf("second click in the window: %+v, want open acme/web#3640", got)
	}
	if got := l.Click(5, y, clock.Add(500*time.Millisecond)); got.Intent != Redraw {
		t.Errorf("a third click right after an open: %+v, want a plain selection", got)
	}

	l.Click(5, y, clock.Add(time.Second))
	if got := l.Click(5, y, clock.Add(time.Second+401*time.Millisecond)); got.Intent != Redraw {
		t.Errorf("second click after the window: %+v, want redraw", got)
	}
	l.Click(5, y, clock.Add(time.Minute))
	other := rowLine(t, l, "3602")
	if got := l.Click(5, other, clock.Add(time.Minute+time.Millisecond)); got.Intent != Redraw {
		t.Errorf("clicks on two rows: %+v, want redraw", got)
	}
	l.Click(5, y, clock.Add(2*time.Minute))
	l.Click(5, 0, clock.Add(2*time.Minute+time.Millisecond))
	if got := l.Click(5, y, clock.Add(2*time.Minute+2*time.Millisecond)); got.Intent != Redraw {
		t.Errorf("a click after a tab click: %+v, want redraw", got)
	}
}

func TestClickTabLineSwitchesView(t *testing.T) {
	l := newList(fixture(), Options{})
	line := frame(l, 80, 30)[0]
	split := strings.Index(line, "my PRs")
	if got := l.Click(split, 0, clock); got.Intent != Redraw {
		t.Errorf("click on my PRs: %+v, want redraw", got)
	}
	if got := selectedNumber(t, l); got != 3700 {
		t.Errorf("selected #%d, want the own view's #3700", got)
	}
	if got := l.Click(split, 0, clock); got.Intent != None {
		t.Errorf("click on the active tab: %+v, want none", got)
	}
	if got := l.Click(0, 0, clock); got.Intent != Redraw {
		t.Errorf("click on the others' tab: %+v, want redraw", got)
	}
	if got := selectedNumber(t, l); got != 3631 {
		t.Errorf("selected #%d, want #3631", got)
	}
	for x, want := range map[int]int{0: 3631, 14: 3631, 15: 3631, 16: 3700, 17: 3700, 26: 3700} {
		l.Click(0, 0, clock)
		l.Click(x, 0, clock)
		if got := selectedNumber(t, l); got != want {
			t.Errorf("click at x=%d selected #%d, want #%d", x, got, want)
		}
	}
}

func TestWheelMovesCursor(t *testing.T) {
	l := newList(fixture(), Options{})
	frame(l, 80, 30)
	if got := l.Wheel(1); got.Intent != Redraw {
		t.Errorf("wheel down: %+v, want redraw", got)
	}
	if got := selectedNumber(t, l); got != 3640 {
		t.Errorf("selected #%d, want #3640", got)
	}
	l.Wheel(3)
	if got := selectedNumber(t, l); got != 3660 {
		t.Errorf("selected #%d after wheel 3, want #3660", got)
	}
	if got := l.Wheel(50); got.Intent != Redraw || selectedNumber(t, l) != 3670 {
		t.Errorf("wheel past the end: %+v #%d, want a clamp at #3670", got, selectedNumber(t, l))
	}
	if got := l.Wheel(1); got.Intent != None {
		t.Errorf("wheel at the end: %+v, want none", got)
	}
	l.Wheel(-99)
	if got := selectedNumber(t, l); got != 3631 {
		t.Errorf("selected #%d after wheel up, want #3631", got)
	}
	empty := New(Options{}, testPalette)
	if got := empty.Wheel(1); got.Intent != None {
		t.Errorf("wheel on an empty list: %+v", got)
	}
}

func TestClickOnTheTabLineBeforeAnyFrameIsInert(t *testing.T) {
	for name, paint := range map[string]func(*List){
		"no Lines call": func(*List) {},
		"empty frame":   func(l *List) { l.Lines(0, 0) },
	} {
		t.Run(name, func(t *testing.T) {
			l := newList(fixture(), Options{})
			paint(l)
			if got := l.Click(0, 0, clock); got != (Action{}) {
				t.Fatalf("Click(0, 0) = %+v, want None", got)
			}
			if l.view != Others {
				t.Fatalf("view = %v, want Others", l.view)
			}
		})
	}
}
