package list

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
)

var sizeRE = regexp.MustCompile(`\+\d+k?/-\d+k?`)

// worstFixture has 12 cells of badges (🪦🤖📝❌📦🟡), 5 digit numbers, 120 character titles and
// two repos in both views.
func worstFixture() Data {
	long := strings.Repeat("Very long title that keeps going ", 4)[:120]
	all := func(p *domain.PR) { p.IsDraft, p.ChecksState, p.InMergeQueue = true, "FAILURE", true }
	mod := func(i *classify.Item) { i.BotAuthored, i.MyReview = true, "CHANGES_REQUESTED" }
	d := Data{Sessions: map[string]SessionState{}}
	add := func(dst *[]classify.Item, st classify.State, n int, r string, s SessionState) {
		p := pr(n, long, "an-author-with-a-long-login", all, inRepo(r), size(123456, 98765))
		*dst = append(*dst, item(st, p, mod))
		d.Sessions[RowKey(p)] = s
	}
	for i, st := range []classify.State{classify.AwaitingHuman, classify.AwaitingBot, classify.AwaitingApproved, classify.Approved} {
		r := "acme/web"
		if i%2 == 1 {
			r = "acme/other-service"
		}
		add(&d.Others, st, 10000+i, r, SessionDead)
	}
	for i, st := range []classify.State{classify.ReplyHuman, classify.ReplyBot, classify.Replied} {
		add(&d.Own, st, 20000+i, "acme/other-service", SessionDead)
	}
	return d
}

func TestFormatSizeTable(t *testing.T) {
	for _, c := range []struct {
		adds, dels int
		want       string
	}{
		{1, 0, "+1/-0"},
		{0, 1, "+0/-1"},
		{100, 60, "+100/-60"},
		{9999, 9999, "+9999/-9999"},
		{9999, 10000, "+9999/-10k"},
		{12345, 3000, "+12k/-3000"},
		{12345, 678, "+12k/-678"},
		{12345, 23999, "+12k/-23k"},
		{0, 0, ""},
		{-1, 0, ""},
	} {
		if got := formatSize(c.adds, c.dels); got != c.want {
			t.Errorf("formatSize(%d, %d) = %q, want %q", c.adds, c.dels, got, c.want)
		}
	}
}

func TestNarrowWidthsKeepNumberAndBadges(t *testing.T) {
	d := worstFixture()
	for _, w := range []int{20, 29, 35, 40, 47, 59, 70, 110} {
		for _, emoji := range []bool{true, false} {
			for _, view := range []string{"1", "2"} {
				l := newList(d, Options{Emoji: emoji})
				press(l, view)
				lines := frame(l, w, 30)
				label := fmt.Sprintf("width %d emoji %v view %s", w, emoji, view)
				found := 0
				for y, text := range lines {
					if sw(text) > w {
						t.Errorf("%s: line %d is %d cells: %q", label, y, sw(text), text)
					}
					key, ok := l.RowAt(y)
					if !ok {
						continue
					}
					found++
					it := findItem(d, key)
					if !strings.Contains(text, "#"+strconv.Itoa(it.PR.Number)) {
						t.Errorf("%s: number missing: %q", label, text)
					}
					badges := rowBadges(row{item: it, session: d.Sessions[key]}, emoji)
					if !strings.HasSuffix(text, badges) {
						t.Errorf("%s: badges %q are not the end of %q", label, badges, text)
					}
					if !strings.HasPrefix(text, " ") && !strings.HasPrefix(text, "▌") {
						t.Errorf("%s: no marker column: %q", label, text)
					}
				}
				if found == 0 {
					t.Errorf("%s: no row lines", label)
				}
			}
		}
	}
}

func findItem(d Data, key string) classify.Item {
	for _, items := range [][]classify.Item{d.Others, d.Own} {
		for _, it := range items {
			if RowKey(it.PR) == key {
				return it
			}
		}
	}
	return classify.Item{}
}

