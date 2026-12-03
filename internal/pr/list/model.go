// Package list is the pure state machine and renderer of the read-only PR list: no Bubble Tea,
// no terminal, no clock. The root feeds it data and key strings and paints the lines it returns.
package list

import (
	"slices"
	"strconv"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

type View int

const (
	Others View = iota
	Own
)

type Banner struct {
	Err      string
	Stale    bool
	Warnings []string
}

type Data struct {
	Others, Own []classify.Item
	// Sessions is keyed by RowKey; a PR without an entry has no session.
	Sessions map[string]SessionState
	// Hidden marks the rows hidden with H, keyed by RowKey.
	Hidden map[string]bool
	// Busy is the verb of a write in flight on a row, keyed by RowKey, such as "approving".
	Busy   map[string]string
	Banner Banner
}

// Options.RepoCount of 0 means the number of distinct repos in the data.
type Options struct {
	Emoji     bool
	RepoCount int
	// CursorMarker is painted right after the search caret, where the root finds the cell an IME opens at.
	CursorMarker string
}

type Intent int

const (
	None Intent = iota
	Redraw
	Open
	Review
	Refresh
	Quit
	Send
	Approve
	RequestChanges
	ReRequest
	Merge
	RerunCI
	Close
	Checks
	Browser
	Link
	Unlink
	Handled
	Hide
)

// Action.Key is the row key of the selected row for every intent but Redraw, Refresh and Quit.
// The list does not gate by view or state: the root does.
type Action struct {
	Intent Intent
	Key    string
}

type Line struct{ Text, Tone string }

const nothingHidden = "nothing hidden"

type row struct {
	item    classify.Item
	session SessionState
	key     string
	hidden  bool
	busy    string
}

type List struct {
	opts Options
	pal  Palette
	sty  styles

	rows       [2][]row
	banner     Banner
	repos      int
	view       View
	cursor     [2]int
	top        [2]int
	showHidden bool
	pendingG   bool
	// searching is typing into the query; a query outlives it until esc.
	searching bool
	query     string
	needle    string
	status    string
	clock     string

	// Geometry of the last Lines call, which Click and RowAt read.
	lineKeys  []string
	bodyH     int
	tabSplit  int
	lastKey   string
	lastClick time.Time
}

func New(o Options, p Palette) *List {
	return &List{opts: o, pal: p, sty: newStyles(p)}
}

func (l *List) SetOptions(o Options) { l.opts = o }

func (l *List) SetPalette(p Palette) { l.pal, l.sty = p, newStyles(p) }

func RowKey(pr domain.PR) string { return pr.Repo + "#" + strconv.Itoa(pr.Number) }

func (l *List) SetData(d Data) {
	var keep [2]string
	for v := range keep {
		if r, ok := l.rowAt(View(v), l.cursor[v]); ok {
			keep[v] = r.key
		}
	}
	others := classify.PromoteStarted(d.Others, func(pr domain.PR) (linked, live bool) {
		s := d.Sessions[RowKey(pr)]
		return s != SessionNone, s != SessionDead && s != SessionArchived
	})
	build := func(items []classify.Item) []row {
		out := make([]row, len(items))
		for i, it := range items {
			k := RowKey(it.PR)
			out[i] = row{item: it, session: d.Sessions[k], key: k, hidden: d.Hidden[k], busy: busyVerb(d.Busy[k])}
		}
		return out
	}
	l.rows = [2][]row{build(others), build(d.Own)}
	l.banner = d.Banner
	l.banner.Warnings = slices.Clone(d.Banner.Warnings)
	seen := map[string]bool{}
	for _, rs := range l.rows {
		for _, r := range rs {
			seen[r.item.PR.Repo] = true
		}
	}
	l.repos = len(seen)
	for v := range keep {
		rows := l.visible(View(v))
		l.cursor[v] = clamp(l.cursor[v], len(rows))
		for i, r := range rows {
			if keep[v] != "" && r.key == keep[v] {
				l.cursor[v] = i
			}
		}
	}
}

func (l *List) repoCount() int {
	if l.opts.RepoCount > 0 {
		return l.opts.RepoCount
	}
	return l.repos
}

// concealed rows are only shown while h is on.
func concealed(r row) bool {
	return r.hidden || r.item.State == classify.WaitingOnAuthor || r.item.State == classify.Handled
}

func (l *List) ShowHidden() bool { return l.showHidden }

func (l *List) View() View { return l.view }

// ConcealedCount is the rows of v that only h shows.
func (l *List) ConcealedCount(v View) int { return l.concealedCount(v) }

// Visible is the rows the current view displays.
func (l *List) Visible() int { return len(l.visible(l.view)) }

func (l *List) SelectedHidden() bool {
	r, ok := l.selectedRow()
	return ok && r.hidden
}

func (l *List) concealedCount(v View) int {
	n := 0
	for _, r := range l.rows[v] {
		if concealed(r) {
			n++
		}
	}
	return n
}

// visible is the rows of a view in display order: grouped by state, each group in the order the
// classifier gave.
func (l *List) visible(v View) []row {
	var shown []row
	for _, r := range l.rows[v] {
		if (l.showHidden || !concealed(r)) && l.matches(r) {
			shown = append(shown, r)
		}
	}
	out := make([]row, 0, len(shown))
	known := map[classify.State]bool{}
	for _, st := range classify.States() {
		known[st] = true
		for _, r := range shown {
			if r.item.State == st {
				out = append(out, r)
			}
		}
	}
	for _, r := range shown {
		if !known[r.item.State] {
			out = append(out, r)
		}
	}
	return out
}

func (l *List) rowAt(v View, i int) (row, bool) {
	rows := l.visible(v)
	if i < 0 || i >= len(rows) {
		return row{}, false
	}
	return rows[i], true
}

func (l *List) selectedRow() (row, bool) { return l.rowAt(l.view, l.cursor[l.view]) }

// Find is the row of v with this key, wherever the cursor, a search and h leave it; onlyH is a
// row that only h shows.
func (l *List) Find(v View, key string) (item classify.Item, onlyH, ok bool) {
	for _, r := range l.rows[v] {
		if r.key == key {
			return r.item, concealed(r), true
		}
	}
	return classify.Item{}, false, false
}

func (l *List) Selected() (classify.Item, SessionState, bool) {
	r, ok := l.selectedRow()
	return r.item, r.session, ok
}

// Status is the transient message of the last key, else the selected row's own status.
func (l *List) Status() string {
	if l.status != "" {
		return l.status
	}
	if r, ok := l.selectedRow(); ok {
		return OneLine(rowStatus(r.item))
	}
	return ""
}

// Counts excludes concealed rows even while h shows them.
func (l *List) Counts() (others, own int) {
	return len(l.rows[Others]) - l.concealedCount(Others), len(l.rows[Own]) - l.concealedCount(Own)
}

func clamp(i, n int) int {
	if n == 0 || i < 0 {
		return 0
	}
	return min(i, n-1)
}

func (l *List) Key(k string) Action {
	g := l.pendingG
	l.pendingG, l.status = false, ""
	if l.searching {
		return l.searchKey(k)
	}
	n := len(l.visible(l.view))
	cur := &l.cursor[l.view]
	switch k {
	case "j", "down":
		l.step(1)
	case "k", "up":
		l.step(-1)
	case "g":
		if !g {
			l.pendingG = true
			return Action{}
		}
		*cur = 0
	case "G":
		*cur = clamp(n-1, n)
	case "ctrl+d":
		*cur = clamp(*cur+l.halfPage(), n)
	case "ctrl+u":
		*cur = clamp(*cur-l.halfPage(), n)
	case "tab":
		l.view = 1 - l.view
	case "1":
		l.view = Others
	case "2":
		l.view = Own
	case "h":
		if !l.showHidden && l.concealedCount(Others)+l.concealedCount(Own) == 0 {
			l.status = nothingHidden
			break
		}
		l.toggleShowHidden()
	case "enter", "right":
		return l.open(Open)
	case "ctrl+r":
		return l.open(Review)
	case "r":
		return Action{Intent: Refresh}
	case "q":
		return Action{Intent: Quit}
	case "/":
		l.startSearch()
	case "n", "N":
		if l.query == "" {
			return Action{}
		}
		if k == "N" {
			l.step(-1)
		} else {
			l.step(1)
		}
	case "esc":
		if l.query == "" {
			return Action{}
		}
		l.clearQuery()
	default:
		if i, ok := rowIntents[k]; ok {
			return l.open(i)
		}
		return Action{}
	}
	return Action{Intent: Redraw}
}

var rowIntents = map[string]Intent{
	"space": Send, " ": Send, "a": Approve, "C": RequestChanges, "R": ReRequest, "m": Merge,
	"f": RerunCI, "x": Close, "c": Checks, "o": Browser, "l": Link, "u": Unlink, "d": Handled, "H": Hide,
}

func (l *List) open(i Intent) Action {
	if r, ok := l.selectedRow(); ok {
		return Action{Intent: i, Key: r.key}
	}
	return Action{}
}

// step moves one row and wraps at the ends.
func (l *List) step(d int) {
	n := len(l.visible(l.view))
	if n <= 1 {
		return
	}
	l.cursor[l.view] = ((l.cursor[l.view]+d)%n + n) % n
}

func (l *List) halfPage() int { return max(1, l.bodyH/2) }

func (l *List) toggleShowHidden() {
	before := [2][]row{l.visible(Others), l.visible(Own)}
	l.showHidden = !l.showHidden
	for v := range before {
		l.reselect(View(v), before[v])
	}
}

// reselect keeps the cursor on the PR it was on in before when that PR is still displayed, else
// moves it to the displayed PR nearest to it in before, the next one on a tie.
func (l *List) reselect(v View, before []row) {
	rows := l.visible(v)
	at := make(map[string]int, len(rows))
	for i, r := range rows {
		at[r.key] = i
	}
	cur := l.cursor[v]
	l.cursor[v] = clamp(cur, len(rows))
	if cur < 0 || cur >= len(before) {
		return
	}
	for d := 0; d < len(before); d++ {
		for _, j := range []int{cur + d, cur - d} {
			if j < 0 || j >= len(before) {
				continue
			}
			if i, ok := at[before[j].key]; ok {
				l.cursor[v] = i
				return
			}
		}
	}
}
