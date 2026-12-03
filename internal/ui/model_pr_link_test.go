package ui

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/domain"
	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/list"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/ui/presentation"
	tea "github.com/charmbracelet/bubbletea"
)

type prFakeStore struct {
	mu         sync.Mutex
	links      map[string]string
	handled    map[string]classify.Mark
	hidden     map[string]bool
	sets       [][2]string
	drops      [][]string
	handledSet []string
	hiddenSet  []string
	err        error
	calls      int
}

func (f *prFakeStore) Links() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	out := map[string]string{}
	for k, v := range f.links {
		out[k] = v
	}
	return out
}

func (f *prFakeStore) SetLink(key, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return f.err
	}
	if f.links == nil {
		f.links = map[string]string{}
	}
	f.links[key] = id
	f.sets = append(f.sets, [2]string{key, id})
	return nil
}

func (f *prFakeStore) DropSessions(ids ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.drops = append(f.drops, slices.Clone(ids))
	for k, v := range f.links {
		if v != "" && slices.Contains(ids, v) {
			delete(f.links, k)
		}
	}
	return nil
}

func (f *prFakeStore) Handled() map[string]classify.Mark {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.handled
}

func (f *prFakeStore) SetHandled(key string, mk classify.Mark, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return f.err
	}
	next := maps.Clone(f.handled)
	if next == nil {
		next = map[string]classify.Mark{}
	}
	if on {
		next[key] = mk
	} else {
		delete(next, key)
	}
	f.handled = next
	f.handledSet = append(f.handledSet, key)
	return nil
}

func (f *prFakeStore) Hidden() map[string]bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return maps.Clone(f.hidden)
}

func (f *prFakeStore) SetHidden(key string, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return f.err
	}
	if f.hidden == nil {
		f.hidden = map[string]bool{}
	}
	if on {
		f.hidden[key] = true
	} else {
		delete(f.hidden, key)
	}
	f.hiddenSet = append(f.hiddenSet, key)
	return nil
}

func (f *prFakeStore) handledSets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.handledSet)
}

func (f *prFakeStore) hiddenSets() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.hiddenSet)
}

func (f *prFakeStore) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *prFakeStore) resetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = 0
}

func (f *prFakeStore) writes() ([][2]string, [][]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.sets), slices.Clone(f.drops)
}

func prFetchWith(t *testing.T, m *Model) tea.Cmd {
	t.Helper()
	old := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { return nil }
	t.Cleanup(func() { prReadHeads = old })
	data := prTestData()
	_, cmd := m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	return cmd
}

func prAddSession(m *Model, s store.Session) {
	m.workspace.sessions = append(m.workspace.sessions, s)
}

func TestPRSessionsMapUsesResolveAndPersistsAdoptions(t *testing.T) {
	m := prModel(t)
	m.prefs.glyphMode = presentation.GlyphModeBasic
	fake := &prFakeStore{}
	m.workspace.pr.store = fake
	prAddSession(m, store.Session{ID: "sess-101", Name: "pr-web-101", Status: status.Working})
	cmd := prFetchWith(t, m)
	if sets, _ := fake.writes(); len(sets) != 0 {
		t.Fatalf("Update wrote %v; the write belongs to a cmd", sets)
	}
	if got := m.workspace.pr.resolved["acme/web#101"]; got.SessionID != "sess-101" || got.Source != link.SourceName {
		t.Fatalf("resolution %+v", got)
	}
	if line := prRowLine(t, m, "#101"); !strings.Contains(line, "someone w") {
		t.Fatalf("the adopted session does not show: %q", line)
	}
	var results []prLinksMsg
	for _, msg := range prRunAll(cmd) {
		if r, ok := msg.(prLinksMsg); ok {
			results = append(results, r)
		}
	}
	if sets, _ := fake.writes(); !reflect.DeepEqual(sets, [][2]string{{"acme/web#101", "sess-101"}}) {
		t.Fatalf("persisted %v", sets)
	}
	if len(results) != 1 {
		t.Fatalf("%d link results, want 1", len(results))
	}
	m.handleMsg(results[0])
	if m.workspace.pr.links["acme/web#101"] != "sess-101" || m.workspace.pr.resolved["acme/web#101"].Source != link.SourceExplicit {
		t.Fatalf("the snapshot did not take the link: %v", m.workspace.pr.links)
	}
	if _, cmd := m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen}); cmd != nil {
		t.Fatal("a link already stored was written again")
	}
}

