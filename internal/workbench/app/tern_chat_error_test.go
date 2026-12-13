package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/l3aro/perk-workbench/internal/ai"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

type failingNativeChatClient struct{ fakeChatClient }

func (failingNativeChatClient) ChatStream(context.Context, ai.Request) (<-chan ai.StreamEvent, error) {
	return nil, errors.New("provider unavailable")
}

func TestNativeChatProviderError(t *testing.T) {
	m := nativeChatModel(t, failingNativeChatClient{})
	m, cmd := nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "hello"})
	m, _ = resolveChatCommand(m, cmd)
	snap := m.ternChatSnapshot()
	if snap.Busy || !strings.Contains(snap.Error, "provider unavailable") {
		t.Fatalf("provider error snapshot: %+v", snap)
	}
}

func TestNativeChatRejectWrite(t *testing.T) {
	ctx := context.Background()
	service, err := openTestSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	if _, err := service.Execute(ctx, "CREATE TABLE test (value TEXT)"); err != nil {
		t.Fatal(err)
	}
	client := &toolWriteClient{firstCalls: []ai.ToolCall{{ID: "write-1", Name: "sql_write", Input: map[string]any{"query": "INSERT INTO test VALUES ('rejected')"}}}}
	m := nativeChatModel(t, client)
	m.Database = service
	m.databaseInfo = service.Info()
	m.chat.component.Executor = chatExecutor{service: service}
	m, cmd := nativeChatAction(m, 7, ternview.ChatRequest{Action: "send", Text: "insert"})
	for i := 0; i < 5 && m.ternChatSnapshot().Approval == nil && cmd != nil; i++ {
		m, cmd = resolveChatCommand(m, cmd)
	}
	approval := m.ternChatSnapshot().Approval
	if approval == nil {
		t.Fatal("write was not presented for approval")
	}
	m, cmd = nativeChatAction(m, 7, ternview.ChatRequest{Action: "reject", ID: approval.ID})
	if cmd == nil {
		t.Fatal("rejection did not reach the chat workflow")
	}
	m, _ = resolveChatCommand(m, cmd)
	result, err := service.ExecuteReadOnly(ctx, "SELECT count(*) FROM test")
	if err != nil || *result.Rows[0][0] != "0" {
		t.Fatalf("rejected write executed: %v %v", result, err)
	}
	if m.ternChatSnapshot().Busy {
		t.Fatal("rejected turn still busy")
	}
}
