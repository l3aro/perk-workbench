package app

import (
	"net/url"
	"strings"

	"github.com/l3aro/perk-workbench/internal/core"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

// connectionHistoryScope returns the stable history isolation key for one
// connection scope. Non-PostgreSQL products keep the historical profile-only
// scope. PostgreSQL cannot address another database from one session, so its
// history is isolated by both profile and actual database; switching back to
// a database therefore restores that database's history without mixing other
// databases on the same server.
func connectionHistoryScope(profileID, product, database string) string {
	if profileID == "" {
		return ""
	}
	if !strings.EqualFold(product, "PostgreSQL") || database == "" {
		return profileID
	}
	return profileID + ":" + database
}

// connectionProfileID returns the saved profile identity for the active
// connection. Tests and older construction paths may populate only
// connectionID; split off a PostgreSQL database suffix in that fallback.
func (m Model) connectionProfileID() string {
	if m.profileID != "" {
		return m.profileID
	}
	if profileID, _, ok := strings.Cut(m.connectionID, ":"); ok {
		return profileID
	}
	return m.connectionID
}

// postgresDatabaseForOpen resolves the actual PostgreSQL database for an
// open result. Schema objects carry the server-authoritative database name
// (essential when the target URL has a blank database), falling back to the
// target URL's dbname/database parameter or path only when no schema object
// identifies the connected database.
func postgresDatabaseForOpen(product string, objects []sharedsql.SchemaObject, target string) string {
	if !strings.EqualFold(product, "PostgreSQL") {
		return ""
	}
	for _, object := range objects {
		if object.Type == "schema" && object.Database != "" {
			return object.Database
		}
	}
	u, err := url.Parse(strings.TrimSpace(target))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" {
		return ""
	}
	params := u.Query()
	if name := params.Get("dbname"); name != "" {
		return name
	}
	if name := params.Get("database"); name != "" {
		return name
	}
	return strings.TrimLeft(u.Path, "/")
}

// clearPostgresDatabaseScope drops workspace drafts, query results, chat
// drafts, table structure/browse caches, and whole-schema caches when a
// PostgreSQL session switches databases. A failed switch never calls this,
// preserving the active database's workspace.
func (m *Model) clearPostgresDatabaseScope() {
	m.SelectedTable = ""
	m.WorkspaceTarget = core.WorkspaceTarget{}
	m.BrowsePage = 0
	m.browse.component.Loading = false
	m.browse.component.PageTag++
	m.clearTableWorkspace()

	// clearTableWorkspace clears structure columns and forms; also drop the
	// rendered structure/index/foreign-key table rows and cached metadata.
	m.schema.component.Reset()
	m.schema.component.Structure.Rows = nil
	m.schema.component.Structure.Indexes.SetRows(nil)
	m.schema.component.Structure.IndexRows = nil
	m.schema.component.Structure.IndexInfo = nil
	m.schema.component.Structure.IndexesFilter = ""
	m.schema.component.Structure.Filter = ""
	m.schema.component.Structure.ForeignKeys.SetRows(nil)
	m.schema.component.Structure.ForeignKeyRows = nil
	m.schema.component.Structure.ForeignKeyInfo = nil
	m.schema.component.Structure.ReferencingForeignKeyInfo = nil
	m.schema.component.Structure.ForeignKeysFilter = ""
	m.schema.component.Structure.DiagramDepth = 1
	m.schema.component.Structure.TableFiltering = false
	m.schema.component.Structure.TableFilterInput.SetValue("")
	m.schema.foreignKeysAll = nil
	m.schema.indexesAll = nil

	// A query still running against the previous database must not deliver
	// its result into the new database's workspace.
	if m.Running() {
		m.CancelQuery()
		_, _ = m.Workflow.FinishQuery()
	}
	// Query workspace draft, results, recall history, and query-log scope
	// are all database-bound.
	m.queryLog.reset()
	m.queryLog.resultsStatus = ""
	m.queryLog.resultsNumericColumns = nil
	m.queryLog.results.SetColumns(nil)
	m.layout.resultsColumn, m.layout.resultsOffset = 0, 0
	m.chat.nativeDrafts = nil
}