func TestPRAdoptionInFlightIsNotSentTwice(t *testing.T) {
	m := prModel(t)
	m.workspace.pr.store = &prFakeStore{}
	prAddSession(m, store.Session{ID: "sess-101", Name: "pr-web-101", Status: status.Idle})
	prFetchWith(t, m)
	if _, cmd := m.handleMsg(prHeadsMsg{gen: m.workspace.pr.gen}); cmd != nil {
		t.Fatal("the heads answer sent the adoption again while it was in flight")
	}
}

func TestPRDeletedSessionLinkIsDroppedThroughACmd(t *testing.T) {
	m := prModel(t)
	fake := &prFakeStore{links: map[string]string{"acme/web#101": "gone", "acme/web#999": ""}}
	m.workspace.pr.store, m.workspace.pr.links = fake, fake.Links()
	cmd := prFetchWith(t, m)
	if _, drops := fake.writes(); len(drops) != 0 {
		t.Fatal("Update dropped a link")
	}
	var res prLinksMsg
	for _, msg := range prRunAll(cmd) {
		if r, ok := msg.(prLinksMsg); ok {
			res = r
		}
	}
	if _, drops := fake.writes(); !reflect.DeepEqual(drops, [][]string{{"gone"}}) {
		t.Fatalf("dropped %v", drops)
	}
	m.handleMsg(res)
	if _, ok := m.workspace.pr.links["acme/web#101"]; ok || m.workspace.pr.links["acme/web#999"] != "" {
		t.Fatalf("snapshot %v", m.workspace.pr.links)
	}
}

func TestPRNoDropWhileTheSessionListIsEmpty(t *testing.T) {
	m := prModel(t)
	fake := &prFakeStore{links: map[string]string{"acme/web#101": "sess"}}
	m.workspace.pr.store, m.workspace.pr.links = fake, fake.Links()
	m.workspace.sessions = nil
	if cmd := prFetchWith(t, m); len(prRunAll(cmd)) != 1 {
		t.Fatal("only the heads scan should answer")
	}
	if _, drops := fake.writes(); len(drops) != 0 {
		t.Fatalf("an empty session list dropped %v", drops)
	}
}

func TestPRLinkWriteFailureWarnsAndDoesNotLoop(t *testing.T) {
	m := prModel(t)
	m.workspace.pr.store = &prFakeStore{err: errors.New("disk full")}
	prAddSession(m, store.Session{ID: "sess-101", Name: "pr-web-101", Status: status.Idle})
	var res prLinksMsg
	for _, msg := range prRunAll(prFetchWith(t, m)) {
		if r, ok := msg.(prLinksMsg); ok {
			res = r
		}
	}
	if _, cmd := m.handleMsg(res); cmd != nil {
		t.Fatal("a failed write started another")
	}
	if !m.errBar.warned() || !strings.Contains(m.errBar.text, "disk full") {
		t.Fatalf("notice %q", m.errBar.text)
	}
	if m.workspace.pr.resolved["acme/web#101"].SessionID != "sess-101" {
		t.Fatal("the name match vanished with the failed write")
	}
}

func TestArchivedSessionsAreScannedForState(t *testing.T) {
	m := prModel(t)
	m.prefs.glyphMode = presentation.GlyphModeBasic
	prAddSession(m, store.Session{ID: "old", Name: "pr-web-102", Status: status.Idle, Archived: true})
	prFetchWith(t, m)
	if got := m.workspace.pr.resolved["acme/web#102"]; got.State != list.SessionArchived || got.SessionID != "old" {
		t.Fatalf("resolution %+v", got)
	}
	if line := prRowLine(t, m, "#102"); !strings.Contains(line, "someone a") {
		t.Fatalf("no archived glyph: %q", line)
	}
	if _, ok := m.prSessionFor(prTestPR(102, "")); ok {
		t.Fatal("an archived session was offered to open")
	}
}

