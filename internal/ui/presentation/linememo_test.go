package presentation

import "testing"

// A line every frame asks for stays; one no frame asks for is gone within
// two generations, so a pane that streams for a day does not grow the memo.
func TestLineMemoKeepsWhatIsReadAndDropsTheRest(t *testing.T) {
	var memo LineMemo[int]
	memo.Put(-1, "read every turn")
	memo.Put(-2, "never read again")
	for i := range 4 * lineMemoGeneration {
		memo.Put(i, "passing")
		if i%(lineMemoGeneration/2) == 0 {
			if line, kept := memo.Get(-1); !kept || line != "read every turn" {
				t.Fatalf("after %d puts the line read every turn is gone", i)
			}
		}
	}
	if _, kept := memo.Get(-2); kept {
		t.Fatal("a line nothing read survived four generations")
	}
	if held := len(memo.young) + len(memo.old); held > 2*lineMemoGeneration {
		t.Fatalf("memo holds %d lines, two generations are %d", held, 2*lineMemoGeneration)
	}
}

func TestLineMemoAnswersWithWhatWasPut(t *testing.T) {
	var memo LineMemo[string]
	if _, kept := memo.Get("absent"); kept {
		t.Fatal("an empty memo answered")
	}
	memo.Put("row", "first")
	memo.Put("row", "second")
	if line, kept := memo.Get("row"); !kept || line != "second" {
		t.Fatalf("Get = %q, %t; want the line put last", line, kept)
	}
}
