package ui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/classify"
	"github.com/YoanWai/agent-manager/internal/pr/link"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
	"github.com/YoanWai/agent-manager/internal/store"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uilaunch "github.com/YoanWai/agent-manager/internal/ui/spawn/launch"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

var prCtrlR = tea.KeyMsg{Type: tea.KeyCtrlR}

const (
	prCloneRefusal = `no local clone: set repos."acme/web".path`
	prCapRefusal   = "prompt over 2000 characters: shorten the PR prompt in the prr config"
)

// prFormModel is the real model in the PR view with #101 and #102 listed,
// neither linked, and acme/web cloned at a directory that exists.
func prFormModel(t *testing.T, mod func(*prconfig.Config)) *Model {
	t.Helper()
	m := buildModel(t)
	m.handleKey(prToggleKey(m))
	if !m.prActive() {
		t.Fatal("the PR toggle key did not enter the PR view")
	}
	cfg := prconfig.Config{
		Login:   "me-login",
		Repos:   []prconfig.Repo{{Name: "acme/web", Path: t.TempDir()}},
		Prompts: map[string]string{"others_response": prSpaceTemplate},
	}
	if mod != nil {
		mod(&cfg)
	}
	pr := &m.workspace.pr
	pr.cfg, pr.store = cfg, &prFakeStore{}
	data := prTestData()
	m.handleMsg(prFetchMsg{gen: pr.gen, poller: pr.poller, res: refresh.Result{Others: data.Others, Own: data.Own}})
	preparedView(m)
	return m
}

// prSpaceReady presses space and runs the clone check it returns.
func prSpaceReady(t *testing.T, m *Model) tea.Cmd {
	t.Helper()
	_, cmd := m.handleKey(prSpaceKey)
	if cmd == nil {
		t.Fatalf("space returned no clone check; status %q, notice %q", prStatus(m), m.errBar.text)
	}
	_, next := m.handleMsg(cmd())
	return next
}

func prOpenFormFor(t *testing.T, m *Model) {
	t.Helper()
	prSpaceReady(t, m)
	if m.form() == nil {
		t.Fatalf("no form is open; status %q, notice %q", prStatus(m), m.errBar.text)
	}
}

func prGitRepo(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "web")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// prSpawnTicks answers every tick of the spawn watch at once and records the
// delay it was asked for.
func prSpawnTicks(t *testing.T) *[]time.Duration {
	t.Helper()
	var delays []time.Duration
	old := prTick
	prTick = func(d time.Duration, fn func(time.Time) tea.Msg) tea.Cmd {
		delays = append(delays, d)
		return func() tea.Msg { return fn(time.Time{}) }
	}
	t.Cleanup(func() { prTick = old })
	return &delays
}

func prAddStarted(m *Model, name string) store.Session {
	sess := store.Session{ID: "started-" + name, Name: name, Group: "web/Reviews", Tool: "claude", Status: "idle", Cwd: "/tmp/started"}
	m.workspace.sessions = append(m.workspace.sessions, sess)
	return sess
}

func prDefaultGroup(m *Model) string {
	picker := m.groupPickerFor(m.contextGroup())
	return picker.GroupPath()
}

func TestSpaceWithoutASessionOpensTheFormPrefilled(t *testing.T) {
	m := prFormModel(t, nil)
	pr := &m.workspace.pr
	dir := pr.cfg.Repos[0].Path
	prompt := prSpacePrompt(t, m)
	before := realRailOf(m)
	_, cmd := m.handleKey(prSpaceKey)
	if cmd == nil || m.form() != nil || len(m.surfaces) != 0 {
		t.Fatalf("space opened the form before the clone was checked: cmd %t, %d surfaces", cmd != nil, len(m.surfaces))
	}
	m.handleMsg(cmd())
	f := m.form()
	if f == nil {
		t.Fatalf("no form is open; status %q, notice %q", prStatus(m), m.errBar.text)
	}
	if f.Name() != "pr-web-101" || f.Dir() != dir || !f.Worktree() {
		t.Fatalf("form name %q, dir %q, worktree %t", f.Name(), f.Dir(), f.Worktree())
	}
	if f.DirAuto() || f.WorktreeAuto() || !f.DefaultsTouched() {
		t.Fatal("the prefill is a default a later load or group move may overwrite")
	}
	got := m.formPromptFor().Input.Value()
	if got != prompt || !strings.Contains(got, "gh pr checkout 101 --detach") || !strings.Contains(got, "re-review https://") {
		t.Fatalf("form prompt %q, want %q", got, prompt)
	}
	if _, card := surfaceOf[*prConfirmSurface](m); card {
		t.Fatal("space opened the confirm card; the form is the confirmation")
	}
	if after := realRailOf(m); after.effects != before.effects || len(after.sessions) != len(before.sessions) {
		t.Fatal("opening the form queued work or added a session")
	}
	if !m.prActive() || !pr.on {
		t.Fatal("the form left the PR view")
	}
	frame := ansi.Strip(preparedView(m))
	for _, want := range []string{"New Session", "pr-web-101"} {
		if !strings.Contains(frame, want) {
			t.Errorf("the frame lacks %q:\n%s", want, frame)
		}
	}
}

