package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/l3aro/perk-workbench/internal/core"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/browse"
	"github.com/l3aro/perk-workbench/internal/workbench/connection"
	"github.com/l3aro/perk-workbench/internal/workbench/schema"
)

func TestTunnelPlanRewritesTargetToLoopback(t *testing.T) {
	model := readyModel(t)
	form := &model.connection.component.Form
	form.Values.Plugin = "mysql"
	form.Values.Driver = driverMySQL
	form.Values.Host = "db.internal"
	form.Values.Port = "3306"
	form.Values.User = "alice"
	form.Values.Pass = "secret"
	form.Values.Target = "app"
	form.Values.MySQLTLS = mysqlTLSDisabled
	form.Values.Extras = map[string]string{
		connection.FieldSSHHost:     "bastion.example",
		connection.FieldSSHPort:     "2222",
		connection.FieldSSHUser:     "jump",
		connection.FieldSSHPassword: "jump-secret",
	}
	plan, err := model.tunnelPlanForForm()
	if err != nil {
		t.Fatal(err)
	}
	if plan == nil {
		t.Fatal("tunnel plan missing")
	}
	if plan.remoteHost != "db.internal" || plan.remotePort != "3306" {
		t.Fatalf("remote = %s:%s", plan.remoteHost, plan.remotePort)
	}
	if plan.config.Host != "bastion.example" || plan.config.Port != "2222" || plan.config.User != "jump" || plan.config.Password != "jump-secret" {
		t.Fatalf("ssh config = %#v", plan.config)
	}
	rewritten := plan.buildTarget("127.0.0.1", "4567")
	if !strings.HasPrefix(rewritten, "mysql:") {
		t.Fatalf("rewritten target = %q, want mysql prefix", rewritten)
	}
	dsn, err := mysql.ParseDSN(strings.TrimPrefix(rewritten, "mysql:"))
	if err != nil {
		t.Fatal(err)
	}
	if dsn.Addr != "127.0.0.1:4567" || dsn.User != "alice" || dsn.Passwd != "secret" || dsn.DBName != "app" {
		t.Fatalf("rewritten DSN = %#v", dsn)
	}
}

func TestTunnelPlanDisabledAndIncomplete(t *testing.T) {
	model := readyModel(t)
	plan, err := model.tunnelPlanForForm()
	if err != nil || plan != nil {
		t.Fatalf("empty extras = %#v, %v; want disabled", plan, err)
	}
	model.connection.component.Form.Values.Extras = map[string]string{connection.FieldSSHHost: "bastion", connection.FieldSSHUser: "jump"}
	if _, err := model.tunnelPlanForForm(); err == nil {
		t.Fatal("SSH config without credential did not fail")
	}
	model.connection.component.Form.Values.Extras = map[string]string{connection.FieldSSHUser: "jump"}
	if _, err := model.tunnelPlanForForm(); err == nil {
		t.Fatal("SSH settings without host did not fail")
	}
}

func TestUpdateOpenClosesSupersededAndFailedTunnels(t *testing.T) {
	model := New("", context.Background(), testOpen, false)
	model.openTag = 5

	closed := false
	superseded := &sshTunnelHandle{closer: func() error { closed = true; return nil }}
	updated, _ := model.updateOpen(databaseOpenedMsg{openTag: 4, tunnel: superseded})
	model = updated.(Model)
	if !closed {
		t.Fatal("superseded tunnel was not closed")
	}

	existing := &sshTunnelHandle{closer: func() error { return nil }}
	model.tunnel = existing
	failedClosed := false
	failedTunnel := &sshTunnelHandle{closer: func() error { failedClosed = true; return nil }}
	updated, _ = model.updateOpen(databaseOpenedMsg{openTag: model.openTag, err: errors.New("boom"), reconnect: true, tunnel: failedTunnel})
	model = updated.(Model)
	if !failedClosed {
		t.Fatal("failed open tunnel was not closed")
	}
	if model.tunnel != existing {
		t.Fatal("failed reconnect did not keep the existing tunnel")
	}
}