func TestNarrowFramesAt29And35(t *testing.T) {
	d := worstFixture()
	d.Others = d.Others[:2]
	for _, c := range []struct {
		w     int
		emoji bool
		want  []string
	}{
		{29, true, []string{
			"others' PRs (2)  my PRs (3)",
			"⏱️ AWAITING (human) (1)",
			"▌#10000 Very lo… 🪦🤖📝❌📦🟡",
			"⏱️🤖 AWAITING (bot) (1)",
			" #10001 Very lo… 🪦🤖📝❌📦🟡",
			"", "", "", "",
			"queued in acme/web", // the selected row is queued
		}},
		{29, false, []string{
			"others' PRs (2)  my PRs (3)",
			"[W] AWAITING (human) (1)",
			"▌web#10000    Very lo… xBDXQ~",
			"[Wb] AWAITING (bot) (1)",
			" other…#10001 Very lo… xBDXQ~",
			"", "", "", "",
			"queued in acme/web", // the selected row is queued
		}},
		{35, true, []string{
			"others' PRs (2)  my PRs (3)",
			"⏱️ AWAITING (human) (1)",
			"▌web#10000    Very lo… 🪦🤖📝❌📦🟡",
			"⏱️🤖 AWAITING (bot) (1)",
			" other…#10001 Very lo… 🪦🤖📝❌📦🟡",
			"", "", "", "",
			"queued in acme/web", // the selected row is queued
		}},
		{35, false, []string{
			"others' PRs (2)  my PRs (3)",
			"[W] AWAITING (human) (1)",
			"▌web#10000          Very lo… xBDXQ~",
			"[Wb] AWAITING (bot) (1)",
			" other-servi…#10001 Very lo… xBDXQ~",
			"", "", "", "",
			"queued in acme/web", // the selected row is queued
		}},
	} {
		l := newList(d, Options{Emoji: c.emoji})
		got := frame(l, c.w, 10)
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("width %d emoji %v:\n%s\nwant\n%s", c.w, c.emoji, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

func sizedFixture() Data {
	d := fixture()
	for i, s := range [][2]int{{100, 60}, {7, 0}, {12345, 3000}, {0, 0}, {9999, 10000}, {1, 1}} {
		d.Others[i].PR.Additions, d.Others[i].PR.Deletions = s[0], s[1]
	}
	for i := range d.Own {
		d.Own[i].PR.Additions, d.Own[i].PR.Deletions = 500+i, 20
	}
	return d
}

func TestNoLineExceedsWidth(t *testing.T) {
	two := sizedFixture()
	two.Others[1].PR.Repo = "acme/other-service"
	for name, d := range map[string]Data{"standard": fixture(), "sized": sizedFixture(), "two repos": two, "worst": worstFixture(), "concealed": concealedFixture(), "keycap": keycapFixture()} {
		d.Banner = Banner{Err: "gh: could not reach api.github.com after three attempts\nstack", Stale: true, Warnings: []string{"a", "b", "c", "d", "e"}}
		for _, w := range []int{20, 25, 29, 40, 47, 50, 59, 70, 110} {
			for _, emoji := range []bool{true, false} {
				for _, keys := range [][]string{nil, {"2"}, {"h", "G"}} {
					l := newList(d, Options{Emoji: emoji})
					press(l, keys...)
					lines := frame(l, w, 40)
					if len(lines) > 40 {
						t.Errorf("%s w=%d: %d lines, want at most 40", name, w, len(lines))
					}
					for _, text := range lines {
						if sw(text) > w {
							t.Errorf("%s w=%d emoji=%v keys=%v: line is %d cells: %q", name, w, emoji, keys, sw(text), text)
						}
					}
				}
			}
		}
	}
}

func TestLinesNeverExceedHeight(t *testing.T) {
	d := fixture()
	d.Banner = Banner{Err: "boom", Stale: true, Warnings: []string{"a", "b", "c", "d"}}
	for h := 0; h <= 14; h++ {
		l := newList(d, Options{})
		if got := len(l.Lines(60, h)); got > h {
			t.Errorf("height %d: %d lines", h, got)
		}
	}
}

func TestDropOrderSizeAuthorRepoIcon(t *testing.T) {
	full := columns{icon: 4, repo: 12, num: 6, size: 9, author: 14, badges: 6}
	gone := map[string]int{}
	for w := 120; w >= 20; w-- {
		c := full
		c.squeeze(w)
		for name, absent := range map[string]bool{"size": c.size == 0, "author": c.author == 0, "repo": c.repo < 0, "icon": c.icon == 0} {
			if absent && gone[name] == 0 {
				gone[name] = w
			}
			if !absent && gone[name] != 0 {
				t.Errorf("width %d: %s came back after being dropped at %d", w, name, gone[name])
			}
		}
		if c.title != 0 && c.title < minTitle {
			t.Errorf("width %d: title of %d cells, want it left out under %d", w, c.title, minTitle)
		}
	}
	if !(gone["size"] > gone["author"] && gone["author"] > gone["repo"] && gone["repo"] > gone["icon"] && gone["icon"] > 0) {
		t.Errorf("drop widths %v, want size, then author, then repo, then icon", gone)
	}
	tiny := columns{num: 6, badges: 12, repo: -1}
	tiny.squeeze(20)
	if tiny.title != 0 || tiny.prefix()+tiny.badges != 20 {
		t.Errorf("at 20 cells the title gives way to the number and the badges: %+v", tiny)
	}
}

func TestStateIconDroppedBelow40(t *testing.T) {
	d := fixture()
	for _, emoji := range []bool{true, false} {
		for w, want := range map[int]bool{80: true, 50: true, 41: true, 40: true, 39: false, 29: false, 20: false} {
			l := newList(d, Options{Emoji: emoji})
			lines := frame(l, w, 20)
			text := lines[2]
			if got := strings.Contains(text[1:], icon(classify.AwaitingHuman, emoji)); got != want {
				t.Errorf("emoji %v width %d: icon in row = %v, want %v: %q", emoji, w, !want, want, text)
			}
			if !strings.HasPrefix(lines[1], icon(classify.AwaitingHuman, emoji)+" AWAITING") {
				t.Errorf("emoji %v width %d: the header lost its icon: %q", emoji, w, lines[1])
			}
		}
	}
}

func TestDropOrderOnRows(t *testing.T) {
	d := sizedFixture()
	d.Others[1].PR.Repo = "acme/other-service"
	for i := range d.Others {
		d.Others[i].PR.Title = strings.Repeat("A long title ", 10)
		d.Others[i].PR.Author.Login = "renovate-bot-a"
	}
	has := func(lines []string, s string) bool { return strings.Contains(strings.Join(lines, "\n"), s) }
	l := newList(d, Options{Emoji: true})
	wide := frame(l, 110, 30)
	for _, s := range []string{"+100/-60", "renovate-bot-a", "other-service#3640", "web#3631", "⏱️ "} {
		if !has(wide, s) {
			t.Errorf("width 110 lacks %q:\n%s", s, strings.Join(wide, "\n"))
		}
	}
	mid := frame(l, 52, 30)
	if sizeRE.MatchString(strings.Join(mid, "\n")) {
		t.Errorf("width 52 keeps the size column:\n%s", strings.Join(mid, "\n"))
	}
	if !has(mid, "renovate") || !has(mid, "other-service#3640") {
		t.Errorf("width 52 lost the author or the repo before the size:\n%s", strings.Join(mid, "\n"))
	}
	narrow := frame(l, 41, 30)
	if has(narrow, "renovate") || sizeRE.MatchString(strings.Join(narrow, "\n")) {
		t.Errorf("width 41 keeps the author or the size:\n%s", strings.Join(narrow, "\n"))
	}
	if !strings.Contains(narrow[2], "⏱️") || !has(narrow, "web#3631") {
		t.Errorf("width 41 dropped the icon or the repo before the author:\n%s", strings.Join(narrow, "\n"))
	}
	tight := frame(l, 24, 30)
	for y, line := range tight {
		if _, ok := l.RowAt(y); ok && (strings.Contains(line, "web#") || strings.Contains(line[1:], "⏱️") || !strings.Contains(line, "A long ti")) {
			t.Errorf("width 24 keeps the repo or the icon, or lost the title: %q", line)
		}
	}
	for _, line := range tight {
		if strings.Contains(line, "#3631") && !strings.Contains(line, "🔧❌🟢") {
			t.Errorf("width 24 lost badges: %q", line)
		}
	}
}

func TestSizeColumn(t *testing.T) {
	two := func(w int, opts ...string) []string {
		l := newList(sizedFixture(), Options{Emoji: true})
		press(l, opts...)
		return frame(l, w, 30)
	}
	for w, want := range map[int]bool{32: false, 45: false, 49: false, 50: true, 80: true} {
		if got := sizeRE.MatchString(strings.Join(two(w), "\n")); got != want && w != 50 {
			t.Errorf("width %d: size shown %v, want %v", w, got, want)
		}
	}
	if strings.Contains(strings.Join(two(110, "2"), "\n"), "+500/") {
		t.Error("my PRs show a size")
	}
	ends := map[int]int{}
	for _, line := range two(110) {
		if loc := sizeRE.FindStringIndex(line); loc != nil {
			ends[sw(line[:loc[1]])]++
		}
	}
	if len(ends) != 1 {
		t.Errorf("the sizes end at columns %v, want one: right-aligned", ends)
	}
	for _, line := range two(110) {
		if strings.Contains(line, "#3655") && !strings.Contains(line, "#3655            Add login metrics") {
			t.Errorf("row without a size %q, want its column kept blank so the titles align", line)
		}
	}
	withSizes, without := strings.Join(two(110, "2"), "\n"), func() string {
		l := newList(fixture(), Options{Emoji: true})
		press(l, "2")
		return strings.Join(frame(l, 110, 30), "\n")
	}()
	if withSizes != without {
		t.Errorf("my PRs differ with sizes:\n%s\nwant\n%s", withSizes, without)
	}
}

func TestSizeColumnDroppedBeforeAuthorWhenTitleTooShort(t *testing.T) {
	d := fixture()
	for i := range d.Others {
		d.Others[i].PR.Additions, d.Others[i].PR.Deletions = 12345, 3000
		d.Others[i].PR.Author.Login = "renovate-bot-a"
	}
	for _, c := range []struct {
		w    int
		size bool
	}{{70, true}, {53, true}, {52, false}, {50, false}} {
		l := newList(d, Options{Emoji: true})
		v := strings.Join(frame(l, c.w, 30), "\n")
		if got := sizeRE.MatchString(v); got != c.size {
			t.Errorf("width %d: size shown %v, want %v\n%s", c.w, got, c.size, v)
		}
		if !strings.Contains(v, "renovate-bot-a") {
			t.Errorf("width %d: the author gave way before the size:\n%s", c.w, v)
		}
	}
}

func TestStateColumnAligned(t *testing.T) {
	d := worstFixture()
	for _, w := range []int{40, 47, 80} {
		for _, emoji := range []bool{true, false} {
			l := newList(d, Options{Emoji: emoji, RepoCount: 1})
			lines := frame(l, w, 30)
			cols := map[int]bool{}
			for y, line := range lines {
				if _, ok := l.RowAt(y); ok {
					i := strings.Index(line, "#")
					cols[sw(line[:i])] = true
				}
			}
			if len(cols) != 1 {
				t.Errorf("w=%d emoji=%v: '#' starts at columns %v, want one column:\n%s", w, emoji, cols, strings.Join(lines, "\n"))
			}
		}
	}
}

// keycapFixture holds graphemes with an ASCII base, which ansi.Truncate and ansi.StringWidth
// measure differently, in titles, an author and a repo.
func keycapFixture() Data {
	d := worstFixture()
	d.Others[0].PR.Title = "Step 1️⃣ done"
	d.Others[1].PR.Title = "keycap 1️⃣ flag " + strings.Repeat("1️⃣ ", 30)
	d.Others[2].PR.Author.Login = "dev1️⃣1️⃣1️⃣1️⃣1️⃣1️⃣1️⃣1️⃣"
	d.Others[3].PR.Repo = "acme/repo1️⃣1️⃣1️⃣1️⃣1️⃣1️⃣"
	d.Own[0].PR.Title = "Step 1️⃣ done"
	return d
}

func TestKeycapTitleNeverPanicsOrOverflows(t *testing.T) {
	for _, d := range []Data{keycapFixture(), {
		Others: []classify.Item{item(classify.NewTeam, pr(1, "keycap 1️⃣ flag", "dev"))},
		Banner: Banner{Err: "1️⃣ boom", Stale: true, Warnings: []string{"1️⃣ warn"}},
	}} {
		for w := 1; w <= 120; w++ {
			for _, emoji := range []bool{true, false} {
				for _, view := range []string{"1", "2"} {
					l := newList(d, Options{Emoji: emoji})
					press(l, view)
					for _, line := range l.Lines(w, 40) {
						if got := ansi.StringWidth(line.Text); got > w {
							t.Fatalf("width %d emoji %v view %s: line is %d cells: %q", w, emoji, view, got, ansi.Strip(line.Text))
						}
					}
				}
			}
		}
	}
}

func TestTruncateMeasuresLikeStringWidth(t *testing.T) {
	for w := 0; w <= 12; w++ {
		for _, tail := range []string{"", "…"} {
			if got := truncate("keycap 1️⃣ flag 1️⃣ 1️⃣", w, tail); ansi.StringWidth(got) > w {
				t.Errorf("truncate to %d cells (tail %q) = %q, %d cells", w, tail, got, ansi.StringWidth(got))
			}
		}
	}
}

func TestTitleFragmentsAreLeftOut(t *testing.T) {
	d := worstFixture()
	d.Others = d.Others[:2]
	for _, c := range []struct {
		w     int
		emoji bool
		want  []string
	}{
		{20, true, []string{
			"others' PRs (2)  my…",
			"⏱️ AWAITING (human)…",
			"▌#10000 🪦🤖📝❌📦🟡",
			"⏱️🤖 AWAITING (bot)…",
			" #10001 🪦🤖📝❌📦🟡",
			"", "", "", "",
			"queued in acme/web", // the selected row is queued
		}},
		{22, true, []string{
			"others' PRs (2)  my P…",
			"⏱️ AWAITING (human) (…",
			"▌#10000 🪦🤖📝❌📦🟡",
			"⏱️🤖 AWAITING (bot) (…",
			" #10001 🪦🤖📝❌📦🟡",
			"", "", "", "",
			"queued in acme/web", // the selected row is queued
		}},
		{24, true, []string{
			"others' PRs (2)  my PRs…",
			"⏱️ AWAITING (human) (1)",
			"▌#10000 🪦🤖📝❌📦🟡",
			"⏱️🤖 AWAITING (bot) (1)",
			" #10001 🪦🤖📝❌📦🟡",
			"", "", "", "",
			"queued in acme/web", // the selected row is queued
		}},
		{20, false, []string{
			"others' PRs (2)  my…",
			"[W] AWAITING (human…",
			"▌#10000 xBDXQ~",
			"[Wb] AWAITING (bot)…",
			" #10001 xBDXQ~",
			"", "", "", "",
			"queued in acme/web", // the selected row is queued
		}},
	} {
		l := newList(d, Options{Emoji: c.emoji})
		got := frame(l, c.w, 10)
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("width %d emoji %v:\n%s\nwant\n%s", c.w, c.emoji, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

func TestOneLineMakesHostileTextInert(t *testing.T) {
	cases := map[string][2]string{
		"ansi":    {"a\x1b[31mred\x1b[0m\x1b[2Jb", "aredb"},
		"osc":     {"a\x1b]52;c;aGk=\x07b\x1b]8;;https://x\x1b\\c", "abc"},
		"c1":      {"a\u009b31mb\u0085c", "a31mbc"},
		"bidi":    {"a‮b⁦c⁩", "abc"},
		"breaks":  {"a\nb\r\nc\td", "a b  c d"},
		"control": {"a\x07b\x00c\x7fd", "abcd"},
	}
	for name, c := range cases {
		if got := OneLine(c[0]); got != c[1] {
			t.Errorf("%s: OneLine(%q) = %q, want %q", name, c[0], got, c[1])
		}
	}
}

func busyOn(d Data, n int, verb string) Data {
	d.Busy = map[string]string{RowKey(pr(n, "", "")): verb}
	return d
}

func TestNarrowRowsStillKeepNumberAndBadgesWithBusyMarker(t *testing.T) {
	const verb = "re-requesting"
	d := worstFixture()
	d.Busy = map[string]string{}
	for _, items := range [][]classify.Item{d.Others, d.Own} {
		for _, it := range items {
			d.Busy[RowKey(it.PR)] = verb
		}
	}
	for _, w := range []int{20, 29, 35, 40, 47, 59, 70, 110} {
		for _, emoji := range []bool{true, false} {
			for _, view := range []string{"1", "2"} {
				l := newList(d, Options{Emoji: emoji})
				press(l, view)
				lines := frame(l, w, 30)
				label := fmt.Sprintf("width %d emoji %v view %s", w, emoji, view)
				found := 0
				for y, text := range lines {
					if sw(text) > w {
						t.Errorf("%s: line %d is %d cells: %q", label, y, sw(text), text)
					}
					key, ok := l.RowAt(y)
					if !ok {
						continue
					}
					found++
					it := findItem(d, key)
					if !strings.Contains(text, "#"+strconv.Itoa(it.PR.Number)) {
						t.Errorf("%s: number missing: %q", label, text)
					}
					checks := checkBadges(it, emoji)
					rest, ok := strings.CutSuffix(text, checks)
					if !ok {
						t.Errorf("%s: badges %q are not the end of %q", label, checks, text)
						continue
					}
					rest = strings.TrimRight(rest, " ")
					shown := rest[strings.LastIndex(rest, " ")+1:]
					if !(shown == verb || (strings.HasSuffix(shown, "…") && strings.HasPrefix(verb, strings.TrimSuffix(shown, "…")))) {
						t.Errorf("%s: %q before the badges is neither the verb nor a shortened verb: %q", label, shown, text)
					}
				}
				if found == 0 {
					t.Errorf("%s: no row lines", label)
				}
			}
		}
	}
}

func TestBusyVerbIsCappedAndLeavesTheTitleItsRoom(t *testing.T) {
	d := busyOn(fixture(), 3631, strings.Repeat("v", 60))
	l := newList(d, Options{Emoji: true})
	for _, text := range frame(l, 80, 30) {
		if strings.Contains(text, "#3631") && !strings.Contains(text, "vvvvvvvvv…") {
			t.Errorf("a very long verb is not capped with an ellipsis: %q", text)
		}
		if strings.Contains(text, "#3631") && !strings.Contains(text, "Fix login") {
			t.Errorf("the verb pushed the title out at width 80: %q", text)
		}
	}
}

func TestRowsThatAreNotBusyRenderTheSameWithABusyRow(t *testing.T) {
	for name, d := range map[string]Data{"worst": worstFixture(), "fixture": fixture()} {
		for _, w := range []int{29, 35, 47, 60, 80} {
			for _, emoji := range []bool{true, false} {
				for _, view := range []string{"1", "2"} {
					base := newList(d, Options{Emoji: emoji})
					press(base, view)
					want := base.Lines(w, 40)
					var busyKey string
					for y := range want {
						if k, ok := base.RowAt(y); ok && y > 3 {
							busyKey = k
						}
					}
					busy := d
					busy.Busy = map[string]string{busyKey: "re-requesting"}
					l := newList(busy, Options{Emoji: emoji})
					press(l, view)
					got := l.Lines(w, 40)
					label := fmt.Sprintf("%s width %d emoji %v view %s", name, w, emoji, view)
					if len(got) != len(want) {
						t.Fatalf("%s: %d lines, want %d", label, len(got), len(want))
					}
					for y := range want {
						if k, _ := l.RowAt(y); k == busyKey && k != "" {
							if got[y] == want[y] {
								t.Errorf("%s: the busy row %q did not change", label, ansi.Strip(got[y].Text))
							}
							continue
						}
						if got[y] != want[y] {
							t.Errorf("%s: line %d moved\n%q\nwas\n%q", label, y, got[y].Text, want[y].Text)
						}
					}
				}
			}
		}
	}
}