func TestSpaceWithoutAClonePathRefusesWithPrrsText(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"empty": "", "missing": filepath.Join(t.TempDir(), "gone"), "a file": file,
	} {
		t.Run(name, func(t *testing.T) {
			m := prModel(t)
			m.workspace.pr.cfg = prconfig.Config{Login: "me-login", Repos: []prconfig.Repo{{Name: "acme/web", Path: path}}}
			before := realRailOf(m)
			_, cmd := m.handleKey(prSpaceKey)
			if cmd != nil {
				m.handleMsg(cmd())
			}
			if prStatus(m) != prCloneRefusal {
				t.Fatalf("status %q, want %q", prStatus(m), prCloneRefusal)
			}
			if len(m.surfaces) != 0 || m.errBar.text != "" || realRailOf(m).effects != before.effects || !m.prActive() {
				t.Fatalf("the refusal changed more than the status: %d surfaces, notice %q", len(m.surfaces), m.errBar.text)
			}
		})
	}
}

func TestSpaceOnARepoThatIsNotConfiguredSaysSo(t *testing.T) {
	m := prModel(t)
	m.workspace.pr.cfg = prconfig.Config{Login: "me-login", Repos: []prconfig.Repo{{Name: "acme/other", Path: t.TempDir()}}}
	if _, cmd := m.handleKey(prSpaceKey); cmd != nil {
		t.Fatal("space checked a clone for a repo that is not configured")
	}
	if prStatus(m) != `repo "acme/web" is not configured` || len(m.surfaces) != 0 {
		t.Fatalf("status %q, %d surfaces", prStatus(m), len(m.surfaces))
	}
}

func TestSpaceRefusesAPromptOverTheComposerCap(t *testing.T) {
	if got := promptField().Input.CharLimit; got != 2000 {
		t.Fatalf("the composer caps at %d, the refusal text says 2000", got)
	}
	m := prFormModel(t, nil)
	m.workspace.pr.cfg.Prompts = map[string]string{"others_response": "x"}
	base := len(prSpacePrompt(t, m))
	pad := func(total int) string { return "x" + strings.Repeat("y", total-base) }
	m.workspace.pr.cfg.Prompts = map[string]string{"others_response": pad(2001)}
	before := realRailOf(m)
	if _, cmd := m.handleKey(prSpaceKey); cmd != nil {
		t.Fatal("space checked a clone for a prompt the form would cut")
	}
	if prStatus(m) != prCapRefusal || len(m.surfaces) != 0 || realRailOf(m).effects != before.effects {
		t.Fatalf("status %q, %d surfaces", prStatus(m), len(m.surfaces))
	}
	m.workspace.pr.cfg.Prompts = map[string]string{"others_response": pad(2000)}
	prOpenFormFor(t, m)
	if got := m.formPromptFor().Input.Value(); len(got) != 2000 || got != prSpacePrompt(t, m) {
		t.Fatalf("a prompt at the cap was cut to %d", len(got))
	}
}

func TestSpaceCapCountsWhatTheComposerKeeps(t *testing.T) {
	m := prFormModel(t, nil)
	m.workspace.pr.cfg.Prompts = map[string]string{"others_response": "x"}
	base := len([]rune(prSpacePrompt(t, m)))
	m.workspace.pr.cfg.Prompts = map[string]string{"others_response": "x\t" + strings.Repeat("é", 1900-base)}
	prOpenFormFor(t, m)
	if got := m.formPromptFor().Input.Value(); !strings.Contains(got, "gh pr checkout 101 --detach") {
		t.Fatalf("a prompt well under the cap was cut or refused: %q", got)
	}
}