func TestSchemaDefinitionViewerAndLineage(t *testing.T) {
	model := readyModel(t)
	model = resizeModel(model, 120, 40)
	model.Focus, model.Tab = focusWorkspace, tabStructure
	model.WorkspaceTarget = core.WorkspaceTarget{Kind: core.WorkspaceTable, Table: "orders"}
	model.SelectedTable = "orders"
	model.schema.component.Objects = []sharedsql.SchemaObject{
		{Database: "main", Type: "table", Name: "orders"},
		{Database: "main", Type: "view", Name: "order_totals", Definition: "CREATE VIEW order_totals AS SELECT id, total FROM orders"},
	}
	model.schema.component.Structure.Columns = []sharedsql.ColumnInfo{{Name: "id"}, {Name: "total"}}
	view := model.schema.component.Objects[1]
	if cmd := model.openDefinitionViewer(view); cmd != nil {
		t.Fatalf("definition viewer returned unexpected command")
	}
	if model.browse.component.CellViewer == nil || !strings.Contains(model.browse.component.CellViewer.Content(), "CREATE VIEW order_totals") {
		t.Fatalf("definition viewer content = %#v", model.browse.component.CellViewer)
	}
	// Lineage scans the loaded definitions and reports the dependent view.
	_ = model.openLineageViewer()
	if model.browse.component.CellViewer == nil || !strings.Contains(model.browse.component.CellViewer.Content(), "order_totals") {
		t.Fatalf("lineage content = %#v", model.browse.component.CellViewer)
	}
	// Schema ObjectDefinitionRequested event opens the same viewer.
	updated, _ := model.Update(schema.ObjectDefinitionRequested{Object: view})
	model = updated.(Model)
	if model.browse.component.CellViewer == nil {
		t.Fatal("ObjectDefinitionRequested did not open the viewer")
	}
}

func TestSchemaDiffDoneDisplaysReport(t *testing.T) {
	model := readyModel(t)
	model = resizeModel(model, 120, 40)
	updated, cmd := model.updateSchemaDiffDone(schemaDiffDoneMsg{otherName: "staging"})
	model = updated.(Model)
	if cmd != nil {
		t.Fatalf("schema diff returned unexpected command")
	}
	if model.browse.component.CellViewer == nil || !strings.Contains(model.browse.component.CellViewer.Content(), "No schema differences") {
		t.Fatalf("schema diff viewer = %#v", model.browse.component.CellViewer)
	}
}

func TestBuildSchemaSnapshotReadsTablesViewsAndKeepsDefinitions(t *testing.T) {
	model := readyModel(t)
	model.appContext = context.Background()
	if _, err := model.Database.Execute(model.appContext, "CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)"); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Database.Execute(model.appContext, "CREATE VIEW item_names AS SELECT name FROM items"); err != nil {
		t.Fatal(err)
	}
	objects, err := model.Database.ListSchema(model.appContext)
	if err != nil {
		t.Fatal(err)
	}
	// The app test fixture service lists tables/views without definitions;
	// attach one to verify snapshot objects pass definitions through.
	for i := range objects {
		if objects[i].Name == "item_names" {
			objects[i].Definition = "CREATE VIEW item_names AS SELECT name FROM items"
		}
	}
	snapshot, err := buildSchemaSnapshot(model.appContext, model.Database, "SQLite", objects, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Tables["items"]) != 2 {
		t.Fatalf("items columns = %#v", snapshot.Tables["items"])
	}
	if snapshot.Tables["item_names"] == nil {
		t.Fatal("view columns missing from snapshot")
	}
	found := false
	for _, object := range snapshot.Objects {
		if object.Name == "item_names" && strings.Contains(object.Definition, "CREATE VIEW") {
			found = true
		}
	}
	if !found {
		t.Fatalf("view definition missing from snapshot objects: %#v", snapshot.Objects)
	}
}

func TestSchemaObjectByRef(t *testing.T) {
	model := readyModel(t)
	model.schema.component.Objects = []sharedsql.SchemaObject{
		{Database: "main", Type: "view", Name: "active_users", Definition: "CREATE VIEW active_users AS SELECT 1"},
		{Database: "other", Type: "trigger", Name: "audit"},
	}
	if object, ok := model.schemaObjectByRef("main", "active_users"); !ok || object.Type != "view" {
		t.Fatalf("lookup main/active_users = %#v, %v", object, ok)
	}
	if _, ok := model.schemaObjectByRef("main", "audit"); ok {
		t.Fatal("lookup ignored the database qualifier")
	}
}

func TestScopeObjectOpenForDefinitionPersistsViewer(t *testing.T) {
	model := readyModel(t)
	model = resizeModel(model, 120, 40)
	model.Focus, model.Tab = focusWorkspace, tabBrowse
	object := sharedsql.SchemaObject{Database: "main", Type: "trigger", Name: "audit_trigger", Definition: "CREATE TRIGGER audit_trigger AFTER INSERT ON t FOR EACH ROW SELECT 1"}
	updated, cmd := model.applyBrowseEvent(browse.ObjectOpenRequested{Object: object}, nil)
	model = updated.(Model)
	if cmd != nil {
		t.Fatalf("unexpected command: %v", cmd != nil)
	}
	if model.browse.component.CellViewer == nil || !strings.Contains(model.browse.component.CellViewer.Content(), "CREATE TRIGGER") {
		t.Fatalf("definition viewer not opened from scope object list: %#v", model.browse.component.CellViewer)
	}
}
