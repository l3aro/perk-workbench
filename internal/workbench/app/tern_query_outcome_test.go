package app

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/l3aro/perk-workbench/internal/database/plugin"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

type unknownOutcomeService struct {
	sharedsql.Service
	started chan struct{}
}

func (s *unknownOutcomeService) Execute(ctx context.Context, _ string) (sharedsql.Result, error) {
	close(s.started)
	<-ctx.Done()
	return sharedsql.Result{}, fmt.Errorf("%w: %w", plugin.ErrOutcomeUnknown, ctx.Err())
}

func TestTernCanceledQueryPreservesUnknownOutcome(t *testing.T) {
	model := readyModel(t)
	service := &unknownOutcomeService{Service: model.Database, started: make(chan struct{})}
	model.Database = service
	model.serviceGeneration = 42
	ternTestSession(&model)
	ctx, cancel := context.WithCancel(context.Background())
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternQueryRequestMsg{session: model.ternSession, ctx: ctx, statement: "INSERT INTO test VALUES (1)", confirmed: true, reply: reply})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("query was not started")
	}
	<-service.started
	cancel()
	updated, _ = model.Update(ternTestExecuteQuery(cmd))
	model = updated.(Model)
	select {
	case result := <-reply:
		if !errors.Is(result.err, plugin.ErrOutcomeUnknown) {
			t.Fatalf("lost unknown outcome: %v", result.err)
		}
		if len(result.snapshot.QueryLog) != 1 {
			t.Fatalf("missing query log: %#v", result.snapshot.QueryLog)
		}
		entry := result.snapshot.QueryLog[0]
		if entry.Status != "failed" || entry.Replayable || entry.DirectReplay {
			t.Fatalf("unknown outcome was offered for replay: %#v", entry)
		}
	default:
		t.Fatal("query did not reply")
	}
}
