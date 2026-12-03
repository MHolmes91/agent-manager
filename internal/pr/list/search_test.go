package list

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

const testMarker = "\x1b]1337;test-caret\x07"

func typeText(l *List, text string) {
	for _, r := range text {
		if r == ' ' {
			l.Key("space")
			continue
		}
		l.Key(string(r))
	}
}

func searchFixture() Data {
	d := fixture()
	d.Others = append(d.Others, item(classify.NotRequested, pr(3680, "Rework the CLI", "Frank", inRepo("acme/api"))))
	return d
}

func visibleNumbers(l *List) []int {
	var out []int
	for _, r := range l.visible(l.View()) {
		out = append(out, r.item.PR.Number)
	}
	return out
}

func TestSearchFiltersByNumberTitleAuthorRepo(t *testing.T) {
	for _, c := range []struct {
		query string
		want  []int
	}{
		{"login", []int{3631, 3655, 3670}},
		{"LOGIN", []int{3631, 3655, 3670}},
		{"Login Redirect", []int{3631}},
		{"bob", []int{3640}},
		{"FRANK", []int{3680}},
		{"3640", []int{3640}},
		{"#3640", []int{3640}},
		{"364", []int{3640}},
		{"acme/api", []int{3680}},
		{"api#3680", []int{3680}},
		{"API", []int{3680}},
		{"zzz", nil},
	} {
		l := newList(searchFixture(), Options{})
		l.Key("/")
		typeText(l, c.query)
		if got := visibleNumbers(l); !slices.Equal(got, c.want) {
			t.Errorf("/%s: rows %v, want %v", c.query, got, c.want)
		}
	}
	l := newList(searchFixture(), Options{})
	l.Key("/")
	typeText(l, "login")
	for _, want := range []string{"AWAITING (human) (1)", "NEW (direct) (1)", "NEW (seen) (1)"} {
		if got := strings.Join(frame(l, 80, 20), "\n"); !strings.Contains(got, want) {
			t.Errorf("the filtered body lacks the group header %q:\n%s", want, got)
		}
	}
	if got := strings.Join(frame(l, 80, 20), "\n"); strings.Contains(got, "AWAITING (bot)") {
		t.Errorf("an empty group is shown:\n%s", got)
	}
}

func TestSearchEnterKeepsFilterEscClears(t *testing.T) {
	l := newList(fixture(), Options{})
	if got := l.Key("/"); got.Intent != Redraw || !l.Searching() {
		t.Fatalf("/: %+v, searching %t", got, l.Searching())
	}
	typeText(l, "login")
	if got := l.Key("enter"); got.Intent != Redraw || l.Searching() || l.Query() != "login" || l.Visible() != 3 {
		t.Fatalf("enter: %+v, searching %t, query %q, rows %d; want the filter kept and typing over", got, l.Searching(), l.Query(), l.Visible())
	}
	if got := l.Key("esc"); got.Intent != Redraw || l.Query() != "" || l.Visible() != 6 {
		t.Fatalf("esc after enter: %+v, query %q, rows %d; want the filter cleared", got, l.Query(), l.Visible())
	}
	if got := l.Key("esc"); got.Intent != None {
		t.Errorf("esc with no query: %+v, want none so the root can leave", got)
	}
	l.Key("/")
	typeText(l, "bob")
	if l.Key("esc"); l.Searching() || l.Query() != "" || l.Visible() != 6 {
		t.Errorf("esc while typing: searching %t, query %q, rows %d; want both cleared", l.Searching(), l.Query(), l.Visible())
	}
	l.Key("/")
	typeText(l, "bob")
	l.Key("enter")
	if l.Key("/"); !l.Searching() || l.Query() != "" || l.Visible() != 6 {
		t.Errorf("/ again: searching %t, query %q, rows %d; want a fresh empty query", l.Searching(), l.Query(), l.Visible())
	}
}

func TestSearchStepsWithNAndNOnlyWithAQuery(t *testing.T) {
	l := newList(fixture(), Options{})
	if got := l.Key("n"); got.Intent != None || selectedNumber(t, l) != 3631 {
		t.Fatalf("n with no query: %+v, #%d", got, selectedNumber(t, l))
	}
	if got := l.Key("N"); got.Intent != None || selectedNumber(t, l) != 3631 {
		t.Fatalf("N with no query: %+v, #%d", got, selectedNumber(t, l))
	}
	l.Key("/")
	typeText(l, "login")
	l.Key("enter")
	for _, c := range []struct {
		key  string
		want int
	}{{"n", 3655}, {"n", 3670}, {"n", 3631}, {"N", 3670}, {"N", 3655}} {
		if got := l.Key(c.key); got.Intent != Redraw || selectedNumber(t, l) != c.want {
			t.Errorf("%s: %+v, #%d, want #%d", c.key, got, selectedNumber(t, l), c.want)
		}
	}
	l.Key("esc")
	if got := l.Key("n"); got.Intent != None {
		t.Errorf("n after the query was cleared: %+v", got)
	}
}

