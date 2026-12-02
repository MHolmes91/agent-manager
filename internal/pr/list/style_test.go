package list

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

var sgrRE = regexp.MustCompile("\x1b\\[([0-9;]*)m")

// backgrounds lists the SGR parameters that set a background, reading the 38 and 48 colour
// arguments as the arguments they are, so a channel value of 48 is not taken for a background.
func backgrounds(s string) []string {
	var out []string
	for _, m := range sgrRE.FindAllStringSubmatch(s, -1) {
		params := strings.Split(m[1], ";")
		for i := 0; i < len(params); i++ {
			n, _ := strconv.Atoi(params[i])
			switch {
			case n == 38 || n == 48:
				if n == 48 {
					out = append(out, m[0])
				}
				if i+1 < len(params) && params[i+1] == "5" {
					i += 2
				} else {
					i += 4
				}
			case (n >= 40 && n <= 47) || n == 49 || (n >= 100 && n <= 107):
				out = append(out, m[0])
			case n == 7:
				out = append(out, m[0])
			}
		}
	}
	return out
}

func TestPaletteOnlyForegroundColours(t *testing.T) {
	d := concealedFixture()
	d.Banner = Banner{Err: "boom", Stale: true, Warnings: []string{"w"}}
	for _, emoji := range []bool{true, false} {
		for _, keys := range [][]string{nil, {"2"}, {"h", "G"}, {"j", "j"}} {
			l := newList(d, Options{Emoji: emoji})
			press(l, keys...)
			for _, w := range []int{20, 29, 80} {
				for _, line := range l.Lines(w, 40) {
					if bg := backgrounds(line.Text); len(bg) > 0 {
						t.Errorf("width %d keys %v: background %q in %q", w, keys, bg, line.Text)
					}
					if line.Text == ansi.Strip(line.Text) && strings.TrimSpace(line.Text) != "" {
						t.Errorf("unstyled line %q", line.Text)
					}
				}
			}
		}
	}
	if got := backgrounds("\x1b[38;2;1;48;49m\x1b[1;38;5;48m"); len(got) != 0 {
		t.Errorf("a colour channel read as a background: %v", got)
	}
	if got := backgrounds("\x1b[1;48;2;1;2;3m"); len(got) != 1 {
		t.Errorf("a real background was missed: %v", got)
	}
	if got := backgrounds("\x1b[49m"); len(got) != 1 {
		t.Errorf("the default background was missed: %v", got)
	}
}

func hexSeq(hex string) string {
	r, _ := strconv.ParseUint(hex[1:3], 16, 8)
	g, _ := strconv.ParseUint(hex[3:5], 16, 8)
	b, _ := strconv.ParseUint(hex[5:7], 16, 8)
	return "38;2;" + strconv.Itoa(int(r)) + ";" + strconv.Itoa(int(g)) + ";" + strconv.Itoa(int(b))
}

func TestSelectedRowCarriesToneAndBrightBold(t *testing.T) {
	l := newList(fixture(), Options{Emoji: true})
	lines := l.Lines(80, 20)
	var selected []Line
	for _, line := range lines {
		if line.Tone != "" {
			selected = append(selected, line)
		}
	}
	if len(selected) != 1 || selected[0].Tone != testPalette.Selected {
		t.Fatalf("selected lines %+v, want one with tone %s", selected, testPalette.Selected)
	}
	text := selected[0].Text
	if !strings.Contains(text, "\x1b[1;"+hexSeq(testPalette.Bright)+"m") {
		t.Errorf("selected row %q is not bold in the bright foreground", text)
	}
	if !strings.Contains(text, hexSeq(testPalette.Dim)) || !strings.Contains(text, hexSeq(testPalette.Accent)) {
		t.Errorf("selected row %q lacks its dim meta or accent marker", text)
	}
	if strings.Contains(text, hexSeq(testPalette.Text)) || strings.Contains(text, hexSeq(testPalette.Subtle)) {
		t.Errorf("selected row %q uses the unselected colours", text)
	}
	for _, line := range lines {
		if line.Tone == "" && strings.Contains(line.Text, hexSeq(testPalette.Bright)) {
			t.Errorf("an unselected line %q is bright", line.Text)
		}
	}
	var other Line
	for y, line := range lines {
		if _, ok := l.RowAt(y); ok && line.Tone == "" {
			other = line
			break
		}
	}
	if !strings.Contains(other.Text, hexSeq(testPalette.Text)) || !strings.Contains(other.Text, hexSeq(testPalette.Subtle)) {
		t.Errorf("unselected row %q lacks its text and subtle meta", other.Text)
	}
}

func TestRolesUsePaletteColours(t *testing.T) {
	d := fixture()
	d.Banner = Banner{Err: "boom", Stale: true, Warnings: []string{"w"}}
	l := newList(d, Options{})
	lines := l.Lines(80, 20)
	has := func(i int, hex string) bool { return strings.Contains(lines[i].Text, hexSeq(hex)) }
	if !has(0, testPalette.Accent) || !strings.Contains(lines[0].Text, "\x1b[1;"+hexSeq(testPalette.Accent)) || !has(0, testPalette.Subtle) {
		t.Errorf("tab line %q: want the active tab in bold accent and the other in subtle", lines[0].Text)
	}
	if !has(1, testPalette.Errored) || !has(2, testPalette.Waiting) || !has(3, testPalette.Waiting) {
		t.Errorf("banners %q %q %q: want errored, waiting, waiting", lines[1].Text, lines[2].Text, lines[3].Text)
	}
	if !has(4, testPalette.Accent2) || !strings.Contains(lines[4].Text, "\x1b[1;"+hexSeq(testPalette.Accent2)) {
		t.Errorf("group header %q: want bold accent2", lines[4].Text)
	}
	press(l, "2")
	l.Lines(80, 20)
	l.SetPalette(Palette{Selected: "#010203", Bright: "#aabbcc"})
	for _, line := range l.Lines(80, 20) {
		if line.Tone != "" && line.Tone != "#010203" {
			t.Errorf("tone %q after SetPalette, want #010203", line.Tone)
		}
	}
}

func TestSessionGlyphColours(t *testing.T) {
	want := map[SessionState]string{
		SessionWorking: testPalette.Working, SessionLive: testPalette.Working, SessionWaiting: testPalette.Waiting,
		SessionIdle: testPalette.Idle, SessionDead: testPalette.Errored, SessionArchived: testPalette.Subtle,
	}
	s := newStyles(testPalette)
	for st, hex := range want {
		if got := s.session(st).Render("x"); !strings.Contains(got, hexSeq(hex)) {
			t.Errorf("session %v rendered %q, want %s", st, got, hex)
		}
	}
}
