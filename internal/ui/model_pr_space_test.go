package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/pr/action"
	"github.com/YoanWai/agent-manager/internal/pr/prconfig"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	uieffects "github.com/YoanWai/agent-manager/internal/ui/effects"
	uiquicksend "github.com/YoanWai/agent-manager/internal/ui/quick/send"
	uilifecycle "github.com/YoanWai/agent-manager/internal/ui/session/lifecycle"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
)

const prSpaceTemplate = "re-review {url}\nsecond line\nthird line\nfourth line\nfifth line"

// prEffectsOf is every request of type T on the lanes, queued or running.
func prEffectsOf[T uieffects.Request](m *Model) []T {
	var out []T
	jobs := append([]*uieffects.Job{m.effects.Main.Active, m.effects.Input.Active}, m.effects.Main.Pending...)
	for _, job := range jobs {
		if job == nil {
			continue
		}
		if req, ok := job.Request.(T); ok {
			out = append(out, req)
		}
	}
	return out
}

func prHasEffect[T uieffects.Request](m *Model) bool { return len(prEffectsOf[T](m)) > 0 }

// prSpaceModel is the PR view with #101 linked to add-rate-limiting, which
// mod can change, and a config whose prompt for #101 is prSpaceTemplate.
func prSpaceModel(t *testing.T, mod func(*store.Session)) *Model {
	t.Helper()
	m := prLinkedModel(t)
	m.workspace.pr.cfg = prconfig.Config{
		Login:   "me-login",
		Repos:   []prconfig.Repo{{Name: "acme/web", Path: "/tmp/acme-web"}},
		Prompts: map[string]string{"others_response": prSpaceTemplate},
	}
	if mod != nil {
		mod(&m.workspace.sessions[prSessionIndex(t, m, prLinkedID)])
	}
	m.workspace.pr.links = map[string]string{"acme/web#101": prLinkedID}
	m.prSetData()
	preparedView(m)
	return m
}

func prLinkedSession(t *testing.T, m *Model) *store.Session {
	t.Helper()
	return &m.workspace.sessions[prSessionIndex(t, m, prLinkedID)]
}

func prSpacePrompt(t *testing.T, m *Model) string {
	t.Helper()
	item, _, _ := m.workspace.pr.list.Selected()
	text, err := action.Prompt(m.workspace.pr.cfg, item.PR, item, false)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func prCard(t *testing.T, m *Model) *prConfirmSurface {
	t.Helper()
	card, ok := surfaceOf[*prConfirmSurface](m)
	if !ok {
		t.Fatalf("no confirm card is open; status %q, notice %q", m.workspace.pr.list.Status(), m.errBar.text)
	}
	return card
}

// prSendTicks drives the send chain by the clock it would run on.
func prSendTick(m *Model) tea.Cmd {
	pr := &m.workspace.pr
	_, cmd := m.handleMsg(prSendTickMsg{gen: pr.gen, chain: pr.sendChain})
	return cmd
}

func prStatus(m *Model) string { return m.workspace.pr.list.Status() }

func prFinishLifecycle(m *Model) {
	for _, job := range append([]*uieffects.Job{m.effects.Main.Active}, m.effects.Main.Pending...) {
		if job != nil {
			if req, ok := job.Request.(uilifecycle.Request); ok {
				m.ledger.lifecycle.ClearPending(req.Target)
			}
		}
	}
	m.effects.Main.Active, m.effects.Main.Pending = nil, nil
}

func TestEnterWithoutASessionSaysSpaceStartsOne(t *testing.T) {
	m := prModel(t)
	before := realRailOf(m)
	_, cmd := m.handleKey(key("enter"))
	if cmd != nil || prStatus(m) != "no session: space starts one" {
		t.Fatalf("cmd %t, status %q", cmd != nil, prStatus(m))
	}
	if m.errBar.text != "" || len(m.surfaces) != 0 || !m.prActive() {
		t.Fatalf("a toast %q, %d surfaces, active %t", m.errBar.text, len(m.surfaces), m.prActive())
	}
	if after := realRailOf(m); after.effects != before.effects {
		t.Fatal("enter without a session queued work")
	}
	if strings.Contains(prStatus(m), "gh pr checkout") {
		t.Fatal("the old checkout hint is back")
	}
}

func TestEnterFocusesTheLinkedSessionLiveWorkingWaitingIdle(t *testing.T) {
	for _, st := range []string{status.Working, status.Waiting, status.Idle, status.Finished, status.Starting, status.Errored, ""} {
		t.Run(st, func(t *testing.T) {
			m := prSpaceModel(t, func(s *store.Session) { s.Status = st })
			_, cmd := m.handleKey(key("enter"))
			if m.workspace.pr.on || cmd == nil {
				t.Fatalf("enter stayed in the PR view or queued nothing: on %t", m.workspace.pr.on)
			}
			if id, ok := prProbeFor(m); !ok || id != prLinkedID {
				t.Fatalf("no focus probe for the session: %q %t", id, ok)
			}
			if m.errBar.text != "" {
				t.Fatalf("a live session raised %q", m.errBar.text)
			}
		})
	}
}

func TestEnterOnADeadSessionFocusesAndHints(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Dead })
	_, cmd := m.handleKey(key("enter"))
	if id, ok := prProbeFor(m); !ok || id != prLinkedID || cmd == nil || m.workspace.pr.on {
		t.Fatalf("enter on a dead session did not focus it: %q %t", id, ok)
	}
	if m.errBar.text != "dead: space revives and sends" || !m.errBar.warned() {
		t.Fatalf("hint %q (warned %t)", m.errBar.text, m.errBar.warned())
	}
}

