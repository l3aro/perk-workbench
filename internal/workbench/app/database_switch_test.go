package app

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

func newDatabaseSwitchModel(t *testing.T) (Model, *closeTrackingService) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	oldService := &closeTrackingService{Service: &createDatabaseStub{}}
	model := New("", context.Background(), nil, false)
	model.State = stateReady
	model.Target = "postgres://alice:secret@db.example.test:5433/employees?sslmode=disable"
	model.connectionTarget = model.Target
	model.connectionPlugin = "postgres"
	model.databaseInfo = sharedsql.DatabaseInfo{Product: "PostgreSQL", Version: "16"}
	model.profileID = "profile-1"
	model.connectionID = "profile-1:employees"
	model.Database = oldService
	model.queryLog.path = filepath.Join(t.TempDir(), "data.db")
	model.notifications.path = filepath.Join(t.TempDir(), "notifications.db")
	_ = model.setSchemaObjects([]sharedsql.SchemaObject{
		{Database: "employees", Type: "database", Name: "employees"},
		{Database: "employees", Type: "schema", Name: "public"},
		{Database: "employees", Type: "table", Name: "public.people"},
		{Database: "employers", Type: "database", Name: "employers"},
	})
	model.ternRuntime = NewTernRuntime()
	session := &ternSessionState{
		id:           7,
		openTag:      model.openTag,
		connectionID: model.connectionID,
		ctx:          context.Background(),
		updates:      make(chan ternview.Snapshot, 8),
		chatRequests: make(chan ternChatDispatch, 4),
		cancel:       func() {},
		service:      oldService,
	}
	model.ternActive = session
	model.ternRuntime.active = session
	return model, oldService
}

func databaseSwitchRequest(requestID uint64, database string) ternview.ConnectionRequest {
	return ternview.ConnectionRequest{
		Action:    "switch-database",
		Values:    map[string]string{"database": database},
		RequestID: requestID,
	}
}

func TestTernDatabaseSwitch_successAcknowledgesBeforeRestartAndIsolatesScope(t *testing.T) {
	model, oldService := newDatabaseSwitchModel(t)
	model.queryLog.editor.setValue("select * from public.people")
	newService := &closeTrackingService{Service: &createDatabaseStub{}}
	var opened []string
	model.openDatabase = func(_ context.Context, pluginID, target string) (sharedsql.Opened, error) {
		opened = append(opened, pluginID+"|"+target)
		return sharedsql.Opened{
			Target:  target,
			Service: newService,
			Info:    sharedsql.DatabaseInfo{Product: "PostgreSQL", Version: "16"},
			Objects: []sharedsql.SchemaObject{
				{Database: "employers", Type: "database", Name: "employers"},
				{Database: "employers", Type: "schema", Name: "public"},
				{Database: "employers", Type: "table", Name: "public.jobs"},
				{Database: "employees", Type: "database", Name: "employees"},
			},
		}, nil
	}

	updated, command := model.ternConnectionRequest(ternConnectionRequestMsg{
		session: 7,
		ctx:     context.Background(),
		request: databaseSwitchRequest(1, "employers"),
	})
	model = updated.(Model)
	if command == nil {
		t.Fatal("switch request returned no command")
	}
	pending := model.ternConnectionSnapshot()
	if pending == nil || !pending.Busy || !pending.Accepted || pending.RequestID != 1 || pending.Open {
		t.Fatalf("pending connection snapshot = %#v", pending)
	}
	if !model.ternActive.databaseSwitchPending {
		t.Fatal("switch was not marked pending")
	}

	// A duplicate switch while the first is opening is ignored.
	duplicate, duplicateCmd := model.ternConnectionRequest(ternConnectionRequestMsg{
		session: 7,
		ctx:     context.Background(),
		request: databaseSwitchRequest(2, "employees"),
	})
	if duplicateCmd != nil || duplicate.(Model).ternActive.connectionRequestID != 1 {
		t.Fatal("duplicate switch while pending was accepted")
	}

	result := command()
	openedMessage, ok := result.(databaseOpenedMsg)
	if !ok {
		t.Fatalf("open result = %#v, want databaseOpenedMsg", result)
	}
	if openedMessage.err != nil || !openedMessage.reconnect {
		t.Fatalf("open result = %#v", openedMessage)
	}
	if len(opened) != 1 || opened[0] != "postgres|postgres://alice:secret@db.example.test:5433/employers?sslmode=disable" {
		t.Fatalf("opened targets = %#v", opened)
	}

	updated, _ = model.Update(openedMessage)
	model = updated.(Model)
	if model.ternActive == nil || model.ternActive.databaseSwitchPending || !model.ternActive.databaseSwitchSucceeded {
		t.Fatal("success did not settle the pending switch")
	}
	var ack ternview.Snapshot
	for len(model.ternActive.updates) > 0 {
		ack = <-model.ternActive.updates
	}
	if ack.Connection == nil || ack.Connection.Open || ack.Connection.Busy || !ack.Connection.Accepted || ack.Connection.RequestID != 1 {
		t.Fatalf("success acknowledgement = %#v", ack.Connection)
	}

	updated, _ = model.Update(ternSessionFinishedMsg{
		session:      7,
		draft:        "select * from public.people",
		initialDraft: "select * from public.people",
	})
	model = updated.(Model)
	if model.ternActive != nil {
		t.Fatal("session did not finish after switching")
	}
	if model.Target != "postgres://alice:secret@db.example.test:5433/employers?sslmode=disable" {
		t.Fatalf("target = %q", model.Target)
	}
	if model.connectionID != "profile-1:employers" || model.profileID != "profile-1" {
		t.Fatalf("scope = %q profile = %q", model.connectionID, model.profileID)
	}
	if model.Database != newService || !oldService.closed {
		t.Fatal("successful switch did not install the new service and close the old one")
	}
	if model.queryLog.editor.value != "" || len(model.queryLog.results.Rows()) != 0 {
		t.Fatalf("database switch kept old draft/results: %q", model.queryLog.editor.value)
	}
}