func TestSearchResetsCursorsAndCounts(t *testing.T) {
	l := newList(fixture(), Options{})
	l.Lines(80, 20)
	press(l, "j", "j", "2", "j")
	l.Key("1")
	if selectedNumber(t, l) != 3602 {
		t.Fatalf("setup: selected #%d", selectedNumber(t, l))
	}
	l.Key("/")
	if selectedNumber(t, l) != 3631 {
		t.Errorf("/ left the cursor on #%d, want the first row", selectedNumber(t, l))
	}
	l.Key("2")
	if got := l.Visible(); l.Query() != "2" || got != 1 || l.View() != Others {
		t.Fatalf("typing is text: query %q, rows %d, view %v", l.Query(), got, l.View())
	}
	l.Key("backspace")
	typeText(l, "bob")
	if selectedNumber(t, l) != 3640 {
		t.Errorf("the filter left #%d selected, want the first visible row #3640", selectedNumber(t, l))
	}
	l.Key("enter")
	l.Key("2")
	if got := l.View(); got != Own {
		t.Fatalf("view %v after 2, want own", got)
	}
	if l.Visible() != 0 {
		t.Errorf("own view shows %d rows for /bob, want 0", l.Visible())
	}
	l.Key("1")
	if selectedNumber(t, l) != 3640 {
		t.Errorf("back on the others view: selected #%d", selectedNumber(t, l))
	}
	if o, w := l.Counts(); o != 6 || w != 4 {
		t.Errorf("tab counts %d, %d with a filter on, want 6, 4", o, w)
	}
	if got := frame(l, 80, 20)[0]; !strings.Contains(got, "others' PRs (6)") || !strings.Contains(got, "my PRs (4)") {
		t.Errorf("the tab line counts the filter: %q", got)
	}
}

func TestSearchLineShowsTheQuery(t *testing.T) {
	l := newList(fixture(), Options{CursorMarker: testMarker})
	last := func(w int) string {
		ls := l.Lines(w, 20)
		return ls[len(ls)-1].Text
	}
	l.Key("/")
	if got := last(60); ansi.Strip(got) != "/" || !strings.HasSuffix(got, testMarker) {
		t.Errorf("an empty query paints %q, want / then the caret marker", got)
	}
	typeText(l, "log in")
	if got := last(60); ansi.Strip(got) != "/log in" || !strings.HasSuffix(got, testMarker) {
		t.Errorf("typing paints %q, want /log in then the marker", got)
	}
	for _, w := range []int{20, 29} {
		typeText(l, strings.Repeat("x", 40))
		for _, line := range l.Lines(w, 20) {
			if sw(line.Text) > w {
				t.Errorf("width %d: a line is %d wide: %q", w, sw(line.Text), ansi.Strip(line.Text))
			}
		}
		got := ansi.Strip(last(w))
		if !strings.HasPrefix(got, "/…") || !strings.HasSuffix(got, "x") || sw(got) > w-1 {
			t.Errorf("width %d: the long query paints %q, want /…, its tail, and a cell for the caret", w, got)
		}
	}
	l.Key("esc")
	l.Key("/")
	typeText(l, "bob")
	l.Key("enter")
	if got := last(60); strings.Contains(got, testMarker) || !strings.Contains(ansi.Strip(got), "/bob") {
		t.Errorf("an applied query paints %q, want /bob and no caret", got)
	}
	l.SetStatus("nothing hidden")
	if got := ansi.Strip(last(60)); !strings.Contains(got, "/bob") || !strings.Contains(got, "nothing hidden") {
		t.Errorf("a status beside an applied query paints %q, want both", got)
	}
	l.Key("esc")
	if got := strings.Join(frame(l, 60, 20), "\n"); strings.Contains(got, "/bob") {
		t.Errorf("a cleared query is still painted:\n%s", got)
	}
}

func TestSearchEmptyResultText(t *testing.T) {
	l := newList(fixture(), Options{})
	l.Key("/")
	typeText(l, "nothing")
	if got := strings.Join(frame(l, 60, 20), "\n"); !strings.Contains(got, "no PRs match /nothing") {
		t.Errorf("an empty result paints:\n%s", got)
	}
	l.Key("esc")
	l.Key("2")
	l.Key("/")
	typeText(l, "nothing")
	for _, w := range []int{20, 29} {
		for _, line := range l.Lines(w, 12) {
			if sw(line.Text) > w {
				t.Errorf("width %d: a line is %d wide: %q", w, sw(line.Text), ansi.Strip(line.Text))
			}
		}
	}
	l.Key("esc")
	if got := strings.Join(frame(l, 60, 20), "\n"); strings.Contains(got, "no PRs match") {
		t.Errorf("the empty text outlives the query:\n%s", got)
	}
}

