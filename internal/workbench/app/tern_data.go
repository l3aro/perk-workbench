package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/l3aro/perk-workbench/internal/datamove"
	"github.com/l3aro/perk-workbench/internal/schemadiff"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/profile"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

type ternDataReply struct {
	text string
	err  error
}

type ternDataActionMsg struct {
	session uint64
	ctx     context.Context
	request ternview.DataActionRequest
	reply   chan ternDataReply
}

type ternDataActionDoneMsg struct {
	session   uint64
	action    string
	path      string
	target    string
	text      string
	startedAt time.Time
	outcomes  []scriptOutcome
	last      sharedsql.Result
	err       error
}

func (m Model) ternDataAction(message ternDataActionMsg) (tea.Model, tea.Cmd) {
	fail := func(err error) (tea.Model, tea.Cmd) {
		message.reply <- ternDataReply{err: err}
		return m, nil
	}
	s := m.ternActive
	if s == nil || s.id != message.session || s.openTag != m.openTag || s.connectionID != m.connectionID {
		return fail(context.Canceled)
	}
	if m.Database == nil {
		return fail(errors.New("no database is open"))
	}
	request := message.request
	action := strings.TrimSpace(request.Action)
	switch action {
	case "export":
		columns, rows, ok := m.queryResultForExport()
		if !ok {
			return fail(errors.New("no query result to export"))
		}
		format, err := datamove.ParseFormat(request.Format)
		if err != nil {
			return fail(err)
		}
		path, err := datamove.ExpandPath(request.Path)
		if err != nil {
			return fail(err)
		}
		startedAt := time.Now()
		return m, func() tea.Msg {
			data, err := datamove.Encode(format, columns, rows)
			if err == nil {
				err = datamove.WriteFile(path, data)
			}
			text := fmt.Sprintf("Exported %d rows to %s (%s)", len(rows), path, strings.ToUpper(string(format)))
			if err != nil {
				text = ""
			}
			message.reply <- ternDataReply{text: text, err: err}
			return ternDataActionDoneMsg{session: s.id, action: action, path: path, text: text, startedAt: startedAt, err: err}
		}
	case "import":
		if m.ReadOnly {
			return fail(errors.New("connection is read-only"))
		}
		target := strings.TrimSpace(request.Table)
		if target == "" {
			target = m.SelectedTable
		}
		if target == "" {
			return fail(errors.New("target table is required"))
		}
		capabilities := m.writeCapabilities()
		writer := m.rowWriter()
		documentWriter := m.documentWriter()
		documentCapability := capabilities.Document
		if writer == nil && (documentWriter == nil || documentCapability == nil) {
			return fail(m.rowWriteUnsupportedError())
		}
		targetQualified := target
		if m.databaseInfo.Product == "MySQL" && request.Database != "" {
			targetQualified = request.Database + "." + target
		}
		service := m.Database
		ctx := message.ctx
		startedAt := time.Now()
		return m, func() tea.Msg {
			msg := ternDataActionDoneMsg{session: s.id, action: action, path: request.Path, target: target, startedAt: startedAt}
			data, err := datamove.ReadFile(request.Path)
			if err == nil {
				format, parseErr := datamove.ParseFormat(request.Format)
				if parseErr != nil {
					err = parseErr
				} else if writer != nil {
					columns, infoErr := service.TableInfo(ctx, targetQualified)
					if infoErr != nil {
						err = infoErr
					} else {
						var count int
						count, err = importRowsIntoTable(ctx, writer, targetQualified, columns, format, data)
						msg.text = fmt.Sprintf("Imported %d rows into %s", count, target)
					}
				} else {
					var count int
					count, err = importDocuments(ctx, documentWriter, *documentCapability, targetQualified, format, data)
					msg.text = fmt.Sprintf("Imported %d documents into %s", count, target)
				}
			}
			if err != nil {
				msg.err = err
			}
			message.reply <- ternDataReply{text: msg.text, err: msg.err}
			return msg
		}
	case "run-sql":
		path, err := datamove.ExpandPath(request.Path)
		if err != nil {
			return fail(err)
		}
		startedAt := time.Now()
		script, ok := m.Workflow.StartScript(m.appContext)
		if !ok {
			return fail(errors.New("a query is already running"))
		}
		readOnly := m.ReadOnly
		return m, func() tea.Msg {
			data, readErr := datamove.ReadFile(path)
			msg := ternDataActionDoneMsg{session: s.id, action: action, path: path, startedAt: startedAt}
			if readErr != nil {
				msg.err = readErr
				message.reply <- ternDataReply{err: readErr}
				return msg
			}
			statements, splitErr := sharedsql.SplitStatements(string(data))
			if splitErr != nil {
				msg.err = splitErr
				message.reply <- ternDataReply{err: splitErr}
				return msg
			}
			if len(statements) == 0 {
				msg.err = errors.New("SQL file contains no statements")
				message.reply <- ternDataReply{err: msg.err}
				return msg
			}
			for _, statement := range statements {
				if err := script.Context.Err(); err != nil {
					msg.outcomes = append(msg.outcomes, scriptOutcome{statement: statement, startedAt: time.Now(), err: err})
					break
				}
				exec := script.Service.Execute
				if readOnly {
					exec = script.Service.ExecuteReadOnly
				}
				started := time.Now()
				result, err := exec(script.Context, statement)
				msg.outcomes = append(msg.outcomes, scriptOutcome{statement: statement, startedAt: started, result: result, err: err})
				if err != nil {
					msg.err = fmt.Errorf("statement %d: %w", len(msg.outcomes), err)
					break
				}
				msg.last = result
			}
			if msg.err != nil {
				message.reply <- ternDataReply{err: msg.err}
				return msg
			}
			msg.text = fmt.Sprintf("Ran %d statements from %s", len(msg.outcomes), path)
			message.reply <- ternDataReply{text: msg.text}
			return msg
		}
	case "schema-diff":
		name := strings.TrimSpace(request.Profile)
		if name == "" {
			return fail(errors.New("profile name is required"))
		}
		var other profile.Profile
		found := false
		for _, saved := range m.connection.component.Profiles {
			if saved.ID == m.profileID {
				continue
			}
			if strings.EqualFold(saved.Name, name) || saved.ID == name {
				other, found = saved, true
				break
			}
		}
		if !found {
			return fail(fmt.Errorf("profile %q not found", name))
		}
		pluginID, target, plan, err := profileOpenSetup(other)
		if err != nil {
			return fail(err)
		}
		currentProduct := m.databaseInfo.Product
		currentService := m.Database
		currentObjects := append([]sharedsql.SchemaObject(nil), m.schema.component.Objects...)
		currentDatabase := ""
		if currentProduct == "MySQL" {
			currentDatabase = strings.TrimSpace(m.connection.component.Form.Values.Target)
		}
		otherDatabase := ""
		if other.Driver == profile.DriverMySQL {
			otherDatabase = strings.TrimSpace(other.Target)
		}
		openDatabase := m.openDatabase
		appContext := m.appContext
		startedAt := time.Now()
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(appContext, 30*time.Second)
			defer cancel()
			msg := ternDataActionDoneMsg{session: s.id, action: action, target: other.Name, startedAt: startedAt}
			left, err := buildSchemaSnapshot(ctx, currentService, currentProduct, currentObjects, currentDatabase)
			if err != nil {
				msg.err = err
				message.reply <- ternDataReply{err: err}
				return msg
			}
			opened, tunnel, err := openWithTunnelPlan(ctx, openDatabase, pluginID, target, plan)
			if err != nil {
				msg.err = err
				message.reply <- ternDataReply{err: err}
				return msg
			}
			defer func() {
				if opened.Service != nil {
					_ = opened.Service.Close()
				}
				if tunnel != nil {
					tunnel.Close()
				}
			}()
			right, err := buildSchemaSnapshot(ctx, opened.Service, opened.Info.Product, opened.Objects, otherDatabase)
			if err != nil {
				msg.err = err
				message.reply <- ternDataReply{err: err}
				return msg
			}
			report := schemadiff.Diff(left, right)
			text := report.String()
			if !report.Empty() {
				text = fmt.Sprintf("+%d added · -%d removed · ~%d changed\n\n%s", report.Added, report.Removed, report.Changed, text)
			}
			msg.text = text
			message.reply <- ternDataReply{text: text}
			return msg
		}
	}
	return fail(fmt.Errorf("unknown data action %q", request.Action))
}

