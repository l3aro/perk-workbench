package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/l3aro/perk-workbench/internal/core"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/profile"
	"github.com/l3aro/perk-workbench/third_party/bubbles/table"
)

// TestConnectionScope_postgresInitialBlankTargetMatchesReconnectAndSwitchBack
// guards stable PostgreSQL history isolation: an initial connection whose
// target URL leaves the database blank resolves the actual database from the
// schema objects, and reconnecting to that same database (or switching away
// and back) always produces the same profile+database scope.
func TestConnectionScope_postgresInitialBlankTargetMatchesReconnectAndSwitchBack(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := New("", context.Background(), testOpen, false)
	model.queryLog.path = filepath.Join(t.TempDir(), "data.db")
	model.connection.component.Form.Values.Driver = driverPostgreSQL
	model.connection.component.Form.Values.Plugin = "postgres"
	model.connection.component.Form.Values.Name = "PG"
	model.connection.component.Form.Values.Host = "db.example.test"
	model.connection.component.Form.Values.Port = "5432"
	model.connection.component.Form.Values.User = "alice"
	model.connection.component.Form.Values.Target = ""
	model.State, model.Target = stateOpening, "postgres://alice@db.example.test:5432/"

	opened := func(objects []sharedsql.SchemaObject) databaseOpenedMsg {
		return databaseOpenedMsg{
			pluginID:  "postgres",
			target:    "postgres://alice@db.example.test:5432/",
			service:   &createDatabaseStub{},
			info:      sharedsql.DatabaseInfo{Product: "PostgreSQL", Version: "16"},
			objects:   objects,
			openTag:   model.openTag,
			requested: model.Target,
		}
	}

	updated, _ := model.updateOpen(opened([]sharedsql.SchemaObject{
		{Database: "postgres", Type: "database", Name: "postgres"},
		{Database: "postgres", Type: "schema", Name: "public"},
	}))
	model = updated.(Model)
	if !profile.ValidID(model.profileID) || model.profileID == "" {
		t.Fatalf("profileID = %q, want a saved UUIDv7 profile", model.profileID)
	}
	initialScope := model.profileID + ":postgres"
	if model.connectionID != initialScope {
		t.Fatalf("initial scope = %q, want %q", model.connectionID, initialScope)
	}

	// Switch to another database on the same profile.
	profileID := model.profileID
	model.openTag++
	switchMsg := opened([]sharedsql.SchemaObject{
		{Database: "analytics", Type: "database", Name: "analytics"},
		{Database: "analytics", Type: "schema", Name: "public"},
	})
	switchMsg.reconnect = true
	switchMsg.target = "postgres://alice@db.example.test:5432/analytics"
	switchMsg.requested = switchMsg.target
	updated, _ = model.updateOpen(switchMsg)
	model = updated.(Model)
	if model.profileID != profileID {
		t.Fatalf("switch changed profile identity from %q to %q", profileID, model.profileID)
	}
	if got, want := model.connectionID, model.profileID+":analytics"; got != want {
		t.Fatalf("switched scope = %q, want %q", got, want)
	}

	// Switch back to the originally connected database: the scope must match
	// the initial blank-target open exactly.
	model.openTag++
	backMsg := opened([]sharedsql.SchemaObject{
		{Database: "postgres", Type: "database", Name: "postgres"},
		{Database: "postgres", Type: "schema", Name: "public"},
	})
	backMsg.reconnect = true
	backMsg.target = "postgres://alice@db.example.test:5432/postgres"
	backMsg.requested = backMsg.target
	updated, _ = model.updateOpen(backMsg)
	model = updated.(Model)
	if model.connectionID != initialScope {
		t.Fatalf("switch-back scope = %q, want initial scope %q", model.connectionID, initialScope)
	}
}

