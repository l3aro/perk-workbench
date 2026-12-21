package mysql

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

const maxExplainParseDepth = 64

const (
	explainModePlan    = "plan"
	explainModeAnalyze = "analyze"
)

func (s *Service) ExplainOptions(ctx context.Context, statement string) ([]driver.ExplainMode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateStatement(statement); err != nil {
		return nil, explainValidationError(err)
	}
	keyword := sharedsql.StatementKeyword(statement)
	if !explainableKeyword(keyword) {
		return nil, nil
	}
	modes := []driver.ExplainMode{{ID: explainModePlan, Label: "EXPLAIN"}}
	if queryLikeKeyword(keyword) && s.supportsExplainAnalyze() {
		modes = append(modes, driver.ExplainMode{ID: explainModeAnalyze, Label: "EXPLAIN ANALYZE", Analyze: true})
	}
	return modes, nil
}

func (s *Service) Explain(ctx context.Context, request driver.ExplainRequest) (driver.ExplainPlan, error) {
	if err := ctx.Err(); err != nil {
		return driver.ExplainPlan{}, err
	}
	if err := validateStatement(request.Statement); err != nil {
		return driver.ExplainPlan{}, explainValidationError(err)
	}
	mode := request.Mode
	if mode == "" {
		mode = explainModePlan
	}
	keyword := sharedsql.StatementKeyword(request.Statement)
	switch mode {
	case explainModePlan:
		if !explainableKeyword(keyword) {
			return driver.ExplainPlan{}, explainValidationError(errors.New("statement does not support explain"))
		}
		return s.explainPlan(ctx, request.Statement)
	case explainModeAnalyze:
		if !queryLikeKeyword(keyword) {
			return driver.ExplainPlan{}, explainValidationError(errors.New("explain analyze is only supported for SELECT, TABLE, and WITH statements"))
		}
		if !s.supportsExplainAnalyze() {
			return driver.ExplainPlan{}, explainValidationError(errors.New("explain analyze requires MySQL 8.0.18 or later"))
		}
		return s.explainAnalyze(ctx, request.Statement)
	default:
		return driver.ExplainPlan{}, explainValidationError(fmt.Errorf("unsupported explain mode %q", request.Mode))
	}
}

func explainableKeyword(keyword string) bool {
	switch keyword {
	case "SELECT", "TABLE", "INSERT", "DELETE", "UPDATE", "REPLACE", "WITH":
		return true
	default:
		return false
	}
}

func queryLikeKeyword(keyword string) bool {
	switch keyword {
	case "SELECT", "TABLE", "WITH":
		return true
	default:
		return false
	}
}

func (s *Service) supportsExplainAnalyze() bool {
	if strings.Contains(strings.ToLower(s.info.Version), "mariadb") {
		return false
	}
	return mysqlVersionAtLeast(s.info.Version, 8, 0, 18)
}

func mysqlVersionAtLeast(version string, wantMajor, wantMinor, wantPatch int) bool {
	version = strings.TrimSpace(version)
	start := 0
	for start < len(version) && (version[start] < '0' || version[start] > '9') {
		start++
	}
	version = version[start:]
	var parts [3]int
	for index := range parts {
		end := 0
		for end < len(version) && version[end] >= '0' && version[end] <= '9' {
			end++
		}
		if end == 0 {
			break
		}
		value, err := strconv.Atoi(version[:end])
		if err != nil {
			return false
		}
		parts[index] = value
		version = version[end:]
		if index < len(parts)-1 {
			if len(version) == 0 || version[0] != '.' {
				break
			}
			version = version[1:]
		}
	}
	if parts[0] != wantMajor {
		return parts[0] > wantMajor
	}
	if parts[1] != wantMinor {
		return parts[1] > wantMinor
	}
	return parts[2] >= wantPatch
}

func explainValidationError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	if existing, ok := err.(*driver.OperationError); ok {
		return existing
	}
	return driver.NewOperationError(driver.KindValidation, err.Error())
}

