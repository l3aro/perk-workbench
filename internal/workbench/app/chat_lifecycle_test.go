package app

import (
	"context"
	"testing"
	"time"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/chat"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

type blockingChatService struct {
	sharedsql.Service
	started  chan struct{}
	canceled chan struct{}
	release  chan struct{}
	closed   chan struct{}
}

func (s *blockingChatService) execute(ctx context.Context) (sharedsql.Result, error) {
	close(s.started)
	<-ctx.Done()
	close(s.canceled)
	<-s.release
	return sharedsql.Result{}, ctx.Err()
}
func (s *blockingChatService) Execute(ctx context.Context, _ string) (sharedsql.Result, error) {
	return s.execute(ctx)
}
func (s *blockingChatService) ExecuteReadOnly(ctx context.Context, _ string) (sharedsql.Result, error) {
	return s.execute(ctx)
}
func (s *blockingChatService) Close() error { close(s.closed); return nil }

func TestChatConcurrentApprovals(t *testing.T) {
	m := New("", context.Background(), nil, false)
	for i, id := range []string{"one", "two", "three"} {
		gen := int64(i + 1)
		m.chat.component.Runs[id] = &chat.Run{Gen: gen, Loading: true, PendingWrite: &chat.PendingWrite{Generation: gen}, RoundState: &chat.ToolRoundState{ToolDeadline: time.Now().Add(time.Minute)}}
		updated, _ := m.applyChatEvent(chat.ConfirmationRequested{Generation: gen, Statement: id}, nil)
		m = updated.(Model)
	}
	if p := m.chatPendingWrite(1); p == nil || p.Statement != "one" {
		t.Fatal("first approval lost")
	}
	if p := m.chatPendingWrite(2); p == nil || p.Statement != "two" {
		t.Fatal("second approval lost")
	}
	if p := m.chatTakePendingWrite(2); p == nil || p.Statement != "two" {
		t.Fatal("cannot resolve queued approval")
	}
	if m.chat.writePending == nil || m.chat.writePending.Generation != 1 {
		t.Fatal("resolving queued approval changed active dialog")
	}
	if p := m.chatTakePendingWrite(1); p == nil || p.Statement != "one" {
		t.Fatal("cannot resolve first approval")
	}
	if m.chat.writePending == nil || m.chat.writePending.Generation != 3 || m.chat.writeConfirmation == nil {
		t.Fatal("next approval not presented")
	}
	if p := m.chatTakePendingWrite(3); p == nil || p.Statement != "three" {
		t.Fatal("cannot resolve next approval")
	}
	if m.chat.writeConfirmation != nil {
		t.Fatal("dialog remains after approvals")
	}
}

func TestChatWorkersJoinBeforeDisconnectAndShutdown(t *testing.T) {
	for _, shutdown := range []bool{false, true} {
		for _, write := range []bool{false, true} {
			t.Run(map[bool]string{false: "disconnect", true: "shutdown"}[shutdown]+"/"+map[bool]string{false: "read", true: "write"}[write], func(t *testing.T) {
				s := &blockingChatService{started: make(chan struct{}), canceled: make(chan struct{}), release: make(chan struct{}), closed: make(chan struct{})}
				m := New("", context.Background(), nil, false)
				m.Database = s
				m.chat.workers = newChatDBWorkers()
				workers := m.chat.workers
				runtime := NewTernRuntime()
				runtime.chatWorkers = m.chat.workers
				done := make(chan struct{})
				var writeCommand func() tea.Msg
				if write {
					m.chat.component.YoloWrites = true
					m.chat.component.Runs["run"] = &chat.Run{Gen: 1, Loading: true, RoundState: &chat.ToolRoundState{ChatContext: context.Background()}}
					updated, cmd := m.applyChatEvent(chat.ConfirmationRequested{Generation: 1, Statement: "write"}, nil)
					m = updated.(Model)
					writeCommand = cmd
				}
				go func() {
					defer close(done)
					if write {
						writeCommand()
					} else {
						_, _ = (chatExecutor{service: s, workers: workers}).ExecuteReadOnly(context.Background(), "read")
					}
				}()
				<-s.started
				stopped := make(chan struct{})
				go func() {
					if shutdown {
						runtime.Wait()
						_ = s.Close()
					} else {
						m.disconnect()
					}
					close(stopped)
				}()
				<-s.canceled
				select {
				case <-s.closed:
					t.Fatal("service closed before driver returned")
				default:
				}
				close(s.release)
				<-done
				<-stopped
				select {
				case <-s.closed:
				default:
					t.Fatal("service not closed")
				}
			})
		}
	}
}