func TestSpaceOnALiveSessionOpensTheCardWithThePromptPreview(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	before := realRailOf(m)
	if _, cmd := m.handleKey(prSpaceKey); cmd != nil {
		t.Fatal("space ran work before the card was confirmed")
	}
	prCard(t, m)
	if realRailOf(m).effects != before.effects {
		t.Fatal("opening the card queued an effect")
	}
	frame := ansi.Strip(preparedView(m))
	for _, want := range []string{
		"confirm: send to add-rate-limiting",
		"    re-review https://",
		"    The PR is not checked out in this worktree yet",
		"    second line",
		"    …",
		"enter send", "esc cancel",
	} {
		if !strings.Contains(frame, want) {
			t.Errorf("the card lacks %q:\n%s", want, frame)
		}
	}
	if strings.Contains(frame, "fifth line") || strings.Contains(frame, "third line") {
		t.Errorf("the preview shows more than three lines:\n%s", frame)
	}
	if !m.prActive() || !m.workspace.pr.on {
		t.Fatal("the card left the PR view")
	}
}

func TestEnterInTheCardSendsThroughTheLaneAndSaysSent(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	prompt := prSpacePrompt(t, m)
	m.handleKey(prSpaceKey)
	_, cmd := m.handleKey(key("enter"))
	if len(m.surfaces) != 0 || cmd == nil {
		t.Fatalf("enter left the card open (%d) or returned no work", len(m.surfaces))
	}
	sends := prEffectsOf[uiquicksend.SendRequest](m)
	if len(sends) != 1 || sends[0].Session.ID != prLinkedID || sends[0].Text != prompt {
		t.Fatalf("lane sends %+v, want one to %s with %q", sends, prLinkedID, prompt)
	}
	if sends[0].ComposerGen != 0 || m.quick() != nil {
		t.Fatal("the send went through the quick bar")
	}
	if prStatus(m) != "sending to add-rate-limiting..." {
		t.Fatalf("status %q", prStatus(m))
	}
	prLinkedSession(t, m).LastPrompt = prompt
	if prSendTick(m); strings.HasPrefix(prStatus(m), "sent to") {
		t.Fatal("sent to was said while the request was still on the lane")
	}
	m.effects.Main.Active, m.effects.Main.Pending = nil, nil
	prSendTick(m)
	if prStatus(m) != "sent to add-rate-limiting" || len(m.workspace.pr.awaitingSend) != 0 {
		t.Fatalf("status %q, waiting %v", prStatus(m), m.workspace.pr.awaitingSend)
	}
	if prSendTick(m); prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatal("the prompt was sent twice")
	}
}