func explainContextError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return nil
}

func explainJSONStatement(statement string) string {
	return "EXPLAIN FORMAT=JSON " + statement
}

func explainTabularStatement(statement string) string {
	return "EXPLAIN " + statement
}

func explainAnalyzeStatement(statement string) string {
	return "EXPLAIN ANALYZE " + statement
}

func (s *Service) explainPlan(ctx context.Context, statement string) (driver.ExplainPlan, error) {
	jsonStatement := explainJSONStatement(statement)
	raw, err := s.explainJSONCell(ctx, jsonStatement)
	if err == nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return driver.ExplainPlan{}, ctxErr
		}
		plan := driver.ExplainPlan{
			Statement: jsonStatement,
			Mode:      explainModePlan,
			Nodes:     []driver.ExplainNode{},
			RawFormat: "json",
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return plan, nil
		}
		nodes, parseErr := parseMySQLJSONPlan(raw)
		if parseErr != nil {
			return driver.ExplainPlan{}, fmt.Errorf("explaining statement: %w", parseErr)
		}
		plan.Nodes = nodes
		plan.Raw = formatMySQLJSONRaw(raw)
		return plan, nil
	}
	if ctxErr := explainContextError(ctx, err); ctxErr != nil {
		return driver.ExplainPlan{}, ctxErr
	}
	tableStatement := explainTabularStatement(statement)
	columns, rows, tableErr := s.explainTableRows(ctx, tableStatement)
	if tableErr != nil {
		if ctxErr := explainContextError(ctx, tableErr); ctxErr != nil {
			return driver.ExplainPlan{}, ctxErr
		}
		return driver.ExplainPlan{}, fmt.Errorf("explaining statement: %w", tableErr)
	}
	return driver.ExplainPlan{
		Statement: tableStatement,
		Mode:      explainModePlan,
		Nodes:     parseMySQLTabularPlan(columns, rows),
		Raw:       formatMySQLTabularRaw(columns, rows),
		RawFormat: "text",
	}, nil
}

func (s *Service) explainAnalyze(ctx context.Context, statement string) (driver.ExplainPlan, error) {
	analysisStatement := explainAnalyzeStatement(statement)
	raw, err := s.explainTextRows(ctx, analysisStatement)
	if err != nil {
		if ctxErr := explainContextError(ctx, err); ctxErr != nil {
			return driver.ExplainPlan{}, ctxErr
		}
		return driver.ExplainPlan{}, fmt.Errorf("explaining statement: %w", err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return driver.ExplainPlan{}, ctxErr
	}
	return driver.ExplainPlan{
		Statement: analysisStatement,
		Mode:      explainModeAnalyze,
		Nodes:     parseMySQLTreePlan(raw),
		Raw:       raw,
		RawFormat: "text",
	}, nil
}

func (s *Service) explainJSONCell(ctx context.Context, statement string) ([]byte, error) {
	rows, err := s.db.QueryContext(ctx, statement)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		var cell any
		if err := rows.Scan(&cell); err != nil {
			return nil, closeRows(rows, "scanning explain plan", err)
		}
		if err := rows.Err(); err != nil {
			return nil, closeRows(rows, "iterating explain plan", err)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("closing explain plan rows: %w", err)
		}
		return explainCellBytes(cell), nil
	}
	if err := rows.Err(); err != nil {
		return nil, closeRows(rows, "iterating explain plan", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("closing explain plan rows: %w", err)
	}
	return nil, nil
}

func (s *Service) explainTableRows(ctx context.Context, statement string) (columns []string, rows [][]string, err error) {
	result, err := s.db.QueryContext(ctx, statement)
	if err != nil {
		return nil, nil, err
	}
	columns, err = result.Columns()
	if err != nil {
		return nil, nil, closeRows(result, "reading explain columns", err)
	}
	for result.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := result.Scan(pointers...); err != nil {
			return nil, nil, closeRows(result, "scanning explain rows", err)
		}
		row := make([]string, len(columns))
		for index, value := range values {
			row[index] = explainCellString(value)
		}
		rows = append(rows, row)
	}
	if err := result.Err(); err != nil {
		return nil, nil, closeRows(result, "iterating explain rows", err)
	}
	if err := result.Close(); err != nil {
		return nil, nil, fmt.Errorf("closing explain rows: %w", err)
	}
	return columns, rows, nil
}

