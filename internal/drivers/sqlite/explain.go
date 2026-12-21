package sqlite

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

const (
	explainModeQueryPlan = "query-plan"
	explainModeBytecode  = "bytecode"

	explainTruncatedWarning = "Plan output was truncated at the display cap."
)

func explainModes() []driver.ExplainMode {
	return []driver.ExplainMode{
		{ID: explainModeQueryPlan, Label: "EXPLAIN QUERY PLAN"},
		{ID: explainModeBytecode, Label: "EXPLAIN"},
	}
}

// ExplainOptions reports the plan modes valid for one statement. SQLite's
// EXPLAIN variants are read-only and never execute the underlying statement,
// so every valid non-EXPLAIN statement supports both modes.
func (s *Service) ExplainOptions(ctx context.Context, statement string) ([]driver.ExplainMode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateExplainStatement(statement); err != nil {
		return nil, nil
	}
	return explainModes(), nil
}

func (s *Service) Explain(ctx context.Context, request driver.ExplainRequest) (driver.ExplainPlan, error) {
	if err := ctx.Err(); err != nil {
		return driver.ExplainPlan{}, err
	}
	if err := validateExplainStatement(request.Statement); err != nil {
		return driver.ExplainPlan{}, err
	}
	mode, err := normalizeExplainMode(request.Mode)
	if err != nil {
		return driver.ExplainPlan{}, err
	}

	var wrapped string
	switch mode {
	case explainModeQueryPlan:
		wrapped = "EXPLAIN QUERY PLAN " + request.Statement
	case explainModeBytecode:
		wrapped = "EXPLAIN " + request.Statement
	}
	result, err := s.executeValidated(ctx, wrapped)
	if err != nil {
		return driver.ExplainPlan{}, err
	}

	plan := driver.ExplainPlan{
		Statement: wrapped,
		Mode:      mode,
		Nodes:     []driver.ExplainNode{},
		RawFormat: "text",
	}
	switch mode {
	case explainModeQueryPlan:
		plan.Nodes, plan.Raw, err = parseQueryPlan(result)
	case explainModeBytecode:
		plan.Nodes, plan.Raw, err = parseBytecode(result)
	}
	if err != nil {
		return driver.ExplainPlan{}, err
	}
	if result.Truncated {
		plan.Warnings = append(plan.Warnings, explainTruncatedWarning)
	}
	return plan, nil
}

func validateExplainStatement(statement string) error {
	if err := ValidateStatement(statement); err != nil {
		return err
	}
	switch sharedsql.StatementKeyword(statement) {
	case "", "EXPLAIN":
		return errors.New("statement cannot be explained")
	default:
		return nil
	}
}

func normalizeExplainMode(mode string) (string, error) {
	if mode == "" {
		return explainModeQueryPlan, nil
	}
	switch mode {
	case explainModeQueryPlan, explainModeBytecode:
		return mode, nil
	default:
		return "", fmt.Errorf("unknown explain mode %q", mode)
	}
}

type queryPlanRow struct {
	id     int
	parent int
	detail string
}

func parseQueryPlan(result driver.Result) ([]driver.ExplainNode, string, error) {
	rows, err := decodeQueryPlanRows(result)
	if err != nil {
		return nil, "", err
	}
	if len(rows) == 0 {
		return []driver.ExplainNode{}, "", nil
	}

	children := make(map[int][]int, len(rows))
	idIndex := make(map[int]int, len(rows))
	for index, row := range rows {
		children[row.parent] = append(children[row.parent], index)
		if _, exists := idIndex[row.id]; !exists {
			idIndex[row.id] = index
		}
	}

	visited := make([]bool, len(rows))
	var build func(parent, depth int) []driver.ExplainNode
	build = func(parent, depth int) []driver.ExplainNode {
		if depth > sharedsql.MaxExplainDepth {
			return nil
		}
		indices := children[parent]
		if len(indices) == 0 {
			return nil
		}
		nodes := make([]driver.ExplainNode, 0, len(indices))
		for _, index := range indices {
			if visited[index] {
				continue
			}
			visited[index] = true
			row := rows[index]
			category, relation, indexName := classifyQueryPlanDetail(row.detail)
			node := driver.ExplainNode{
				ID:       strconv.Itoa(row.id),
				NodeType: row.detail,
				Category: category,
				Relation: relation,
				Index:    indexName,
				Details:  []string{row.detail},
			}
			node.Children = build(row.id, depth+1)
			nodes = append(nodes, node)
		}
		return nodes
	}

	nodes := build(0, 0)
	raw := formatQueryPlanRaw(rows, idIndex)
	return nodes, raw, nil
}