func TestSpaceOnAWaitingSessionIsRefused(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Waiting })
	if _, cmd := m.handleKey(prSpaceKey); cmd != nil {
		t.Fatal("space on a waiting session returned work")
	}
	if prStatus(m) != "waiting for input: answer it first" || len(m.surfaces) != 0 || prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatalf("status %q, %d surfaces", prStatus(m), len(m.surfaces))
	}
	// A session that starts waiting while the card is open is refused at enter.
	m = prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	m.handleKey(prSpaceKey)
	prLinkedSession(t, m).Status = status.Waiting
	m.handleKey(key("enter"))
	if prStatus(m) != "waiting for input: answer it first" || prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatalf("a waiting session got the prompt: status %q", prStatus(m))
	}
}

func TestSpaceOnADeadSessionRevivesThenSendsOnceAtRest(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Dead })
	prompt := prSpacePrompt(t, m)
	m.handleKey(prSpaceKey)
	if frame := ansi.Strip(preparedView(m)); !strings.Contains(frame, "confirm: will revive add-rate-limiting, then send") {
		t.Fatalf("the card does not name the plan:\n%s", frame)
	}
	m.handleKey(key("enter"))
	revives := prEffectsOf[uilifecycle.Request](m)
	if len(revives) != 1 || revives[0].Target.Action != uilifecycle.Revive || revives[0].Target.Sessions[0].ID != prLinkedID {
		t.Fatalf("lifecycle requests %+v", revives)
	}
	if prStatus(m) != "reviving add-rate-limiting..." {
		t.Fatalf("status %q", prStatus(m))
	}
	if prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatal("the prompt was sent before the session was back")
	}
	// Still dead, then revived but not yet at rest: nothing is sent.
	if cmd := prSendTick(m); cmd == nil {
		t.Fatal("the chain stopped while the revive was pending")
	}
	prFinishLifecycle(m)
	prSendTick(m)
	prLinkedSession(t, m).Status = status.Starting
	prSendTick(m)
	if prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatal("the prompt was sent to a session that was still starting")
	}
	prLinkedSession(t, m).Status = status.Idle
	prSendTick(m)
	sends := prEffectsOf[uiquicksend.SendRequest](m)
	if len(sends) != 1 || sends[0].Text != prompt {
		t.Fatalf("sends %+v", sends)
	}
	m.effects.Main.Active, m.effects.Main.Pending = nil, nil
	for range 3 {
		prSendTick(m)
	}
	if prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatal("the prompt was sent again")
	}
	prLinkedSession(t, m).LastPrompt = prompt
	prSendTick(m)
	if prStatus(m) != "sent to add-rate-limiting" || m.workspace.pr.sending {
		t.Fatalf("status %q, chain live %t", prStatus(m), m.workspace.pr.sending)
	}
}