func (s *Service) explainTextRows(ctx context.Context, statement string) (string, error) {
	rows, err := s.db.QueryContext(ctx, statement)
	if err != nil {
		return "", err
	}
	columns, err := rows.Columns()
	if err != nil {
		return "", closeRows(rows, "reading explain columns", err)
	}
	var lines []string
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for index := range values {
			pointers[index] = &values[index]
		}
		if err := rows.Scan(pointers...); err != nil {
			return "", closeRows(rows, "scanning explain analyze rows", err)
		}
		parts := make([]string, len(columns))
		for index, value := range values {
			parts[index] = explainCellString(value)
		}
		lines = append(lines, strings.Join(parts, "\t"))
	}
	if err := rows.Err(); err != nil {
		return "", closeRows(rows, "iterating explain analyze rows", err)
	}
	if err := rows.Close(); err != nil {
		return "", fmt.Errorf("closing explain analyze rows: %w", err)
	}
	return strings.Join(lines, "\n"), nil
}

func explainCellBytes(cell any) []byte {
	switch value := cell.(type) {
	case nil:
		return nil
	case []byte:
		return append([]byte(nil), value...)
	case string:
		return []byte(value)
	default:
		return []byte(fmt.Sprint(value))
	}
}

func explainCellString(cell any) string {
	switch value := cell.(type) {
	case nil:
		return ""
	case []byte:
		return string(value)
	case string:
		return value
	default:
		return fmt.Sprint(value)
	}
}

func formatMySQLJSONRaw(raw []byte) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, trimmed, "", "  "); err != nil {
		return string(raw)
	}
	return indented.String()
}

func parseMySQLJSONPlan(raw []byte) ([]driver.ExplainNode, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("decoding explain plan JSON: %w", err)
	}
	if document == nil {
		return nil, errors.New("decoding explain plan JSON: empty document")
	}
	var nodes []driver.ExplainNode
	if queryBlock, ok := document["query_block"]; ok {
		nodes = parseMySQLJSONQueryBlockValue(queryBlock, 1)
	} else {
		nodes = parseMySQLJSONBody(document, 1)
	}
	if nodes == nil {
		nodes = []driver.ExplainNode{}
	}
	return nodes, nil
}

func parseMySQLJSONQueryBlockValue(value any, depth int) []driver.ExplainNode {
	switch typed := value.(type) {
	case map[string]any:
		return []driver.ExplainNode{parseMySQLJSONQueryBlock(typed, depth)}
	case []any:
		var nodes []driver.ExplainNode
		for _, item := range typed {
			nodes = append(nodes, parseMySQLJSONQueryBlockValue(item, depth+1)...)
		}
		return nodes
	default:
		return nil
	}
}

func parseMySQLJSONQueryBlock(block map[string]any, depth int) driver.ExplainNode {
	node := driver.ExplainNode{
		NodeType:  "Query block",
		Category:  driver.ExplainCategoryResult,
		CostModel: driver.ExplainCostUnknown,
	}
	if value, ok := mysqlJSONValueText(block["select_id"]); ok {
		node.Details = append(node.Details, "select_id="+value)
	}
	if message, ok := block["message"].(string); ok && message != "" {
		node.Details = append(node.Details, "message="+message)
	}
	appendMySQLCostInfoDetails(&node, block["cost_info"])
	if depth <= maxExplainParseDepth {
		node.Children = parseMySQLJSONBody(block, depth+1)
	}
	return node
}

