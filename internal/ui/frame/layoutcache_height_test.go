package frame

import (
	"fmt"
	"testing"

	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	"github.com/charmbracelet/lipgloss"
)

func TestLayoutCacheListHeightUsesActualSelectedTiers(t *testing.T) {
	for _, glyph := range []presentation.GlyphMode{presentation.GlyphModeAdvanced, presentation.GlyphModeBasic} {
		for _, width := range []int{10, 15, 28, 40, 60, 80, 130, 200, 256} {
			t.Run(fmt.Sprintf("%s/%d", glyph, width), func(t *testing.T) {
				var cache LayoutCache
				list := []Section{{Title: "Session", Pairs: [][2]string{{"enter", "focus"}, {"r", "rename"}}}, {Title: "View", Quiet: true, Pairs: [][2]string{{"q", "quit"}, {"?", "help"}}}}
				refs := [][]Section{list, {{Title: "Session", Pairs: [][2]string{{"alt+backspace", "a longer action"}, {"ctrl+shift+r", "another long action"}}}, list[1]}}
				for _, change := range []func(){func() {}, func() { list[0].Pairs[0] = [2]string{"ctrl+alt+backspace", "a different action"} }, func() { list[0].Hint = "a hint" }, func() { list[1].Alerts = [][2]string{{"M", "unread messages"}} }, func() { list[0].Title = "A much longer title" }} {
					change()
					f := Footer{Mode: glyph, List: list, Measurement: cache.Measure(refs, width, 8, glyph), Width: width}
					want := lipgloss.Height(f.ListLegend().Text)
					height := cache.ListHeight(f)
					f.ListHeight = func() int { return cache.ListHeight(f) }
					if height != want {
						t.Fatalf("height=%d want%d", height, want)
					}
					tier := Section{Title: "Focused", Pairs: [][2]string{{"ctrl+q", "back"}}}
					bar := f.Transient(tier)
					if got := lipgloss.Height(bar.Text); got < want {
						t.Fatalf("transient height=%d base=%d", got, want)
					}
					if len(bar.Hits) == 0 {
						t.Fatal("transient lost back key hit")
					}
				}
			})
		}
	}
}

func TestLayoutCacheListHeightReservesTallestReference(t *testing.T) {
	var cache LayoutCache
	list := []Section{
		{Title: "Session", Pairs: [][2]string{{"r", "rename"}}},
		{Title: "View", Pairs: [][2]string{{"q", "quit"}}},
	}
	taller := append([]Section{{Title: "Messages", Pairs: [][2]string{{"M", "read"}}}}, list...)
	f := Footer{Mode: presentation.GlyphModeAdvanced, Width: 200, List: list}
	for _, tc := range []struct {
		refs [][]Section
		want int
	}{
		{[][]Section{list}, 2},
		{[][]Section{list, taller}, 3},
		{[][]Section{list}, 2},
	} {
		f.Measurement = cache.Measure(tc.refs, f.Width, MaxRows, f.Mode)
		if got := lipgloss.Height(f.ListLegend().Text); got != tc.want {
			t.Fatalf("painted height with %d references = %d, want %d", len(tc.refs), got, tc.want)
		}
		if got := cache.ListHeight(f); got != tc.want {
			t.Fatalf("cached height with %d references = %d, want %d", len(tc.refs), got, tc.want)
		}
	}
}
