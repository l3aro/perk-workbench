package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/l3aro/perk-workbench/internal/database/plugin"
	"github.com/l3aro/perk-workbench/internal/datamove"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
	"github.com/l3aro/perk-workbench/third_party/huh"
)

// sqlFilePicker is the modal that picks one .sql file to run. Selecting it
// opens the confirmation stage; confirmed scripts run statements in order
// through the normal query lifecycle (cancelable, logged, read-only aware).
type sqlFilePicker struct {
	form       *huh.Form
	path       string
	confirm    *confirmationDialog
	statements []string
}

type scriptOutcome struct {
	statement string
	startedAt time.Time
	result    sharedsql.Result
	err       error
}

// sqlScriptDoneMsg completes one script run with every executed statement's
// outcome in execution order.
type sqlScriptDoneMsg struct {
	requestID  uint64
	generation uint64
	path       string
	outcomes   []scriptOutcome
}

func (m *Model) openSQLFilePicker() tea.Cmd {
	width := max(min(m.layout.tableViewportWidth, 72), 40)
	picker := &sqlFilePicker{}
	picker.form = newForm(huh.NewGroup(
		uikit.NewEditableInput(huh.NewInput().Key("path").Title("SQL file").Placeholder("schema.sql").Value(&picker.path), &picker.path),
	)).WithShowHelp(width >= 40).WithWidth(width)
	m.overlay.sqlFile = picker
	return picker.form.Init()
}

func (m Model) updateSQLFilePicker(message tea.Msg) (tea.Model, tea.Cmd) {
	picker := m.overlay.sqlFile
	if picker == nil {
		return m, nil
	}
	if picker.confirm != nil {
		completed, action := picker.confirm.Update(message, m.layout.width, m.layout.height)
		if !completed {
			return m, nil
		}
		picker.confirm = nil
		if action != "run" {
			m.overlay.sqlFile = nil
			return m, nil
		}
		statements := append([]string(nil), picker.statements...)
		path := picker.path
		m.overlay.sqlFile = nil
		return m.startSQLScript(path, statements)
	}
	if keyPress, ok := message.(tea.KeyPressMsg); ok && keyPress.Key().Code == tea.KeyEscape {
		m.overlay.sqlFile = nil
		return m, nil
	}
	model, command := picker.form.Update(message)
	picker.form = model.(*huh.Form)
	if picker.form.State != huh.StateCompleted {
		return m, command
	}
	path, err := datamove.ExpandPath(picker.path)
	if err != nil {
		m.overlay.sqlFile = nil
		m.setStatus(safeText("SQL file: " + err.Error()))
		return m, nil
	}
	info, statErr := os.Stat(path)
	if statErr != nil {
		m.overlay.sqlFile = nil
		m.setStatus(safeText("SQL file: " + statErr.Error()))
		return m, nil
	}
	if info.IsDir() {
		m.overlay.sqlFile = nil
		m.setStatus("SQL file: path is a directory")
		return m, nil
	}
	data, readErr := datamove.ReadFile(path)
	if readErr != nil {
		m.overlay.sqlFile = nil
		m.setStatus(safeText("SQL file: " + readErr.Error()))
		return m, nil
	}
	statements, splitErr := sharedsql.SplitStatements(string(data))
	if splitErr != nil {
		m.overlay.sqlFile = nil
		m.setStatus(safeText("SQL file: " + splitErr.Error()))
		return m, nil
	}
	if len(statements) == 0 {
		m.overlay.sqlFile = nil
		m.setStatus("SQL file contains no statements")
		return m, nil
	}
	picker.path = path
	picker.statements = statements
	label := "statement"
	if len(statements) != 1 {
		label = "statements"
	}
	picker.confirm = yesNoConfirmation("Run SQL file?", fmt.Sprintf("%s — %d %s", path, len(statements), label), "run")
	return m, nil
}

