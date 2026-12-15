package app

import (
	"context"
	"strings"
	"testing"

	"github.com/l3aro/perk-workbench/internal/ai"
	"github.com/l3aro/perk-workbench/internal/workbench/chat"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func nativeChatModel(t *testing.T, client chat.Client) Model {
	t.Helper()
	m := New("", context.Background(), nil, false)
	m.State = stateReady
	m.SetAI(client, nil)
	m.applyLayout(140, 32)
	m.ternRuntime = NewTernRuntime()
	m.ternActive = &ternSessionState{id: 7, openTag: m.openTag, connectionID: m.connectionID, ctx: context.Background(), updates: make(chan ternview.Snapshot, 1), cancel: func() {}}
	m.ternRuntime.active = m.ternActive
	return m
}

func nativeChatAction(m Model, session uint64, action ternview.ChatRequest) (Model, tea.Cmd) {
	updated, cmd := m.ternChatRequest(ternChatRequestMsg{session: session, ctx: context.Background(), request: action})
	return updated.(Model), cmd
}

func TestNativeChatStreamAndCancel(t *testing.T) {
	m := nativeChatModel(t, fakeChatClient{})
	m, cmd := nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "help"})
	if snap := m.ternChatSnapshot(); !snap.Busy || len(snap.Messages) != 1 || snap.Messages[0].Content != "help" {
		t.Fatalf("initial snapshot: %+v", snap)
	}
	m, cmd = resolveChatCommand(m, cmd)
	if snap := m.ternChatSnapshot(); snap.Streaming != "Add " || !snap.Busy {
		t.Fatalf("streaming snapshot: %+v", snap)
	}
	oldGen := m.chat.component.ActiveRun().Gen
	oldRunID := m.ternChatSnapshot().RunID
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "cancel", RunID: oldRunID})
	if snap := m.ternChatSnapshot(); snap.Busy || snap.Streaming != "" {
		t.Fatalf("cancel snapshot: %+v", snap)
	}
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "again", RunID: oldRunID})
	updated, _ := m.Update(chat.StreamMsg{ConversationID: m.chat.component.ActiveID, Gen: oldGen, Delta: "stale"})
	m = updated.(Model)
	if snap := m.ternChatSnapshot(); !snap.Busy || snap.Streaming != "" {
		t.Fatalf("stale stream changed new turn: %+v", snap)
	}
	_ = cmd
}

func TestNativeChatSnapshotExposesSlashCommandState(t *testing.T) {
	m := nativeChatModel(t, fakeChatClient{})
	m.chat.component.YoloWrites = true
	m.chat.component.ShareResults = true
	snapshot := m.ternChatSnapshot()
	if !snapshot.YoloWrites || !snapshot.ShareResults {
		t.Fatalf("slash state snapshot = %+v", snapshot)
	}
}

func TestNativeChatRejectedSendKeepsDraft(t *testing.T) {
	m := nativeChatModel(t, fakeChatClient{})
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "draft", Text: "keep me"})
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "keep me", ConversationID: "stale", RequestID: 42})
	snapshot := m.ternChatSnapshot()
	if snapshot.SendRequestID != 42 || snapshot.SendAccepted || snapshot.SendError == "" || snapshot.Drafts[""] != "keep me" || snapshot.Busy {
		t.Fatalf("rejected send did not preserve draft: %+v", snapshot)
	}
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "keep me", RequestID: 43})
	snapshot = m.ternChatSnapshot()
	if snapshot.SendRequestID != 43 || !snapshot.SendAccepted || snapshot.Drafts[""] != "" || !snapshot.Busy {
		t.Fatalf("accepted send did not clear draft: %+v", snapshot)
	}
}

func TestNativeChatStaleSession(t *testing.T) {
	m := nativeChatModel(t, fakeChatClient{})
	m, _ = nativeChatAction(m, 6, ternview.ChatRequest{Action: "send", Text: "old"})
	if snap := m.ternChatSnapshot(); snap.Busy || len(snap.Messages) != 0 {
		t.Fatalf("stale session changed chat: %+v", snap)
	}
	m.openTag++
	m, _ = nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "wrong connection"})
	if snap := m.ternChatSnapshot(); snap.Busy || len(snap.Messages) != 0 {
		t.Fatalf("stale connection changed chat: %+v", snap)
	}
}

func TestNativeChatWriteApproval(t *testing.T) {
	ctx := context.Background()
	service, err := openTestSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if _, err := service.Execute(ctx, "CREATE TABLE test (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	client := &toolWriteClient{firstCalls: []ai.ToolCall{{ID: "write-1", Name: "sql_write", Input: map[string]any{"query": "INSERT INTO test VALUES ('approved')"}}}}
	m := nativeChatModel(t, client)
	m.Database = service
	m.databaseInfo = service.Info()
	m.Target = "postgres://alice:secret@example.test/private"
	m.chat.component.Executor = chatExecutor{service: service}
	m, cmd := nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "insert"})
	for i := 0; i < 5 && m.ternChatSnapshot().Approval == nil && cmd != nil; i++ {
		m, cmd = resolveChatCommand(m, cmd)
	}
	approval := m.ternChatSnapshot().Approval
	if approval == nil || approval.Target == "" {
		t.Fatal("write was not presented with its target")
	}
	if strings.Contains(approval.Target, "secret") || strings.Contains(approval.Target, "alice") {
		t.Fatalf("approval target exposed credentials: %q", approval.Target)
	}
	pending := m.chatPendingWrite(m.chat.component.ActiveRun().Gen)
	statement := pending.Statement
	pending.Statement = "INSERT INTO test VALUES ('other')"
	m, ignored := nativeChatAction(m, 7, ternview.ChatRequest{Action: "approve", ID: approval.ID})
	if ignored != nil || m.ternChatSnapshot().Approval == nil {
		t.Fatal("approval accepted after statement changed")
	}
	pending.Statement = statement
	product := m.databaseInfo.Product
	m.databaseInfo.Product = "different database"
	m, ignored = nativeChatAction(m, 7, ternview.ChatRequest{Action: "approve", ID: approval.ID})
	if ignored != nil || m.ternChatSnapshot().Approval == nil {
		t.Fatal("approval accepted after target changed")
	}
	m.databaseInfo.Product = product
	run := m.chat.component.ActiveRun()
	conversationID := run.ConversationID
	run.ConversationID = "different conversation"
	m, ignored = nativeChatAction(m, 7, ternview.ChatRequest{Action: "approve", ID: approval.ID})
	if ignored != nil || m.ternChatSnapshot().Approval == nil {
		t.Fatal("approval accepted after conversation changed")
	}
	run.ConversationID = conversationID
	m, ignored = nativeChatAction(m, 7, ternview.ChatRequest{Action: "approve", ID: "stale"})
	if ignored != nil || m.ternChatSnapshot().Approval == nil {
		t.Fatal("stale approval accepted")
	}
	result, err := service.ExecuteReadOnly(ctx, "SELECT count(*) FROM test")
	if err != nil || *result.Rows[0][0] != "0" {
		t.Fatalf("write ran before approval: %v %v", result, err)
	}
	m, cmd = nativeChatAction(m, 7, ternview.ChatRequest{Action: "approve", ID: approval.ID})
	if cmd == nil {
		t.Fatal("approval did not start write")
	}
	m, cmd = resolveChatCommand(m, cmd)
	m = driveToolRoundToCompletion(t, m, cmd)
	result, err = service.ExecuteReadOnly(ctx, "SELECT count(*) FROM test")
	if err != nil || *result.Rows[0][0] != "1" {
		t.Fatalf("approved write missing: %v %v", result, err)
	}
}