func TestAwaitingSendIsDeliveredOnceAndAbandonedOnLeave(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Dead })
	m.handleKey(prSpaceKey)
	m.handleKey(key("enter"))
	staleGen, staleChain := m.workspace.pr.gen, m.workspace.pr.sendChain
	if len(m.workspace.pr.awaitingSend) != 1 || !m.workspace.pr.sending {
		t.Fatalf("nothing waits: %v", m.workspace.pr.awaitingSend)
	}
	m.handleKey(key("esc"))
	if m.workspace.pr.on || len(m.workspace.pr.awaitingSend) != 0 || m.workspace.pr.sending {
		t.Fatalf("leaving kept the prompt: on %t, waiting %v", m.workspace.pr.on, m.workspace.pr.awaitingSend)
	}
	if !strings.Contains(m.errBar.text, "not sent to add-rate-limiting") || !m.errBar.warned() {
		t.Fatalf("leaving said %q", m.errBar.text)
	}
	prFinishLifecycle(m)
	prLinkedSession(t, m).Status = status.Idle
	m.handleMsg(prSendTickMsg{gen: staleGen, chain: staleChain})
	if prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatal("a tick of the abandoned chain sent the prompt")
	}
	// Coming back must not revive the old chain either.
	m.handleKey(prToggleKey(m))
	m.handleMsg(prSendTickMsg{gen: staleGen, chain: staleChain})
	if prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatal("a tick of an earlier visit sent the prompt")
	}
}

func TestAwaitingSendIsAbandonedOnQuit(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Dead })
	m.handleKey(prSpaceKey)
	m.handleKey(key("enter"))
	prFinishLifecycle(m)
	prLinkedSession(t, m).Status = status.Idle
	m.effects.Quitting = true
	if cmd := prSendTick(m); cmd != nil {
		t.Fatal("the chain went on while quitting")
	}
	if prHasEffect[uiquicksend.SendRequest](m) || len(m.workspace.pr.awaitingSend) != 0 || !strings.Contains(m.errBar.text, "not sent to add-rate-limiting") {
		t.Fatalf("quitting: waiting %v, notice %q", m.workspace.pr.awaitingSend, m.errBar.text)
	}
}

func TestAwaitingSendGivesUpAfterNinetySeconds(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Dead })
	m.handleKey(prSpaceKey)
	m.handleKey(key("enter"))
	ticks := 0
	for m.workspace.pr.sending && ticks < 200 {
		prSendTick(m)
		ticks++
	}
	if ticks != prSendTicks+1 || !strings.Contains(m.errBar.text, "gave up waiting for add-rate-limiting") {
		t.Fatalf("gave up after %d ticks with %q", ticks, m.errBar.text)
	}
}

func TestSpaceOnAnArchivedSessionRestoresRevivesThenSends(t *testing.T) {
	for _, tc := range []struct {
		name    string
		running bool
		label   string
		text    string
	}{
		{"still running", true, "restore+send", "will restore add-rate-limiting, then send"},
		{"not running", false, "restore+revive+send", "will restore and revive add-rate-limiting, then send"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := prSpaceModel(t, func(s *store.Session) {
				s.Archived = true
				s.Status = status.Idle
				if !tc.running {
					s.Status = status.Dead
				}
			})
			prompt := prSpacePrompt(t, m)
			if got := prSpaceLabel(m.prRowState()); got != tc.label {
				t.Fatalf("footer label %q, want %q", got, tc.label)
			}
			m.handleKey(prSpaceKey)
			if got := prCard(t, m).c.Text; got != tc.text {
				t.Fatalf("the card says %q, want %q", got, tc.text)
			}
			m.handleKey(key("enter"))
			reqs := prEffectsOf[uilifecycle.Request](m)
			if len(reqs) != 1 || reqs[0].Target.Action != uilifecycle.Restore || prStatus(m) != "restoring add-rate-limiting..." {
				t.Fatalf("first step %+v, status %q", reqs, prStatus(m))
			}
			prSendTick(m)
			if len(prEffectsOf[uilifecycle.Request](m)) != 1 {
				t.Fatal("the next step ran before the restore finished")
			}
			prFinishLifecycle(m)
			prLinkedSession(t, m).Archived = false
			prSendTick(m)
			if !tc.running {
				revives := prEffectsOf[uilifecycle.Request](m)
				if len(revives) != 1 || revives[0].Target.Action != uilifecycle.Revive {
					t.Fatalf("after the restore: %+v", revives)
				}
				// The restored pane exists while its agent is dead: a revive
				// that refuses a live pane would skip it and never send.
				if !revives[0].AllowLive {
					t.Fatal("the revive after a restore refuses a session whose pane exists")
				}
				prFinishLifecycle(m)
				prLinkedSession(t, m).Status = status.Starting
				prSendTick(m)
				if prHasEffect[uiquicksend.SendRequest](m) {
					t.Fatal("sent while the revived agent was starting")
				}
				prLinkedSession(t, m).Status = status.Idle
				prSendTick(m)
			} else if len(prEffectsOf[uilifecycle.Request](m)) != 0 {
				t.Fatal("a running archived session was revived")
			}
			sends := prEffectsOf[uiquicksend.SendRequest](m)
			if len(sends) != 1 || sends[0].Text != prompt || sends[0].Session.Archived {
				t.Fatalf("sends %+v", sends)
			}
		})
	}
}

