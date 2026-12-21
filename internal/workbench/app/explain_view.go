package app

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	explainmodel "github.com/l3aro/perk-workbench/internal/explain"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func explainHeatStyle(level explainmodel.HeatLevel) lipgloss.Style {
	color := colorMuted
	switch level {
	case explainmodel.HeatCool:
		color = colorSuccess
	case explainmodel.HeatWarm:
		color = colorWarn
	case explainmodel.HeatHot:
		color = colorDanger
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color)).Bold(true)
}

func explainCategoryStyle(category sharedsql.ExplainCategory) lipgloss.Style {
	color := colorMuted
	switch category {
	case sharedsql.ExplainCategoryResult:
		color = colorPrimary
	case sharedsql.ExplainCategorySort:
		color = colorFocused
	case sharedsql.ExplainCategoryJoin:
		color = colorSecondary
	case sharedsql.ExplainCategoryTableScan:
		color = colorWarn
	case sharedsql.ExplainCategoryIndexScan:
		color = colorSuccess
	case sharedsql.ExplainCategoryLookup:
		color = colorPrimary
	case sharedsql.ExplainCategoryMaterialize:
		color = colorMuted
	case sharedsql.ExplainCategoryAggregate:
		color = colorFocused
	case sharedsql.ExplainCategoryExchange:
		color = colorWarn
	case sharedsql.ExplainCategoryModify:
		color = colorDanger
	}
	return lipgloss.NewStyle().Foreground(lipgloss.Color(color))
}

func explainTreePrefixes(nodes []explainmodel.Node) []string {
	prefixes := make([]string, len(nodes))
	var walk func(index int, ancestry []bool)
	walk = func(index int, ancestry []bool) {
		node := nodes[index]
		if len(ancestry) > 0 {
			var builder strings.Builder
			for _, last := range ancestry[:len(ancestry)-1] {
				if last {
					builder.WriteString("   ")
				} else {
					builder.WriteString("│  ")
				}
			}
			if ancestry[len(ancestry)-1] {
				builder.WriteString("└─ ")
			} else {
				builder.WriteString("├─ ")
			}
			prefixes[index] = builder.String()
		}
		for position, child := range node.Children {
			last := position == len(node.Children)-1
			walk(child, append(append([]bool(nil), ancestry...), last))
		}
	}
	for _, root := range nodesRoots(nodes) {
		walk(root, nil)
	}
	return prefixes
}

func nodesRoots(nodes []explainmodel.Node) []int {
	var roots []int
	for index, node := range nodes {
		if node.Parent < 0 {
			roots = append(roots, index)
		}
	}
	return roots
}

func explainNodeRow(node explainmodel.Node, prefix string, width int) string {
	glyph := explainCategoryStyle(node.Category).Render(explainmodel.CategoryGlyph(node.Category))
	title := explainmodel.NodeTitle(node)
	left := prefix + glyph + " " + safeText(title)
	if node.Relation != "" {
		left += " · " + safeText(node.Relation)
	}
	if node.Index != "" {
		left += " [" + safeText(node.Index) + "]"
	}
	rightParts := make([]string, 0, 3)
	if node.CostShare != nil {
		rightParts = append(rightParts, explainHeatStyle(node.Heat).Render(explainmodel.FormatCostShare(node.CostShare)))
	}
	if node.RowMismatch != nil {
		rightParts = append(rightParts, explainHeatStyle(explainmodel.HeatWarm).Render(explainmodel.FormatMismatch(node.RowMismatch)))
	}
	if node.Rows != nil {
		rightParts = append(rightParts, statusStyle.Render("rows "+explainmodel.FormatNumber(node.Rows)))
	}
	right := strings.Join(rightParts, " ")
	leftWidth := ansi.StringWidth(left)
	rightWidth := ansi.StringWidth(right)
	if right != "" && leftWidth+1+rightWidth > width {
		left = ansi.Truncate(left, max(width-rightWidth-1, 1), "…")
		leftWidth = ansi.StringWidth(left)
	}
	if right == "" {
		return ansi.Truncate(left, width, "…")
	}
	gap := max(width-leftWidth-rightWidth, 1)
	return left + strings.Repeat(" ", gap) + right
}

