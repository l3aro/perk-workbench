package chat

import (
	"context"
	"testing"

	"github.com/l3aro/perk-workbench/internal/ai"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

type blockedAssistantHistory struct {
	History
	started chan struct{}
	release chan struct{}
	users   chan struct{}
}

func (h *blockedAssistantHistory) AppendMessage(_ context.Context, _, _ string, message ai.Message) error {
	if message.Role == ai.RoleAssistant {
		close(h.started)
		<-h.release
	} else if message.Role == ai.RoleUser {
		h.users <- struct{}{}
	}
	return nil
}

type orderingClient struct{ Client }

func (orderingClient) AgentForPrompt(string) string { return "assistant" }

func TestNextTurnWaitsForAssistantHistory(t *testing.T) {
	history := &blockedAssistantHistory{started: make(chan struct{}), release: make(chan struct{}), users: make(chan struct{}, 1)}
	defer close(history.release)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cm := New()
	cm.SetAI(orderingClient{}, history)
	cm.SetContext(ctx)
	cm.ActiveID = "conversation"
	cm.Runs[cm.ActiveID] = &Run{ConversationID: cm.ActiveID, ConnectionID: "scope", Gen: 1, Loading: true, StreamBuffer: "first answer"}
	cm.NextGen = 2
	cm, _, persist := cm.Update(StreamMsg{ConversationID: cm.ActiveID, Gen: 1, Done: true}, uikit.Layout{}, nil, Context{ConnectionID: "scope"})
	if persist == nil {
		t.Fatal("assistant answer was not persisted")
	}
	<-history.started
	cm.Input.SetValue("next question")
	_, _, command := cm.StartChat(Context{ConnectionID: "scope"})
	batch, ok := command().(tea.BatchMsg)
	if !ok || len(batch) == 0 {
		t.Fatal("missing turn command")
	}
	cancel()
	message := batch[0]()
	if stream, ok := message.(StreamMsg); !ok || stream.Err == nil {
		t.Fatalf("canceled waiting turn = %#v", message)
	}
	select {
	case <-history.users:
		t.Fatal("next user message persisted before the previous assistant answer")
	default:
	}
}