func TestPromptValidationErrorsAreShownNotSent(t *testing.T) {
	for _, tc := range []struct{ name, template, want string }{
		{"slash", "/go {url}", "starting with /"},
		{"dash", "-x {url}", "starting with -"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
			m.workspace.pr.cfg.Prompts = map[string]string{"others_response": tc.template}
			before := realRailOf(m)
			if _, cmd := m.handleKey(prSpaceKey); cmd != nil {
				t.Fatal("space returned work")
			}
			if !strings.HasPrefix(prStatus(m), "prompt for acme/web: ") || !strings.Contains(prStatus(m), tc.want) {
				t.Fatalf("status %q", prStatus(m))
			}
			if len(m.surfaces) != 0 || realRailOf(m).effects != before.effects {
				t.Fatalf("a rejected prompt opened a card (%d) or queued work", len(m.surfaces))
			}
		})
	}
}

func TestSpaceSaysWhyThereIsNothingToSend(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	m.workspace.pr.cfg.Repos = nil
	m.handleKey(prSpaceKey)
	if prStatus(m) != `repo "acme/web" is not configured` || len(m.surfaces) != 0 {
		t.Fatalf("status %q", prStatus(m))
	}
}

func TestSendTextIsSanitised(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) {
		s.Status = status.Idle
		s.Name = "add\x1b]52;c;aGk=\x07-rate\r\nlimiting"
	})
	m.workspace.pr.cfg.Prompts = map[string]string{"others_response": "review {title} at {url}\n{repo}#{number}"}
	m.workspace.pr.others[0].PR.Title = "Fix \x1b[31mred\x1b[0m\x07 title\r\nsecond\x00line"
	m.prSetData()
	m.handleKey(prSpaceKey)
	// The raw frame, since stripping it first would hide the very escapes
	// the check is for.
	frame := preparedView(m)
	for _, bad := range []string{"\x1b]52", "\x07", "\r", "aGk="} {
		if strings.Contains(frame, bad) {
			t.Errorf("the card carries %q:\n%s", bad, ansi.Strip(frame))
		}
	}
	m.handleKey(key("enter"))
	sends := prEffectsOf[uiquicksend.SendRequest](m)
	if len(sends) != 1 {
		t.Fatalf("sends %+v", sends)
	}
	for _, r := range sends[0].Text {
		if r != '\n' && (r < 0x20 || r == 0x7f) {
			t.Fatalf("the sent text carries the control character %q: %q", r, sends[0].Text)
		}
	}
	if !strings.Contains(sends[0].Text, "Fix [31mred[0m title") || !strings.Contains(sends[0].Text, "secondline") {
		t.Fatalf("the title was not stripped as expected: %q", sends[0].Text)
	}
}

func TestSpaceHintAndKeyAgreeWithTheRow(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	var space prKeySpec
	for _, spec := range prSpecs() {
		if spec.Key == "space" {
			space = spec
		}
	}
	state := m.prRowState()
	if !space.works(state) || space.label(state) != "send" {
		t.Fatalf("space: works %t, label %q", space.works(state), space.label(state))
	}
	none := prModel(t).prRowState()
	if !space.works(none) || space.label(none) != "start" {
		t.Fatalf("space on a row with no session: works %t, label %q", space.works(none), space.label(none))
	}
}

