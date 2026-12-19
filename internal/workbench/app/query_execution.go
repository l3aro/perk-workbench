package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/l3aro/perk-workbench/internal/core"
	"github.com/l3aro/perk-workbench/internal/database/plugin"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/schema"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

type querySucceededMsg struct {
	requestID    uint64
	generation   uint64
	statement    string
	startedAt    time.Time
	result       sharedsql.Result
	reloadSchema bool
}

type queryFailedMsg struct {
	requestID  uint64
	generation uint64
	statement  string
	startedAt  time.Time
	err        error
}

type queryCanceledMsg struct {
	requestID  uint64
	generation uint64
	statement  string
	startedAt  time.Time
	result     sharedsql.Result
}

func (m Model) startQuery() (tea.Model, tea.Cmd) {
	return m.startQueryStatement(m.queryLog.editor.selectedOrValue(), false)
}

// startQueryStatement runs a statement asynchronously; reloadSchema requests
// a sidebar refresh when the statement succeeds (table actions only).
func (m Model) startQueryStatement(statement string, reloadSchema bool) (tea.Model, tea.Cmd) {
	return m.startQueryStatementContext(m.appContext, statement, reloadSchema)
}

func (m Model) startQueryStatementContext(ctx context.Context, statement string, reloadSchema bool) (tea.Model, tea.Cmd) {
	query, ok := m.Workflow.StartQuery(ctx, statement)
	if !ok {
		return m, nil
	}
	m.recordQueryHistory(query.Statement)
	startedAt := time.Now()
	return m, func() tea.Msg {
		exec := query.Service.Execute
		if m.ReadOnly {
			exec = query.Service.ExecuteReadOnly
		}
		result, err := exec(query.Context, query.Statement)
		if err == nil {
			return querySucceededMsg{requestID: query.RequestID, generation: m.serviceGeneration, statement: query.Statement, startedAt: startedAt, result: result, reloadSchema: reloadSchema}
		}
		if errors.Is(err, context.Canceled) && !errors.Is(err, plugin.ErrOutcomeUnknown) {
			return queryCanceledMsg{requestID: query.RequestID, generation: m.serviceGeneration, statement: query.Statement, startedAt: startedAt}
		}
		return queryFailedMsg{requestID: query.RequestID, generation: m.serviceGeneration, statement: query.Statement, startedAt: startedAt, err: err}
	}
}

func (m *Model) recordQueryHistory(statement string) {
	m.queryLog.history = append([]string{statement}, m.queryLog.history...)
	if len(m.queryLog.history) > queryLogLimit {
		m.queryLog.history = m.queryLog.history[:queryLogLimit]
	}
	m.queryLog.historyIndex = -1
}

func (m *Model) recallQueryHistory(direction int) bool {
	if len(m.queryLog.history) == 0 {
		return false
	}
	if direction > 0 {
		if m.queryLog.historyIndex == -1 {
			m.queryLog.historyIndex = 0
		} else if m.queryLog.historyIndex < len(m.queryLog.history)-1 {
			m.queryLog.historyIndex++
		} else {
			return false // already at the oldest entry; never wrap
		}
	} else {
		if m.queryLog.historyIndex <= 0 {
			if m.queryLog.historyIndex == -1 {
				return false // Down outside recall mode
			}
			m.queryLog.historyIndex = -1
		} else {
			m.queryLog.historyIndex--
		}
	}
	if m.queryLog.historyIndex == -1 {
		m.queryLog.editor.setValue("")
	} else {
		m.queryLog.editor.setValue(m.queryLog.history[m.queryLog.historyIndex])
	}
	return true
}

func (m *Model) cancelQuery() {
	m.Workflow.CancelQuery()
}