func TestPRSessionPollRefreshesTheRowsWithoutAPRMessage(t *testing.T) {
	m := prModel(t)
	m.prefs.glyphMode = presentation.GlyphModeBasic
	prFetchWith(t, m)
	prAddSession(m, store.Session{ID: "sess-103", Name: "pr-web-103", Status: status.Waiting})
	m.prRailFrame(40, 10)
	if line := prRowLine(t, m, "#103"); !strings.Contains(line, "someone h") {
		t.Fatalf("a polled session did not show: %q", line)
	}
	if got := m.workspace.pr.resolved["acme/web#103"]; got.SessionID != "sess-103" || got.State != list.SessionWaiting {
		t.Fatalf("resolution %+v", got)
	}
}

func TestPRConfigCmdOpensTheStoreOffUpdate(t *testing.T) {
	dir := t.TempDir()
	m := prModel(t)
	m.services.configDir = dir
	fake := &prFakeStore{links: map[string]string{"acme/web#1": "x"}}
	var opened []string
	old := prOpenStore
	prOpenStore = func(d string) (prLinkStore, error) { opened = append(opened, d); return fake, nil }
	t.Cleanup(func() { prOpenStore = old })
	cmd := m.prConfigCmd(false)
	if len(opened) != 0 {
		t.Fatal("building the cmd opened the store")
	}
	msg := cmd().(prConfigMsg)
	if !reflect.DeepEqual(opened, []string{filepath.Join(dir, "pr")}) {
		t.Fatalf("opened %v", opened)
	}
	if msg.store != prLinkStore(fake) || msg.links["acme/web#1"] != "x" {
		t.Fatalf("message %+v", msg)
	}
	m.workspace.pr.store = fake
	if _ = m.prConfigCmd(true)(); len(opened) != 1 {
		t.Fatal("a reload opened the store again")
	}
}

func TestPRConfigCmdLeavesTheStateAloneWithoutAConfigDir(t *testing.T) {
	m := prModel(t)
	m.services.configDir = ""
	old := prOpenStore
	prOpenStore = func(string) (prLinkStore, error) { t.Fatal("opened a store under no directory"); return nil, nil }
	t.Cleanup(func() { prOpenStore = old })
	if msg := m.prConfigCmd(false)().(prConfigMsg); msg.store != nil || msg.storeErr != nil {
		t.Fatalf("message %+v", msg)
	}
}

func TestPRCorruptStateWarnsOnceAndStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pr"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pr", "links.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := prModel(t)
	m.services.configDir = dir
	msg := m.prConfigCmd(false)().(prConfigMsg)
	if msg.store == nil || msg.storeErr == nil || len(msg.links) != 0 {
		t.Fatalf("message %+v", msg)
	}
	msg.gen, msg.seq = m.workspace.pr.gen, m.workspace.pr.cfgSeq
	m.handleMsg(msg)
	data := prTestData()
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	if text := prFrameText(m); !strings.Contains(text, "links.json") {
		t.Fatalf("no warning in the view:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(dir, "pr", "links.json.bad")); err != nil {
		t.Fatalf("the corrupt file was not set aside: %v", err)
	}
	again := m.prConfigCmd(true)().(prConfigMsg)
	if again.storeErr != nil || again.store != msg.store {
		t.Fatalf("a second load: store same %t, err %v", again.store == msg.store, again.storeErr)
	}
}