func explainDetailLines(node *explainmodel.Node, width int) []string {
	if node == nil {
		return []string{"", ""}
	}
	category := explainCategoryStyle(node.Category).Render(explainmodel.CategoryLabel(node.Category))
	parts := []string{explainHeatStyle(node.Heat).Render("◆") + " " + safeText(explainmodel.NodeTitle(*node)), category}
	if node.Relation != "" {
		parts = append(parts, "on "+safeText(node.Relation))
	}
	if node.Index != "" {
		parts = append(parts, "["+safeText(node.Index)+"]")
	}
	if node.CostShare != nil {
		parts = append(parts, "cost "+explainmodel.FormatCostShare(node.CostShare))
	}
	if node.Cost != nil {
		parts = append(parts, "total "+explainmodel.FormatFloat(*node.Cost))
	}
	if node.Rows != nil {
		parts = append(parts, "est "+explainmodel.FormatNumber(node.Rows))
	}
	if node.ActualRows != nil {
		actual := "actual " + explainmodel.FormatNumber(node.ActualRows)
		if node.RowMismatch != nil {
			actual += " " + explainmodel.FormatMismatch(node.RowMismatch)
		}
		parts = append(parts, actual)
	}
	first := ansi.Truncate(strings.Join(parts, " · "), width, "…")
	detail := strings.Join(node.Details, " · ")
	if detail == "" {
		detail = "no additional details"
	}
	second := statusStyle.Render(ansi.Truncate(safeText(detail), width, "…"))
	return []string{first, second}
}

func explainHeaderLine(state *explainState, width int) string {
	left := "◆ Plan"
	if state.mode != "" {
		left += " · " + explainmodel.ModeLabel(state.mode)
	}
	left += fmt.Sprintf(" · %d nodes", len(state.model.Nodes))
	views := []string{"Graph", "Summary", "Raw"}
	labels := make([]string, len(views))
	for index, label := range views {
		if explainViewMode(index) == state.view {
			labels[index] = explainHeatStyle(explainmodel.HeatWarm).Render("[" + label + "]")
		} else {
			labels[index] = statusStyle.Render(label)
		}
	}
	right := strings.Join(labels, " ") + " " + statusStyle.Render("p view")
	leftWidth, rightWidth := ansi.StringWidth(left), ansi.StringWidth(right)
	if leftWidth+1+rightWidth > width {
		left = ansi.Truncate(left, max(width-rightWidth-1, 1), "…")
		leftWidth = ansi.StringWidth(left)
	}
	gap := max(width-leftWidth-rightWidth, 1)
	return explainHeatStyle(explainmodel.HeatWarm).Render(left) + strings.Repeat(" ", gap) + right
}

// explainViewportView renders the active explain view in the query tab's
// result area. It returns table.Height()+1 lines, matching the normal table
// viewport (header plus rows).
func (m Model) explainViewportView(state *explainState, width int) string {
	height := m.queryLog.results.Height()
	width = max(width, 1)
	lines := make([]string, 0, height+1)
	switch state.view {
	case explainViewSummary:
		resizeResultsTable(&state.summary, width, max(m.layout.resultsHeight-5, 2))
		return tableViewportViewWithAlignment(state.summary, state.summaryNumericColumns, state.summaryOffset, width, state.summaryColumn)
	case explainViewRaw:
		if len(state.rawLines) == 0 {
			lines = append(lines, explainHeaderLine(state, width), "(no raw plan)", "")
			for len(lines) < height+1 {
				lines = append(lines, "")
			}
			return strings.Join(lines[:height+1], "\n")
		}
		state.rawOffset = min(max(state.rawOffset, 0), max(len(state.rawLines)-1, 0))
		bodyRows := max(height, 1)
		for index := state.rawOffset; index < len(state.rawLines) && len(lines)-1 < bodyRows; index++ {
			lines = append(lines, statusStyle.Render(ansi.Truncate(safeText(state.rawLines[index]), width, "…")))
		}
		for len(lines)-1 < bodyRows {
			lines = append(lines, "")
		}
		return strings.Join(append([]string{explainHeaderLine(state, width)}, lines...)[:height+1], "\n")
	}

	lines = append(lines, explainHeaderLine(state, width))
	if len(state.model.Nodes) == 0 {
		lines = append(lines, "No plan nodes returned.")
		if len(state.model.Plan.Warnings) > 0 {
			lines = append(lines, statusStyle.Render(ansi.Truncate(safeText(strings.Join(state.model.Plan.Warnings, " · ")), width, "…")))
		}
		for len(lines) < height+1 {
			lines = append(lines, "")
		}
		return strings.Join(lines[:height+1], "\n")
	}
	detailRows := 2
	if height < 5 {
		detailRows = 0
	}
	bodyRows := max(height-detailRows, 1)
	state.selected = min(max(state.selected, 0), len(state.model.Nodes)-1)
	if state.selected < state.graphOffset {
		state.graphOffset = state.selected
	}
	if state.selected >= state.graphOffset+bodyRows {
		state.graphOffset = state.selected - bodyRows + 1
	}
	state.graphOffset = min(max(state.graphOffset, 0), max(len(state.model.Nodes)-bodyRows, 0))
	prefixes := explainTreePrefixes(state.model.Nodes)
	nodeRows := make([]string, 0, len(state.model.Nodes))
	for index, node := range state.model.Nodes {
		row := explainNodeRow(node, prefixes[index], width)
		if index == state.selected {
			row = lipgloss.NewStyle().Background(lipgloss.Color(colorStripe)).Width(width).Render(row)
		}
		nodeRows = append(nodeRows, row)
	}
	for index := state.graphOffset; index < len(nodeRows) && len(lines) < 1+bodyRows; index++ {
		lines = append(lines, nodeRows[index])
	}
	for len(lines) < 1+bodyRows {
		lines = append(lines, "")
	}
	if detailRows > 0 {
		detail := explainDetailLines(state.selectedNode(), width)
		lines = append(lines, detail[:detailRows]...)
	}
	for len(lines) < height+1 {
		lines = append(lines, "")
	}
	return strings.Join(lines[:height+1], "\n")
}

