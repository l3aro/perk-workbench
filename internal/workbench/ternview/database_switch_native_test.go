package ternview

import (
	"context"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func databaseSwitchTestSnapshot(requests *[]ConnectionRequest, callback func(context.Context, ConnectionRequest)) Snapshot {
	schema := []SchemaItem{
		{Name: "employees", Database: "employees", Kind: "database"},
		{Name: "public", Database: "employees", Kind: "schema"},
		{Name: "public.employees", Database: "employees", Kind: "table"},
		{Name: "employers", Database: "employers", Kind: "database"},
	}
	return Snapshot{
		Product:    "PostgreSQL",
		Database:   "employees",
		Schema:     schema,
		Connection: &ConnectionSnapshot{Connected: true},
		ConnectionRequest: func(ctx context.Context, request ConnectionRequest) {
			if requests != nil {
				*requests = append(*requests, request)
			}
			callback(ctx, request)
		},
	}
}

func TestDatabaseSwitchUnloadedRootAndExplicitRequest(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	v := newViewer(databaseSwitchTestSnapshot(&requests, func(context.Context, ConnectionRequest) {}))
	list := v.schemaList()
	row := func(index int) ui.Item { return list.Children[index].(ui.Item) }
	if got := row(3).Value.String(); got != "unloaded" {
		t.Fatalf("noncurrent database value = %q, want unloaded", got)
	}
	if got := row(0).Value.String(); got != "(1)" {
		t.Fatalf("current database value = %q, want (1)", got)
	}
	v.focus, v.schemaRow = 1, 2
	if _, _ = v.input(ctx, nil, tern.Key{Name: "down"}); len(requests) != 0 {
		t.Fatal("selection movement switched database")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed {
		t.Fatal("enter on noncurrent database was ignored")
	}
	if len(requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(requests))
	}
	req := requests[0]
	if req.Action != "switch-database" || req.ProfileID != "" || req.Confirmed || req.RequestID != 1 {
		t.Fatalf("request = %#v", req)
	}
	if len(req.Values) != 1 || req.Values["database"] != "employers" {
		t.Fatalf("request values = %#v", req.Values)
	}
	if !v.databaseSwitchInFlight() {
		t.Fatal("switch was not pending immediately after request")
	}
	if _, _ = v.input(ctx, nil, tern.Key{Name: "x", Text: "x"}); len(requests) != 1 {
		t.Fatal("input while switching sent another request")
	}
}

func TestDatabaseSwitchButtonAndCurrentActions(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	v := newViewer(databaseSwitchTestSnapshot(&requests, func(context.Context, ConnectionRequest) {}))
	v.focus, v.schemaRow = 1, 3
	actions := v.schemaActions()
	found := false
	for _, action := range actions {
		button, ok := action.(ui.Button)
		if ok && button.Common.Key == "switch-database" {
			found = true
		}
		if ok && (button.Common.Key == "drop-database" || button.Common.Key == "rename-database") {
			t.Fatalf("current database offered %q", button.Common.Key)
		}
	}
	if !found {
		t.Fatal("noncurrent database root has no Switch database button")
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.switch-database"}); !changed || len(requests) != 1 {
		t.Fatalf("button request: changed=%t requests=%d", changed, len(requests))
	}

	v = newViewer(databaseSwitchTestSnapshot(&requests, func(context.Context, ConnectionRequest) {}))
	v.focus, v.schemaRow = 1, 0
	for _, action := range v.schemaActions() {
		if button, ok := action.(ui.Button); ok && (button.Common.Key == "switch-database" || button.Common.Key == "drop-database" || button.Common.Key == "rename-database") {
			t.Fatalf("current database offered %q", button.Common.Key)
		}
	}
	before := len(requests)
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || len(requests) != before {
		t.Fatalf("enter on current database: changed=%t requests=%d", changed, len(requests))
	}
}

func TestDatabaseSwitchDraftConfirmationAndFailureRecovery(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	v := newViewer(databaseSwitchTestSnapshot(&requests, func(context.Context, ConnectionRequest) {}))
	v.draft, v.cursor = []rune("select * from employees"), len("select * from employees")
	v.focus, v.schemaRow = 1, 3
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || len(requests) != 0 {
		t.Fatalf("draft switch skipped confirmation: changed=%t requests=%d", changed, len(requests))
	}
	if !v.databaseSwitch.confirming || v.focusTarget() != "" {
		t.Fatal("draft confirmation did not open or left text focus active")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed || v.databaseSwitch.confirming || string(v.draft) != "select * from employees" {
		t.Fatal("cancel lost the draft")
	}
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || len(requests) != 1 {
		t.Fatalf("confirm did not send switch: changed=%t requests=%d", changed, len(requests))
	}
	req := requests[0]
	next := v.snapshot
	next.Connection = &ConnectionSnapshot{Busy: false, RequestID: req.RequestID, Accepted: false, Message: "database switch failed: permission denied"}
	v.updateSnapshot(next)
	if v.databaseSwitchInFlight() {
		t.Fatal("failed switch stayed pending")
	}
	if string(v.draft) != "select * from employees" || v.message != "database switch failed: permission denied" {
		t.Fatalf("failed switch draft=%q message=%q", string(v.draft), v.message)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || !v.databaseSwitch.confirming {
		t.Fatal("failed switch did not allow retry")
	}
}

func TestDatabaseSwitchBusyBlocksUntilSuccessAck(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	v := newViewer(databaseSwitchTestSnapshot(&requests, func(context.Context, ConnectionRequest) {}))
	v.focus, v.schemaRow = 1, 3
	v.input(ctx, nil, tern.Key{Name: "enter"})
	req := requests[0]
	busy := v.snapshot
	busy.Connection = &ConnectionSnapshot{Connected: true, Busy: true, RequestID: req.RequestID, Accepted: true}
	v.updateSnapshot(busy)
	if !v.databaseSwitchInFlight() || v.focusTarget() != "" {
		t.Fatal("busy snapshot did not block interaction")
	}
	if _, _ = v.input(ctx, nil, &tern.Action{ID: "main.switch-database"}); len(requests) != 1 {
		t.Fatal("busy switch accepted another request")
	}
	success := v.snapshot
	success.Database = "employers"
	success.Connection = &ConnectionSnapshot{Connected: true, Busy: false, RequestID: req.RequestID, Accepted: true}
	v.updateSnapshot(success)
	if v.databaseSwitchInFlight() || len(v.draft) != 0 || v.message != "" {
		t.Fatalf("success did not settle: pending=%t draft=%q message=%q", v.databaseSwitchInFlight(), string(v.draft), v.message)
	}
}

func TestDatabaseSwitchGuardsActiveOperations(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name  string
		setup func(*viewer)
		want  string
	}{
		{"query", func(v *viewer) { v.cancel = func() {} }, "query is running"},
		{"query confirmation", func(v *viewer) { v.confirm = "delete from t" }, "query confirmation"},
		{"row write", func(v *viewer) { v.browseWrite = &browseWriteState{} }, "row write"},
		{"document", func(v *viewer) { v.document = &documentEditorState{} }, "document edit"},
		{"external editor", func(v *viewer) { v.externalEditor = make(chan externalEditResult, 1) }, "external editor"},
		{"schema form", func(v *viewer) { v.schemaForm = &schemaForm{} }, "schema change"},
		{"browse loading", func(v *viewer) { v.browseDone = make(chan browseResult, 1) }, "database operation"},
		{"chat", func(v *viewer) { v.snapshot.Chat.Busy = true }, "assistant"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []ConnectionRequest
			v := newViewer(databaseSwitchTestSnapshot(&requests, func(context.Context, ConnectionRequest) {}))
			v.focus, v.schemaRow = 1, 3
			tc.setup(v)
			if changed := v.requestDatabaseSwitch(ctx, "employers"); !changed {
				t.Fatal("blocked switch was not handled")
			}
			if len(requests) != 0 || v.databaseSwitch.confirming {
				t.Fatalf("blocked switch requested %d or confirmed %t", len(requests), v.databaseSwitch.confirming)
			}
			if !strings.Contains(strings.ToLower(v.message), tc.want) {
				t.Fatalf("message = %q, want %q", v.message, tc.want)
			}
		})
	}
}

func TestDatabaseSwitchDoubleClickActivatesRoot(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	v := newViewer(databaseSwitchTestSnapshot(&requests, func(context.Context, ConnectionRequest) {}))
	changed, _ := v.input(ctx, nil, &tern.Activate{ID: "main.schema", Item: "3"})
	if !changed || len(requests) != 1 || requests[0].Values["database"] != "employers" {
		t.Fatalf("double-click switch: changed=%t requests=%#v", changed, requests)
	}
	if v.schemaRow != 3 || !v.databaseSwitchInFlight() {
		t.Fatalf("double-click state: row=%d pending=%t", v.schemaRow, v.databaseSwitchInFlight())
	}

	// A schema child and the current database root keep their expand/collapse
	// behavior rather than requesting a connection change.
	var plain []ConnectionRequest
	current := newViewer(databaseSwitchTestSnapshot(&plain, func(context.Context, ConnectionRequest) {}))
	changed, _ = current.input(ctx, nil, &tern.Activate{ID: "main.schema", Item: "0"})
	if !changed || len(plain) != 0 {
		t.Fatalf("current database double-click: changed=%t requests=%d", changed, len(plain))
	}
	schemaChild := newViewer(databaseSwitchTestSnapshot(&plain, func(context.Context, ConnectionRequest) {}))
	changed, _ = schemaChild.input(ctx, nil, &tern.Activate{ID: "main.schema", Item: "1"})
	if !changed || len(plain) != 0 {
		t.Fatalf("schema double-click: changed=%t requests=%d", changed, len(plain))
	}

	// Double-clicking while a draft is unsaved opens the same confirmation
	// as Enter, without immediately dropping the draft or requesting a switch.
	draft := newViewer(databaseSwitchTestSnapshot(&plain, func(context.Context, ConnectionRequest) {}))
	draft.draft, draft.cursor = []rune("select 1"), len("select 1")
	if changed, _ := draft.input(ctx, nil, &tern.Activate{ID: "main.schema", Item: "3"}); !changed || !draft.databaseSwitch.confirming || len(plain) != 0 {
		t.Fatalf("draft double-click: changed=%t confirming=%t requests=%d", changed, draft.databaseSwitch.confirming, len(plain))
	}
}

func TestDatabaseSwitchSharesConnectionSequence(t *testing.T) {
	ctx := context.Background()
	var requests []ConnectionRequest
	v := newViewer(databaseSwitchTestSnapshot(&requests, func(context.Context, ConnectionRequest) {}))
	v.connection.sequence = 7
	v.focus, v.schemaRow = 1, 3
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if len(requests) != 1 || requests[0].RequestID != 8 {
		t.Fatalf("request id = %d, want 8", requests[0].RequestID)
	}
}