// TestConnectionScope_postgresSwitchClearsWorkspaceButFailurePreservesIt
// guards the database-switch transition: successful PostgreSQL switches drop
// drafts, query results, recall history, chat drafts, and table/schema
// caches; a failed switch leaves every piece of the active session intact.
func TestConnectionScope_postgresSwitchClearsWorkspaceButFailurePreservesIt(t *testing.T) {
	model := readyModel(t)
	model.Database = &createDatabaseStub{}
	model.Target = "postgres://alice@db.example.test:5432/main"
	model.databaseInfo = sharedsql.DatabaseInfo{Product: "PostgreSQL", Version: "16"}
	model.profileID = "profile-1"
	model.connectionID = "profile-1:main"
	_ = model.setSchemaObjects([]sharedsql.SchemaObject{
		{Database: "main", Type: "database", Name: "main"},
		{Database: "main", Type: "schema", Name: "public"},
		{Database: "main", Type: "table", Name: "public.accounts"},
	})
	model.SelectedTable, model.WorkspaceTarget = "public.accounts", core.WorkspaceTarget{
		Kind: core.WorkspaceTable, Database: "main", Schema: "public", Table: "accounts",
	}
	model.BrowsePage = 2
	model.queryLog.editor.setValue("SELECT secret")
	model.queryLog.history = []string{"SELECT old"}
	model.queryLog.historyIndex = 0
	model.setResults(sharedsql.Result{
		Columns: []string{"value"}, Rows: [][]*string{{stringPointer("old")}},
		UntruncatedRows: [][]*string{{stringPointer("old")}},
	})
	model.browse.component.Table.SetRows([]table.Row{{"old-row"}})
	model.browse.component.Result = sharedsql.Result{Columns: []string{"old"}}
	model.browse.component.Loading = true
	model.schema.component.Structure.Table.SetRows([]table.Row{{"old-col"}})
	model.schema.component.Structure.Columns = []sharedsql.ColumnInfo{{Name: "old"}}
	model.schema.foreignKeysAll = map[string][]sharedsql.ForeignKeyInfo{"old": nil}
	model.schema.indexesAll = map[string][]sharedsql.IndexInfo{"old": nil}
	model.chat.nativeDrafts = map[string]string{"conv": "draft"}

	// Failed switch: the active database workspace is untouched.
	model.openTag++
	model.reconnectPending = true
	updated, _ := model.updateOpen(databaseOpenedMsg{
		requested: "postgres://alice@db.example.test:5432/other",
		target:    "postgres://alice@db.example.test:5432/other",
		info:      sharedsql.DatabaseInfo{Product: "PostgreSQL"},
		reconnect: true,
		openTag:   model.openTag,
		err:       errors.New("boom"),
	})
	model = updated.(Model)
	if model.connectionID != "profile-1:main" || model.queryLog.editor.value != "SELECT secret" ||
		len(model.queryLog.results.Rows()) != 1 || len(model.queryLog.history) != 1 ||
		model.SelectedTable != "public.accounts" || len(model.browse.component.Table.Rows()) != 1 ||
		len(model.schema.component.Structure.Table.Rows()) != 1 || model.schema.foreignKeysAll == nil ||
		model.chat.nativeDrafts == nil {
		t.Fatal("failed database switch changed the active PostgreSQL workspace")
	}

	// Successful switch to another database clears all database-bound state.
	model.openTag++
	updated, _ = model.updateOpen(databaseOpenedMsg{
		requested: "postgres://alice@db.example.test:5432/other",
		target:    "postgres://alice@db.example.test:5432/other",
		service:   &createDatabaseStub{},
		info:      sharedsql.DatabaseInfo{Product: "PostgreSQL", Version: "16"},
		objects: []sharedsql.SchemaObject{
			{Database: "other", Type: "database", Name: "other"},
			{Database: "other", Type: "schema", Name: "public"},
		},
		reconnect: true,
		openTag:   model.openTag,
	})
	model = updated.(Model)
	if model.connectionID != "profile-1:other" || model.profileID != "profile-1" {
		t.Fatalf("scope = %q profile = %q, want profile-1:other for profile-1", model.connectionID, model.profileID)
	}
	if model.queryLog.editor.value != "" || len(model.queryLog.results.Rows()) != 0 ||
		model.queryLog.resultsRaw != nil || model.queryLog.resultsStatus != "" ||
		len(model.queryLog.history) != 0 || model.queryLog.historyIndex != -1 {
		t.Fatal("successful database switch kept the previous query workspace")
	}
	if model.chat.nativeDrafts != nil {
		t.Fatal("successful database switch kept native chat drafts")
	}
	if model.SelectedTable != "" || model.WorkspaceTarget.Kind != core.WorkspaceNone || model.BrowsePage != 0 {
		t.Fatalf("workspace target = %q/%v/%d, want cleared", model.SelectedTable, model.WorkspaceTarget, model.BrowsePage)
	}
	if len(model.browse.component.Table.Rows()) != 0 || len(model.browse.component.Result.Columns) != 0 ||
		model.browse.component.Loading || model.browse.component.Pending {
		t.Fatal("successful database switch kept cached browse table state")
	}
	if len(model.schema.component.Structure.Table.Rows()) != 0 ||
		len(model.schema.component.Structure.Columns) != 0 ||
		model.schema.foreignKeysAll != nil || model.schema.indexesAll != nil {
		t.Fatal("successful database switch kept cached schema/table state")
	}
}