func parseMySQLJSONBody(body map[string]any, depth int) []driver.ExplainNode {
	if depth > maxExplainParseDepth || body == nil {
		return nil
	}
	var nodes []driver.ExplainNode
	if table, ok := body["table"].(map[string]any); ok {
		nodes = append(nodes, parseMySQLJSONTable(table, depth+1))
	}
	if value, ok := body["nested_loop"]; ok {
		nodes = append(nodes, parseMySQLJSONNestedLoop(value, depth+1)...)
	}
	if operation, ok := body["ordering_operation"].(map[string]any); ok {
		nodes = append(nodes, parseMySQLJSONOperation("Sort", driver.ExplainCategorySort, operation, depth+1))
	}
	if operation, ok := body["grouping_operation"].(map[string]any); ok {
		nodes = append(nodes, parseMySQLJSONOperation("Aggregate", driver.ExplainCategoryAggregate, operation, depth+1))
	}
	if operation, ok := body["duplicates_removal"].(map[string]any); ok {
		nodes = append(nodes, parseMySQLJSONOperation("Distinct", driver.ExplainCategorySort, operation, depth+1))
	}
	if operation, ok := body["windowing"].(map[string]any); ok {
		nodes = append(nodes, parseMySQLJSONOperation("Window", driver.ExplainCategoryOther, operation, depth+1))
	}
	if value, ok := body["union_result"]; ok {
		nodes = append(nodes, parseMySQLJSONUnion(value, depth+1)...)
	}
	wrappers := []struct {
		key      string
		nodeType string
		category driver.ExplainCategory
	}{
		{"materialized_from_subquery", "Materialized subquery", driver.ExplainCategoryMaterialize},
		{"attached_subqueries", "Attached subqueries", driver.ExplainCategoryOther},
		{"select_list_subqueries", "Select list subqueries", driver.ExplainCategoryOther},
		{"optimized_away_subqueries", "Optimized away subqueries", driver.ExplainCategoryOther},
		{"query_specifications", "Query specifications", driver.ExplainCategoryResult},
	}
	for _, wrapper := range wrappers {
		value, ok := body[wrapper.key]
		if !ok || value == nil {
			continue
		}
		nodes = append(nodes, driver.ExplainNode{
			NodeType:  wrapper.nodeType,
			Category:  wrapper.category,
			CostModel: driver.ExplainCostUnknown,
			Children:  parseMySQLJSONSubqueryEntries(value, depth+1),
		})
	}
	if queryBlock, ok := body["query_block"]; ok {
		nodes = append(nodes, parseMySQLJSONQueryBlockValue(queryBlock, depth+1)...)
	}
	return nodes
}

func parseMySQLJSONNestedLoop(value any, depth int) []driver.ExplainNode {
	var children []driver.ExplainNode
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if entry, ok := item.(map[string]any); ok {
				children = append(children, parseMySQLJSONBody(entry, depth+1)...)
			}
		}
	case map[string]any:
		children = append(children, parseMySQLJSONBody(typed, depth+1)...)
	}
	if len(children) == 0 {
		return nil
	}
	if len(children) == 1 {
		return children
	}
	return []driver.ExplainNode{{
		NodeType:  "Nested loop",
		Category:  driver.ExplainCategoryJoin,
		CostModel: driver.ExplainCostUnknown,
		Children:  children,
	}}
}

func parseMySQLJSONOperation(nodeType string, category driver.ExplainCategory, body map[string]any, depth int) driver.ExplainNode {
	node := driver.ExplainNode{
		NodeType:  nodeType,
		Category:  category,
		CostModel: driver.ExplainCostUnknown,
	}
	appendMySQLFlagDetails(&node, body, "using_filesort", "using_temporary_table")
	node.Children = parseMySQLJSONBody(body, depth+1)
	return node
}

