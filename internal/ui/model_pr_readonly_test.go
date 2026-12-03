package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/YoanWai/agent-manager/internal/pr/exec"
	"github.com/YoanWai/agent-manager/internal/pr/refresh"
)

// prNoCalls is a runner that fails the test on any call.
func prNoCalls(t *testing.T) *exec.Fake {
	return &exec.Fake{Handler: func(name string, args []string) ([]byte, error) {
		t.Errorf("unscripted runner call: %s %s", name, strings.Join(args, " "))
		return nil, errors.New("unscripted")
	}}
}

// prFailReloadUnderATick presses r over a config that no longer loads, fires
// a poll tick while the reload is in flight and returns that tick's read,
// held, after the failed reload answered.
func prFailReloadUnderATick(t *testing.T, m *Model) prFetchMsg {
	t.Helper()
	pr := &m.workspace.pr
	prWriteConfigFile(t, "this is = = not toml")
	_, reload := m.handleKey(runeKey("r"))
	if reload == nil {
		t.Fatal("r started nothing")
	}
	_, tick := m.handleMsg(prTickMsg{gen: pr.gen})
	late := prMsgOf[prFetchMsg](t, tick)
	m.handleMsg(prMsgOf[prConfigMsg](t, reload))
	if !pr.cfgFailed || pr.poller != nil {
		t.Fatalf("test setup: the reload did not fail (failed %t)", pr.cfgFailed)
	}
	return late
}

func TestAFailedReloadUnderReadOnlyIsNeverUndoneByAnOldPollersRead(t *testing.T) {
	t.Setenv("PRR_READ_ONLY", "1")
	m := prLive(t, &prStubReader{res: prStubResult()}, prNoCalls(t), prTestConfig)
	if !m.workspace.pr.cfg.ReadOnly || m.workspace.pr.list.Visible() == 0 {
		t.Fatalf("test setup: read only %t, %d rows", m.workspace.pr.cfg.ReadOnly, m.workspace.pr.list.Visible())
	}
	m.handleMsg(prFailReloadUnderATick(t, m))
	preparedView(m)
	if n := m.workspace.pr.list.Visible(); n != 0 {
		t.Fatalf("the old poller's read put %d rows back after the reload failed", n)
	}
	if !m.prRowState().ReadOnly {
		t.Fatal("a failed config load turned read_only off")
	}
	if m.workspace.pr.reading != 0 || m.workspace.pr.inflight != 0 {
		t.Fatalf("the dropped read still counts: reading %d, clock %d", m.workspace.pr.reading, m.workspace.pr.inflight)
	}
}

func TestAFailedReloadLeavesEveryWriteKeyInert(t *testing.T) {
	m := prLive(t, &prStubReader{res: prStubResult()}, prNoCalls(t), prTestConfig)
	pr := &m.workspace.pr
	late := prFailReloadUnderATick(t, m)
	// Rows put back by any path, the zeroed config still writes nothing.
	pr.others, pr.own = late.res.Others, late.res.Own
	m.prSetData()
	preparedView(m)
	if pr.list.Visible() == 0 {
		t.Fatal("test setup: no rows")
	}
	if !m.prRowState().ReadOnly {
		t.Fatal("a failed config load left the write keys on")
	}
	footer := prFooterText(m)
	for _, key := range []string{"a approve", "x close", "m merge", "C request"} {
		if strings.Contains(footer, key) {
			t.Errorf("the footer offers %q after a failed load:\n%s", key, footer)
		}
	}
	for _, key := range []string{"a", "x", "m", "y"} {
		m.handleKey(runeKey(key))
	}
	if len(m.surfaces) != 0 {
		t.Fatalf("a write card opened after a failed load")
	}
}

func TestAWriteCardOpenWhenTheReloadFailsSendsNothing(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	prGoTo(t, rig.m, "1", 103)
	rig.press("x")
	card := prCard(t, rig.m)
	pr := &rig.m.workspace.pr
	pr.cfgFailed = true
	rig.pump(card.c.Run())
	if len(rig.argv()) != 0 {
		t.Fatalf("a write went out after a failed config load: %v", rig.argv())
	}
}

func TestAnOldPollersTargetedReadIsDropped(t *testing.T) {
	rig := newPrWriteRig(t, prNoQueue, nil)
	pr := &rig.m.workspace.pr
	prGoTo(t, rig.m, "1", 101)
	before := len(rig.rows())
	held := prMsgOf[prRereadMsg](t, rig.m.prRereadCmd(prTargetOf(pr.others[0].PR), false, true))
	rig.m.handleMsg(prConfigMsg{gen: pr.gen, seq: pr.cfgSeq, err: errors.New("bad config")})
	if len(rig.rows()) != 0 || before == 0 {
		t.Fatalf("test setup: %d rows before, %d after the failed load", before, len(rig.rows()))
	}
	rig.m.handleMsg(held)
	if n := len(rig.rows()); n != 0 {
		t.Fatalf("an old poller's targeted read put %d rows back", n)
	}
	if pr.inflight != 0 {
		t.Fatalf("the dropped read left the clock counting %d", pr.inflight)
	}
	pr.poller = refresh.NewPoller(rig.rd, rig.fake, prWriteCfg)
	pr.cfgFailed = false
	rig.m.handleMsg(held)
	if n := len(rig.rows()); n != 0 {
		t.Fatalf("a targeted read of a replaced poller put %d rows back", n)
	}
}

func TestAFailedConfigLoadLeavesThePopupsRerunKeysInert(t *testing.T) {
	rig := newChRig(t, chOK(chMixed()))
	rig.open()
	rig.key("f")
	rig.m.workspace.pr.cfgFailed = true
	rig.run(rig.send(chKey("y")))
	if len(rig.calls()) != 0 {
		t.Fatalf("a popup write went out after a failed config load: %v", rig.calls())
	}
	rig = newChRig(t, chOK(chMixed()))
	rig.m.workspace.pr.cfgFailed = true
	rig.open()
	if text := chText(rig.m); strings.Contains(text, "Re-run") {
		t.Errorf("the popup offers a re-run after a failed config load:\n%s", text)
	}
	rig.key("enter", "f", "r")
	if len(rig.m.surfaces) != 1 || len(rig.calls()) != 0 {
		t.Errorf("a re-run key after a failed config load did something: stack %d, calls %v", len(rig.m.surfaces), rig.calls())
	}
}
