package list

import (
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

func keyOf(n int) string { return RowKey(pr(n, "", "")) }

func TestSelectMovesTheCursorAndSwitchesTab(t *testing.T) {
	l := newList(fixture(), Options{})
	if got := l.Select(keyOf(3702)); got != Selected {
		t.Fatalf("Select = %v, want Selected", got)
	}
	if l.View() != Own || selectedNumber(t, l) != 3702 {
		t.Fatalf("view %v, selected #%d; want the own tab on #3702", l.View(), selectedNumber(t, l))
	}
	if got := l.Select(keyOf(3602)); got != Selected || l.View() != Others || selectedNumber(t, l) != 3602 {
		t.Fatalf("Select back: %v, view %v, #%d", got, l.View(), selectedNumber(t, l))
	}
}

func TestSelectPrefersTheCurrentTabWhenBothHaveTheKey(t *testing.T) {
	d := fixture()
	d.Own = append(d.Own, item(classify.ReplyHuman, pr(3640, "Same PR in both tabs", "me")))
	l := newList(d, Options{})
	press(l, "2")
	if got := l.Select(keyOf(3640)); got != Selected || l.View() != Own {
		t.Fatalf("Select = %v on view %v, want Selected on the own tab", got, l.View())
	}
	press(l, "1")
	if got := l.Select(keyOf(3640)); got != Selected || l.View() != Others {
		t.Fatalf("Select = %v on view %v, want Selected on the others tab", got, l.View())
	}
}

func TestSelectReportsConcealedWithoutMovingAndSelectsWithShowHidden(t *testing.T) {
	d := fixture()
	d.Hidden = map[string]bool{keyOf(3702): true}
	l := newList(d, Options{})
	press(l, "j")
	before := selectedNumber(t, l)
	if got := l.Select(keyOf(3702)); got != Concealed {
		t.Fatalf("Select = %v, want Concealed", got)
	}
	if l.View() != Others || selectedNumber(t, l) != before || l.ShowHidden() {
		t.Fatalf("a Concealed result moved: view %v, #%d (was #%d), showHidden %t", l.View(), selectedNumber(t, l), before, l.ShowHidden())
	}
	press(l, "h")
	if got := l.Select(keyOf(3702)); got != Selected || l.View() != Own || selectedNumber(t, l) != 3702 {
		t.Fatalf("Select with h on = %v, view %v, #%d", got, l.View(), selectedNumber(t, l))
	}
}

func TestSelectReportsConcealedForAHandledAndAWaitingRow(t *testing.T) {
	d := fixture()
	d.Others = append(d.Others,
		item(classify.Handled, pr(3800, "Handled", "x")),
		item(classify.WaitingOnAuthor, pr(3801, "Waiting", "x")))
	l := newList(d, Options{})
	for _, n := range []int{3800, 3801} {
		if got := l.Select(keyOf(n)); got != Concealed {
			t.Errorf("#%d: Select = %v, want Concealed", n, got)
		}
	}
}

func TestSelectReportsFilteredByAnAppliedQuery(t *testing.T) {
	l := newList(fixture(), Options{})
	press(l, "/", "e", "s", "l", "i", "n", "t", "enter")
	if l.Query() != "eslint" || selectedNumber(t, l) != 3640 {
		t.Fatalf("test setup: query %q, selected #%d", l.Query(), selectedNumber(t, l))
	}
	if got := l.Select(keyOf(3700)); got != Filtered {
		t.Fatalf("Select of a row the query hides = %v, want Filtered", got)
	}
	if l.View() != Others || selectedNumber(t, l) != 3640 || l.Query() != "eslint" {
		t.Fatalf("a Filtered result changed state: view %v, #%d, query %q", l.View(), selectedNumber(t, l), l.Query())
	}
	if got := l.Select(keyOf(3640)); got != Selected {
		t.Fatalf("Select of a row the query shows = %v, want Selected", got)
	}
	press(l, "esc")
	if got := l.Select(keyOf(3700)); got != Selected || l.View() != Own {
		t.Fatalf("Select after clearing the query = %v, view %v", got, l.View())
	}
}

func TestSelectMissingLeavesEverythingAsItWas(t *testing.T) {
	l := newList(fixture(), Options{})
	press(l, "2", "j")
	if got := l.Select("acme/web#9999"); got != Missing {
		t.Fatalf("Select = %v, want Missing", got)
	}
	if got := l.Select(""); got != Missing {
		t.Fatalf("Select of an empty key = %v, want Missing", got)
	}
	if l.View() != Own || selectedNumber(t, l) != 3701 {
		t.Fatalf("a Missing result moved: view %v, #%d", l.View(), selectedNumber(t, l))
	}
}

func TestSelectOnAnEmptyListIsSafe(t *testing.T) {
	l := New(Options{}, testPalette)
	if got := l.Select(keyOf(1)); got != Missing {
		t.Fatalf("Select on a list with no data = %v, want Missing", got)
	}
	l.SetData(Data{})
	if got := l.Select(keyOf(1)); got != Missing {
		t.Fatalf("Select on an empty list = %v, want Missing", got)
	}
	if _, _, ok := l.Selected(); ok {
		t.Fatal("an empty list selects a row")
	}
}

func TestSelectedRowSurvivesSetDataByKey(t *testing.T) {
	d := fixture()
	l := newList(d, Options{})
	if l.Select(keyOf(3702)) != Selected {
		t.Fatal("test setup: Select failed")
	}
	d.Own = append([]classify.Item{item(classify.ReplyHuman, pr(3690, "New first row", "me"))}, d.Own...)
	l.SetData(d)
	if l.View() != Own || selectedNumber(t, l) != 3702 {
		t.Fatalf("SetData lost the selected row: view %v, #%d", l.View(), selectedNumber(t, l))
	}
}

func TestSelectNeverChangesTheQueryOrShowHidden(t *testing.T) {
	d := fixture()
	d.Hidden = map[string]bool{keyOf(3702): true}
	l := newList(d, Options{})
	press(l, "/", "a", "enter")
	query := l.Query()
	for _, k := range []string{keyOf(3702), keyOf(3640), keyOf(3700), "acme/web#9999"} {
		l.Select(k)
		if l.Query() != query || l.ShowHidden() || l.Searching() {
			t.Fatalf("Select(%s) changed the query %q (was %q), showHidden %t or searching", k, l.Query(), query, l.ShowHidden())
		}
	}
}

func TestSelectTakesASelectableOffTabCopyWhenTheCurrentTabsCopyIsNotSelectable(t *testing.T) {
	d := fixture()
	d.Others = append(d.Others, item(classify.Handled, pr(3900, "Handled here", "x")))
	d.Own = append(d.Own, item(classify.ReplyHuman, pr(3900, "Visible there", "me")))
	l := newList(d, Options{})
	if l.View() != Others {
		t.Fatal("test setup: not on the others tab")
	}
	if got := l.Select(keyOf(3900)); got != Selected || l.View() != Own {
		t.Fatalf("Select = %v on view %v, want the selectable own copy", got, l.View())
	}
	press(l, "1")
	press(l, "h")
	if got := l.Select(keyOf(3900)); got != Selected || l.View() != Others {
		t.Fatalf("with h on both copies are selectable: Select = %v on view %v, want the current tab", got, l.View())
	}
}
