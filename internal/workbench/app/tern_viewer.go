package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/l3aro/perk-workbench/internal/lineage"
	"github.com/l3aro/perk-workbench/internal/log"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/browse"
	"github.com/l3aro/perk-workbench/internal/workbench/diagram"
	"github.com/l3aro/perk-workbench/internal/workbench/notification"
	"github.com/l3aro/perk-workbench/internal/workbench/schema"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func ternDiagramTableName(item ternview.SchemaItem) string {
	name := item.Name
	if item.Database != "" && item.Database != name && !strings.Contains(name, ".") {
		return item.Database + "." + name
	}
	return name
}

func ternDisplay(value string) string {
	display := sharedsql.SanitizeDisplay(value, 300)
	if utf8.RuneCountInString(display) > 300 {
		n := 0
		for offset := range display {
			if n == 299 {
				return display[:offset] + "…"
			}
			n++
		}
	}
	return display
}

func ternBrowser(service sharedsql.Service, info sharedsql.DatabaseInfo, readOnly bool, capabilities sharedsql.WriteCapabilities) ternview.BrowseFunc {
	if service == nil {
		return nil
	}
	naming := schema.Model{}
	schemaSnapshot := schema.Snapshot{Database: info}
	return func(ctx context.Context, item ternview.SchemaItem, options sharedsql.BrowseOptions) (ternview.Snapshot, bool, error) {
		switch item.Kind {
		case "table", "view", "collection":
		default:
			return ternview.Snapshot{}, false, fmt.Errorf("cannot browse schema object of kind %q", item.Kind)
		}
		if strings.TrimSpace(item.Name) == "" || options.Offset < 0 || options.Limit < 1 || options.Limit > sharedsql.MaxRows {
			return ternview.Snapshot{}, false, errors.New("invalid browse request")
		}
		if err := ctx.Err(); err != nil {
			return ternview.Snapshot{}, false, err
		}
		target := naming.TableName(schema.Item{Name: item.Name, Database: item.Database}, schemaSnapshot)
		writeInfo := &ternview.BrowseWriteInfo{Enabled: capabilities.RowWriter && !readOnly, ReadOnly: readOnly}
		if readOnly {
			writeInfo.Reason = "connection is read-only"
		} else if !capabilities.RowWriter {
			writeInfo.Reason = "row editing is not supported by " + info.Product
		}
		var infoColumns []sharedsql.ColumnInfo
		if capabilities.RowWriter && !readOnly {
			columns, err := service.TableInfo(ctx, target)
			if err != nil {
				writeInfo.Enabled = false
				writeInfo.Reason = err.Error()
			} else {
				infoColumns = columns
				writeInfo.Columns = make([]ternview.BrowseColumn, len(columns))
				for i, column := range columns {
					writeInfo.Columns[i] = ternview.BrowseColumn{Name: column.Name, Type: column.Type, Nullable: column.Nullable, PrimaryKey: column.PrimaryKey}
				}
				// Typed identities (and plugin row keys) exist only when the
				// browse statement asks for the display columns explicitly.
				if len(options.Columns) == 0 {
					options.Columns = make([]string, len(columns))
					for i, column := range columns {
						options.Columns[i] = column.Name
					}
				}
			}
		}
		result, err := service.BrowseTable(ctx, target, options)
		if err != nil {
			return ternview.Snapshot{}, false, err
		}
		if err := ctx.Err(); err != nil {
			return ternview.Snapshot{}, false, err
		}
		snapshot := ternview.Snapshot{Columns: result.Columns, BrowseWriteInfo: writeInfo}
		rows := result.Rows[:min(len(result.Rows), options.Limit)]
		snapshot.RawRows = result.UntruncatedRows[:min(len(result.UntruncatedRows), len(rows))]
		for _, row := range rows {
			cells := make([]string, len(row))
			nulls := make([]bool, len(row))
			for i, value := range row {
				nulls[i] = value == nil
				if value != nil {
					cells[i] = ternDisplay(*value)
				}
			}
			snapshot.Rows = append(snapshot.Rows, cells)
			snapshot.Nulls = append(snapshot.Nulls, nulls)
		}
		if writeInfo.Enabled {
			snapshot.BrowseKeys = make([]ternview.BrowseRowKey, len(rows))
			for i := range rows {
				raw, primary, err := browse.PrepareWriteRow(result, i, infoColumns)
				if err != nil {
					continue
				}
				key, err := browse.WriteKeyValues(result, i, raw, primary)
				if err != nil {
					continue
				}
				snapshot.BrowseKeys[i] = key
			}
		}
		if capabilities.Document != nil {
			snapshot.Document = capabilities.Document
			snapshot.DocumentIDs = append([]sharedsql.DocumentPayload(nil), result.DocumentIDs...)
			reader, canRead := service.(sharedsql.DocumentReader)
			writer, canWrite := service.(sharedsql.DocumentWriter)
			if canRead {
				snapshot.DocumentRead = func(ctx context.Context, item ternview.SchemaItem, identity sharedsql.DocumentPayload) (sharedsql.DocumentPayload, error) {
					return reader.ReadDocument(ctx, item.Name, identity)
				}
			}
			if canWrite {
				snapshot.DocumentWrite = func(ctx context.Context, request sharedsql.DocumentWriteRequest) (sharedsql.WriteResult, error) {
					switch request.Operation {
					case sharedsql.DocumentWriteInsert:
						if request.Document == nil {
							return sharedsql.WriteResult{}, errors.New("document payload is missing")
						}
						result, err := writer.InsertDocument(ctx, request.Collection, *request.Document)
						return sharedsql.WriteResult{RowsAffected: result.RowsAffected, Statement: result.Statement, StatementMetadata: result.StatementMetadata}, err
					case sharedsql.DocumentWriteReplace:
						if request.ID == nil || request.Document == nil {
							return sharedsql.WriteResult{}, errors.New("document identity or payload is missing")
						}
						result, err := writer.ReplaceDocument(ctx, request.Collection, *request.ID, *request.Document)
						return sharedsql.WriteResult{RowsAffected: result.RowsAffected, Statement: result.Statement, StatementMetadata: result.StatementMetadata}, err
					case sharedsql.DocumentWriteDelete:
						if request.ID == nil {
							return sharedsql.WriteResult{}, errors.New("document identity is missing")
						}
						result, err := writer.DeleteDocument(ctx, request.Collection, *request.ID)
						return sharedsql.WriteResult{RowsAffected: result.RowsAffected, Statement: result.Statement, StatementMetadata: result.StatementMetadata}, err
					default:
						return sharedsql.WriteResult{}, fmt.Errorf("unsupported document operation %q", request.Operation)
					}
				}
			}
		}
		return snapshot, result.HasMore || len(result.Rows) > options.Limit, nil
	}
}

