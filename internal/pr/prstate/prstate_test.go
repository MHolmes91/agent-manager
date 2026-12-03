package prstate

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
)

const key = "acme/web#12"

var at = time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)

func open(t *testing.T) (*Store, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "pr")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestOpenCreatesDirWith0700AndFilesWith0600(t *testing.T) {
	s, dir := open(t)
	if err := s.SetLink(key, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHandled(key, classify.Mark{At: at}, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHidden(key, true); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("no Unix permission bits")
	}
	if got := perm(t, dir); got != 0o700 {
		t.Fatalf("dir mode = %o", got)
	}
	for _, name := range []string{"links.json", "handled.json", "hidden.json"} {
		if got := perm(t, filepath.Join(dir, name)); got != 0o600 {
			t.Fatalf("%s mode = %o", name, got)
		}
	}
}

func TestOpenRefusesAnEmptyDir(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatal("Open(\"\") succeeded")
	}
}

func TestLinksRoundTripAndTombstone(t *testing.T) {
	s, dir := open(t)
	if got := s.Links(); len(got) != 0 {
		t.Fatalf("fresh links = %v", got)
	}
	if err := s.SetLink(key, "s1"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetLink("acme/web#13", ""); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := again.Links()
	if v, ok := got[key]; !ok || v != "s1" {
		t.Fatalf("links = %v", got)
	}
	if v, ok := got["acme/web#13"]; !ok || v != "" {
		t.Fatalf("tombstone lost: %v", got)
	}
	got[key] = "mutated"
	if again.Links()[key] != "s1" {
		t.Fatal("Links returned the live map")
	}
}

func TestDropSessionsKeepsTombstones(t *testing.T) {
	s, dir := open(t)
	for k, v := range map[string]string{"acme/web#1": "s1", "acme/web#2": "s2", "acme/web#3": "s1", "acme/web#4": ""} {
		if err := s.SetLink(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DropSessions("s1", "missing"); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := again.Links()
	if len(got) != 2 || got["acme/web#2"] != "s2" {
		t.Fatalf("links = %v", got)
	}
	if v, ok := got["acme/web#4"]; !ok || v != "" {
		t.Fatalf("tombstone dropped: %v", got)
	}
}

func TestHandledRoundTrip(t *testing.T) {
	s, dir := open(t)
	m := classify.Mark{At: at, Head: "abc123"}
	if err := s.SetHandled(key, m, true); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := again.Handled()[key]; !got.At.Equal(at) || got.Head != "abc123" {
		t.Fatalf("handled = %+v", got)
	}
	if err := again.SetHandled(key, classify.Mark{}, false); err != nil {
		t.Fatal(err)
	}
	if got := again.Handled(); len(got) != 0 {
		t.Fatalf("after clear = %v", got)
	}
	third, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := third.Handled(); len(got) != 0 {
		t.Fatalf("clear not persisted: %v", got)
	}
}

func TestHandledReadsAPlainTimeAsAMarkWithoutAHead(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pr")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "handled.json"), []byte(`{"acme/web#12":"2026-01-02T10:00:00Z"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Handled()[key]; !got.At.Equal(at) || got.Head != "" {
		t.Fatalf("handled = %+v", got)
	}
}

func TestHiddenRoundTrip(t *testing.T) {
	s, dir := open(t)
	if err := s.SetHidden(key, true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHidden("acme/web#13", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetHidden("acme/web#13", false); err != nil {
		t.Fatal(err)
	}
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := again.Hidden()
	if len(got) != 1 || !got[key] {
		t.Fatalf("hidden = %v", got)
	}
	got["x"] = true
	if len(again.Hidden()) != 1 {
		t.Fatal("Hidden returned the live map")
	}
}

func TestCorruptFileIsMovedAsideAndReported(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pr")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("links.json", "{not json")
	write("links.json.bad", "older")
	write("hidden.json", `["acme/web#12"]`)
	s, err := Open(dir)
	if err == nil || !strings.Contains(err.Error(), "links.json") {
		t.Fatalf("err = %v", err)
	}
	if s == nil {
		t.Fatal("no store returned with the error")
	}
	if len(s.Links()) != 0 {
		t.Fatalf("links = %v", s.Links())
	}
	if !s.Hidden()[key] {
		t.Fatal("a corrupt links file lost the hidden file")
	}
	bad, rerr := os.ReadFile(filepath.Join(dir, "links.json.bad"))
	if rerr != nil || string(bad) != "{not json" {
		t.Fatalf(".bad = %q, %v", bad, rerr)
	}
	if _, serr := os.Stat(filepath.Join(dir, "links.json")); !os.IsNotExist(serr) {
		t.Fatalf("corrupt file still in place: %v", serr)
	}
	if err := s.SetLink(key, "s1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatalf("reopen after recovery: %v", err)
	}
}

func TestWritesAreAtomicNoTempLeftBehind(t *testing.T) {
	s, dir := open(t)
	for i := range 5 {
		k := fmt.Sprintf("acme/web#%d", i)
		if err := s.SetLink(k, "s1"); err != nil {
			t.Fatal(err)
		}
		if err := s.SetHandled(k, classify.Mark{At: at}, true); err != nil {
			t.Fatal(err)
		}
		if err := s.SetHidden(k, true); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	want := "handled.json hidden.json links.json"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("dir = %q, want %q", got, want)
	}
}

func TestConcurrentSetLinkIsSafeUnderRace(t *testing.T) {
	s, dir := open(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k := fmt.Sprintf("acme/web#%d", i)
			if err := s.SetLink(k, "s1"); err != nil {
				t.Error(err)
			}
			_ = s.Links()
			if err := s.SetHandled(k, classify.Mark{At: at}, true); err != nil {
				t.Error(err)
			}
			_ = s.Handled()
		}()
	}
	wg.Wait()
	again, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Links()) != 20 || len(again.Handled()) != 20 {
		t.Fatalf("links=%d handled=%d", len(again.Links()), len(again.Handled()))
	}
}

func TestAnUnreadableFileOpensNoStoreAndKeepsTheFile(t *testing.T) {
	for _, name := range []string{"links.json", "handled.json", "hidden.json"} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "pr")
			if err := os.MkdirAll(filepath.Join(dir, name), 0o700); err != nil {
				t.Fatal(err)
			}
			s, err := Open(dir)
			if s != nil || err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("Open over an unreadable %s = %v, %v; want no store and an error naming it", name, s, err)
			}
			if info, serr := os.Stat(filepath.Join(dir, name)); serr != nil || !info.IsDir() {
				t.Fatalf("the unreadable %s was moved or replaced: %v", name, serr)
			}
		})
	}
}

func TestAPermissionDeniedFileOpensNoStore(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("mode 000 does not deny a read here")
	}
	dir := filepath.Join(t.TempDir(), "pr")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "links.json")
	if err := os.WriteFile(path, []byte(`{"acme/web#12":"s1"}`), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
	if s, err := Open(dir); s != nil || err == nil {
		t.Fatalf("Open over an unreadable links.json = %v, %v", s, err)
	}
}

func TestAMixedTypeFileLeavesNoPartialEntries(t *testing.T) {
	for _, c := range []struct{ name, body string }{
		{"links.json", `{"acme/web#1":"s1","acme/web#2":5}`},
		{"hidden.json", `["acme/web#1",5]`},
		{"handled.json", `{"acme/web#1":"2026-01-02T10:00:00Z","acme/web#2":5}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "pr")
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, c.name), []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := Open(dir)
			if s == nil || err == nil {
				t.Fatalf("Open = %v, %v; want a store and the parse error", s, err)
			}
			if len(s.Links()) != 0 || len(s.Hidden()) != 0 || len(s.Handled()) != 0 {
				t.Fatalf("a rejected %s left entries: links %v, hidden %v, handled %v", c.name, s.Links(), s.Hidden(), s.Handled())
			}
		})
	}
}
