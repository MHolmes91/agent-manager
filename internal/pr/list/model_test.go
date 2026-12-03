package list

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	dt "github.com/YoanWai/agent-manager/internal/pr/domain/domaintest"
)

func TestMain(m *testing.M) {
	lipgloss.SetColorProfile(termenv.TrueColor)
	os.Exit(m.Run())
}

const repo = "acme/web"

var t0 = time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC)

var testPalette = Palette{
	Selected: "#202428",
	Bright:   "#f0f0f0", Text: "#c0c0c0", Dim: "#909090", Subtle: "#707070", Accent: "#5599ee", Accent2: "#ee9955",
	Working: "#11aa11", Waiting: "#aaaa11", Errored: "#aa1111", Idle: "#6611aa",
}

var othersRank = map[classify.State]int{
	classify.AwaitingHuman: 1, classify.AwaitingBot: 2, classify.AwaitingApproved: 3, classify.Started: 4,
	classify.NewDirect: 5, classify.NewTeam: 6, classify.NewSeen: 7, classify.NotRequested: 8,
	classify.Approved: 9, classify.WaitingOnAuthor: 10, classify.Handled: 11,
}

func pr(n int, title, author string, mods ...dt.Opt) domain.PR {
	p := dt.PR(repo, n, mods...)
	p.Title, p.Author.Login = title, author
	p.CreatedAt = t0
	return p
}

func item(st classify.State, p domain.PR, mods ...func(*classify.Item)) classify.Item {
	it := classify.Item{PR: p, State: st, Rank: othersRank[st]}
	for _, m := range mods {
		m(&it)
	}
	return it
}

func checks(s string) dt.Opt { return func(p *domain.PR) { p.ChecksState = s } }

func size(adds, dels int) dt.Opt {
	return func(p *domain.PR) { p.Additions, p.Deletions = adds, dels }
}

func inRepo(r string) dt.Opt { return func(p *domain.PR) { p.Repo = r } }

func review(s string) func(*classify.Item) { return func(i *classify.Item) { i.MyReview = s } }

func session(n int, s SessionState) (string, SessionState) { return RowKey(pr(n, "", "")), s }

func fixture() Data {
	return Data{
		Others: []classify.Item{
			item(classify.AwaitingHuman, pr(3631, "Fix login redirect loop", "alice", checks("SUCCESS")), review("CHANGES_REQUESTED")),
			item(classify.AwaitingBot, pr(3640, "Bump eslint to v9", "bob", checks("PENDING")), review("COMMENTED")),
			item(classify.AwaitingApproved, pr(3602, "Refactor auth middleware", "carol", checks("FAILURE")), review("APPROVED")),
			item(classify.NewDirect, pr(3655, "Add login metrics", "dave")),
			item(classify.NewTeam, pr(3660, "Update dependencies", "bot-c"), func(i *classify.Item) { i.BotAuthored = true }),
			item(classify.NewSeen, pr(3670, "Docs tweak for login page", "erin")),
		},
		Own: []classify.Item{
			item(classify.ReplyHuman, pr(3700, "My feature flag work", "me", checks("SUCCESS"))),
			item(classify.ReplyBot, pr(3701, "Chore: tidy imports", "me")),
			item(classify.Replied, pr(3702, "Stacked change on release", "me", func(p *domain.PR) {
				p.InMergeQueue, p.QueueState, p.QueuePosition, p.QueueChecks = true, "AWAITING_CHECKS", 2, "PENDING"
			})),
			item(classify.Quiet, pr(3703, "WIP experiment", "me", dt.Draft())),
		},
		Sessions: map[string]SessionState{
			RowKey(pr(3631, "", "")): SessionWorking,
			RowKey(pr(3640, "", "")): SessionIdle,
			RowKey(pr(3602, "", "")): SessionDead,
			RowKey(pr(3700, "", "")): SessionWaiting,
			RowKey(pr(3701, "", "")): SessionLive,
			RowKey(pr(3703, "", "")): SessionArchived,
		},
	}
}

func newList(d Data, o Options) *List {
	l := New(o, testPalette)
	l.SetData(d)
	return l
}

func plain(ls []Line) []string {
	out := make([]string, len(ls))
	for i, l := range ls {
		out[i] = ansi.Strip(l.Text)
	}
	return out
}