func parseMySQLJSONUnion(value any, depth int) []driver.ExplainNode {
	node := driver.ExplainNode{
		NodeType:  "Union",
		Category:  driver.ExplainCategoryResult,
		CostModel: driver.ExplainCostUnknown,
	}
	if body, ok := value.(map[string]any); ok {
		appendMySQLFlagDetails(&node, body, "using_temporary_table")
		if specifications, ok := body["query_specifications"]; ok {
			node.Children = parseMySQLJSONSubqueryEntries(specifications, depth+1)
		} else {
			node.Children = parseMySQLJSONBody(body, depth+1)
		}
	} else {
		node.Children = parseMySQLJSONSubqueryEntries(value, depth+1)
	}
	return []driver.ExplainNode{node}
}

func parseMySQLJSONSubqueryEntries(value any, depth int) []driver.ExplainNode {
	if depth > maxExplainParseDepth {
		return nil
	}
	switch typed := value.(type) {
	case map[string]any:
		if queryBlock, ok := typed["query_block"]; ok {
			return parseMySQLJSONQueryBlockValue(queryBlock, depth+1)
		}
		return parseMySQLJSONBody(typed, depth+1)
	case []any:
		var nodes []driver.ExplainNode
		for _, item := range typed {
			nodes = append(nodes, parseMySQLJSONSubqueryEntries(item, depth+1)...)
		}
		return nodes
	default:
		return nil
	}
}

func parseMySQLJSONTable(table map[string]any, depth int) driver.ExplainNode {
	name := mysqlJSONString(table["table_name"])
	rawAccess := strings.TrimSpace(mysqlJSONString(table["access_type"]))
	access := strings.ToLower(rawAccess)
	key := mysqlJSONString(table["key"])
	nodeType, category := mysqlTableOperator(access, name)
	node := driver.ExplainNode{
		NodeType: nodeType,
		Category: category,
		Relation: name,
	}
	if key != "" && !strings.EqualFold(key, "NULL") {
		node.Index = key
	}
	if rows, ok := mysqlJSONNumber(table["rows_examined_per_scan"]); ok {
		node.Rows = new(rows)
	} else if rows, ok := mysqlJSONNumber(table["rows_produced_per_join"]); ok {
		node.Rows = new(rows)
	}
	if rawAccess != "" {
		node.Details = append(node.Details, "access_type="+rawAccess)
	}
	for _, field := range []string{"key", "possible_keys", "rows_examined_per_scan", "rows_produced_per_join", "filtered"} {
		value, ok := table[field]
		if !ok {
			continue
		}
		if text, ok := mysqlJSONValueText(value); ok {
			node.Details = append(node.Details, field+"="+text)
		}
	}
	appendMySQLCostInfoDetails(&node, table["cost_info"])
	applyMySQLCostInfo(&node, table["cost_info"])
	appendMySQLFlagDetails(&node, table, "using_filesort", "using_temporary_table")
	if depth <= maxExplainParseDepth {
		node.Children = parseMySQLJSONBody(table, depth+1)
	}
	return node
}

func mysqlTableOperator(access, table string) (string, driver.ExplainCategory) {
	prefix := func(label string) string {
		if table == "" {
			return label
		}
		return label + " on " + table
	}
	switch strings.ToLower(strings.TrimSpace(access)) {
	case "all":
		return prefix("Table scan"), driver.ExplainCategoryTableScan
	case "index":
		return prefix("Index scan"), driver.ExplainCategoryIndexScan
	case "range":
		return prefix("Index lookup"), driver.ExplainCategoryIndexScan
	case "ref", "eq_ref", "const", "system", "ref_or_null", "unique_subquery", "index_subquery", "fulltext":
		return prefix("Index lookup"), driver.ExplainCategoryLookup
	case "index_merge":
		return prefix("Index scan"), driver.ExplainCategoryIndexScan
	case "":
		return prefix("Table access"), driver.ExplainCategoryOther
	default:
		return prefix("Table access") + " (" + access + ")", driver.ExplainCategoryOther
	}
}