func TestSpaceUsesTheRepoGroupWhenItExists(t *testing.T) {
	t.Run("default group", func(t *testing.T) {
		m := prFormModel(t, nil)
		m.workspace.groups = append(m.workspace.groups, "web/Reviews")
		prOpenFormFor(t, m)
		if got := m.form().GroupPath(); got != "web/Reviews" {
			t.Fatalf("form group %q, want web/Reviews", got)
		}
	})
	t.Run("configured group", func(t *testing.T) {
		m := prFormModel(t, func(c *prconfig.Config) { c.Repos[0].Group = "team/prs" })
		m.workspace.groups = append(m.workspace.groups, "web/Reviews", "team/prs")
		prOpenFormFor(t, m)
		if got := m.form().GroupPath(); got != "team/prs" {
			t.Fatalf("form group %q, want team/prs", got)
		}
	})
	t.Run("a group under an ancestor only a session names", func(t *testing.T) {
		m := prFormModel(t, nil)
		m.workspace.sessions = append(m.workspace.sessions, store.Session{ID: "old", Name: "old", Group: "web/Reviews", Status: "idle"})
		prOpenFormFor(t, m)
		if got := m.form().GroupPath(); got != "web/Reviews" {
			t.Fatalf("form group %q, want web/Reviews", got)
		}
	})
	t.Run("missing group falls back to the form default", func(t *testing.T) {
		m := prFormModel(t, nil)
		want := prDefaultGroup(m)
		groups := len(m.workspace.groups)
		prOpenFormFor(t, m)
		if got := m.form().GroupPath(); got != want {
			t.Fatalf("form group %q, want the default %q", got, want)
		}
		if len(m.workspace.groups) != groups || prHasEffect[uilaunch.GroupRequest](m) {
			t.Fatal("space created a group")
		}
	})
	t.Run("an archived group is not offered", func(t *testing.T) {
		m := prFormModel(t, nil)
		m.workspace.groups = append(m.workspace.groups, "web/Reviews")
		m.workspace.archivedGroups = map[string]bool{"web/Reviews": true}
		want := prDefaultGroup(m)
		prOpenFormFor(t, m)
		if got := m.form().GroupPath(); got != want {
			t.Fatalf("form group %q, want the default %q", got, want)
		}
	})
}

func TestSpaceKeepsTheClonePathWhenTheGroupMoves(t *testing.T) {
	m := prFormModel(t, nil)
	m.workspace.groups = append(m.workspace.groups, "web/Reviews")
	m.workspace.groupPaths = map[string]string{"web/Reviews": t.TempDir(), "backend": t.TempDir()}
	dir := m.workspace.pr.cfg.Repos[0].Path
	prOpenFormFor(t, m)
	m.moveGroupCursor(1)
	if m.form().Dir() != dir {
		t.Fatalf("moving the group changed the clone path to %q", m.form().Dir())
	}
}

func TestSubmittingTheFormAdoptsTheSessionByNameAndStartsTheRow(t *testing.T) {
	repo := prGitRepo(t)
	m := prFormModel(t, func(c *prconfig.Config) { c.Repos[0].Path = repo })
	pr := &m.workspace.pr
	delays := prSpawnTicks(t)
	oldHeads := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { return nil }
	t.Cleanup(func() { prReadHeads = oldHeads })
	prSelectNumber(t, m, 102)
	prSpaceReady(t, m)
	if m.form() == nil || !m.workspace.pr.spawnWatch.active || len(*delays) != 1 || (*delays)[0] != prSpawnWatchEvery {
		t.Fatalf("no form or no watch; status %q, notice %q, ticks %v", prStatus(m), m.errBar.text, *delays)
	}
	if got := m.form().Name(); got != "pr-web-102" {
		t.Fatalf("form name %q", got)
	}
	m.applyTestMsg(t, m.formWorktreeProbeCmd(false)())
	if frame := prFrameText(m); strings.Contains(frame, "STARTED") {
		t.Fatalf("the row started before the form was submitted:\n%s", frame)
	}

	_, cmd := m.submitForm()
	if cmd == nil || m.effects.Main.Active == nil {
		t.Fatal("enter in the form did not queue the spawn")
	}
	request := m.effects.Main.Active.Request.(uilaunch.Request)
	if request.Name != "pr-web-102" || request.RawDir != repo || !request.WantWorktree || !strings.Contains(request.Prompt, "gh pr checkout 102 --detach") {
		t.Fatalf("spawn request %+v", request)
	}
	m.applyTestMsg(t, cmd())
	if m.form() != nil {
		t.Fatal("the form is still open after the spawn landed")
	}
	idx := -1
	for i, s := range m.workspace.sessions {
		if s.Name == "pr-web-102" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatalf("no session named pr-web-102 in %+v", m.workspace.sessions)
	}
	id := m.workspace.sessions[idx].ID

	preparedView(m)
	res := pr.resolved["acme/web#102"]
	if res.SessionID != id || res.Source != link.SourceName {
		t.Fatalf("resolved %+v, want the new session adopted by name", res)
	}
	if frame := prFrameText(m); !strings.Contains(frame, "STARTED") {
		t.Fatalf("the row did not start:\n%s", frame)
	}

	next := prSpawnWatchTick(t, m)
	if next == nil {
		t.Fatal("the watch did not start the re-scan after the form closed")
	}
	for range prRescanMax + 2 {
		if next = prRescanStep(t, m, next); next == nil {
			break
		}
	}
	store := pr.store.(*prFakeStore)
	if len(store.sets) != 1 || store.sets[0] != [2]string{"acme/web#102", id} {
		t.Fatalf("the adoption was not persisted: %v", store.sets)
	}
	if len(*delays) == 0 {
		t.Fatal("no tick was asked for")
	}
}