func frame(l *List, w, h int) []string { return plain(l.Lines(w, h)) }

func press(l *List, keys ...string) {
	for _, k := range keys {
		l.Key(k)
	}
}

func selectedNumber(t *testing.T, l *List) int {
	t.Helper()
	it, _, ok := l.Selected()
	if !ok {
		t.Fatal("nothing selected")
	}
	return it.PR.Number
}

func wantSelected(t *testing.T, d Data, want int, keys ...string) {
	t.Helper()
	l := newList(d, Options{Emoji: true})
	l.Lines(80, 21)
	press(l, keys...)
	if got := selectedNumber(t, l); got != want {
		t.Errorf("keys %q: selected #%d, want #%d", keys, got, want)
	}
}

func manyRows(n int) Data {
	var d Data
	for i := 0; i < n; i++ {
		d.Others = append(d.Others, item(classify.NewTeam, pr(100+i, "Row title", "dev")))
	}
	return d
}

func waitingRow() classify.Item {
	return item(classify.WaitingOnAuthor, pr(3679, "Waiting on its author", "gina"))
}

var handledAt = time.Date(2026, 11, 14, 15, 4, 0, 0, time.UTC)

func handledRow() classify.Item {
	return item(classify.Handled, pr(3690, "Suggested approval by the bot", "gina"), func(i *classify.Item) { i.HandledAt = handledAt })
}

func TestKeysMapToIntents(t *testing.T) {
	for _, c := range []struct {
		key  string
		want Intent
	}{
		{"enter", Open}, {"right", Open}, {"ctrl+r", Review}, {"r", Refresh}, {"q", Quit},
		{"j", Redraw}, {"k", Redraw}, {"down", Redraw}, {"up", Redraw}, {"G", Redraw}, {"ctrl+d", Redraw},
		{"ctrl+u", Redraw}, {"tab", Redraw}, {"1", Redraw}, {"2", Redraw},
		{"esc", None}, {"ctrl+c", None}, {"z", None}, {"A", None},
	} {
		l := newList(fixture(), Options{})
		if got := l.Key(c.key); got.Intent != c.want {
			t.Errorf("%q: intent %v, want %v", c.key, got.Intent, c.want)
		} else if (c.want == Open || c.want == Review) && got.Key != "acme/web#3631" {
			t.Errorf("%q: key %q, want the selected row key", c.key, got.Key)
		}
	}
	l := newList(fixture(), Options{})
	if got := l.Key("g"); got.Intent != None {
		t.Errorf("first g: intent %v, want none", got.Intent)
	}
	if got := l.Key("g"); got.Intent != Redraw {
		t.Errorf("gg: intent %v, want redraw", got.Intent)
	}
	empty := New(Options{}, testPalette)
	for _, k := range []string{"enter", "right", "ctrl+r"} {
		if got := empty.Key(k); got.Intent != None {
			t.Errorf("%q on an empty list: intent %v, want none", k, got.Intent)
		}
	}
	if got := empty.Key("r"); got.Intent != Refresh {
		t.Errorf("r on an empty list: intent %v, want refresh", got.Intent)
	}
}

func TestNavigationWrapsAndPages(t *testing.T) {
	d := fixture()
	wantSelected(t, d, 3631)
	wantSelected(t, d, 3640, "j")
	wantSelected(t, d, 3602, "down", "j")
	wantSelected(t, d, 3640, "j", "j", "k")
	wantSelected(t, d, 3640, "j", "j", "up")
	wantSelected(t, d, 3670, "k")
	wantSelected(t, d, 3631, "G", "j")
	wantSelected(t, d, 3670, "j", "j", "j", "j", "j")
	wantSelected(t, d, 3670, "G")
	wantSelected(t, d, 3631, "G", "g", "g")
	wantSelected(t, d, 3670, "G", "k", "g", "j", "g")

	many := manyRows(40)
	// A 21 line frame leaves 20 body lines (a header and 19 rows); half a page is 10.
	wantSelected(t, many, 110, "ctrl+d")
	wantSelected(t, many, 120, "ctrl+d", "ctrl+d")
	wantSelected(t, many, 139, "ctrl+d", "ctrl+d", "ctrl+d", "ctrl+d", "ctrl+d")
	wantSelected(t, many, 110, "ctrl+d", "ctrl+d", "ctrl+u")
	wantSelected(t, many, 100, "ctrl+d", "ctrl+u", "ctrl+u")
	l := newList(many, Options{})
	l.Lines(80, 21)
	press(l, "ctrl+d")
	if got := selectedNumber(t, l); got != 110 {
		t.Errorf("half page of a 21 line frame moved to #%d, want #110", got)
	}
}

