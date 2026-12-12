package app

import (
	"context"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

type ternViewerFinishedMsg struct {
	err       error
	model     *Model
	draft     string
	commands  []tea.Cmd
	automatic bool
}

type ternViewerCommand struct {
	ctx      context.Context
	snapshot ternview.Snapshot
	stdin    io.Reader
	stdout   io.Writer
	stderr   io.Writer
	model    Model
	draft    string
	commands []tea.Cmd
}

func (c *ternViewerCommand) SetStdin(in io.Reader)   { c.stdin = in }
func (c *ternViewerCommand) SetStdout(out io.Writer) { c.stdout = out }
func (c *ternViewerCommand) SetStderr(out io.Writer) { c.stderr = out }
func (c *ternViewerCommand) Run() error {
	var err error
	c.draft, err = ternview.Run(c.ctx, c.snapshot, c.query, c.stdin, c.stdout)
	return err
}

func (c *ternViewerCommand) query(ctx context.Context, statement string, confirmed bool) (ternview.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return c.model.ternViewerSnapshot(), err
	}
	if c.model.Running() {
		return c.model.ternViewerSnapshot(), errors.New("a query is already running")
	}
	if strings.TrimSpace(statement) == "" {
		return c.model.ternViewerSnapshot(), errors.New("query is empty")
	}
	if !confirmed && requiresQueryConfirmation(statement) {
		return c.model.ternViewerSnapshot(), ternview.ErrConfirmationRequired
	}

	updated, run := c.model.startQueryStatementContext(ctx, statement, false)
	c.model = updated.(Model)
	if run == nil {
		return c.model.ternViewerSnapshot(), errors.New("query could not be started")
	}
	message := run()
	var err error
	if ctx.Err() != nil {
		// A backend may return success even after cancellation. Treat it as
		// canceled, just as the regular workflow does after CancelQuery.
		switch result := message.(type) {
		case querySucceededMsg:
			message = queryCanceledMsg{requestID: result.requestID, statement: result.statement, startedAt: result.startedAt}
		case queryFailedMsg:
			message = queryCanceledMsg{requestID: result.requestID, statement: result.statement, startedAt: result.startedAt}
		}
		err = ctx.Err()
	}
	var cmd tea.Cmd
	switch result := message.(type) {
	case querySucceededMsg:
		updated, cmd = c.model.updateQuerySuccess(result)
	case queryFailedMsg:
		updated, cmd = c.model.updateQueryFailure(result)
		err = result.err
	case queryCanceledMsg:
		updated, cmd = c.model.updateQueryCanceled(result)
		if err == nil {
			err = context.Canceled
		}
	}
	c.model = updated.(Model)
	if cmd != nil {
		c.commands = append(c.commands, cmd)
	}
	return c.model.ternViewerSnapshot(), err
}

func (m Model) ternViewerSnapshot() ternview.Snapshot {
	snapshot := ternview.Snapshot{Status: m.queryLog.resultsStatus, Statement: m.queryLog.editor.value}
	if m.Status != "" {
		snapshot.Status = m.Status
	}
	for _, object := range m.schema.component.Objects {
		snapshot.Schema = append(snapshot.Schema, ternview.SchemaItem{Name: object.Name, Kind: object.Type})
	}
	columns := m.queryLog.results.Columns()
	for _, column := range columns[:m.queryLog.resultsColumnCount] {
		snapshot.Columns = append(snapshot.Columns, column.Title)
	}
	rows := m.queryLog.results.Rows()
	for _, row := range rows[:min(len(rows), sharedsql.MaxRows)] {
		cells := append([]string(nil), row...)
		for i, cell := range cells {
			if utf8.RuneCountInString(cell) > 300 {
				cells[i] = sharedsql.SanitizeDisplay(cell, 300)
			}
		}
		snapshot.Rows = append(snapshot.Rows, cells)
	}
	return snapshot
}

func (m Model) openTernViewer() tea.Cmd {
	return m.openTernViewerMode(false)
}

func (m *Model) autoOpenTernViewer() tea.Cmd {
	if !m.autoTernViewer {
		return nil
	}
	m.autoTernViewer = false
	return m.openTernViewerMode(true)
}

func (m Model) openTernViewerMode(automatic bool) tea.Cmd {
	command := &ternViewerCommand{ctx: m.appContext, snapshot: m.ternViewerSnapshot(), model: m, draft: m.queryLog.editor.value}
	return tea.Exec(command, func(err error) tea.Msg {
		return ternViewerFinishedMsg{err: err, model: &command.model, draft: command.draft, commands: command.commands, automatic: automatic}
	})
}