func (m Model) startSQLScript(path string, statements []string) (tea.Model, tea.Cmd) {
	script, ok := m.Workflow.StartScript(m.appContext)
	if !ok {
		return m, nil
	}
	m.setStatus(fmt.Sprintf("running %s (%d statements)", filepath.Base(path), len(statements)))
	readOnly := m.ReadOnly
	generation := m.serviceGeneration
	return m, func() tea.Msg {
		outcomes := make([]scriptOutcome, 0, len(statements))
		for _, statement := range statements {
			if err := script.Context.Err(); err != nil {
				outcomes = append(outcomes, scriptOutcome{statement: statement, startedAt: time.Now(), err: err})
				break
			}
			startedAt := time.Now()
			exec := script.Service.Execute
			if readOnly {
				exec = script.Service.ExecuteReadOnly
			}
			result, err := exec(script.Context, statement)
			outcomes = append(outcomes, scriptOutcome{statement: statement, startedAt: startedAt, result: result, err: err})
			if err != nil {
				break
			}
		}
		return sqlScriptDoneMsg{requestID: script.RequestID, generation: generation, path: path, outcomes: outcomes}
	}
}

func (m Model) updateSQLScriptDone(message sqlScriptDoneMsg) (tea.Model, tea.Cmd) {
	if !m.Workflow.MatchesQuery(message.requestID) {
		return m, nil
	}
	_, quit := m.Workflow.FinishQuery()

	var commands []tea.Cmd
	failed := false
	canceled := false
	executed := 0
	var lastErr error
	var lastResult sharedsql.Result
	for _, outcome := range message.outcomes {
		status := "success"
		messageText := ""
		if outcome.err != nil {
			switch {
			case errors.Is(outcome.err, context.Canceled) && !errors.Is(outcome.err, plugin.ErrOutcomeUnknown):
				status = "canceled"
				messageText = "canceled"
				canceled = true
			default:
				status = "failed"
				messageText = outcome.err.Error()
				failed = true
				lastErr = outcome.err
			}
		} else {
			executed++
			lastResult = outcome.result
		}
		statement := writeLogStatement(outcome.statement, outcome.result)
		if status == "success" {
			messageText = queryLogMessage(statement, outcome.result.RowsAffected, len(outcome.result.Rows))
		}
		entry := withStatementMetadata(queryLogEntry{
			ExecutionGeneration: message.generation,
			StartedAt:           outcome.startedAt,
			Statement:           statement,
			Duration:            time.Since(outcome.startedAt),
			Message:             messageText,
			Status:              status,
			Replayable:          true,
		}, outcome.result.StatementMetadata)
		if outcome.err != nil {
			var pluginErr *plugin.Error
			if errors.As(outcome.err, &pluginErr) {
				entry.Hint = pluginErr.Hint
				entry.SuggestedStatement = pluginErr.SuggestedStatement
			}
			if errors.Is(outcome.err, plugin.ErrOutcomeUnknown) {
				entry.ExecutionGeneration = 0
				entry.Replayable = false
			}
		}
		if command := m.appendQueryLog(entry); command != nil {
			commands = append(commands, command)
		}
		if failed || canceled {
			break
		}
	}

	total := len(message.outcomes)
	switch {
	case canceled:
		m.setStatus(fmt.Sprintf("SQL file canceled after %d of %d statements", executed, total))
	case failed:
		if plugin.IsTerminal(lastErr) {
			m.setStatus(pluginStoppedCTA)
		} else {
			m.setStatus(safeText(fmt.Sprintf("SQL file failed: %v", lastErr)))
		}
	default:
		if len(message.outcomes) > 0 {
			m.setResults(lastResult)
			m.queryLog.editorValidity = sqlValidityPending
			commands = append(commands, m.scheduleSQLValidation())
		}
		m.setStatus(fmt.Sprintf("ran %d statements from %s", executed, filepath.Base(message.path)))
	}
	if executed > 0 {
		commands = append(commands, m.loadSchema())
	}
	if quit {
		commands = append(commands, tea.Quit)
	}
	if len(commands) == 0 {
		return m, nil
	}
	return m, tea.Batch(commands...)
}
