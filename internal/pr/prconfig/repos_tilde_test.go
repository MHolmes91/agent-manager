package prconfig

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestARootRelativeHomeNeverPromotesATildePathToAUNCPath(t *testing.T) {
	sep := string(filepath.Separator)
	for _, home := range []string{sep, sep + "home" + sep + "me", "C:" + sep + "Users" + sep + "me"} {
		raw, joined := expandTilde(home, "~"+sep+sep+"server"+sep+"share")
		if raw != home+sep+sep+"server"+sep+"share" {
			t.Errorf("home %q: the validated text is %q", home, raw)
		}
		if strings.HasPrefix(joined, sep+sep) {
			t.Errorf("home %q: the path used from here on is %q, a UNC path", home, joined)
		}
		if want := filepath.Join(home, sep+"server"+sep+"share"); joined != want {
			t.Errorf("home %q: joined %q, want %q", home, joined, want)
		}
	}
}

func TestTheTildeAloneIsTheHome(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "home", "me")
	if raw, joined := expandTilde(home, "~"); raw != home || joined != home {
		t.Fatalf("raw %q, joined %q", raw, joined)
	}
}