func ternSchemaInspector(service sharedsql.Service, info sharedsql.DatabaseInfo) ternview.SchemaInspectFunc {
	naming := schema.Model{}
	snapshot := schema.Snapshot{Database: info}
	return func(ctx context.Context, item ternview.SchemaItem, section ternview.SchemaSection) (ternview.SchemaInspection, error) {
		switch item.Kind {
		case "table", "view", "collection":
		default:
			return ternview.SchemaInspection{}, fmt.Errorf("cannot inspect schema object of kind %q", item.Kind)
		}
		if strings.TrimSpace(item.Name) == "" {
			return ternview.SchemaInspection{}, errors.New("cannot inspect schema object without a name")
		}
		switch section {
		case ternview.SchemaColumns, ternview.SchemaIndexes, ternview.SchemaForeignKeys:
		default:
			return ternview.SchemaInspection{}, fmt.Errorf("cannot inspect schema section %q", section)
		}
		if err := ctx.Err(); err != nil {
			return ternview.SchemaInspection{}, err
		}
		target := naming.TableName(schema.Item{Name: item.Name, Database: item.Database}, snapshot)
		var result ternview.SchemaInspection
		switch section {
		case ternview.SchemaColumns:
			columns, err := service.TableInfo(ctx, target)
			if err != nil {
				return ternview.SchemaInspection{}, err
			}
			result.Columns = make([]ternview.SchemaColumn, len(columns))
			for i, column := range columns {
				result.Columns[i] = ternview.SchemaColumn{
					Name: column.Name, Type: column.Type, Attributes: column.Attributes,
					Nullable: column.Nullable, Default: column.DefaultValue, PrimaryKey: column.PrimaryKey,
				}
			}
		case ternview.SchemaIndexes:
			indexes, err := service.ListIndexes(ctx, target)
			if err != nil {
				return ternview.SchemaInspection{}, err
			}
			result.Indexes = make([]ternview.SchemaIndex, len(indexes))
			for i, index := range indexes {
				result.Indexes[i] = ternview.SchemaIndex{
					Name: index.Name, Unique: index.Unique, PrimaryKey: index.PrimaryKey, Columns: index.Columns,
				}
			}
		case ternview.SchemaForeignKeys:
			keys, err := service.ListForeignKeys(ctx, target)
			if err != nil {
				return ternview.SchemaInspection{}, err
			}
			result.ForeignKeys = make([]ternview.SchemaForeignKey, len(keys))
			for i, key := range keys {
				result.ForeignKeys[i] = ternview.SchemaForeignKey{
					ID: key.ID, Columns: key.Columns, ReferenceTable: key.ReferenceTable, ReferenceSchema: key.ReferenceSchema,
					ReferenceColumns: key.ReferenceColumns, OnDelete: key.OnDelete, OnUpdate: key.OnUpdate,
				}
			}
		}
		if err := ctx.Err(); err != nil {
			return ternview.SchemaInspection{}, err
		}
		return result, nil
	}
}

