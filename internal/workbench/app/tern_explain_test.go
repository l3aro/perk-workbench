package app

import (
	"context"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

func TestTernExplainRequestPublishesPlan(t *testing.T) {
	model := readyModel(t)
	stub := &explainStubService{Service: model.Database, options: func(string) []sharedsql.ExplainMode {
		return []sharedsql.ExplainMode{{ID: "plan", Label: "EXPLAIN"}}
	}, plan: func(request sharedsql.ExplainRequest) (sharedsql.ExplainPlan, error) {
		return sharedsql.ExplainPlan{
			Statement: "EXPLAIN " + request.Statement, Mode: request.Mode, RawFormat: "text", Raw: "plan raw",
			Nodes: []sharedsql.ExplainNode{{
				NodeType: "Seq Scan", Relation: "widgets", Category: sharedsql.ExplainCategoryTableScan,
			}},
		}, nil
	}}
	model.Database = stub
	ternTestSession(&model)
	reply := make(chan ternQueryReply, 1)
	updated, cmd := model.Update(ternExplainRequestMsg{
		session: model.ternSession, ctx: context.Background(), statement: "SELECT 1", mode: "plan", reply: reply,
	})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("tern explain did not start")
	}
	updated, _ = model.Update(ternTestExecuteQuery(cmd))
	model = updated.(Model)
	select {
	case result := <-reply:
		if result.err != nil {
			t.Fatalf("explain reply err = %v", result.err)
		}
		if result.snapshot.ExplainPlan == nil || result.snapshot.ExplainPlan.Mode != "plan" || len(result.snapshot.ExplainPlan.Nodes) != 1 {
			t.Fatalf("snapshot plan = %#v", result.snapshot.ExplainPlan)
		}
		if result.snapshot.ExplainPlan.Nodes[0].Relation != "widgets" {
			t.Fatalf("snapshot plan node = %#v", result.snapshot.ExplainPlan.Nodes[0])
		}
	default:
		t.Fatal("tern explain did not reply")
	}
	if len(model.queryLog.component.Entries) == 0 || model.queryLog.component.Entries[0].Statement != "SELECT 1" {
		t.Fatalf("query log = %#v", model.queryLog.component.Entries)
	}
}
