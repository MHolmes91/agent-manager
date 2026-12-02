package list

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

func TestHeaderText(t *testing.T) {
	for _, c := range []struct {
		st    classify.State
		n     int
		emoji bool
		want  string
	}{
		{classify.AwaitingHuman, 1, true, "⏱️ AWAITING (human) (1)"},
		{classify.AwaitingBot, 2, true, "⏱️🤖 AWAITING (bot) (2)"},
		{classify.NewTeam, 12, true, "✨ NEW (team or no requests) (12)"},
		{classify.ApprovedInline, 1, true, "✅💬 APPROVED WITH INLINE COMMENTS (1)"},
		{classify.Started, 3, true, "🚧 STARTED (3)"},
		{classify.Started, 3, false, "[S] STARTED (3)"},
		{classify.ApprovedInline, 1, false, "[Ai] APPROVED WITH INLINE COMMENTS (1)"},
		{classify.Handled, 1, false, "[d] HANDLED (1)"},
		{classify.State("mystery"), 1, false, " mystery (1)"},
	} {
		if got := headerText(c.st, c.n, c.emoji); got != c.want {
			t.Errorf("headerText(%s, %d, %v) = %q, want %q", c.st, c.n, c.emoji, got, c.want)
		}
	}
}

func TestFrameOthers80(t *testing.T) {
	d := fixture()
	d.Others[0].PR.Additions, d.Others[0].PR.Deletions = 120, 30
	d.Others[1].PR.Additions, d.Others[1].PR.Deletions = 12345, 678
	for _, c := range []struct {
		emoji bool
		want  []string
	}{
		{true, []string{
			"others' PRs (6)  my PRs (4)",
			"⏱️ AWAITING (human) (1)",
			"▌⏱️   #3631  +120/-30 Fix login redirect loop                       alice 🔧❌🟢",
			"⏱️🤖 AWAITING (bot) (1)",
			" ⏱️🤖 #3640 +12k/-678 Bump eslint to v9                             bob   💤💭🟡",
			"⏱️✅ AWAITING (approved) (1)",
			" ⏱️✅ #3602           Refactor auth middleware                      carol 🪦✅🔴",
			"❗ NEW (direct) (1)",
			" ❗   #3655           Add login metrics                             dave  ➕",
			"✨ NEW (team or no requests) (1)",
			" ✨   #3660           Update dependencies                           bot-c ➕🤖",
			"👀 NEW (seen) (1)",
			" 👀   #3670           Docs tweak for login page                     erin  ➕",
		}},
		{false, []string{
			"others' PRs (6)  my PRs (4)",
			"[W] AWAITING (human) (1)",
			"▌[W]  #3631  +120/-30 Fix login redirect loop                         alice wX+",
			"[Wb] AWAITING (bot) (1)",
			" [Wb] #3640 +12k/-678 Bump eslint to v9                               bob   zC~",
			"[Wa] AWAITING (approved) (1)",
			" [Wa] #3602           Refactor auth middleware                        carol xAF",
			"[!] NEW (direct) (1)",
			" [!]  #3655           Add login metrics                               dave  [+]",
			"[*] NEW (team or no requests) (1)",
			" [*]  #3660           Update dependencies                             bot-c [+]B",
			"[s] NEW (seen) (1)",
			" [s]  #3670           Docs tweak for login page                       erin  [+]",
		}},
	} {
		l := newList(d, Options{Emoji: c.emoji})
		got := frame(l, 80, 40)
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("emoji %v:\n%s\nwant\n%s", c.emoji, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

func TestFrameOwn80(t *testing.T) {
	l := newList(fixture(), Options{Emoji: true})
	press(l, "2")
	want := []string{
		"others' PRs (6)  my PRs (4)",
		"💬 REPLY (human) (1)",
		"▌💬   #3700 My feature flag work                                       me ✋🟢",
		"💬🤖 REPLY (bot) (1)",
		" 💬🤖 #3701 Chore: tidy imports                                        me 🔧",
		"🔁 REPLIED (1)",
		" 🔁   #3702 Stacked change on release                                  me ➕📦🟡",
		"🔇 QUIET (1)",
		" 🔇   #3703 WIP experiment                                             me 📁📝",
	}
	if got := frame(l, 80, 40); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("frame\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestEmojiFalseFrameIsASCII(t *testing.T) {
	for _, view := range []string{"1", "2"} {
		l := newList(concealedFixture(), Options{})
		press(l, view, "h")
		v := strings.Join(frame(l, 80, 40), "\n")
		for _, r := range v {
			if r >= utf8.RuneSelf && r != '…' && r != '▌' {
				t.Errorf("view %s: non-ASCII rune %q in an ASCII frame:\n%s", view, r, v)
				break
			}
		}
	}
}

func TestEmptyViewAndBannerLines(t *testing.T) {
	l := New(Options{}, testPalette)
	if got := frame(l, 60, 10); strings.Join(got, "|") != "others' PRs (0)  my PRs (0)|no PRs in this view" {
		t.Errorf("empty list: %q", got)
	}
	d := fixture()
	d.Banner = Banner{
		Err:      "gh: not authenticated, run gh auth login\nmore detail that must not show",
		Stale:    true,
		Warnings: []string{"acme/web#3631: review threads truncated at 50\nsecond line", "w2", "w3", "w4", "w5"},
	}
	l = newList(d, Options{})
	got := frame(l, 80, 12)
	want := []string{
		"others' PRs (6)  my PRs (4)",
		"error: gh: not authenticated, run gh auth login",
		"stale: showing cached PRs until the next refresh lands",
		"warning: acme/web#3631: review threads truncated at 50",
		"warning: w2",
		"warning: w3",
		"warning: 2 more",
	}
	if strings.Join(got[:len(want)], "\n") != strings.Join(want, "\n") {
		t.Errorf("banner lines\n%s\nwant\n%s", strings.Join(got[:len(want)], "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(strings.Join(got, "\n"), "more detail") || strings.Contains(strings.Join(got, "\n"), "second line") {
		t.Errorf("banners show more than their first line:\n%s", strings.Join(got, "\n"))
	}
	if strings.Contains(strings.Join(frame(newList(fixture(), Options{}), 80, 12), "\n"), "stale:") {
		t.Error("banners shown without banner data")
	}
	short := frame(l, 80, 4)
	if len(short) != 4 || short[0] != "others' PRs (6)  my PRs (4)" || !strings.HasPrefix(short[1], "error:") || !strings.Contains(short[3], "#3631") {
		t.Errorf("a short frame %q must keep the tab line, clip the banners and leave a body line", short)
	}
	if got := frame(l, 80, 1); len(got) != 1 || got[0] != "others' PRs (6)  my PRs (4)" {
		t.Errorf("a one line frame %q, want the tab line", got)
	}
	empty := newList(Data{Banner: Banner{Stale: true}}, Options{})
	if got := frame(empty, 80, 3); strings.Join(got, "|") != "others' PRs (0)  my PRs (0)|stale: showing cached PRs until the next refresh lands|no PRs in this view" {
		t.Errorf("empty list with a banner: %q", got)
	}
}

func TestTwoReposNameTheRepo(t *testing.T) {
	d := fixture()
	d.Others[1].PR.Repo = "acme/other-service"
	d.Own[1].PR.Repo = "acme/other-service"
	l := newList(d, Options{Emoji: true, RepoCount: 2})
	v := strings.Join(frame(l, 80, 40), "\n")
	for _, s := range []string{"web#3631", "other-service#3640"} {
		if !strings.Contains(v, s) {
			t.Errorf("%q missing:\n%s", s, v)
		}
	}
	if strings.Contains(v, "acme/web#") || strings.Contains(v, " #3631") {
		t.Errorf("the repo is not short or still bare:\n%s", v)
	}
	press(l, "2")
	if v := strings.Join(frame(l, 80, 40), "\n"); !strings.Contains(v, "web#3700") || !strings.Contains(v, "other-service#3701") {
		t.Errorf("my PRs lack their repos:\n%s", v)
	}
	narrow := newList(d, Options{Emoji: true, RepoCount: 2})
	if v := strings.Join(frame(narrow, 32, 40), "\n"); !strings.Contains(v, "#3640 Bump") {
		t.Errorf("at 32 cells the repo should give way to the title:\n%s", v)
	}
}

func TestOwnApprovedHeaders(t *testing.T) {
	d := Data{Own: []classify.Item{
		item(classify.ApprovedInline, pr(3720, "Approved with comments", "me")),
		item(classify.Approved, pr(3644, "Approved body only", "me")),
	}}
	l := newList(d, Options{Emoji: true})
	press(l, "2")
	v := strings.Join(frame(l, 80, 20), "\n")
	if !strings.Contains(v, "✅💬 APPROVED WITH INLINE COMMENTS (1)") || !strings.Contains(v, "✅ APPROVED (1)") ||
		strings.Index(v, "WITH INLINE COMMENTS") > strings.Index(v, "✅ APPROVED (1)") {
		t.Errorf("headers:\n%s", v)
	}
}

func TestNotRequestedHeaderAndGlyph(t *testing.T) {
	d := fixture()
	d.Others = append(d.Others,
		item(classify.NotRequested, pr(3667, "Rotate the deploy keys", "frank")),
		item(classify.Approved, pr(3690, "Approved by a colleague", "erin")))
	for _, emoji := range []bool{true, false} {
		l := newList(d, Options{Emoji: emoji})
		v := strings.Join(frame(l, 80, 40), "\n")
		want := []string{"👀 NEW (seen) (1)", "🌐 NOT REQUESTED (1)", "✅ APPROVED (1)"}
		if !emoji {
			want = []string{"[s] NEW (seen) (1)", "[n] NOT REQUESTED (1)", "[A] APPROVED (1)"}
		}
		last := -1
		for _, s := range want {
			at := strings.Index(v, s)
			if at < 0 || at < last {
				t.Fatalf("emoji %v: %q missing or out of order:\n%s", emoji, s, v)
			}
			last = at
		}
	}
}

func TestGroupedOrderFollowsStates(t *testing.T) {
	d := Data{Own: []classify.Item{
		item(classify.Quiet, pr(1, "q", "me")),
		item(classify.Approved, pr(2, "a", "me")),
		item(classify.ReplyBot, pr(3, "rb", "me")),
		item(classify.ReplyHuman, pr(4, "rh", "me")),
		item(classify.Replied, pr(5, "r", "me")),
		item(classify.ApprovedInline, pr(6, "ai", "me")),
		item(classify.State("future"), pr(7, "f", "me")),
	}}
	l := newList(d, Options{})
	press(l, "2")
	var order []string
	for y := range frame(l, 80, 30) {
		if key, ok := l.RowAt(y); ok {
			order = append(order, key[strings.Index(key, "#")+1:])
		}
	}
	if got := strings.Join(order, " "); got != "4 3 6 2 5 1 7" {
		t.Errorf("row order %q, want the classify.States order with unknown states last", got)
	}
}

func TestStripsC1AndBidiControls(t *testing.T) {
	d := fixture()
	d.Others[0].PR.Title = "evil\u009b31mred\u009d0;title\u0007 title"
	d.Others[0].PR.Author.Login = "mallory\u202eexe.\u2066x\u2069"
	d.Others[0].PR.Repo = "acme/we\u009bb"
	d.Banner = Banner{Err: "boom\u0085\u202d"}
	l := newList(d, Options{Emoji: true, RepoCount: 2})
	v := strings.Join(frame(l, 100, 30), "\n")
	for _, r := range v {
		if (r >= 0x80 && r <= 0x9f) || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			t.Errorf("control rune %U in the frame:\n%s", r, v)
			break
		}
	}
	if !strings.Contains(v, "#3631") || !strings.Contains(v, "mallory") || !strings.Contains(v, "error: boom") {
		t.Errorf("sanitising removed the text:\n%s", v)
	}
}

func TestScrollKeepsCursorVisibleAndTopStable(t *testing.T) {
	l := newList(manyRows(40), Options{})
	const h = 11
	cursorLine := func() int {
		for y, line := range l.Lines(60, h) {
			if strings.HasPrefix(line.Text, "\x1b") && line.Tone != "" {
				return y
			}
		}
		return -1
	}
	if got := cursorLine(); got != 2 {
		t.Fatalf("cursor on line %d at first, want 2", got)
	}
	first := frame(l, 60, h)
	for i := 0; i < 5; i++ {
		press(l, "j")
		l.Lines(60, h)
	}
	if got := frame(l, 60, h); unmarked(got) != unmarked(first) {
		t.Errorf("the window moved while the cursor stayed inside it:\n%s", strings.Join(got, "\n"))
	}
	for i := 0; i < 30; i++ {
		press(l, "j")
		y := cursorLine()
		if y < 1 || y > h-1 {
			t.Fatalf("after %d more j the cursor is on line %d, outside 1..%d", i, y, h-1)
		}
	}
	atBottom := cursorLine()
	if atBottom != h-1 {
		t.Errorf("scrolling down parks the cursor on line %d, want the last line %d", atBottom, h-1)
	}
	before := frame(l, 60, h)
	press(l, "k")
	if got := frame(l, 60, h); unmarked(got) != unmarked(before) {
		t.Errorf("moving up inside the window rescrolled it:\n%s\nwas\n%s", strings.Join(got, "\n"), strings.Join(before, "\n"))
	}
	for i := 0; i < 34; i++ {
		press(l, "k")
		if y := cursorLine(); y < 1 || y > h-1 {
			t.Fatalf("moving up: cursor on line %d, outside 1..%d", y, h-1)
		}
	}
	top := frame(l, 60, h)
	if !strings.Contains(top[1], "NEW (team or no requests) (40)") {
		t.Errorf("back at the first row the header is cut off:\n%s", strings.Join(top, "\n"))
	}
	l.SetData(manyRows(40))
	if got := frame(l, 60, h); strings.Join(got, "\n") != strings.Join(top, "\n") {
		t.Errorf("a refresh moved the window:\n%s", strings.Join(got, "\n"))
	}
	press(l, "G")
	bottom := frame(l, 60, h)
	l.SetData(manyRows(40))
	if got := frame(l, 60, h); strings.Join(got, "\n") != strings.Join(bottom, "\n") {
		t.Errorf("a refresh at the bottom moved the window:\n%s", strings.Join(got, "\n"))
	}
	l.SetData(manyRows(5))
	if got := frame(l, 60, h); len(got) != 7 || !strings.Contains(got[1], "NEW") {
		t.Errorf("a shrunk list left the window past its end:\n%s", strings.Join(got, "\n"))
	}
}

func TestBusyMarkerReplacesTheSessionGlyph(t *testing.T) {
	for _, c := range []struct {
		emoji       bool
		glyph, tail string
	}{{true, "🔧", "❌🟢"}, {false, "w", "X+"}} {
		d := busyOn(fixture(), 3631, "approving")
		l := newList(d, Options{Emoji: c.emoji})
		lines := l.Lines(80, 40)
		var busy, other string
		for _, line := range lines {
			s := ansi.Strip(line.Text)
			switch {
			case strings.Contains(s, "#3631"):
				busy = line.Text
			case strings.Contains(s, "#3640"):
				other = s
			}
		}
		text := ansi.Strip(busy)
		if !strings.HasSuffix(text, " approving "+c.tail) || strings.Contains(text, c.glyph) {
			t.Errorf("emoji %v: busy row %q, want the verb in place of %q", c.emoji, text, c.glyph)
		}
		if !strings.Contains(busy, hexSeq(testPalette.Dim)+"mapproving") {
			t.Errorf("emoji %v: busy verb %q is not dim", c.emoji, busy)
		}
		if strings.Contains(other, "approving") {
			t.Errorf("emoji %v: the marker leaked to another row: %q", c.emoji, other)
		}
	}
	l := newList(busyOn(fixture(), 3655, "closing"), Options{Emoji: true})
	for _, text := range frame(l, 80, 40) {
		if strings.Contains(text, "#3655") && !strings.HasSuffix(text, "closing") {
			t.Errorf("a busy row without check badges: %q, want the bare verb at the end", text)
		}
		if strings.Contains(text, "#3655") && strings.Contains(text, "➕") {
			t.Errorf("session glyph kept beside the verb: %q", text)
		}
	}
}

func TestBusyVerbIsMadeInert(t *testing.T) {
	l := newList(busyOn(fixture(), 3631, "app\x1b[31mro\x07ving"), Options{Emoji: true})
	for _, line := range l.Lines(80, 40) {
		if strings.Contains(ansi.Strip(line.Text), "#3631") && !strings.Contains(ansi.Strip(line.Text), "approving") {
			t.Errorf("verb not sanitised: %q", line.Text)
		}
	}
}