func TestTabAnd1And2SwitchViews(t *testing.T) {
	cases := []struct {
		keys       []string
		want, hide string
	}{
		{nil, "#3631", "#3700"},
		{[]string{"tab"}, "#3700", "#3631"},
		{[]string{"tab", "tab"}, "#3631", "#3700"},
		{[]string{"2"}, "#3700", "#3631"},
		{[]string{"2", "1"}, "#3631", "#3700"},
		{[]string{"2", "2"}, "#3700", "#3631"},
	}
	for _, c := range cases {
		l := newList(fixture(), Options{Emoji: true})
		press(l, c.keys...)
		v := strings.Join(frame(l, 80, 30), "\n")
		if !strings.Contains(v, c.want) || strings.Contains(v, c.hide) {
			t.Errorf("keys %q: want %s shown and %s hidden:\n%s", c.keys, c.want, c.hide, v)
		}
	}
	l := newList(fixture(), Options{})
	press(l, "j", "j", "2", "j", "1")
	if got := selectedNumber(t, l); got != 3602 {
		t.Errorf("returning to the others' view selected #%d, want its cursor #3602", got)
	}
}

func concealedFixture() Data {
	d := fixture()
	d.Others = append(d.Others, waitingRow(), handledRow())
	return d
}

func TestHTogglesConcealed(t *testing.T) {
	l := newList(concealedFixture(), Options{Emoji: true})
	v := strings.Join(frame(l, 80, 40), "\n")
	for _, s := range []string{"HANDLED", "WAITING ON AUTHOR", "#3679", "#3690"} {
		if strings.Contains(v, s) {
			t.Errorf("concealed %q shown before h:\n%s", s, v)
		}
	}
	if got := frame(l, 80, 40)[0]; got != "others' PRs (6)  my PRs (4)" {
		t.Errorf("tab line %q, want the counts without concealed rows", got)
	}

	press(l, "h")
	rows := frame(l, 80, 40)
	v = strings.Join(rows, "\n")
	for _, s := range []string{"⏳ WAITING ON AUTHOR (1)", "🏁 HANDLED (1)", "#3679", "#3690"} {
		if !strings.Contains(v, s) {
			t.Errorf("%q missing after h:\n%s", s, v)
		}
	}
	if strings.Index(v, "WAITING ON AUTHOR") > strings.Index(v, "HANDLED") || strings.Index(v, "#3670") > strings.Index(v, "WAITING ON AUTHOR") {
		t.Errorf("concealed rows not last, waiting before handled:\n%s", v)
	}
	if rows[0] != "others' PRs (6)  my PRs (4)" {
		t.Errorf("tab line %q while shown, want the same counts", rows[0])
	}
	press(l, "h")
	if strings.Contains(strings.Join(frame(l, 80, 40), "\n"), "HANDLED") {
		t.Error("h again did not conceal")
	}

	ascii := newList(concealedFixture(), Options{})
	press(ascii, "h")
	if v := strings.Join(frame(ascii, 80, 40), "\n"); !strings.Contains(v, "[d] HANDLED (1)") || !strings.Contains(v, "[au] WAITING ON AUTHOR (1)") {
		t.Errorf("ASCII headers missing:\n%s", v)
	}
}