var prSpaceKey = tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}

func TestSentIsNotSaidForAnEarlierIdenticalPrompt(t *testing.T) {
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Idle })
	prLinkedSession(t, m).LastPrompt = prSpacePrompt(t, m)
	m.handleKey(prSpaceKey)
	m.handleKey(key("enter"))
	if !prHasEffect[uiquicksend.SendRequest](m) {
		t.Fatal("test setup: nothing queued")
	}
	prSendTick(m)
	if got := prStatus(m); got != "sending to add-rate-limiting..." {
		t.Fatalf("with the request still queued the status is %q", got)
	}
	m.effects.Main.Active, m.effects.Main.Pending = nil, nil
	prSendTick(m)
	if got := prStatus(m) + m.errBar.text; strings.Contains(got, "sent to") || !strings.Contains(m.errBar.text, "could not confirm that add-rate-limiting got the prompt") {
		t.Fatalf("an unprovable send said %q / %q", prStatus(m), m.errBar.text)
	}
	if len(m.workspace.pr.awaitingSend) != 0 {
		t.Fatal("the entry stayed")
	}
}

func prDeadSendWaiting(t *testing.T) *Model {
	t.Helper()
	m := prSpaceModel(t, func(s *store.Session) { s.Status = status.Dead })
	m.handleKey(prSpaceKey)
	m.handleKey(key("enter"))
	if len(m.workspace.pr.awaitingSend) != 1 {
		t.Fatal("test setup: nothing waits")
	}
	return m
}

func prReviveDone(t *testing.T, m *Model) {
	t.Helper()
	prFinishLifecycle(m)
	prLinkedSession(t, m).Status = status.Idle
}

func TestAwaitingSendIsDroppedWhenTheLinkChanges(t *testing.T) {
	for _, tc := range []struct{ name, to string }{{"unlinked", ""}, {"relinked", "ui-polish"}} {
		t.Run(tc.name, func(t *testing.T) {
			m := prDeadSendWaiting(t)
			m.workspace.pr.links = map[string]string{"acme/web#101": tc.to}
			m.prSetData()
			prReviveDone(t, m)
			prSendTick(m)
			if prHasEffect[uiquicksend.SendRequest](m) {
				t.Fatal("the prompt went to a session the PR is no longer linked to")
			}
			if len(m.workspace.pr.awaitingSend) != 0 || !strings.Contains(m.errBar.text, "not sent to add-rate-limiting: the link changed") {
				t.Fatalf("waiting %v, notice %q", m.workspace.pr.awaitingSend, m.errBar.text)
			}
		})
	}
}

func TestAwaitingSendIsDroppedWhenTheRowLeavesTheList(t *testing.T) {
	m := prDeadSendWaiting(t)
	m.workspace.pr.others = m.workspace.pr.others[1:]
	m.prSetData()
	prReviveDone(t, m)
	prSendTick(m)
	if prHasEffect[uiquicksend.SendRequest](m) || len(m.workspace.pr.awaitingSend) != 0 || !strings.Contains(m.errBar.text, "the PR left the list") {
		t.Fatalf("waiting %v, notice %q", m.workspace.pr.awaitingSend, m.errBar.text)
	}
}

func TestSendCarriesTheSessionAsItIsAfterTheRevive(t *testing.T) {
	m := prDeadSendWaiting(t)
	prReviveDone(t, m)
	launched := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	prLinkedSession(t, m).AgentLaunchedAt = launched
	prSendTick(m)
	sends := prEffectsOf[uiquicksend.SendRequest](m)
	if len(sends) != 1 || !sends[0].Session.AgentLaunchedAt.Equal(launched) {
		t.Fatalf("sends %+v", sends)
	}
}