func (m Model) updateQuerySuccess(message querySucceededMsg) (tea.Model, tea.Cmd) {
	if !m.Workflow.MatchesQuery(message.requestID) {
		return m, nil
	}
	_, quit := m.Workflow.FinishQuery()
	m.setResults(message.result)
	if message.statement != "" && len(message.result.Rows) > 0 {
		m.queryLog.results.SetCursor(0)
	}
	statement := writeLogStatement(message.statement, message.result)
	entry := withStatementMetadata(queryLogEntry{ExecutionGeneration: message.generation, StartedAt: message.startedAt, Statement: statement, Duration: message.result.Duration, Message: queryLogMessage(statement, message.result.RowsAffected, len(message.result.Rows)), Status: "success"}, message.result.StatementMetadata)
	if entry.Sensitive {
		m.queryLog.history = slices.DeleteFunc(m.queryLog.history, func(statement string) bool { return statement == message.statement })
	}
	appendCmd := m.appendQueryLog(entry)
	if quit {
		return m, tea.Sequence(appendCmd, tea.Quit)
	}
	// Schema may have changed (DDL); recheck the editor value against it.
	m.queryLog.editorValidity = sqlValidityPending
	if message.reloadSchema {
		// A table action succeeded: close its popup and refresh the sidebar.
		m.schema.component.Structure.TableForm = schema.TableForm{}
		m.schema.component.Structure.TableFormRunning = false
		return m, tea.Batch(appendCmd, m.scheduleSQLValidation(), m.loadSchema())
	}
	return m, tea.Batch(appendCmd, m.scheduleSQLValidation())
}

func (m Model) updateQueryFailure(message queryFailedMsg) (tea.Model, tea.Cmd) {
	if !m.Workflow.MatchesQuery(message.requestID) {
		return m, nil
	}
	_, quit := m.Workflow.FinishQuery()
	// Backend advisory guidance travels separately from the raw error:
	// the message keeps the error identity, while the advisory fields
	// render labeled in the detail view and never join the error text.
	var hint, suggested string
	var pluginErr *plugin.Error
	if errors.As(message.err, &pluginErr) {
		hint = pluginErr.Hint
		suggested = pluginErr.SuggestedStatement
	}
	unknown := errors.Is(message.err, plugin.ErrOutcomeUnknown)
	generation := message.generation
	if unknown {
		// Do not offer a one-click retry when the statement might have committed.
		generation = 0
	}
	appendCmd := m.appendQueryLog(queryLogEntry{ExecutionGeneration: generation, StartedAt: message.startedAt, Statement: message.statement, Duration: time.Since(message.startedAt), Message: message.err.Error(), Status: "failed", Replayable: !unknown, Hint: hint, SuggestedStatement: suggested})
	m.chat.component.LastFailedQuery = message.statement
	m.chat.component.LastFailedError = message.err.Error()
	if quit {
		return m, tea.Sequence(appendCmd, tea.Quit)
	}
	if m.schema.component.Structure.TableFormRunning {
		// The table DDL was rejected: keep the popup open with its typed
		// name so the user can adjust or discard it.
		m.schema.component.Structure.TableFormRunning = false
		m.overlay.formMode.Mode = formModeNormal
		// The original structured error stays in the query-log entry and
		// diagnostics; a dead plugin gets the actionable recovery path on
		// the status line instead.
		m.setStatus(safeText(pluginFailureStatus(message.err, "table action failed: "+message.err.Error())))
		return m, appendCmd
	}
	if plugin.IsTerminal(message.err) {
		// The plugin child exited or the protocol died: surface the
		// actionable recovery path. The query-log entry above preserves
		// the original error for detail/diagnostics.
		m.setStatus(safeText(pluginStoppedCTA))
	}
	return m, appendCmd
}

func (m Model) updateQueryCanceled(message queryCanceledMsg) (tea.Model, tea.Cmd) {
	if !m.Workflow.MatchesQuery(message.requestID) {
		return m, nil
	}
	_, quit := m.Workflow.FinishQuery()
	entry := withStatementMetadata(queryLogEntry{ExecutionGeneration: message.generation, StartedAt: message.startedAt, Statement: writeLogStatement(message.statement, message.result), Duration: time.Since(message.startedAt), Message: "canceled", Status: "canceled"}, message.result.StatementMetadata)
	if entry.Sensitive {
		m.queryLog.history = slices.DeleteFunc(m.queryLog.history, func(statement string) bool { return statement == message.statement })
	}
	appendCmd := m.appendQueryLog(entry)
	if quit {
		return m, tea.Sequence(appendCmd, tea.Quit)
	}
	if m.schema.component.Structure.TableFormRunning {
		// The statement never ran; restore the popup.
		m.schema.component.Structure.TableFormRunning = false
		m.overlay.formMode.Mode = formModeNormal
	}
	return m, appendCmd
}

