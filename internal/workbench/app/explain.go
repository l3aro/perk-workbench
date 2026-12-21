package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/l3aro/perk-workbench/internal/database/plugin"
	explainmodel "github.com/l3aro/perk-workbench/internal/explain"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
	"github.com/l3aro/perk-workbench/third_party/bubbles/table"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

type explainSucceededMsg struct {
	requestID  uint64
	generation uint64
	statement  string
	mode       string
	startedAt  time.Time
	plan       sharedsql.ExplainPlan
}

type explainFailedMsg struct {
	requestID  uint64
	generation uint64
	statement  string
	mode       string
	startedAt  time.Time
	err        error
}

type explainCanceledMsg struct {
	requestID  uint64
	generation uint64
	statement  string
	mode       string
	startedAt  time.Time
}

type explainViewMode uint8

const (
	explainViewGraph explainViewMode = iota
	explainViewSummary
	explainViewRaw
)

type explainState struct {
	plan      sharedsql.ExplainPlan
	model     explainmodel.Model
	statement string
	mode      string
	view      explainViewMode
	selected  int

	graphOffset int
	rawOffset   int
	rawLines    []string

	summary               table.Model
	summaryColumn         int
	summaryOffset         int
	summaryNumericColumns []bool
}

func (m Model) explainProvider() sharedsql.ExplainProvider {
	if provider, ok := m.Database.(sharedsql.ExplainProvider); ok {
		return provider
	}
	return nil
}

func (m Model) explainContext() context.Context {
	if m.appContext != nil {
		return m.appContext
	}
	return context.Background()
}

// explainOptionsFor asks the connected driver for the modes valid for one
// statement. Read-only connections hide modes that execute the statement.
// All dialect and engine-version rules live in the driver.
func (m Model) explainOptionsFor(ctx context.Context, statement string) []sharedsql.ExplainMode {
	provider := m.explainProvider()
	if provider == nil || strings.TrimSpace(statement) == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	modes := provider.ExplainOptions(ctx, statement)
	if sharedsql.ValidateExplainModes(modes) != nil {
		return nil
	}
	if !m.ReadOnly {
		return modes
	}
	filtered := make([]sharedsql.ExplainMode, 0, len(modes))
	for _, mode := range modes {
		if !mode.Analyze {
			filtered = append(filtered, mode)
		}
	}
	return filtered
}

func findExplainMode(modes []sharedsql.ExplainMode, id string) (sharedsql.ExplainMode, bool) {
	if id == "" && len(modes) > 0 {
		return modes[0], true
	}
	for _, mode := range modes {
		if mode.ID == id {
			return mode, true
		}
	}
	return sharedsql.ExplainMode{}, false
}

// openExplainPicker asks the driver for explain modes and opens the picker.
func (m *Model) openExplainPicker(statement string) tea.Cmd {
	statement = strings.TrimSpace(statement)
	if statement == "" {
		m.setStatus("nothing to explain")
		return nil
	}
	modes := m.explainOptionsFor(m.explainContext(), statement)
	if len(modes) == 0 {
		m.setStatus("explain is unavailable for this statement")
		return nil
	}
	picker := newExplainPicker(modes, statement, m.layout.tableViewportWidth)
	if picker == nil {
		m.setStatus("explain is unavailable for this statement")
		return nil
	}
	m.overlay.explainPicker = picker
	return picker.form.Init()
}

func (m Model) startExplainStatement(statement, mode string) (tea.Model, tea.Cmd) {
	return m.startExplainStatementContext(m.explainContext(), statement, mode)
}