func (m Model) ternViewerSnapshot() ternview.Snapshot {
	product, version := m.databaseInfo.Product, m.databaseInfo.Version
	snapshot := ternview.Snapshot{
		ResultsStatus:             m.queryLog.resultsStatus,
		ReadOnly:                  m.ReadOnly,
		VimMode:                   m.vimMode,
		Product:                   product,
		Version:                   version,
		EditorLabel:               m.editorLanguage().EditorLabel,
		Statement:                 m.queryLog.editor.value,
		History:                   append([]string(nil), m.queryLog.history...),
		QueryLogPageSize:          m.queryLog.component.PageSize,
		SchemaForeignKeysRevision: m.schema.foreignKeysRev,
		SchemaIndexesRevision:     m.schema.indexesRev,
		ScopeDiagramRevision:      m.schema.scopeDiagramRev,
		TableDiagram: func(item ternview.SchemaItem, depth int, indexMode bool) (diagram.Graph, bool) {
			snapshot := m.schemaSnapshot()
			snapshot.SelectedTable = ternDiagramTableName(item)
			component := m.schema.component
			// The selected table's own structure data belongs to the TUI
			// target, not necessarily this Tern item; derive the diagram from
			// the connection-level caches instead.
			component.Structure.Columns = nil
			component.Structure.ForeignKeyInfo = nil
			component.Structure.ReferencingForeignKeyInfo = nil
			component.Structure.IndexInfo = nil
			return component.FocusDiagramGraph(snapshot, depth, indexMode)
		},
		NotificationPopupGeneration: m.notifications.component.Generation,
		ExplainOptions: func(statement string) []sharedsql.ExplainMode {
			return m.explainOptionsFor(context.Background(), statement)
		},
		Explain: func(ctx context.Context, statement, mode string) (ternview.Snapshot, error) {
			s := m.ternActive
			runtime := m.ternRuntime
			if s == nil || runtime == nil || runtime.program == nil {
				return ternview.Snapshot{}, errors.New("explain is unavailable")
			}
			reply := make(chan ternQueryReply, 1)
			go runtime.program.Send(ternExplainRequestMsg{session: s.id, ctx: ctx, statement: statement, mode: mode, reply: reply})
			select {
			case result := <-reply:
				return result.snapshot, result.err
			case <-ctx.Done():
				return ternview.Snapshot{}, ctx.Err()
			}
		},
		QuoteIdentifier: m.quoteIdentifier,
		QuoteTable: func(item ternview.SchemaItem) string {
			name := item.Name
			if item.Database != "" && product == "MySQL" {
				name = item.Database + "." + name
			}
			return m.actionIdentifier(name)
		},
	}
	for _, command := range m.editorLanguage().Commands {
		snapshot.CompletionWords = append(snapshot.CompletionWords, command.Name)
	}
	snapshot.CompletionWords = append(snapshot.CompletionWords, BuiltinFunctions[product]...)
	if m.Status != "" {
		snapshot.Status = m.Status
	}
	convertNotification := func(entry notification.Entry) ternview.NotificationEntry {
		level := ""
		if entry.Level >= notification.StoredLogLevel(log.LevelDebug) && entry.Level <= notification.StoredLogLevel(log.LevelError) {
			level = log.Level(entry.Level - 1).Title()
		}
		return ternview.NotificationEntry{ID: entry.ID, Timestamp: entry.CreatedAt.Format(time.RFC3339Nano), Time: entry.CreatedAt.Format("2006-01-02 15:04:05"), Title: entry.Title, Description: entry.Description, Level: level}
	}
	for _, entry := range m.notifications.component.Entries {
		snapshot.Notifications = append(snapshot.Notifications, convertNotification(entry))
	}
	if popup := m.notifications.component.Popup; popup != nil {
		entry := convertNotification(*popup)
		snapshot.NotificationPopup = &entry
	}
	for _, entry := range m.queryLog.component.Entries {
		snapshot.QueryLog = append(snapshot.QueryLog, ternview.QueryLogEntry{
			Statement:          entry.Statement,
			Status:             entry.Status,
			Message:            entry.Message,
			Hint:               entry.Hint,
			SuggestedStatement: entry.SuggestedStatement,
			Time:               entry.StartedAt.Format("15:04:05"),
			DateTime:           entry.StartedAt.Format("2006-01-02 15:04:05"),
			Duration:           entry.Duration.Round(time.Microsecond).String(),
			Replayable:         entry.Replayable && !entry.Sensitive && entry.Statement != redactedStatement,
			DirectReplay:       entry.CanReplay() && m.serviceGeneration != 0 && entry.ExecutionGeneration == m.serviceGeneration,
		})
	}
	for _, object := range m.schema.component.Objects {
		snapshot.Schema = append(snapshot.Schema, ternview.SchemaItem{Name: object.Name, Database: object.Database, Kind: object.Type, Definition: object.Definition})
	}
	snapshot.Lineage = func(item ternview.SchemaItem) (string, error) {
		report := lineage.Analyze(m.schema.component.Objects, item.Name, nil, "")
		return strings.Join(report.Lines, "\n"), nil
	}
	if m.queryLog.explain != nil {
		plan := m.queryLog.explain.plan
		snapshot.ExplainPlan = &plan
	}
	snapshot.ScopeDiagram = ternScopeDiagram(m.Database, m.databaseInfo, snapshot.Schema, m.connectedDatabase())
	columns := m.queryLog.results.Columns()
	for _, column := range columns[:m.queryLog.resultsColumnCount] {
		snapshot.Columns = append(snapshot.Columns, column.Title)
	}
	rows := m.queryLog.results.Rows()
	// Result values are immutable after setResults; the snapshot can retain
	// them without copying the potentially large cell contents.
	snapshot.RawRows = m.queryLog.resultsRaw[:min(len(rows), len(m.queryLog.resultsRaw), sharedsql.MaxRows)]
	for rowIndex, row := range rows[:min(len(rows), sharedsql.MaxRows)] {
		cells := append([]string(nil), row...)
		for i, cell := range cells {
			if utf8.RuneCountInString(cell) > 300 {
				cells[i] = ternDisplay(cell)
			}
		}
		snapshot.Rows = append(snapshot.Rows, cells)
		if rowIndex < len(m.queryLog.resultsNulls) {
			snapshot.Nulls = append(snapshot.Nulls, m.queryLog.resultsNulls[rowIndex])
		}
	}
	return snapshot
}

func (m *Model) openTernViewer() tea.Cmd {
	m.autoTernViewer = false
	return m.openTernViewerMode(false)
}

func (m *Model) autoOpenTernViewer() tea.Cmd {
	if !m.autoTernViewer {
		return nil
	}
	m.autoTernViewer = false
	if m.State != stateReady || m.Running() {
		return nil
	}
	return m.openTernViewerMode(true)
}

func (m *Model) openTernViewerMode(automatic bool) tea.Cmd {
	return m.startTernSession(automatic)
}