func decodeQueryPlanRows(result driver.Result) ([]queryPlanRow, error) {
	columnIndex := func(name string, fallback int) int {
		for index, column := range result.Columns {
			if strings.EqualFold(strings.TrimSpace(column), name) {
				return index
			}
		}
		return fallback
	}
	idColumn := columnIndex("id", 0)
	parentColumn := columnIndex("parent", 1)
	detailColumn := columnIndex("detail", 3)

	rows := make([]queryPlanRow, 0, len(result.Rows))
	for _, values := range result.Rows {
		id, err := parsePlanInt(cellText(values, idColumn), idColumn)
		if err != nil {
			return nil, fmt.Errorf("parsing query plan id: %w", err)
		}
		parent, err := parsePlanInt(cellText(values, parentColumn), parentColumn)
		if err != nil {
			return nil, fmt.Errorf("parsing query plan parent: %w", err)
		}
		rows = append(rows, queryPlanRow{id: id, parent: parent, detail: cellText(values, detailColumn)})
	}
	return rows, nil
}

func parsePlanInt(value string, _ int) (int, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, nil
	}
	number, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("invalid number %q: %w", value, err)
	}
	return number, nil
}

func cellText(values []*string, index int) string {
	if index < 0 || index >= len(values) || values[index] == nil {
		return ""
	}
	return *values[index]
}

func queryPlanDepth(rows []queryPlanRow, idIndex map[int]int) []int {
	depths := make([]int, len(rows))
	for index := range rows {
		depth := 0
		parent := rows[index].parent
		seen := map[int]bool{}
		for parent != 0 && depth < sharedsql.MaxExplainDepth {
			if seen[parent] {
				break
			}
			seen[parent] = true
			parentIndex, ok := idIndex[parent]
			if !ok {
				break
			}
			depth++
			parent = rows[parentIndex].parent
		}
		depths[index] = depth
	}
	return depths
}

func formatQueryPlanRaw(rows []queryPlanRow, idIndex map[int]int) string {
	depths := queryPlanDepth(rows, idIndex)
	var builder strings.Builder
	for index, row := range rows {
		if index > 0 {
			builder.WriteByte('\n')
		}
		builder.WriteString(strings.Repeat("  ", depths[index]))
		builder.WriteString(row.detail)
	}
	return builder.String()
}

func classifyQueryPlanDetail(detail string) (driver.ExplainCategory, string, string) {
	trimmed := strings.TrimSpace(detail)
	upper := strings.ToUpper(trimmed)

	switch {
	case upper == "SCAN CONSTANT ROW" || strings.HasPrefix(upper, "SCAN CONSTANT ROW "):
		return driver.ExplainCategoryTableScan, "", ""
	case upper == "SCAN" || strings.HasPrefix(upper, "SCAN "):
		relation, suffix := splitPlanTarget(trimmed[len("SCAN"):])
		return driver.ExplainCategoryTableScan, relation, extractPlanIndex(suffix)
	case upper == "SEARCH" || strings.HasPrefix(upper, "SEARCH "):
		relation, suffix := splitPlanTarget(trimmed[len("SEARCH"):])
		index := extractPlanIndex(suffix)
		category := driver.ExplainCategoryLookup
		if searchUsesIndex(suffix) {
			category = driver.ExplainCategoryIndexScan
		}
		return category, relation, index
	case strings.HasPrefix(upper, "USE TEMP B-TREE"):
		if strings.Contains(upper, "GROUP BY") {
			return driver.ExplainCategoryAggregate, "", ""
		}
		return driver.ExplainCategorySort, "", ""
	case strings.HasPrefix(upper, "CO-ROUTINE") || strings.HasPrefix(upper, "MATERIALIZE"):
		return driver.ExplainCategoryMaterialize, "", ""
	case strings.Contains(upper, "COMPOUND QUERY") || strings.Contains(upper, "UNION") || strings.Contains(upper, "SUBQUERY"):
		return driver.ExplainCategoryResult, "", ""
	default:
		return driver.ExplainCategoryOther, "", ""
	}
}

func splitPlanTarget(rest string) (string, string) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", ""
	}
	if rest[0] == '"' || rest[0] == '`' || rest[0] == '[' {
		open := rest[0]
		close := open
		if open == '[' {
			close = ']'
		}
		if end := strings.IndexByte(rest[1:], close); end >= 0 {
			name := rest[1 : end+1]
			suffix := strings.TrimSpace(rest[end+2:])
			return name, suffix
		}
	}
	end := strings.IndexAny(rest, " \t\r\n")
	if end < 0 {
		return unquotePlanName(rest), ""
	}
	return unquotePlanName(rest[:end]), strings.TrimSpace(rest[end:])
}