// prWatchTick is the tick the watch has pending.
func prWatchTick(m *Model) prSpawnTickMsg {
	return prSpawnTickMsg{gen: m.workspace.pr.gen, chain: m.workspace.pr.spawnWatch.chain}
}

// prSpawnWatchTick delivers the watch's pending tick.
func prSpawnWatchTick(t *testing.T, m *Model) tea.Cmd {
	t.Helper()
	_, next := m.handleMsg(prWatchTick(m))
	return next
}

// prRescanStep runs the commands of one watch step: the heads scan is
// answered, and the tick it carries, if any, is returned.
func prRescanStep(t *testing.T, m *Model, cmd tea.Cmd) tea.Cmd {
	t.Helper()
	var tick tea.Cmd
	var walk func(tea.Cmd)
	walk = func(c tea.Cmd) {
		if c == nil {
			return
		}
		switch msg := c().(type) {
		case tea.BatchMsg:
			for _, child := range msg {
				walk(child)
			}
		case prSpawnTickMsg:
			tick = func() tea.Msg { return msg }
		case prMarkMsg:
			m.handleMsg(msg)
		case prHeadsMsg:
			_, follow := m.handleMsg(msg)
			if follow != nil {
				if linked, ok := follow().(prLinksMsg); ok {
					m.handleMsg(linked)
				}
			}
		}
	}
	walk(cmd)
	if tick == nil {
		return nil
	}
	_, next := m.handleMsg(tick())
	return next
}

func TestRescanChainIsBoundedAndFenced(t *testing.T) {
	setup := func(t *testing.T) (*Model, *int, *[]time.Duration) {
		t.Helper()
		m := prFormModel(t, nil)
		delays := prSpawnTicks(t)
		scans := 0
		oldHeads := prReadHeads
		prReadHeads = func(context.Context, []link.Dir) []link.Head { scans++; return nil }
		t.Cleanup(func() { prReadHeads = oldHeads })
		prSpaceReady(t, m)
		if m.form() == nil || !m.workspace.pr.spawnWatch.active {
			t.Fatalf("no form or watch; status %q", prStatus(m))
		}
		return m, &scans, delays
	}
	created := func(m *Model) {
		prAddStarted(m, "pr-web-101")
		m.closeForm()
	}

	t.Run("an open form is watched without scanning", func(t *testing.T) {
		m, scans, delays := setup(t)
		for range 3 {
			if prSpawnWatchTick(t, m) == nil {
				t.Fatal("the watch ended while the form was open")
			}
		}
		if *scans != 0 || m.workspace.pr.spawnWatch.scans != 0 {
			t.Fatalf("scanned %d times under an open form", *scans)
		}
		for _, d := range *delays {
			if d != prSpawnWatchEvery {
				t.Fatalf("the watch asked for %v", d)
			}
		}
	})

	t.Run("five scans two seconds apart, then it stops", func(t *testing.T) {
		m, scans, delays := setup(t)
		created(m)
		next := prSpawnWatchTick(t, m)
		steps := 0
		for next != nil && steps < 20 {
			steps++
			next = prRescanStep(t, m, next)
		}
		if *scans != prRescanMax {
			t.Fatalf("scanned %d times, want %d", *scans, prRescanMax)
		}
		var asked []time.Duration
		for _, d := range *delays {
			if d == prRescanEvery {
				asked = append(asked, d)
			}
		}
		if len(asked) != prRescanMax-1 {
			t.Fatalf("asked for %d two-second ticks, want %d: %v", len(asked), prRescanMax-1, *delays)
		}
		if m.workspace.pr.spawnWatch.active {
			t.Fatal("the watch is still active after the last scan")
		}
	})

	t.Run("a tick of a replaced chain does nothing", func(t *testing.T) {
		m, scans, _ := setup(t)
		stale := prWatchTick(m)
		created(m)
		m.workspace.pr.spawnWatch.chain++
		if _, cmd := m.handleMsg(stale); cmd != nil || *scans != 0 {
			t.Fatalf("a stale tick ran: cmd %t, %d scans", cmd != nil, *scans)
		}
	})

	t.Run("leaving the view lapses the chain", func(t *testing.T) {
		m, scans, _ := setup(t)
		tick := prWatchTick(m)
		created(m)
		m.prLeave()
		if _, cmd := m.handleMsg(tick); cmd != nil || *scans != 0 {
			t.Fatalf("a tick of a left view ran: cmd %t, %d scans", cmd != nil, *scans)
		}
	})

	t.Run("a second space replaces the chain", func(t *testing.T) {
		m, scans, _ := setup(t)
		old := prWatchTick(m)
		m.closeForm()
		prSpaceReady(t, m)
		created(m)
		if _, cmd := m.handleMsg(old); cmd != nil || *scans != 0 {
			t.Fatalf("the first chain ran after a second space: cmd %t, %d scans", cmd != nil, *scans)
		}
	})
}