func TestHKeepsCursorOnSameRowAndNothingHidden(t *testing.T) {
	l := newList(concealedFixture(), Options{})
	press(l, "G")
	if got := selectedNumber(t, l); got != 3670 {
		t.Fatalf("G selected #%d, want #3670", got)
	}
	press(l, "h")
	if got := selectedNumber(t, l); got != 3670 {
		t.Errorf("h moved the cursor to #%d, want it kept on #3670", got)
	}
	press(l, "G")
	if got := selectedNumber(t, l); got != 3690 {
		t.Fatalf("G with concealed rows shown selected #%d, want #3690", got)
	}
	press(l, "h")
	if got := selectedNumber(t, l); got != 3670 {
		t.Errorf("h on a concealed row selected #%d, want the nearest shown row #3670", got)
	}

	plain := newList(fixture(), Options{})
	if got := plain.Key("h"); got.Intent != Redraw {
		t.Errorf("h with nothing concealed: intent %v, want redraw", got.Intent)
	}
	if got := plain.Status(); got != "nothing hidden" {
		t.Errorf("status %q, want %q", got, "nothing hidden")
	}
	if strings.Contains(strings.Join(frame(plain, 80, 30), "\n"), "HANDLED") {
		t.Error("h with nothing concealed toggled the view")
	}
	press(plain, "j")
	if got := plain.Status(); got != "" {
		t.Errorf("status %q after another key, want it cleared", got)
	}
}

func TestSetDataKeepsSelectionByKey(t *testing.T) {
	l := newList(fixture(), Options{})
	press(l, "j", "j", "2", "j", "j")
	d := fixture()
	d.Others = slices.Concat([]classify.Item{item(classify.AwaitingHuman, pr(1, "Newcomer", "zed"))}, d.Others)
	d.Own = d.Own[1:]
	l.SetData(d)
	if got := selectedNumber(t, l); got != 3702 {
		t.Errorf("own view selected #%d after its row moved up, want #3702", got)
	}
	press(l, "1")
	if got := selectedNumber(t, l); got != 3602 {
		t.Errorf("others' view selected #%d after a row was added above, want #3602", got)
	}

	short := fixture()
	short.Others = short.Others[:2]
	l.SetData(short)
	if got := selectedNumber(t, l); got != 3640 {
		t.Errorf("selected #%d after the cursor row vanished, want the clamped last row #3640", got)
	}
	l.SetData(Data{})
	if _, _, ok := l.Selected(); ok {
		t.Error("a row is selected in an empty list")
	}
}

func TestSetDataPromotesLinkedSessionToStarted(t *testing.T) {
	d := Data{
		Others: []classify.Item{
			item(classify.NewTeam, pr(7, "Dead session", "dev")),
			item(classify.NewTeam, pr(8, "Working session", "dev")),
			item(classify.NewTeam, pr(9, "No session", "dev")),
			item(classify.NewDirect, pr(10, "Archived session", "dev")),
			item(classify.NewSeen, pr(11, "Absent entry", "dev")),
		},
		Own: []classify.Item{item(classify.Quiet, pr(20, "Mine", "me"))},
		Sessions: map[string]SessionState{
			RowKey(pr(7, "", "")):  SessionDead,
			RowKey(pr(8, "", "")):  SessionWorking,
			RowKey(pr(10, "", "")): SessionArchived,
			RowKey(pr(11, "", "")): SessionNone,
			RowKey(pr(20, "", "")): SessionWorking,
		},
	}
	l := newList(d, Options{Emoji: true})
	got := frame(l, 80, 20)
	if got[0] != "others' PRs (5)  my PRs (1)" || got[1] != "🚧 STARTED (3)" || !strings.Contains(got[2], "#8 ") || !strings.Contains(got[2], "Working session") {
		t.Errorf("frame starts\n%s\nwant the tab line, the STARTED header and #8 first", strings.Join(got, "\n"))
	}
	order := ""
	for _, line := range got {
		if i := strings.Index(line, "#"); i >= 0 && !strings.HasPrefix(line, "others") {
			order += strings.Fields(line[i:])[0] + " "
		}
	}
	if order != "#8 #7 #10 #9 #11 " {
		t.Errorf("row order %q, want live working #8 before dead #7 and archived #10 in STARTED, then NEW", order)
	}
	v := strings.Join(got, "\n")
	for _, s := range []string{"✨ NEW (team or no requests) (1)", "👀 NEW (seen) (1)"} {
		if !strings.Contains(v, s) {
			t.Errorf("%q missing; an unlinked PR must stay in its NEW group:\n%s", s, v)
		}
	}
	if strings.Contains(v, "NEW (direct)") {
		t.Errorf("the archived session did not promote #10:\n%s", v)
	}
	press(l, "2")
	if strings.Contains(strings.Join(frame(l, 80, 20), "\n"), "STARTED") {
		t.Error("my PRs were promoted to STARTED")
	}
}