func appendMySQLCostInfoDetails(node *driver.ExplainNode, raw any) {
	info, ok := raw.(map[string]any)
	if !ok || len(info) == 0 {
		return
	}
	keys := make([]string, 0, len(info))
	for key := range info {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if text, ok := mysqlJSONValueText(info[key]); ok {
			node.Details = append(node.Details, key+"="+text)
		}
	}
}

func applyMySQLCostInfo(node *driver.ExplainNode, raw any) {
	info, ok := raw.(map[string]any)
	if !ok {
		return
	}
	read, readOK := mysqlJSONNumber(info["read_cost"])
	eval, evalOK := mysqlJSONNumber(info["eval_cost"])
	if !readOK && !evalOK {
		return
	}
	total := 0.0
	if readOK {
		total += read
	}
	if evalOK {
		total += eval
	}
	node.Cost = new(total)
	node.CostModel = driver.ExplainCostSelf
}

func appendMySQLFlagDetails(node *driver.ExplainNode, body map[string]any, keys ...string) {
	for _, key := range keys {
		value, ok := body[key]
		if !ok {
			continue
		}
		if text, ok := mysqlJSONValueText(value); ok {
			node.Details = append(node.Details, key+"="+text)
		}
	}
}

func mysqlJSONString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func mysqlJSONValueText(value any) (string, bool) {
	switch typed := value.(type) {
	case nil:
		return "", false
	case string:
		return typed, true
	case json.Number:
		return typed.String(), true
	case bool:
		return strconv.FormatBool(typed), true
	case float64:
		return strconv.FormatFloat(typed, 'g', -1, 64), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			text, ok := mysqlJSONValueText(item)
			if !ok {
				text = "null"
			}
			parts = append(parts, text)
		}
		return strings.Join(parts, ","), true
	default:
		return "", false
	}
}

func mysqlJSONNumber(value any) (float64, bool) {
	var number float64
	switch typed := value.(type) {
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		number = parsed
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err != nil {
			return 0, false
		}
		number = parsed
	case float64:
		number = typed
	case int:
		number = float64(typed)
	case int64:
		number = float64(typed)
	default:
		return 0, false
	}
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, false
	}
	return number, true
}

func parseMySQLTreePlan(raw string) []driver.ExplainNode {
	type treeEntry struct {
		indent   int
		node     driver.ExplainNode
		children []*treeEntry
	}
	var roots []*treeEntry
	var stack []*treeEntry
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		indent, content, ok := mysqlTreeLine(line)
		if !ok {
			continue
		}
		entry := &treeEntry{indent: indent, node: parseMySQLTreeNode(content, line)}
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		if len(stack) == 0 {
			roots = append(roots, entry)
		} else {
			parent := stack[len(stack)-1]
			parent.children = append(parent.children, entry)
		}
		stack = append(stack, entry)
	}
	var materialize func(*treeEntry) driver.ExplainNode
	materialize = func(entry *treeEntry) driver.ExplainNode {
		node := entry.node
		if len(entry.children) > 0 {
			node.Children = make([]driver.ExplainNode, 0, len(entry.children))
			for _, child := range entry.children {
				node.Children = append(node.Children, materialize(child))
			}
		}
		return node
	}
	nodes := make([]driver.ExplainNode, 0, len(roots))
	for _, root := range roots {
		nodes = append(nodes, materialize(root))
	}
	return nodes
}

func mysqlTreeLine(line string) (int, string, bool) {
	indent := 0
	index := 0
	for index < len(line) && (line[index] == ' ' || line[index] == '\t') {
		if line[index] == '\t' {
			indent += 4
		} else {
			indent++
		}
		index++
	}
	rest := strings.TrimLeft(line[index:], " \t")
	if !strings.HasPrefix(rest, "->") {
		return 0, "", false
	}
	return indent, strings.TrimSpace(rest[2:]), true
}