func (m Model) ternDataActionFinished(done ternDataActionDoneMsg) (tea.Model, tea.Cmd) {
	s := m.ternActive
	if s == nil || done.session != s.id || s.openTag != m.openTag || s.connectionID != m.connectionID {
		return m, nil
	}
	// A script run owns the workflow slot started in ternDataAction.
	if done.action == "run-sql" && m.Running() {
		_, _ = m.Workflow.FinishQuery()
	}
	var commands []tea.Cmd
	if done.err != nil {
		m.setStatus(safeText(done.action + " failed: " + done.err.Error()))
	} else if done.text != "" {
		m.setStatus(safeText(done.text))
	}
	switch done.action {
	case "import":
		statement := fmt.Sprintf("IMPORT %s INTO %s", done.path, done.target)
		status := "success"
		if done.err != nil {
			status = "failed"
		}
		entry := queryLogEntry{StartedAt: done.startedAt, Statement: statement, Duration: time.Since(done.startedAt), Message: done.text, Status: status, Replayable: false}
		if done.err != nil {
			entry.Message = done.err.Error()
		}
		if cmd := m.appendQueryLog(entry); cmd != nil {
			commands = append(commands, cmd)
		}
		commands = append(commands, m.loadSchema())
	case "run-sql":
		for _, outcome := range done.outcomes {
			status := "success"
			message := ""
			if outcome.err != nil {
				status = "failed"
				if errors.Is(outcome.err, context.Canceled) {
					status = "canceled"
					message = "canceled"
				} else {
					message = outcome.err.Error()
				}
			} else {
				message = queryLogMessage(outcome.statement, outcome.result.RowsAffected, len(outcome.result.Rows))
			}
			statement := writeLogStatement(outcome.statement, outcome.result)
			entry := withStatementMetadata(queryLogEntry{StartedAt: outcome.startedAt, Statement: statement, Duration: time.Since(outcome.startedAt), Message: message, Status: status, Replayable: true}, outcome.result.StatementMetadata)
			if cmd := m.appendQueryLog(entry); cmd != nil {
				commands = append(commands, cmd)
			}
		}
		if done.err == nil && len(done.outcomes) > 0 {
			m.setResults(done.last)
		}
		commands = append(commands, m.loadSchema())
	}
	return m, tea.Batch(commands...)
}