func unquotePlanName(name string) string {
	if len(name) >= 2 {
		switch {
		case name[0] == '"' && name[len(name)-1] == '"',
			name[0] == '`' && name[len(name)-1] == '`',
			name[0] == '[' && name[len(name)-1] == ']':
			return name[1 : len(name)-1]
		}
	}
	return name
}

func extractPlanIndex(suffix string) string {
	trimmed := strings.TrimSpace(suffix)
	if trimmed == "" {
		return ""
	}
	upper := strings.ToUpper(trimmed)
	indexAt := strings.Index(upper, "USING")
	if indexAt < 0 {
		return ""
	}
	rest := strings.TrimSpace(trimmed[indexAt+len("USING"):])
	restUpper := strings.ToUpper(rest)
	for _, prefix := range []string{"AUTOMATIC COVERING INDEX", "AUTOMATIC INDEX", "COVERING INDEX", "UNIQUE INDEX", "INDEX"} {
		if !strings.HasPrefix(restUpper, prefix) {
			continue
		}
		if len(rest) > len(prefix) {
			next := rest[len(prefix)]
			if next != ' ' && next != '\t' && next != '\r' && next != '\n' {
				continue
			}
		}
		tail := strings.TrimSpace(rest[len(prefix):])
		if tail == "" {
			return ""
		}
		end := strings.IndexAny(tail, " \t\r\n(")
		if end < 0 {
			return unquotePlanName(tail)
		}
		return unquotePlanName(tail[:end])
	}
	return ""
}

func searchUsesIndex(suffix string) bool {
	upper := strings.ToUpper(suffix)
	return strings.Contains(upper, "INDEX") || strings.Contains(upper, "PRIMARY KEY")
}

func parseBytecode(result driver.Result) ([]driver.ExplainNode, string, error) {
	if len(result.Rows) == 0 {
		return []driver.ExplainNode{}, "", nil
	}
	columnIndex := func(name string, fallback int) int {
		for index, column := range result.Columns {
			if strings.EqualFold(strings.TrimSpace(column), name) {
				return index
			}
		}
		return fallback
	}
	addrColumn := columnIndex("addr", 0)
	opcodeColumn := columnIndex("opcode", 1)
	parameterColumns := [5]int{
		columnIndex("p1", 2),
		columnIndex("p2", 3),
		columnIndex("p3", 4),
		columnIndex("p4", 5),
		columnIndex("p5", 6),
	}
	commentColumn := columnIndex("comment", 7)

	opcodes := make([]driver.ExplainNode, 0, len(result.Rows))
	lines := make([]string, 0, len(result.Rows))
	for _, values := range result.Rows {
		addr := cellText(values, addrColumn)
		opcode := cellText(values, opcodeColumn)
		comment := cellText(values, commentColumn)

		parts := make([]string, 0, 8)
		appendPart := func(value string) {
			if strings.TrimSpace(value) != "" {
				parts = append(parts, value)
			}
		}
		appendPart(addr)
		appendPart(opcode)
		for _, column := range parameterColumns {
			appendPart(cellText(values, column))
		}
		appendPart(comment)
		line := strings.Join(parts, " ")
		lines = append(lines, line)

		opcodes = append(opcodes, driver.ExplainNode{
			ID:       addr,
			NodeType: opcode,
			Category: bytecodeCategory(opcode),
			Details:  []string{line},
		})
	}

	root := driver.ExplainNode{
		NodeType: "Bytecode program",
		Category: driver.ExplainCategoryResult,
		Children: opcodes,
	}
	return []driver.ExplainNode{root}, strings.Join(lines, "\n"), nil
}

func bytecodeCategory(opcode string) driver.ExplainCategory {
	switch strings.ToUpper(strings.TrimSpace(opcode)) {
	case "OPENREAD", "TABLELOCK":
		return driver.ExplainCategoryTableScan
	case "SEEKGE", "SEEKGT", "IDXGE", "IDXGT", "IDXLE", "IDXLT":
		return driver.ExplainCategoryIndexScan
	case "SORTEROPEN", "SORT":
		return driver.ExplainCategorySort
	case "AGGSTEP", "AGGFINAL", "AGGVALUE", "AGGINVERSE":
		return driver.ExplainCategoryAggregate
	case "RESULTROW", "RESULT":
		return driver.ExplainCategoryResult
	case "INSERT", "UPDATE", "DELETE", "TRANSACTION", "JOURNAL":
		return driver.ExplainCategoryModify
	default:
		return driver.ExplainCategoryOther
	}
}