func TestSessionRefreshPromotesAgain(t *testing.T) {
	d := Data{Others: []classify.Item{item(classify.NewTeam, pr(7, "A PR", "dev"))}}
	l := newList(d, Options{})
	if strings.Contains(strings.Join(frame(l, 80, 20), "\n"), "STARTED") {
		t.Fatal("promoted without a session")
	}
	d.Sessions = map[string]SessionState{RowKey(d.Others[0].PR): SessionWorking}
	l.SetData(d)
	if !strings.Contains(strings.Join(frame(l, 80, 20), "\n"), "[S] STARTED (1)") {
		t.Error("a session that appeared later did not promote the row")
	}
	d.Sessions = nil
	l.SetData(d)
	if strings.Contains(strings.Join(frame(l, 80, 20), "\n"), "STARTED") {
		t.Error("the promotion outlived the session")
	}
}

func TestCountsSelectedAndRowKey(t *testing.T) {
	l := newList(concealedFixture(), Options{})
	if o, w := l.Counts(); o != 6 || w != 4 {
		t.Errorf("counts %d, %d, want 6, 4", o, w)
	}
	it, s, ok := l.Selected()
	if !ok || it.PR.Number != 3631 || s != SessionWorking {
		t.Errorf("selected %d %v %v, want #3631 working", it.PR.Number, s, ok)
	}
	if got := RowKey(pr(5, "", "")); got != "acme/web#5" {
		t.Errorf("RowKey %q", got)
	}
}

func TestRepoCountDerivesFromData(t *testing.T) {
	d := fixture()
	d.Others[1].PR.Repo = "acme/other-service"
	for _, c := range []struct {
		opts Options
		want bool
	}{{Options{RepoCount: 0}, true}, {Options{RepoCount: 1}, false}, {Options{RepoCount: 2}, true}} {
		l := newList(d, c.opts)
		v := strings.Join(frame(l, 80, 30), "\n")
		if got := strings.Contains(v, "other-service#3640"); got != c.want {
			t.Errorf("RepoCount %d: repo shown %v, want %v\n%s", c.opts.RepoCount, got, c.want, v)
		}
	}
	single := newList(fixture(), Options{})
	if strings.Contains(strings.Join(frame(single, 80, 30), "\n"), "web#3631") {
		t.Error("a single repo shows a repo prefix")
	}
}

func TestSetDataKeepsItsOwnCopyOfTheWarnings(t *testing.T) {
	d := fixture()
	d.Banner = Banner{Warnings: []string{"acme/web: first warning"}}
	l := newList(d, Options{})
	before := strings.Join(frame(l, 80, 20), "\n")
	d.Banner.Warnings[0] = "changed by the caller"
	if after := strings.Join(frame(l, 80, 20), "\n"); after != before {
		t.Fatalf("a caller's edit to its warnings changed the frame:\nbefore\n%s\nafter\n%s", before, after)
	}
}

func TestKeysMapToTheNewIntents(t *testing.T) {
	for _, c := range []struct {
		key  string
		want Intent
		row  bool
	}{
		{"space", Send, true}, {" ", Send, true}, {"a", Approve, true}, {"C", RequestChanges, true},
		{"R", ReRequest, true}, {"m", Merge, true}, {"f", RerunCI, true}, {"x", Close, true},
		{"c", Checks, true}, {"o", Browser, true}, {"l", Link, true}, {"u", Unlink, true},
		{"d", Handled, true}, {"H", Hide, true},
		{"/", Redraw, false}, {"n", None, false}, {"N", None, false},
		{"enter", Open, true}, {"ctrl+r", Review, true}, {"r", Refresh, false}, {"q", Quit, false},
	} {
		l := newList(fixture(), Options{})
		press(l, "j")
		got := l.Key(c.key)
		if got.Intent != c.want {
			t.Errorf("%q: intent %v, want %v", c.key, got.Intent, c.want)
		}
		if want := map[bool]string{true: "acme/web#3640", false: ""}[c.row]; got.Key != want {
			t.Errorf("%q: key %q, want %q", c.key, got.Key, want)
		}
	}
	empty := New(Options{}, testPalette)
	for _, k := range []string{"space", "a", "C", "R", "m", "f", "x", "c", "o", "l", "u", "d", "H"} {
		if got := empty.Key(k); got.Intent != None {
			t.Errorf("%q on an empty list: intent %v, want none", k, got.Intent)
		}
	}
	if got := empty.Key("/"); got.Intent != Redraw || !empty.Searching() {
		t.Errorf("/ on an empty list: %+v, searching %t, want search mode", got, empty.Searching())
	}
}