func TestFormCancelLeavesNoState(t *testing.T) {
	m := prFormModel(t, nil)
	delays := prSpawnTicks(t)
	scans := 0
	oldHeads := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { scans++; return nil }
	t.Cleanup(func() { prReadHeads = oldHeads })
	pr := &m.workspace.pr
	before := realRailOf(m)
	groups := len(m.workspace.groups)
	prSpaceReady(t, m)
	if m.form() == nil || !pr.spawnWatch.active {
		t.Fatalf("no form or watch; status %q", prStatus(m))
	}
	m.handleKey(key("esc"))
	if m.form() != nil || len(m.surfaces) != 0 {
		t.Fatal("esc did not close the form")
	}
	if next := prSpawnWatchTick(t, m); next != nil {
		t.Fatal("the watch went on after the form was cancelled")
	}
	if pr.spawnWatch.active || scans != 0 || len(*delays) != 1 {
		t.Fatalf("watch active %t, %d scans, %d ticks asked for", pr.spawnWatch.active, scans, len(*delays))
	}
	after := realRailOf(m)
	if after.effects != before.effects || len(after.sessions) != len(before.sessions) || len(m.workspace.groups) != groups {
		t.Fatalf("the cancelled form left work behind: %+v -> %+v", before, after)
	}
	if st := pr.store.(*prFakeStore); len(st.sets) != 0 || len(st.drops) != 0 {
		t.Fatalf("the cancelled form wrote links: %v %v", st.sets, st.drops)
	}
	if !pr.on || !m.prActive() || pr.awaitingSend != nil || pr.sending || m.errBar.text != "" {
		t.Fatalf("PR view state changed: on %t, notice %q", pr.on, m.errBar.text)
	}
	if prSelected(t, m) != 101 {
		t.Fatal("the selection moved")
	}
}

func TestSpaceStaleCloneCheckOpensNoForm(t *testing.T) {
	t.Run("a second press supersedes the first", func(t *testing.T) {
		m := prFormModel(t, nil)
		_, first := m.handleKey(prSpaceKey)
		_, second := m.handleKey(prSpaceKey)
		if first == nil || second == nil {
			t.Fatal("space returned no clone check")
		}
		m.handleMsg(first())
		if m.form() != nil {
			t.Fatal("a superseded clone check opened the form")
		}
		m.handleMsg(second())
		if m.form() == nil {
			t.Fatal("the latest clone check did not open the form")
		}
	})
	t.Run("the view was left", func(t *testing.T) {
		m := prFormModel(t, nil)
		_, cmd := m.handleKey(prSpaceKey)
		if cmd == nil {
			t.Fatal("space returned no clone check")
		}
		m.prLeave()
		m.handleMsg(cmd())
		if m.form() != nil {
			t.Fatal("a clone check of a left view opened the form")
		}
	})
	t.Run("a session appeared since", func(t *testing.T) {
		m := prFormModel(t, nil)
		_, cmd := m.handleKey(prSpaceKey)
		if cmd == nil {
			t.Fatal("space returned no clone check")
		}
		prAddStarted(m, "pr-web-101")
		m.prSetData()
		m.handleMsg(cmd())
		if m.form() != nil || m.errBar.text == "" {
			t.Fatalf("form open %t, notice %q", m.form() != nil, m.errBar.text)
		}
	})
	t.Run("a card opened since", func(t *testing.T) {
		m := prFormModel(t, nil)
		_, cmd := m.handleKey(prSpaceKey)
		if cmd == nil {
			t.Fatal("space returned no clone check")
		}
		m.openPRHelp()
		m.handleMsg(cmd())
		if m.form() != nil {
			t.Fatal("the form opened over another card")
		}
	})
}

func TestSpaceWithNoCLIEnabledOpensNoFormAndLeavesNoWatch(t *testing.T) {
	m := prFormModel(t, nil)
	m.services.cfg.Tools = nil
	_, cmd := m.handleKey(prSpaceKey)
	if cmd == nil {
		t.Fatal("space returned no clone check")
	}
	m.handleMsg(cmd())
	if m.form() != nil || m.workspace.pr.spawnWatch.active || m.errBar.text == "" {
		t.Fatalf("form %t, watch %t, notice %q", m.form() != nil, m.workspace.pr.spawnWatch.active, m.errBar.text)
	}
}