func TestSearchTypingConsumesOnlyTextBackspaceEnterEsc(t *testing.T) {
	l := newList(fixture(), Options{})
	l.Key("/")
	for _, k := range []string{"q", "P", "?", "r", "h", "j", "x", "a", "d", "m", "g", "G", "1", "2", "n", "N", "/", "space"} {
		if got := l.Key(k); got.Intent != Redraw || !l.Searching() {
			t.Errorf("%q while typing: %+v, searching %t; want text", k, got, l.Searching())
		}
	}
	if want := "qP?rhjxadmgG12nN/ "; l.Query() != want {
		t.Fatalf("query %q, want %q", l.Query(), want)
	}
	for _, k := range []string{"tab", "up", "down", "ctrl+d", "ctrl+u", "ctrl+r", "right", "left", "alt+a", "ctrl+x", "pgdown", "home", "f5", "[hello]", "ctrl+]"} {
		before := l.Query()
		if got := l.Key(k); got.Intent != None || !l.Searching() || l.Query() != before {
			t.Errorf("%q while typing: %+v, searching %t, query %q; want it ignored", k, got, l.Searching(), l.Query())
		}
	}
	if l.View() != Others || l.ShowHidden() {
		t.Error("a key while typing changed the view or the hidden toggle")
	}
}

func TestSearchBackspaceDropsARuneNotAByte(t *testing.T) {
	l := newList(fixture(), Options{})
	l.Key("/")
	typeText(l, "ab\u00e9\u4e16")
	l.Key("backspace")
	l.Key("backspace")
	if got := l.Query(); got != "ab" || !utf8.ValidString(got) {
		t.Errorf("query %q, want ab", got)
	}
	l.Key("backspace")
	l.Key("backspace")
	if got := l.Key("backspace"); got.Intent != None || l.Query() != "" || !l.Searching() {
		t.Errorf("backspace on an empty query: %+v, query %q, searching %t", got, l.Query(), l.Searching())
	}
}

func TestSearchInputIsSanitisedAndCapped(t *testing.T) {
	l := newList(fixture(), Options{})
	l.Key("/")
	for _, k := range []string{"\x1b", "\x00", "\x07", "\u202e", "\x7f", "\u0085"} {
		if got := l.Key(k); got.Intent != None || l.Query() != "" {
			t.Errorf("%q: %+v, query %q; want it dropped", k, got, l.Query())
		}
	}
	if got := l.Paste("ab\x1b[31mc\r\nd\te\x07\u202e"); got.Intent != Redraw || l.Query() != "abc  d e" {
		t.Errorf("a paste left %q (%+v), want it flattened to one clean line", l.Query(), got)
	}
	l.Key("esc")
	l.Key("/")
	l.Paste(strings.Repeat("\u4e16", 150))
	l.Paste(strings.Repeat("y", 150))
	if n := utf8.RuneCountInString(l.Query()); n != 200 {
		t.Errorf("the query holds %d runes, want the cap of 200", n)
	}
	typeText(l, "z")
	if strings.Contains(l.Query(), "z") {
		t.Error("a rune past the cap was appended")
	}
	l.Key("enter")
	if got := l.Paste("more"); got.Intent != None || strings.Contains(l.Query(), "more") {
		t.Errorf("a paste outside typing: %+v, query %q; want it ignored", got, l.Query())
	}
}

func TestSearchKeepsTheSelectedRowStableAcrossDataRefresh(t *testing.T) {
	l := newList(fixture(), Options{})
	l.Key("/")
	typeText(l, "login")
	l.Key("enter")
	l.Key("n")
	if selectedNumber(t, l) != 3655 {
		t.Fatalf("setup: #%d", selectedNumber(t, l))
	}
	l.SetData(fixture())
	if got := selectedNumber(t, l); got != 3655 {
		t.Errorf("a refresh moved the selection to #%d, want #3655", got)
	}
}

func TestSearchHidesConcealedRowsUntilH(t *testing.T) {
	d := concealedFixture()
	l := newList(d, Options{})
	l.Key("/")
	typeText(l, "waiting")
	if l.Visible() != 0 {
		t.Errorf("a concealed row matched while h is off: %d rows", l.Visible())
	}
	l.Key("enter")
	l.Key("h")
	if l.Visible() != 1 {
		t.Errorf("h with a query shows %d rows, want the one concealed match", l.Visible())
	}
}