func TestNewIntentKeysDoNotGateByState(t *testing.T) {
	d := concealedFixture()
	d.Others[0].PR.IsDraft = true
	l := newList(d, Options{})
	l.SetStatus("busy")
	for _, k := range []string{"a", "m", "R", "x", "f"} {
		if got := l.Key(k); got.Intent == None || got.Key != "acme/web#3631" {
			t.Errorf("%q: %+v, want its intent for the selected row", k, got)
		}
	}
	if l.Status() != "" {
		t.Errorf("status %q after a key, want it cleared", l.Status())
	}
}

func hiddenFixture() Data {
	d := fixture()
	d.Hidden = map[string]bool{RowKey(pr(3655, "", "")): true, RowKey(pr(3701, "", "")): true}
	return d
}

func TestHiddenRowsConcealedUntilHAndDimmedWhenShown(t *testing.T) {
	for _, emoji := range []bool{true, false} {
		l := newList(hiddenFixture(), Options{Emoji: emoji})
		v := strings.Join(frame(l, 80, 40), "\n")
		if strings.Contains(v, "#3655") || strings.Contains(v, "NEW (direct)") {
			t.Errorf("emoji %v: hidden row shown before h:\n%s", emoji, v)
		}
		press(l, "h")
		lines := l.Lines(80, 40)
		var row Line
		for _, line := range lines {
			if strings.Contains(ansi.Strip(line.Text), "#3655") {
				row = line
			}
		}
		text := ansi.Strip(row.Text)
		badge := map[bool]string{true: "➕🔕", false: "[+]H"}[emoji]
		if !strings.HasSuffix(text, badge) {
			t.Errorf("emoji %v: hidden row %q does not end with %q", emoji, text, badge)
		}
		if !strings.Contains(row.Text, hexSeq(testPalette.Dim)) || strings.Contains(row.Text, hexSeq(testPalette.Text)) {
			t.Errorf("emoji %v: hidden row %q is not dim", emoji, row.Text)
		}
		for _, line := range lines {
			if s := ansi.Strip(line.Text); strings.Contains(s, "#3640") && strings.Contains(s, "🔕") {
				t.Errorf("a row that is not hidden carries the badge: %q", s)
			}
		}
		press(l, "h")
		if strings.Contains(strings.Join(frame(l, 80, 40), "\n"), "#3655") {
			t.Errorf("emoji %v: h again did not conceal the hidden row", emoji)
		}
	}
}

func TestHiddenRowShownKeepsItsStateGroupAndSelectedLook(t *testing.T) {
	l := newList(hiddenFixture(), Options{Emoji: true})
	press(l, "h", "G")
	if got := selectedNumber(t, l); got != 3670 {
		t.Fatalf("G selected #%d, want #3670", got)
	}
	press(l, "k", "k")
	if got := selectedNumber(t, l); got != 3655 {
		t.Fatalf("k selected #%d, want the hidden row #3655", got)
	}
	var sel Line
	for _, line := range l.Lines(80, 40) {
		if line.Tone != "" {
			sel = line
		}
	}
	if !strings.Contains(sel.Text, hexSeq(testPalette.Bright)) || !strings.HasSuffix(ansi.Strip(sel.Text), "🔕") {
		t.Errorf("selected hidden row %q: want the selected look and the badge", sel.Text)
	}
}

func TestHiddenRowsExcludedFromTabCounts(t *testing.T) {
	l := newList(hiddenFixture(), Options{Emoji: true})
	want := "others' PRs (5)  my PRs (3)"
	if got := frame(l, 80, 40)[0]; got != want {
		t.Errorf("tab line %q, want %q", got, want)
	}
	press(l, "h")
	if got := frame(l, 80, 40)[0]; got != want {
		t.Errorf("tab line %q while shown, want %q", got, want)
	}
	if o, w := l.Counts(); o != 5 || w != 3 {
		t.Errorf("Counts() = %d, %d, want 5, 3", o, w)
	}
}