func TestNoSessionHasCheckedOutErrorIsGone(t *testing.T) {
	gone := func(t *testing.T, where, text string) {
		t.Helper()
		if strings.Contains(text, "no session has") || strings.Contains(text, "run gh pr checkout") && strings.Contains(text, "in a session") {
			t.Errorf("%s still says the dead end: %q", where, text)
		}
	}
	say := func(m *Model) string { return prStatus(m) + "|" + m.errBar.text }
	for name, msg := range map[string]tea.KeyMsg{"enter": key("enter"), "ctrl+r": prCtrlR} {
		t.Run("no session, "+name, func(t *testing.T) {
			m := prModel(t)
			m.handleKey(msg)
			gone(t, name, say(m))
			want := "no session: space starts one"
			if name == "ctrl+r" {
				want = prNoClone("acme/web")
			}
			if prStatus(m) != want || m.errBar.text != "" {
				t.Fatalf("%s says %q, notice %q", name, prStatus(m), m.errBar.text)
			}
		})
	}
	t.Run("space, no session", func(t *testing.T) {
		m := prModel(t)
		m.workspace.pr.cfg = prconfig.Config{Login: "me-login", Repos: []prconfig.Repo{{Name: "acme/web", Path: ""}}}
		m.handleKey(prSpaceKey)
		gone(t, "space", say(m))
	})
	for name, c := range map[string]struct {
		mod       func(*Model)
		reviewing bool
	}{
		// Not checked out goes on to a PR worktree, which these tests never
		// run.
		"linked, not checked out": {func(m *Model) { m.workspace.pr.heads = nil; m.prSetData() }, true},
		"linked, archived": {func(m *Model) {
			prLinkedSession(t, m).Archived = true
			m.workspace.pr.heads = nil
			m.prSetData()
		}, false},
	} {
		t.Run("ctrl+r, "+name, func(t *testing.T) {
			m := prSpaceModel(t, nil)
			c.mod(m)
			prReviewScan(t, nil)
			if _, cmd := m.handleKey(prCtrlR); cmd != nil {
				m.handleMsg(cmd())
			}
			gone(t, name, say(m))
			if strings.Contains(say(m), "gh pr checkout") {
				t.Fatalf("%s still asks for a checkout: %q", name, say(m))
			}
			if got := m.workspace.pr.reviewing != 0; got != c.reviewing {
				t.Fatalf("reviewing %t, want %t", got, c.reviewing)
			}
		})
	}
	t.Run("the source says nothing of it", func(t *testing.T) {
		files, err := filepath.Glob("model_pr*.go")
		if err != nil || len(files) == 0 {
			t.Fatalf("no source files: %v", err)
		}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "no session has") {
				t.Errorf("%s still holds the dead-end text", file)
			}
		}
	})
}

// prReviewScan stubs the heads read the review press runs, answering with
// heads, and counts the reads.
func prReviewScan(t *testing.T, heads []link.Head) *int {
	t.Helper()
	reads := 0
	old := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { reads++; return heads }
	t.Cleanup(func() { prReadHeads = old })
	return &reads
}

func TestReviewWithoutACheckoutScansAfreshThenPreparesAWorktree(t *testing.T) {
	m := prSpaceModel(t, nil)
	m.workspace.pr.heads = nil
	m.prSetData()
	reads := prReviewScan(t, nil)
	_, cmd := m.handleKey(prCtrlR)
	if cmd == nil || strings.Contains(prStatus(m), "not checked out") {
		t.Fatalf("ctrl+r refused from a cache that has no answer: cmd %t, status %q", cmd != nil, prStatus(m))
	}
	if *reads != 0 {
		t.Fatal("the scan ran on the update path")
	}
	_, prepare := m.handleMsg(cmd())
	if prepare == nil || *reads != 1 || strings.Contains(prStatus(m), "not checked out") {
		t.Fatalf("status %q after %d reads, prepare %t; want a worktree prepared after one fresh read", prStatus(m), *reads, prepare != nil)
	}
	if m.workspace.pr.reviewing != m.workspace.pr.gen || len(m.surfaces) != 0 || !m.prActive() {
		t.Fatalf("reviewing %d, %d surfaces", m.workspace.pr.reviewing, len(m.surfaces))
	}
}