func parseMySQLTreeNode(content, rawLine string) driver.ExplainNode {
	lower := strings.ToLower(content)
	nodeType := content
	if index := strings.Index(lower, "(cost="); index >= 0 {
		nodeType = strings.TrimSpace(content[:index])
	} else if index := strings.Index(lower, "(actual time="); index >= 0 {
		nodeType = strings.TrimSpace(content[:index])
	}
	relation, index := parseMySQLTreeObject(nodeType)
	node := driver.ExplainNode{
		NodeType: nodeType,
		Category: mysqlTreeCategory(nodeType),
		Relation: relation,
		Index:    index,
	}
	actualIndex := strings.Index(lower, "actual time=")
	estimate := content
	if actualIndex >= 0 {
		estimate = content[:actualIndex]
	}
	estimateLower := strings.ToLower(estimate)
	if index := strings.Index(estimateLower, "cost="); index >= 0 {
		token := readMySQLMetric(estimate[index+len("cost="):])
		if token != "" {
			node.Details = append(node.Details, "cost="+token)
			if value, ok := mysqlJSONNumber(token); ok {
				node.Cost = new(value)
			}
		}
	}
	if index := strings.Index(estimateLower, "rows="); index >= 0 {
		token := readMySQLMetric(estimate[index+len("rows="):])
		if token != "" {
			node.Details = append(node.Details, "rows="+token)
			if value, ok := mysqlJSONNumber(token); ok {
				node.Rows = new(value)
			}
		}
	}
	if actualIndex >= 0 {
		token := readMySQLMetric(content[actualIndex+len("actual time="):])
		if token != "" {
			node.Details = append(node.Details, "actual time="+token)
		}
		tail := content[actualIndex:]
		tailLower := strings.ToLower(tail)
		if index := strings.Index(tailLower, "rows="); index >= 0 {
			token := readMySQLMetric(tail[index+len("rows="):])
			if token != "" {
				node.Details = append(node.Details, "actual rows="+token)
				if value, ok := mysqlJSONNumber(token); ok {
					node.ActualRows = new(value)
				}
			}
		}
		if index := strings.Index(tailLower, "loops="); index >= 0 {
			token := readMySQLMetric(tail[index+len("loops="):])
			if token != "" {
				node.Details = append(node.Details, "loops="+token)
			}
		}
	}
	if rawLine != "" {
		node.Details = append(node.Details, rawLine)
	}
	return node
}

func readMySQLMetric(value string) string {
	value = strings.TrimLeft(value, " \t")
	end := 0
	for end < len(value) {
		switch value[end] {
		case ' ', '\t', '\r', '\n', ')', ',':
			return value[:end]
		}
		end++
	}
	return value[:end]
}

func parseMySQLTreeObject(operation string) (string, string) {
	lower := strings.ToLower(operation)
	objectOperation := false
	for _, marker := range []string{
		"table scan", "index scan", "covering index scan", "index range scan",
		"index lookup", "single-row index lookup", "covering index lookup", "full-text index search",
	} {
		if strings.Contains(lower, marker) {
			objectOperation = true
			break
		}
	}
	if !objectOperation {
		return "", ""
	}
	onIndex := strings.Index(lower, " on ")
	if onIndex < 0 {
		return "", ""
	}
	tail := operation[onIndex+len(" on "):]
	relation, consumed := readMySQLTreeIdentifier(tail)
	index := ""
	rest := strings.ToLower(tail[consumed:])
	if usingIndex := strings.Index(rest, " using "); usingIndex >= 0 {
		offset := consumed + usingIndex + len(" using ")
		index, _ = readMySQLTreeIdentifier(tail[offset:])
	}
	return relation, index
}

