package app

import (
	"context"
	"testing"
	"time"

	"github.com/l3aro/perk-workbench/internal/ai"
	"github.com/l3aro/perk-workbench/internal/workbench/chat"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

func TestNativeQueuedApprovalExecutesOnlyApprovedStatement(t *testing.T) {
	ctx := context.Background()
	service, err := openTestSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if _, err := service.Execute(ctx, "CREATE TABLE test (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	m := nativeChatModel(t, fakeChatClient{})
	m.Database, m.databaseInfo = service, service.Info()
	deadline := time.Now().Add(time.Minute)
	first := "INSERT INTO test VALUES ('first')"
	approved := "INSERT INTO test VALUES ('approved')"
	unapproved := "INSERT INTO test VALUES ('unapproved')"
	m.chat.writePending = &chat.WriteRequest{Generation: 1, Statement: first, Deadline: deadline}
	m.chat.writeQueue = []chat.WriteRequest{{Generation: 2, Statement: approved, Deadline: deadline}, {Generation: 3, Statement: unapproved, Deadline: deadline}}
	m.chat.component.ActiveID = "two"
	m.chat.component.Runs["two"] = &chat.Run{ConversationID: "two", Gen: 2, Loading: true,
		RoundState:   &chat.ToolRoundState{Gen: 2, ChatContext: ctx},
		PendingWrite: &chat.PendingWrite{Generation: 2, Statement: approved, Call: ai.ToolCall{ID: "second", Name: "sql_write"}},
	}
	approval := m.ternChatSnapshot().Approval
	if approval == nil {
		t.Fatal("queued write approval missing")
	}
	m, cmd := nativeChatAction(m, 7, ternview.ChatRequest{Action: "approve", ID: approval.ID})
	if cmd == nil {
		t.Fatal("approved write did not start")
	}
	result, ok := cmd().(chat.WriteResultMsg)
	if !ok || result.Gen != 2 || result.Err != "" {
		t.Fatalf("write result: %#v", result)
	}
	rows, err := service.ExecuteReadOnly(ctx, "SELECT value FROM test")
	if err != nil || len(rows.Rows) != 1 || *rows.Rows[0][0] != "approved" {
		t.Fatalf("wrong write executed: %#v, %v", rows, err)
	}
	if pending := m.chatPendingWrite(3); pending == nil || pending.Statement != unapproved {
		t.Fatal("other write no longer awaits approval")
	}
}