// schemaLoadedMsg delivers a refreshed schema listing after a table action.
type schemaLoadedMsg struct {
	objects []sharedsql.SchemaObject
	err     error
}

// loadSchema refreshes the sidebar from the database after successful table
// DDL so the schema tree reflects the change.
func (m Model) loadSchema() tea.Cmd {
	return func() tea.Msg {
		objects, err := m.Database.ListSchema(m.appContext)
		return schemaLoadedMsg{objects: objects, err: err}
	}
}

func (m Model) updateSchemaLoaded(message schemaLoadedMsg) (tea.Model, tea.Cmd) {
	if message.err != nil {
		// Keep the previous sidebar; report the refresh failure. A dead
		// plugin gets the actionable recovery path; the original error
		// stays in the diagnostics log.
		m.setStatus(safeText(pluginFailureStatus(message.err, "refreshing schema: "+message.err.Error())))
		return m, nil
	}
	// An active database/schema scope re-filters its object list from the
	// refreshed listing; the sidebar applies the same objects async.
	if m.WorkspaceTarget.Kind == core.WorkspaceDatabase || m.WorkspaceTarget.Kind == core.WorkspaceSchema {
		m.browse.component.SetObjects(m.scopeObjects(message.objects))
		m.resizeScopeObjectsTable()
	}
	return m, tea.Batch(m.setSchemaObjects(message.objects), m.loadSchemaForeignKeysAll(), m.loadSchemaIndexesAll())
}

const sqlValidationDebounce = 250 * time.Millisecond

type sqlValidity uint8

const (
	sqlValidityPending sqlValidity = iota
	sqlValidityValid
	sqlValidityInvalid
)

// sqlValidationTickMsg fires after a quiet period following an editor change;
// the tag drops superseded ticks so only the latest edit is validated.
type sqlValidationTickMsg struct{ tag uint64 }

type sqlValidationMsg struct {
	statement string
	err       error
}

// scheduleSQLValidation debounces validation after the editor value changes.
// SQL is the only language with a statement validator; other query
// languages never schedule validation.
func (m *Model) scheduleSQLValidation() tea.Cmd {
	if !m.isSQLLanguage() {
		return nil
	}
	m.queryLog.validationTag++
	tag := m.queryLog.validationTag
	return tea.Tick(sqlValidationDebounce, func(time.Time) tea.Msg {
		return sqlValidationTickMsg{tag: tag}
	})
}

// validateSQL prepares the current editor value against the open database.
func (m Model) validateSQL(statement string) tea.Cmd {
	ctx, cancel := context.WithTimeout(m.appContext, 2*time.Second)
	return func() tea.Msg {
		defer cancel()
		return sqlValidationMsg{statement: statement, err: m.Database.Validate(ctx, statement)}
	}
}

func (m Model) updateSQLValidationTick(message sqlValidationTickMsg) (tea.Model, tea.Cmd) {
	if message.tag != m.queryLog.validationTag || m.Database == nil || !m.isSQLLanguage() {
		return m, nil
	}
	statement := strings.TrimSpace(m.queryLog.editor.value)
	if statement == "" {
		m.queryLog.editorValidity = sqlValidityPending
		return m, nil
	}
	return m, m.validateSQL(m.queryLog.editor.value)
}

func (m Model) updateSQLValidation(message sqlValidationMsg) (tea.Model, tea.Cmd) {
	if m.queryLog.editor.value != message.statement || !m.isSQLLanguage() {
		return m, nil // stale result for an older revision or language
	}
	if message.err != nil {
		m.queryLog.editorValidity = sqlValidityInvalid
	} else {
		m.queryLog.editorValidity = sqlValidityValid
	}
	return m, nil
}