func TestTernDatabaseSwitch_failurePreservesDraftAndRedactsCredentials(t *testing.T) {
	model, oldService := newDatabaseSwitchModel(t)
	model.queryLog.editor.setValue("select * from public.people")
	model.openDatabase = func(_ context.Context, _, target string) (sharedsql.Opened, error) {
		return sharedsql.Opened{}, fmt.Errorf("permission denied for %s", target)
	}
	updated, command := model.ternConnectionRequest(ternConnectionRequestMsg{
		session: 7,
		ctx:     context.Background(),
		request: databaseSwitchRequest(1, "employers"),
	})
	model = updated.(Model)
	updated, _ = model.Update(command())
	model = updated.(Model)
	if model.ternActive.databaseSwitchPending || model.ternActive.databaseSwitchAccepted {
		t.Fatalf("failed switch state: pending=%t accepted=%t", model.ternActive.databaseSwitchPending, model.ternActive.databaseSwitchAccepted)
	}
	if model.ternActive.databaseSwitchMessage == "" || strings.Contains(model.ternActive.databaseSwitchMessage, "secret") {
		t.Fatalf("failure message = %q", model.ternActive.databaseSwitchMessage)
	}
	snap := model.ternConnectionSnapshot()
	if snap == nil || snap.Busy || snap.Accepted || snap.RequestID != 1 || snap.Message == "" || strings.Contains(snap.Message, "secret") {
		t.Fatalf("failure snapshot = %#v", snap)
	}
	if model.Database != oldService || oldService.closed || model.Target != "postgres://alice:secret@db.example.test:5433/employees?sslmode=disable" {
		t.Fatal("failed switch changed the active session")
	}
	if model.connectionID != "profile-1:employees" || model.profileID != "profile-1" {
		t.Fatalf("failed switch changed scope: %q/%q", model.connectionID, model.profileID)
	}
	if model.queryLog.editor.value != "select * from public.people" {
		t.Fatalf("failed switch lost draft: %q", model.queryLog.editor.value)
	}
	if model.ternActive.openTag != model.openTag {
		t.Fatalf("failed switch did not restore session openTag: %d != %d", model.ternActive.openTag, model.openTag)
	}
}