func TestReviewAfterACheckoutTheCacheDoesNotShowRunsTheReviewOnce(t *testing.T) {
	m := prSpaceModel(t, nil)
	f := &prFakeReview{}
	prWireReview(t, m, f)
	m.workspace.pr.heads = nil
	m.prSetData()
	prReviewScan(t, []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}})
	_, scan := m.handleKey(prCtrlR)
	if scan == nil {
		t.Fatal("ctrl+r returned no scan")
	}
	if _, again := m.handleKey(prCtrlR); again != nil {
		t.Fatal("a second press while the scan runs started more work")
	}
	_, review := m.handleMsg(scan())
	if review == nil || strings.Contains(prStatus(m), "not checked out") {
		t.Fatalf("the fresh scan did not start the review: cmd %t, status %q", review != nil, prStatus(m))
	}
	msg := prMsgOf[prDiffMsg](t, review)
	if msg.err != nil || !reflect.DeepEqual(f.calls(), []int{101}) {
		t.Fatalf("review err %v, reviewed %v", msg.err, f.calls())
	}
	m.handleMsg(msg)
	if !m.workspace.pr.on || m.base != baseReview {
		t.Fatal("the diff did not open over the PR view")
	}
}

func TestReviewScanThatFailsDoesNotClaimTheCheckoutIsMissing(t *testing.T) {
	m := prSpaceModel(t, nil)
	m.workspace.pr.heads = nil
	m.prSetData()
	old := prHeadsTimeout
	prHeadsTimeout = time.Nanosecond
	t.Cleanup(func() { prHeadsTimeout = old })
	oldRead := prReadHeads
	prReadHeads = func(ctx context.Context, _ []link.Dir) []link.Head { <-ctx.Done(); return nil }
	t.Cleanup(func() { prReadHeads = oldRead })
	_, cmd := m.handleKey(prCtrlR)
	_, prepare := m.handleMsg(cmd())
	if strings.Contains(prStatus(m), "not checked out") || prepare == nil || m.workspace.pr.reviewing != m.workspace.pr.gen {
		t.Fatalf("status %q, prepare %t, reviewing %d; want a PR worktree prepared", prStatus(m), prepare != nil, m.workspace.pr.reviewing)
	}
}

func TestReviewScanAnswerAfterTheViewChangedIsDropped(t *testing.T) {
	m := prSpaceModel(t, nil)
	m.workspace.pr.heads = nil
	m.prSetData()
	prReviewScan(t, []link.Head{{SessionID: prLinkedID, Repo: "acme/web", SHA: prTestSHA}})
	_, cmd := m.handleKey(prCtrlR)
	msg := cmd()
	m.prLeave()
	if _, next := m.handleMsg(msg); next != nil || m.workspace.pr.reviewing == m.workspace.pr.gen {
		t.Fatalf("an answer of a left view ran work (%t)", next != nil)
	}
}

func TestSpaceOnARowWithNoSessionIsHintedAndOnALinkedRowStillSends(t *testing.T) {
	m := prModel(t)
	if footer := ansi.Strip(m.footer().Text); !strings.Contains(footer, "space start") {
		t.Fatalf("the footer of a row with no session lacks space start:\n%s", footer)
	}
	m = prSpaceModel(t, nil)
	if footer := ansi.Strip(m.footer().Text); !strings.Contains(footer, "space send") {
		t.Fatalf("the footer of a linked row lacks space send:\n%s", footer)
	}
}

// prTombstoned is prFormModel with #101's link unlinked by u, so neither the
// name nor a checkout may link it again.
func prTombstoned(t *testing.T, extra ...classify.Item) *Model {
	t.Helper()
	m := prFormModel(t, nil)
	pr := &m.workspace.pr
	st := pr.store.(*prFakeStore)
	st.links = map[string]string{"acme/web#101": ""}
	pr.links = map[string]string{"acme/web#101": ""}
	if len(extra) > 0 {
		data := prTestData()
		m.handleMsg(prFetchMsg{gen: pr.gen, poller: pr.poller, res: refresh.Result{Others: append(data.Others, extra...), Own: data.Own}})
	}
	m.prSetData()
	preparedView(m)
	return m
}

// prFinishStart closes the form on a session named tag and runs the watch
// to its end.
func prFinishStart(t *testing.T, m *Model, tag string) store.Session {
	t.Helper()
	prSpawnTicks(t)
	oldHeads := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { return nil }
	t.Cleanup(func() { prReadHeads = oldHeads })
	sess := prAddStarted(m, tag)
	m.closeForm()
	next := prSpawnWatchTick(t, m)
	for range prRescanMax + 2 {
		if next == nil {
			break
		}
		next = prRescanStep(t, m, next)
	}
	return sess
}