func readMySQLTreeIdentifier(value string) (string, int) {
	trimmed := strings.TrimLeft(value, " \t")
	leading := len(value) - len(trimmed)
	if trimmed == "" {
		return "", leading
	}
	if trimmed[0] == '`' {
		var builder strings.Builder
		for index := 1; index < len(trimmed); index++ {
			if trimmed[index] == '`' {
				if index+1 < len(trimmed) && trimmed[index+1] == '`' {
					builder.WriteByte('`')
					index++
					continue
				}
				return builder.String(), leading + index + 1
			}
			builder.WriteByte(trimmed[index])
		}
		return builder.String(), leading + len(trimmed)
	}
	end := strings.IndexAny(trimmed, " \t\r\n(),")
	if end < 0 {
		end = len(trimmed)
	}
	return strings.TrimRight(trimmed[:end], ","), leading + end
}

func mysqlTreeCategory(operation string) driver.ExplainCategory {
	lower := strings.ToLower(operation)
	switch {
	case strings.Contains(lower, "nested loop"), strings.Contains(lower, "join"):
		return driver.ExplainCategoryJoin
	case strings.Contains(lower, "table scan"):
		return driver.ExplainCategoryTableScan
	case strings.Contains(lower, "index scan"), strings.Contains(lower, "range scan"), strings.Contains(lower, "covering index scan"):
		return driver.ExplainCategoryIndexScan
	case strings.Contains(lower, "index lookup"), strings.Contains(lower, "single-row index lookup"):
		return driver.ExplainCategoryLookup
	case strings.Contains(lower, "sort"):
		return driver.ExplainCategorySort
	case strings.Contains(lower, "aggregate"), strings.Contains(lower, "group"):
		return driver.ExplainCategoryAggregate
	case strings.Contains(lower, "materialize"):
		return driver.ExplainCategoryMaterialize
	default:
		return driver.ExplainCategoryOther
	}
}

func parseMySQLTabularPlan(columns []string, rows [][]string) []driver.ExplainNode {
	nodes := make([]driver.ExplainNode, 0, len(rows))
	if len(rows) == 0 {
		return nodes
	}
	normalized := make([]string, len(columns))
	for index, column := range columns {
		normalized[index] = strings.ToLower(strings.TrimSpace(column))
	}
	canonicalColumns := []string{"id", "select_type", "table", "type", "possible_keys", "key", "key_len", "ref", "rows", "filtered", "Extra"}
	for _, row := range rows {
		values := make(map[string]string, len(columns))
		for index, key := range normalized {
			if index < len(row) {
				values[key] = strings.TrimSpace(row[index])
			}
		}
		table := values["table"]
		if strings.EqualFold(table, "NULL") {
			table = ""
		}
		key := values["key"]
		if strings.EqualFold(key, "NULL") {
			key = ""
		}
		access := values["type"]
		nodeType, category := mysqlTableOperator(access, table)
		node := driver.ExplainNode{
			NodeType: nodeType,
			Category: category,
			Relation: table,
			Index:    key,
		}
		if parsed, ok := mysqlJSONNumber(values["rows"]); ok {
			node.Rows = new(parsed)
		}
		for _, column := range canonicalColumns {
			value, ok := values[strings.ToLower(column)]
			if !ok || value == "" {
				continue
			}
			label := column
			if strings.EqualFold(label, "Extra") {
				label = "Extra"
			}
			node.Details = append(node.Details, label+"="+value)
		}
		nodes = append(nodes, node)
	}
	return nodes
}

func formatMySQLTabularRaw(columns []string, rows [][]string) string {
	if len(columns) == 0 {
		return ""
	}
	var builder strings.Builder
	labels := make([]string, len(columns))
	for index, column := range columns {
		labels[index] = strings.TrimSpace(column)
	}
	builder.WriteString(strings.Join(labels, "\t"))
	for _, row := range rows {
		builder.WriteByte('\n')
		cells := make([]string, len(columns))
		for index := range columns {
			if index < len(row) {
				cells[index] = row[index]
			}
		}
		builder.WriteString(strings.Join(cells, "\t"))
	}
	return builder.String()
}
