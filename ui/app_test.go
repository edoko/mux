package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/lunemis/mux/tmux"
)

// tick마다 이전 호출 완료 여부와 무관하게 loadSessions를 다시 dispatch하면,
// 느린 호스트에서 tmux 명령이 무한 적체되어 서버(와 클라이언트 키 입력)가
// 굶는다. in-flight 플래그는 응답이 돌아와야만 풀린다.
func TestTickGuardsDuplicateSessionLoads(t *testing.T) {
	m := NewModel()

	updated, _ := m.Update(tickMsg(time.Time{}))
	m = updated.(Model)
	if !m.sessionsInFlight {
		t.Fatal("first tick should mark the session load in flight")
	}

	// Second tick while the load is still pending must keep the flag set
	// (and therefore skip a duplicate dispatch).
	updated, _ = m.Update(tickMsg(time.Time{}))
	m = updated.(Model)
	if !m.sessionsInFlight {
		t.Fatal("pending session load must stay in flight across ticks")
	}

	updated, _ = m.Update(sessionsLoadedMsg{})
	m = updated.(Model)
	if m.sessionsInFlight {
		t.Error("sessionsLoadedMsg should clear the in-flight flag")
	}
}

func TestPreviewAndTokenFlagsClearOnResponses(t *testing.T) {
	m := NewModel()
	m.previewInFlight = true
	m.tokenInFlight = true

	updated, _ := m.Update(previewLoadedMsg{})
	m = updated.(Model)
	if m.previewInFlight {
		t.Error("previewLoadedMsg should clear the in-flight flag")
	}

	updated, _ = m.Update(tokenUsageLoadedMsg{})
	m = updated.(Model)
	if m.tokenInFlight {
		t.Error("tokenUsageLoadedMsg should clear the in-flight flag")
	}
}

// mux 자신이 떠 있는 pane을 capture하면 직전 프레임이 preview에 되먹임되어
// 내용이 매 tick 달라지고, preview 패널 전체가 초당 2회 다시 그려진다 —
// SSH에서는 이 스트림만으로 클라이언트가 버벅인다. 자기 pane은 capture를
// 건너뛰고 placeholder를 보여준다.
func TestSelfPreviewSkipsCaptureAndRendersPlaceholder(t *testing.T) {
	m := NewModel()
	m.selfPaneID = "%7"
	m.width = 80
	m.height = 20

	updated, _ := m.Update(sessionsLoadedMsg{sessions: []tmux.Session{
		{Name: "work", ID: "$1", ActivePaneID: "%7"},
	}})
	m = updated.(Model)

	if cmd := m.refreshCurrentPreview(); cmd != nil {
		t.Error("capturing our own pane must be skipped")
	}
	if m.previewInFlight {
		t.Error("skipped capture must not mark the preview in flight")
	}
	if !strings.Contains(m.View(), "preview skipped") {
		t.Error("self-pane preview should render the placeholder text")
	}

	// A different pane behaves normally.
	m.selfPaneID = "%99"
	if cmd := m.refreshCurrentPreview(); cmd == nil {
		t.Error("non-self pane must still dispatch a capture")
	}
}

func TestSessionsLoadedClearsListWhenEmpty(t *testing.T) {
	m := NewModel()

	updated, _ := m.Update(sessionsLoadedMsg{sessions: []tmux.Session{{Name: "work"}}})
	m = updated.(Model)
	if len(m.items) != 1 {
		t.Fatalf("after loading one session: items = %d, want 1", len(m.items))
	}

	// Last session killed (or server gone): ListSessions returns (nil, nil).
	updated, _ = m.Update(sessionsLoadedMsg{sessions: nil, err: nil})
	m = updated.(Model)
	if len(m.sessions) != 0 {
		t.Errorf("sessions = %d, want 0 after empty load", len(m.sessions))
	}
	if len(m.items) != 0 {
		t.Errorf("items = %d, want 0 after empty load", len(m.items))
	}
}

// kill 실패는 사용자에게 보여야 하고, 직후 세션 목록이 정상 로드되어도
// 지워지면 안 된다 (키 입력으로만 닫힌다).
func TestKillErrorIsVisibleAndSurvivesReload(t *testing.T) {
	m := NewModel()
	m.width = 80
	m.height = 20

	updated, _ := m.Update(sessionsLoadedMsg{sessions: []tmux.Session{{Name: "work"}}})
	m = updated.(Model)

	updated, _ = m.Update(sessionKilledMsg{name: "work", err: errors.New("can't find session: work")})
	m = updated.(Model)
	if !strings.Contains(m.View(), "can't find session: work") {
		t.Error("kill error should be rendered in the main view")
	}

	// The follow-up successful reload must not wipe the message.
	updated, _ = m.Update(sessionsLoadedMsg{sessions: []tmux.Session{{Name: "work"}}})
	m = updated.(Model)
	if !strings.Contains(m.View(), "can't find session: work") {
		t.Error("kill error should survive a successful session reload")
	}

	// Any keypress dismisses it.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'j'}})
	m = updated.(Model)
	if strings.Contains(m.View(), "can't find session: work") {
		t.Error("kill error should clear on the next keypress")
	}
}

// 세션 이름에 . : $ = 가 들어가면 -t 타깃 문법과 충돌해 kill/capture가
// 실패하므로, 타깃은 항상 세션 ID($N)로 만들어야 한다.
func TestPreviewKeyForItemUsesSessionID(t *testing.T) {
	sess := &tmux.Session{Name: "work.dev", ID: "$5"}
	win := &tmux.Window{Index: 1}
	pane := &tmux.Pane{Index: 2}

	tests := []struct {
		item listItem
		want string
	}{
		{listItem{kind: itemSession, session: sess}, "$5"},
		{listItem{kind: itemWindow, session: sess, window: win}, "$5:1"},
		{listItem{kind: itemPane, session: sess, window: win, pane: pane}, "$5:1.2"},
	}
	for _, tt := range tests {
		got := previewKeyForItem(tt.item).target()
		if got != tt.want {
			t.Errorf("previewKeyForItem(%v).target() = %q, want %q", tt.item.kind, got, tt.want)
		}
	}
}

func TestSessionsLoadedKeepsListOnError(t *testing.T) {
	m := NewModel()

	updated, _ := m.Update(sessionsLoadedMsg{sessions: []tmux.Session{{Name: "work"}}})
	m = updated.(Model)

	// A transient listing failure must not wipe the visible list.
	updated, _ = m.Update(sessionsLoadedMsg{sessions: nil, err: errors.New("boom")})
	m = updated.(Model)
	if len(m.items) != 1 {
		t.Errorf("items = %d, want 1 preserved after load error", len(m.items))
	}
}