func (m Model) startExplainStatementContext(ctx context.Context, statement, mode string) (tea.Model, tea.Cmd) {
	statement = strings.TrimSpace(statement)
	provider := m.explainProvider()
	if provider == nil {
		m.setStatus("explain is not supported by this driver")
		return m, nil
	}
	modes := m.explainOptionsFor(ctx, statement)
	selected, ok := findExplainMode(modes, mode)
	if !ok {
		m.setStatus("explain is unavailable for this statement")
		return m, nil
	}
	if m.ReadOnly && selected.Analyze {
		m.setStatus("explain analyze is unavailable on a read-only connection")
		return m, nil
	}
	query, ok := m.Workflow.StartExplain(ctx, statement)
	if !ok {
		m.setStatus("a query is already running")
		return m, nil
	}
	startedAt := time.Now()
	return m, func() tea.Msg {
		plan, err := provider.Explain(query.Context, sharedsql.ExplainRequest{Statement: query.Statement, Mode: selected.ID})
		if err == nil {
			return explainSucceededMsg{
				requestID: query.RequestID, generation: m.serviceGeneration,
				statement: query.Statement, mode: selected.ID, startedAt: startedAt, plan: plan,
			}
		}
		if errors.Is(err, context.Canceled) && !errors.Is(err, plugin.ErrOutcomeUnknown) {
			return explainCanceledMsg{
				requestID: query.RequestID, generation: m.serviceGeneration,
				statement: query.Statement, mode: selected.ID, startedAt: startedAt,
			}
		}
		return explainFailedMsg{
			requestID: query.RequestID, generation: m.serviceGeneration,
			statement: query.Statement, mode: selected.ID, startedAt: startedAt, err: err,
		}
	}
}

func newExplainState(plan sharedsql.ExplainPlan, statement, mode string) *explainState {
	if plan.Mode == "" {
		plan.Mode = mode
	}
	model := explainmodel.Build(plan)
	selected := hottestExplainNode(model)
	state := &explainState{
		plan:      plan,
		model:     model,
		statement: statement,
		mode:      mode,
		view:      explainViewGraph,
		selected:  selected,
	}
	state.rawLines = splitExplainRawLines(plan.Raw)
	state.buildSummary()
	return state
}

func hottestExplainNode(model explainmodel.Model) int {
	if len(model.Nodes) == 0 {
		return -1
	}
	best, bestShare := 0, -1.0
	for index, node := range model.Nodes {
		if node.CostShare != nil && *node.CostShare > bestShare {
			best, bestShare = index, *node.CostShare
		}
	}
	return best
}

func splitExplainRawLines(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	lines := strings.Split(raw, "\n")
	if len(lines) > 2000 {
		lines = append(lines[:2000], fmt.Sprintf("… %d more lines", len(lines)-2000))
	}
	return lines
}

func (s *explainState) buildSummary() {
	rowsData := s.model.SummaryRows()
	titles := []string{"#", "Operator", "Relation", "Index", "Cost", "Est rows", "Actual", "Δ"}
	rows := make([]table.Row, len(rowsData))
	for index, row := range rowsData {
		operator := strings.Repeat("  ", row.Depth) + row.Operator
		rows[index] = table.Row{
			fmt.Sprint(row.NodeIndex + 1), operator, row.Relation, row.IndexName,
			row.CostShare, row.Rows, row.ActualRows, row.Mismatch,
		}
	}
	s.summary = uikit.NewResultsTable()
	s.summary.SetRows(nil)
	s.summary.SetColumns(tableColumns(titles, rows))
	s.summary.SetRows(rows)
	s.summaryNumericColumns = make([]bool, len(titles))
	for _, index := range []int{0, 4, 5, 6, 7} {
		s.summaryNumericColumns[index] = true
	}
	s.summaryColumn, s.summaryOffset = 0, 0
	if s.selected >= 0 && s.selected < len(rows) {
		s.summary.SetCursor(s.selected)
	}
}

func (s *explainState) statusLine() string {
	view := "graph"
	switch s.view {
	case explainViewSummary:
		view = "summary"
	case explainViewRaw:
		view = "raw"
	}
	parts := []string{"plan", view, fmt.Sprintf("%d nodes", len(s.model.Nodes))}
	if s.mode != "" {
		parts = append(parts, explainmodel.ModeLabel(s.mode))
	}
	if s.selected >= 0 && s.selected < len(s.model.Nodes) {
		parts = append(parts, fmt.Sprintf("node %d/%d", s.selected+1, len(s.model.Nodes)))
	}
	return strings.Join(parts, " · ")
}

// selectedNode returns the active graph node, or nil for an empty plan.
func (s *explainState) selectedNode() *explainmodel.Node {
	if s.selected < 0 || s.selected >= len(s.model.Nodes) {
		return nil
	}
	return &s.model.Nodes[s.selected]
}