// handleExplainKey handles navigation when a visual plan is active in the
// query tab. It reports whether the key was consumed; unhandled keys fall
// through to the ordinary query-tab bindings (run, export, palette).
func (m *Model) handleExplainKey(keyPress tea.KeyPressMsg, keys uikit.KeyMatcher, prepared uikit.PreparedKeyStroke) (tea.Cmd, bool) {
	state := m.queryLog.explain
	if state == nil {
		return nil, false
	}
	if uikit.MatchPrepared(keys, prepared, "explain.view", []uikit.Scope{uikit.ScopeView, uikit.ScopeGlobal}) {
		state.cycleExplainView()
		return nil, true
	}
	if state.view == explainViewSummary {
		if moveTableCell(&state.summary, &state.summaryColumn, &state.summaryOffset, m.layout.tableViewportWidth, keyPress) {
			state.selected = min(max(state.summary.Cursor(), 0), max(len(state.model.Nodes)-1, 0))
			return nil, true
		}
		if keyPress.Key().Code == tea.KeyEscape {
			return nil, false
		}
		updated, command := state.summary.Update(keyPress)
		state.summary = updated
		state.selected = min(max(state.summary.Cursor(), 0), max(len(state.model.Nodes)-1, 0))
		return command, true
	}
	page := max(m.queryLog.results.Height()-2, 1)
	if state.view == explainViewRaw {
		page = max(m.queryLog.results.Height()-1, 1)
		switch keyPress.Key().Code {
		case tea.KeyUp, 'k':
			state.rawOffset = max(state.rawOffset-1, 0)
			return nil, true
		case tea.KeyDown, 'j':
			state.rawOffset = min(state.rawOffset+1, max(len(state.rawLines)-1, 0))
			return nil, true
		case tea.KeyPgUp:
			state.rawOffset = max(state.rawOffset-page, 0)
			return nil, true
		case tea.KeyPgDown:
			state.rawOffset = min(state.rawOffset+page, max(len(state.rawLines)-1, 0))
			return nil, true
		case tea.KeyHome:
			state.rawOffset = 0
			return nil, true
		case tea.KeyEnd:
			state.rawOffset = max(len(state.rawLines)-1, 0)
			return nil, true
		}
		return nil, false
	}
	switch keyPress.Key().Code {
	case tea.KeyUp, 'k':
		state.moveExplainSelection(-1, page)
		return nil, true
	case tea.KeyDown, 'j':
		state.moveExplainSelection(1, page)
		return nil, true
	case tea.KeyPgUp:
		state.moveExplainSelection(-page, page)
		return nil, true
	case tea.KeyPgDown:
		state.moveExplainSelection(page, page)
		return nil, true
	case tea.KeyHome:
		state.selected = 0
		state.graphOffset = 0
		return nil, true
	case tea.KeyEnd:
		state.selected = max(len(state.model.Nodes)-1, 0)
		return nil, true
	}
	return nil, false
}