func TestTernDatabaseSwitch_rejectsUnknownCurrentAndBusyTargets(t *testing.T) {
	tests := []struct {
		name     string
		database string
		setup    func(*Model)
		want     string
	}{
		{name: "missing name", database: "", want: "Database name is required"},
		{name: "unknown", database: "missing", want: "not available"},
		{name: "current", database: "employees", want: "Already connected"},
		{
			name:     "running query",
			database: "employers",
			setup: func(model *Model) {
				if _, ok := model.Workflow.StartQuery(context.Background(), "select 1"); !ok {
					t.Fatal("could not start query")
				}
			},
			want: "query is running",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			model, _ := newDatabaseSwitchModel(t)
			if test.setup != nil {
				test.setup(&model)
			}
			updated, command := model.ternConnectionRequest(ternConnectionRequestMsg{
				session: 7,
				ctx:     context.Background(),
				request: databaseSwitchRequest(1, test.database),
			})
			model = updated.(Model)
			if command != nil {
				t.Fatal("rejected switch returned an open command")
			}
			snap := model.ternConnectionSnapshot()
			if snap == nil || snap.Busy || snap.Accepted || snap.RequestID != 1 || !strings.Contains(snap.Message, test.want) {
				t.Fatalf("rejection snapshot = %#v, want message containing %q", snap, test.want)
			}
			if model.Database == nil || model.Target == "" {
				t.Fatal("rejected switch changed active session")
			}
		})
	}
}

func TestPostgresTargetFor_preservesTLSAndEscapesDatabaseNames(t *testing.T) {
	model := New("", context.Background(), nil, false)
	model.Target = "postgres://alice:secret@db.example.test:5433/employees?sslmode=disable"
	for _, name := range []string{"employers", "my db", "evil?sslmode=require#frag", "a/b", "/leading"} {
		got := model.postgresTargetFor(name)
		parsed, err := url.Parse(got)
		if err != nil {
			t.Fatalf("target for %q = %q: %v", name, got, err)
		}
		if parsed.Scheme != "postgres" || parsed.Host != "db.example.test:5433" || parsed.User.Username() != "alice" {
			t.Fatalf("target for %q = %q", name, got)
		}
		if password, _ := parsed.User.Password(); password != "secret" {
			t.Fatalf("target for %q lost password: %q", name, got)
		}
		query := parsed.Query()
		if query.Get("sslmode") != "disable" || query.Get("database") != "" {
			t.Fatalf("target for %q changed query: %q", name, got)
		}
		if strings.HasPrefix(name, "/") {
			if query.Get("dbname") != name || parsed.Path != "" {
				t.Fatalf("leading-slash database target for %q = %q", name, got)
			}
		} else if parsed.Path != "/"+name {
			t.Fatalf("database target path for %q = %q", name, parsed.Path)
		}
	}
}

func TestTernDatabaseSwitch_rejectsNonPostgresAndOpenScreens(t *testing.T) {
	model, _ := newDatabaseSwitchModel(t)
	model.databaseInfo.Product = "MySQL"
	updated, command := model.ternConnectionRequest(ternConnectionRequestMsg{
		session: 7,
		ctx:     context.Background(),
		request: databaseSwitchRequest(1, "employers"),
	})
	model = updated.(Model)
	if command != nil || !strings.Contains(model.ternConnectionSnapshot().Message, "PostgreSQL") {
		t.Fatalf("non-postgres switch: command=%v snapshot=%#v", command, model.ternConnectionSnapshot())
	}

	model, _ = newDatabaseSwitchModel(t)
	model.openDatabase = func(context.Context, string, string) (sharedsql.Opened, error) {
		return sharedsql.Opened{}, errors.New("open")
	}
	model.ternActive.databaseSwitchRequestID = 99
	model.ternActive.databaseSwitchMessage = "old"
	updated, _ = model.ternConnectionRequest(ternConnectionRequestMsg{
		session: 7,
		ctx:     context.Background(),
		request: ternview.ConnectionRequest{Action: "open", RequestID: 1},
	})
	model = updated.(Model)
	if model.ternActive.databaseSwitchRequestID != 0 || model.ternActive.databaseSwitchMessage != "" {
		t.Fatal("opening the connection screen kept a stale switch acknowledgement")
	}
}