// moveExplainSelection moves the graph selection and keeps it in view.
func (s *explainState) moveExplainSelection(delta, viewportRows int) {
	if len(s.model.Nodes) == 0 {
		return
	}
	s.selected = min(max(s.selected+delta, 0), len(s.model.Nodes)-1)
	if s.selected < s.graphOffset {
		s.graphOffset = s.selected
	}
	if viewportRows > 0 && s.selected >= s.graphOffset+viewportRows {
		s.graphOffset = s.selected - viewportRows + 1
	}
}

// cycleExplainView switches Graph → Summary → Raw → Graph.
func (s *explainState) cycleExplainView() {
	s.view = (s.view + 1) % 3
	if s.view == explainViewSummary {
		if len(s.model.Nodes) > 0 && s.selected >= 0 && s.selected < len(s.model.Nodes) {
			s.summary.SetCursor(s.selected)
		}
		s.summary.Focus()
	} else {
		s.summary.Blur()
		if s.view == explainViewGraph && len(s.summary.Rows()) > 0 {
			s.selected = min(max(s.summary.Cursor(), 0), len(s.model.Nodes)-1)
		}
	}
}

func (m Model) updateExplainSuccess(message explainSucceededMsg) (tea.Model, tea.Cmd) {
	if !m.Workflow.MatchesQuery(message.requestID) {
		return m, nil
	}
	_, quit := m.Workflow.FinishQuery()
	state := newExplainState(message.plan, message.statement, message.mode)
	m.queryLog.explain = state
	m.resizeExplainTables()
	m.layout.resultsColumn, m.layout.resultsOffset = 0, 0
	m.queryLog.results.Focus()
	m.overlay.formMode.Mode = formModeNormal
	m.queryLog.editor.text.Blur()
	statement := strings.TrimSpace(message.statement)
	entry := queryLogEntry{
		ExecutionGeneration: message.generation,
		StartedAt:           message.startedAt,
		Statement:           statement,
		Duration:            time.Since(message.startedAt),
		Message:             fmt.Sprintf("explain · %d nodes", len(state.model.Nodes)),
		Status:              "success",
		Replayable:          true,
	}
	appendCmd := m.appendQueryLog(entry)
	m.setStatus("")
	if quit {
		return m, tea.Sequence(appendCmd, tea.Quit)
	}
	return m, appendCmd
}

func (m Model) updateExplainFailure(message explainFailedMsg) (tea.Model, tea.Cmd) {
	if !m.Workflow.MatchesQuery(message.requestID) {
		return m, nil
	}
	_, quit := m.Workflow.FinishQuery()
	statement := strings.TrimSpace(message.statement)
	if statement == "" {
		statement = message.mode
	}
	entry := queryLogEntry{
		ExecutionGeneration: message.generation,
		StartedAt:           message.startedAt,
		Statement:           statement,
		Duration:            time.Since(message.startedAt),
		Message:             "explain: " + message.err.Error(),
		Status:              "failed",
		Replayable:          true,
	}
	appendCmd := m.appendQueryLog(entry)
	m.setStatus(safeText("explain failed: " + message.err.Error()))
	m.chat.component.LastFailedQuery = message.statement
	m.chat.component.LastFailedError = message.err.Error()
	if quit {
		return m, tea.Sequence(appendCmd, tea.Quit)
	}
	return m, appendCmd
}

func (m Model) updateExplainCanceled(message explainCanceledMsg) (tea.Model, tea.Cmd) {
	if !m.Workflow.MatchesQuery(message.requestID) {
		return m, nil
	}
	_, quit := m.Workflow.FinishQuery()
	entry := queryLogEntry{
		ExecutionGeneration: message.generation,
		StartedAt:           message.startedAt,
		Statement:           message.statement,
		Duration:            time.Since(message.startedAt),
		Message:             "explain canceled",
		Status:              "canceled",
		Replayable:          true,
	}
	appendCmd := m.appendQueryLog(entry)
	if quit {
		return m, tea.Sequence(appendCmd, tea.Quit)
	}
	return m, appendCmd
}

func (m *Model) resizeExplainTables() {
	if m.queryLog.explain == nil {
		return
	}
	width := m.layout.tableViewportWidth
	height := max(m.layout.resultsHeight-5, 2)
	resizeResultsTable(&m.queryLog.explain.summary, width, height)
	m.queryLog.explain.summary.SetCursor(min(max(m.queryLog.explain.summary.Cursor(), 0), max(len(m.queryLog.explain.summary.Rows())-1, 0)))
}