func TestPRCorruptStateWarningSurvivesLeavingBeforeTheFirstAnswer(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "pr"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pr", "links.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := prModel(t)
	m.services.configDir = dir
	first := m.prConfigCmd(false)().(prConfigMsg)
	first.gen, first.seq = m.workspace.pr.gen, m.workspace.pr.cfgSeq
	m.handleKey(key("esc"))
	m.handleMsg(first)
	_, cmd := m.handleKey(prToggleKey(m))
	again := prMsgOf[prConfigMsg](t, cmd)
	if again.store != first.store {
		t.Fatal("entering again opened a second store over the one the dropped answer opened")
	}
	m.handleMsg(again)
	data := prTestData()
	m.handleMsg(prFetchMsg{gen: m.workspace.pr.gen, poller: m.workspace.pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	if text := prFrameText(m); !strings.Contains(text, "links.json") {
		t.Fatalf("the corrupt-state warning was lost with the dropped answer:\n%s", text)
	}
}

func TestPRPollerReadsHandledMarksFromTheStore(t *testing.T) {
	m := prModel(t)
	mark := classify.Mark{Head: "abc"}
	fake := &prFakeStore{handled: map[string]classify.Mark{"acme/web#101": mark}}
	var handled func(domain.PR) classify.Mark
	old := prNewPoller
	prNewPoller = func(cfg prconfig.Config, h func(domain.PR) classify.Mark) *refresh.Poller {
		handled = h
		return old(cfg, h)
	}
	t.Cleanup(func() { prNewPoller = old })
	m.handleMsg(prConfigMsg{gen: m.workspace.pr.gen, seq: m.workspace.pr.cfgSeq, cfg: prconfig.Config{Login: "me-login", Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}}}, store: fake})
	if handled == nil {
		t.Fatal("the poller was built without the handled marks")
	}
	if got := handled(prTestPR(101, "")); got != mark {
		t.Fatalf("mark %+v", got)
	}
	if got := handled(prTestPR(102, "")); got != (classify.Mark{}) {
		t.Fatalf("mark %+v for an unmarked PR", got)
	}
}

func prFixtureRunner(t *testing.T) *exec.Fake {
	t.Helper()
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join("..", "pr", "github", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first, second := read("acme-web-open-1.json"), read("acme-web-open-2.json")
	arg := func(args []string, key string) string {
		for i, a := range args {
			if (a == "-f" || a == "-F") && i+1 < len(args) && strings.HasPrefix(args[i+1], key+"=") {
				return strings.TrimPrefix(args[i+1], key+"=")
			}
		}
		return ""
	}
	return &exec.Fake{Handler: func(_ string, args []string) ([]byte, error) {
		switch {
		case arg(args, "q") == "":
			return []byte(`{"data":{"node":{"commits":{"pageInfo":{"hasNextPage":false,"endCursor":null},"nodes":[]}}}}`), nil
		case arg(args, "after") != "":
			return second, nil
		}
		return first, nil
	}}
}

// The default builder, not a wrapper of it, is what must hand the store's
// marks to the poller: dropping the option leaves every test of the seam green.
func TestPRDefaultPollerClassifiesStoreMarksAsHandled(t *testing.T) {
	old := prNewRunner
	run := prFixtureRunner(t)
	prNewRunner = func() exec.Runner { return run }
	t.Cleanup(func() { prNewRunner = old })
	cfg := prconfig.Config{Login: "me-login", RefreshMinutes: 1, Repos: []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}}}
	poll := func(handled func(domain.PR) classify.Mark) refresh.Result {
		res, err := prNewPoller(cfg, handled).Refresh(context.Background(), time.Now(), true)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	base := poll(nil)
	if len(base.Others) < 2 {
		t.Fatalf("fixture gave %d others", len(base.Others))
	}
	marked, other := base.Others[0].PR, base.Others[1].PR
	if base.Others[0].State == classify.Handled || base.Others[1].State == classify.Handled {
		t.Fatal("test setup: a PR is handled without a mark")
	}
	fake := &prFakeStore{handled: map[string]classify.Mark{list.RowKey(marked): {At: time.Now().AddDate(10, 0, 0)}}}
	got := poll(prHandledFrom(fake))
	state := map[string]classify.State{}
	for _, it := range got.Others {
		state[list.RowKey(it.PR)] = it.State
	}
	if state[list.RowKey(marked)] != classify.Handled {
		t.Fatalf("the marked PR is %q, want handled", state[list.RowKey(marked)])
	}
	if state[list.RowKey(other)] == classify.Handled {
		t.Fatal("a PR without a mark came back handled")
	}
}
