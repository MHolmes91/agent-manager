package cli

import (
	"strings"
	"testing"
	"unicode/utf8"

	prexec "github.com/YoanWai/agent-manager/internal/pr/exec"
)

func TestTheEllipsisCountsInsideTheBound(t *testing.T) {
	exact := strings.Repeat("é", 300)
	if got := prRepoBound(exact, 300); got != exact {
		t.Fatalf("a 300-rune input was cut to %d runes", utf8.RuneCountInString(got))
	}
	for _, in := range []string{strings.Repeat("é", 301), strings.Repeat("é", 5000), strings.Repeat("a", 301)} {
		got := prRepoBound(in, 300)
		if utf8.RuneCountInString(got) != 300 || !strings.HasSuffix(got, "...") || !utf8.ValidString(got) {
			t.Errorf("bound of %d runes = %d runes %.20q", utf8.RuneCountInString(in), utf8.RuneCountInString(got), got)
		}
	}
}

func TestAGhFailureCauseNeverExceedsItsBoundInRunes(t *testing.T) {
	isolateRepos(t)
	long := strings.Repeat("é", 301)
	_, err := runAdd(t, &prexec.Fake{Script: []prexec.Result{{Err: prexec.Failure(long + "\nnext line")}}}, "acme/web")
	if err == nil {
		t.Fatal("a failing gh was accepted")
	}
	const prefix, suffix = "cannot check acme/web with gh: ", " (--no-check skips the check)"
	text := err.Error()
	if !strings.HasPrefix(text, prefix) || !strings.HasSuffix(text, suffix) {
		t.Fatalf("err = %.120q", text)
	}
	cause := strings.TrimSuffix(strings.TrimPrefix(text, prefix), suffix)
	if n := utf8.RuneCountInString(cause); n != 300 || strings.Contains(cause, "next line") {
		t.Fatalf("the cause is %d runes: %.40q", n, cause)
	}
}