func TestSessionStartedAfterUnlinkIsLinkedExplicitly(t *testing.T) {
	m := prTombstoned(t)
	pr := &m.workspace.pr
	prOpenFormFor(t, m)
	sess := prFinishStart(t, m, "pr-web-101")
	st := pr.store.(*prFakeStore)
	if len(st.sets) != 1 || st.sets[0] != [2]string{"acme/web#101", sess.ID} {
		t.Fatalf("link writes %v, want the new session for #101", st.sets)
	}
	if res := pr.resolved["acme/web#101"]; res.SessionID != sess.ID || res.Source != link.SourceExplicit {
		t.Fatalf("resolved %+v, want the new session, explicit", res)
	}
	m.handleKey(prSpaceKey)
	if m.form() != nil {
		t.Fatal("space on the started row opened a second form")
	}
	prCard(t, m)
}

func TestSessionStartedForASharedTagIsLinkedToTheRowItWasStartedFor(t *testing.T) {
	other := prTestPR(101, "Same number, other repo")
	other.Repo = "other/web"
	m := prTombstoned(t, classify.Item{PR: other, State: classify.NewDirect})
	pr := &m.workspace.pr
	prOpenFormFor(t, m)
	sess := prFinishStart(t, m, "pr-web-101")
	if res := pr.resolved["acme/web#101"]; res.SessionID != sess.ID {
		t.Fatalf("the row it was started for resolved %+v", res)
	}
	if res := pr.resolved["other/web#101"]; res.SessionID != "" {
		t.Fatalf("the other PR with the same tag took the session: %+v", res)
	}
	if st := pr.store.(*prFakeStore); len(st.sets) != 1 || st.sets[0][0] != "acme/web#101" {
		t.Fatalf("link writes %v", st.sets)
	}
}

func TestSessionStartedIsNotLinkedOverALinkMadeMeanwhile(t *testing.T) {
	m := prTombstoned(t)
	pr := &m.workspace.pr
	prOpenFormFor(t, m)
	st := pr.store.(*prFakeStore)
	notes := prAddStarted(m, "notes").ID
	st.links["acme/web#101"] = notes
	pr.links = map[string]string{"acme/web#101": notes}
	m.prSetData()
	prFinishStart(t, m, "pr-web-101")
	if len(st.sets) != 0 || pr.resolved["acme/web#101"].SessionID != notes {
		t.Fatalf("a link made meanwhile was replaced: writes %v, resolved %+v", st.sets, pr.resolved["acme/web#101"])
	}
	// The same guard holds at write time, when the view has not yet seen it.
	m = prTombstoned(t)
	pr = &m.workspace.pr
	prOpenFormFor(t, m)
	st = pr.store.(*prFakeStore)
	notes = prAddStarted(m, "notes").ID
	st.links["acme/web#101"] = notes
	prFinishStart(t, m, "pr-web-101")
	if len(st.sets) != 0 || st.links["acme/web#101"] != notes {
		t.Fatalf("the store's newer link was replaced: %v %v", st.sets, st.links)
	}
}

func TestSessionStartedWithAnotherNameIsNotLinked(t *testing.T) {
	m := prTombstoned(t)
	prOpenFormFor(t, m)
	prFinishStart(t, m, "something-else")
	if st := m.workspace.pr.store.(*prFakeStore); len(st.sets) != 0 {
		t.Fatalf("a session with another name was linked: %v", st.sets)
	}
}

func TestSessionStartedAfterTheFormClosedOnAQueuedSpawnIsStillLinked(t *testing.T) {
	m := prTombstoned(t)
	pr := &m.workspace.pr
	prOpenFormFor(t, m)
	prSpawnTicks(t)
	oldHeads := prReadHeads
	prReadHeads = func(context.Context, []link.Dir) []link.Head { return nil }
	t.Cleanup(func() { prReadHeads = oldHeads })
	queued := &uieffects.Job{Request: uilaunch.Request{Kind: uilaunch.Form, Name: "pr-web-101"}}
	m.effects.Main.Pending = append(m.effects.Main.Pending, queued)
	m.closeForm()
	if next := prSpawnWatchTick(t, m); next == nil || !pr.spawnWatch.active {
		t.Fatal("the watch ended while the form's spawn still waited on the lane")
	}
	m.effects.Main.Pending = slices.DeleteFunc(m.effects.Main.Pending, func(j *uieffects.Job) bool { return j == queued })
	sess := prAddStarted(m, "pr-web-101")
	next := prSpawnWatchTick(t, m)
	for range prRescanMax + 2 {
		if next == nil {
			break
		}
		next = prRescanStep(t, m, next)
	}
	if st := pr.store.(*prFakeStore); len(st.sets) != 1 || st.sets[0] != [2]string{"acme/web#101", sess.ID} {
		t.Fatalf("link writes %v, want the session the queued spawn made", st.sets)
	}
}