func TestHWithOnlyHiddenRowsToggles(t *testing.T) {
	l := newList(hiddenFixture(), Options{})
	if got := l.Key("h"); got.Intent != Redraw || l.Status() != "" {
		t.Errorf("h with a hidden row: intent %v status %q, want a plain toggle", got.Intent, l.Status())
	}
	if !l.ShowHidden() {
		t.Error("h did not show the hidden rows")
	}
	none := newList(fixture(), Options{})
	none.Key("h")
	if none.Status() != "nothing hidden" || none.ShowHidden() {
		t.Errorf("h with nothing concealed: status %q shown %v", none.Status(), none.ShowHidden())
	}
}

func TestSetDataDropsAHiddenMarkWhenTheDataSaysSo(t *testing.T) {
	l := newList(hiddenFixture(), Options{})
	d := fixture()
	l.SetData(d)
	if !strings.Contains(strings.Join(frame(l, 80, 40), "\n"), "#3655") {
		t.Error("an unhidden row stayed concealed")
	}
}

func TestViewConcealedCountVisibleAndSelectedHidden(t *testing.T) {
	d := concealedFixture()
	d.Own = append(d.Own, handledRow())
	d.Hidden = map[string]bool{RowKey(d.Others[0].PR): true}
	l := newList(d, Options{})
	if l.View() != Others || l.ConcealedCount(Others) != 3 || l.ConcealedCount(Own) != 1 {
		t.Fatalf("view %v, concealed others %d own %d, want others, 3, 1", l.View(), l.ConcealedCount(Others), l.ConcealedCount(Own))
	}
	if l.Visible() != 5 || l.SelectedHidden() {
		t.Fatalf("visible %d, selected hidden %t, want 5 and false", l.Visible(), l.SelectedHidden())
	}
	press(l, "h")
	if l.Visible() != 8 {
		t.Fatalf("visible %d with h on, want 8", l.Visible())
	}
	for i := 0; i < l.Visible() && !l.SelectedHidden(); i++ {
		press(l, "j")
	}
	if item, _, _ := l.Selected(); !l.SelectedHidden() || RowKey(item.PR) != RowKey(d.Others[0].PR) {
		t.Fatalf("no row reads as hidden with h on, selected %s", RowKey(item.PR))
	}
	press(l, "tab")
	if l.View() != Own || l.ConcealedCount(Own) != 1 {
		t.Fatalf("after tab: view %v, concealed %d", l.View(), l.ConcealedCount(Own))
	}
	if empty := newList(Data{}, Options{}); empty.Visible() != 0 || empty.SelectedHidden() {
		t.Fatal("an empty list reads rows")
	}
}

func TestFindReadsARowWhereverTheCursorSearchAndHideLeaveIt(t *testing.T) {
	l := New(Options{}, testPalette)
	l.SetData(Data{
		Others: []classify.Item{item(classify.NewDirect, pr(1, "one", "a")), item(classify.NewDirect, pr(2, "two", "b")), item(classify.Handled, pr(3, "three", "c"))},
		Own:    []classify.Item{item(classify.Quiet, pr(1, "mine", "me"))},
		Hidden: map[string]bool{RowKey(pr(2, "", "")): true},
	})
	l.Key("/")
	for _, r := range "zzz" {
		l.Key(string(r))
	}
	got, hidden, ok := l.Find(Others, RowKey(pr(1, "", "")))
	if !ok || hidden || got.PR.Title != "one" {
		t.Fatalf("the unsearched row: %q hidden %t ok %t", got.PR.Title, hidden, ok)
	}
	for _, n := range []int{2, 3} {
		if _, hidden, ok := l.Find(Others, RowKey(pr(n, "", ""))); !ok || !hidden {
			t.Errorf("#%d: hidden %t ok %t, want a row only h shows", n, hidden, ok)
		}
	}
	if own, _, ok := l.Find(Own, RowKey(pr(1, "", ""))); !ok || own.PR.Title != "mine" {
		t.Errorf("the own view's #1 is %q ok %t", own.PR.Title, ok)
	}
	if _, _, ok := l.Find(Own, RowKey(pr(9, "", ""))); ok {
		t.Error("found a row that is not there")
	}
}
