package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

const (
	explainModePlan    = "plan"
	explainModeAnalyze = "analyze"

	explainEstimateWarning = "Plan reflects optimizer estimates; row counts are estimates."
)

func explainModes() []driver.ExplainMode {
	return []driver.ExplainMode{
		{ID: explainModePlan, Label: "EXPLAIN"},
		{ID: explainModeAnalyze, Label: "EXPLAIN ANALYZE", Analyze: true},
	}
}

func explainPlanMode() driver.ExplainMode {
	return driver.ExplainMode{ID: explainModePlan, Label: "EXPLAIN"}
}

func explainAnalyzeMode() driver.ExplainMode {
	return driver.ExplainMode{ID: explainModeAnalyze, Label: "EXPLAIN ANALYZE", Analyze: true}
}

func explainQueryLikeKey(keyword string) bool {
	switch keyword {
	case "SELECT", "WITH", "TABLE", "VALUES":
		return true
	default:
		return false
	}
}

func explainPlanKey(keyword string) bool {
	if explainQueryLikeKey(keyword) {
		return true
	}
	switch keyword {
	case "INSERT", "UPDATE", "DELETE", "MERGE":
		return true
	default:
		return false
	}
}

// ExplainOptions reports the plan modes valid for one statement on a
// PostgreSQL connection. EXPLAIN ANALYZE executes the statement, so it is
// only offered for query-like statements and never for mutations.
func (s *Service) ExplainOptions(ctx context.Context, statement string) ([]driver.ExplainMode, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateStatement(statement); err != nil {
		return nil, nil
	}
	keyword := sharedsql.StatementKeyword(statement)
	if explainQueryLikeKey(keyword) {
		return []driver.ExplainMode{explainPlanMode(), explainAnalyzeMode()}, nil
	}
	if explainPlanKey(keyword) {
		return []driver.ExplainMode{explainPlanMode()}, nil
	}
	return nil, nil
}

// Explain builds and runs the native PostgreSQL EXPLAIN statement, then
// parses its JSON output into the canonical plan tree.
func (s *Service) Explain(ctx context.Context, request driver.ExplainRequest) (driver.ExplainPlan, error) {
	if err := ctx.Err(); err != nil {
		return driver.ExplainPlan{}, err
	}
	if err := validateStatement(request.Statement); err != nil {
		return driver.ExplainPlan{}, validationError(err)
	}
	mode := request.Mode
	if mode == "" {
		mode = explainModePlan
	}
	if mode != explainModePlan && mode != explainModeAnalyze {
		return driver.ExplainPlan{}, validationError(fmt.Errorf("unsupported explain mode %q", mode))
	}
	keyword := sharedsql.StatementKeyword(request.Statement)
	switch mode {
	case explainModePlan:
		if !explainPlanKey(keyword) {
			return driver.ExplainPlan{}, validationError(fmt.Errorf("EXPLAIN is not supported for this statement"))
		}
	case explainModeAnalyze:
		if !explainQueryLikeKey(keyword) {
			return driver.ExplainPlan{}, validationError(fmt.Errorf("EXPLAIN ANALYZE is not supported for this statement"))
		}
	}

	var explainSQL string
	if mode == explainModeAnalyze {
		explainSQL = "EXPLAIN (FORMAT JSON, ANALYZE) " + request.Statement
	} else {
		explainSQL = "EXPLAIN (FORMAT JSON) " + request.Statement
	}
	raw, err := s.queryExplain(ctx, explainSQL)
	if err != nil {
		return driver.ExplainPlan{}, err
	}
	plan, err := buildExplainPlan(mode, explainSQL, raw)
	if err != nil {
		return driver.ExplainPlan{}, classifyError(driver.KindOperation, fmt.Errorf("parsing explain plan: %w", err))
	}
	return plan, nil
}

func (s *Service) queryExplain(ctx context.Context, explainSQL string) ([]byte, error) {
	rows, err := s.db.QueryContext(ctx, explainSQL)
	if err != nil {
		return nil, explainQueryError(ctx, fmt.Errorf("executing explain: %w", err))
	}
	defer rows.Close()

	columns, err := rows.Columns()
	if err != nil {
		return nil, explainQueryError(ctx, fmt.Errorf("reading explain columns: %w", err))
	}
	if len(columns) != 1 {
		return nil, validationError(fmt.Errorf("explain returned %d columns, want 1", len(columns)))
	}
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, explainQueryError(ctx, fmt.Errorf("reading explain plan: %w", err))
		}
		return nil, validationError(errors.New("explain returned no rows"))
	}
	var raw []byte
	if err := rows.Scan(&raw); err != nil {
		return nil, explainQueryError(ctx, fmt.Errorf("scanning explain plan: %w", err))
	}
	if rows.Next() {
		return nil, validationError(errors.New("explain returned more than one row"))
	}
	if err := rows.Err(); err != nil {
		return nil, explainQueryError(ctx, fmt.Errorf("reading explain plan: %w", err))
	}
	if raw == nil {
		return nil, validationError(errors.New("explain returned a null plan"))
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, validationError(errors.New("explain returned an empty plan"))
	}
	return raw, nil
}

func explainQueryError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	return classifyError(driver.KindOperation, err)
}

func buildExplainPlan(mode, explainSQL string, raw []byte) (driver.ExplainPlan, error) {
	nodes, warnings, err := parsePostgresPlan(raw)
	if err != nil {
		return driver.ExplainPlan{}, err
	}
	plan := driver.ExplainPlan{
		Statement: explainSQL,
		Mode:      mode,
		Nodes:     nodes,
		RawFormat: "json",
	}
	for _, warning := range warnings {
		if mode == explainModeAnalyze && warning == explainEstimateWarning {
			continue
		}
		plan.Warnings = append(plan.Warnings, warning)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, bytes.TrimSpace(raw), "", "  "); err == nil {
		plan.Raw = indented.String()
	} else {
		plan.Raw = string(raw)
	}
	if mode == explainModePlan && !explainHasActualRows(nodes) && !explainHasWarning(plan.Warnings, explainEstimateWarning) {
		plan.Warnings = append(plan.Warnings, explainEstimateWarning)
	}
	return plan, nil
}

func explainHasWarning(warnings []string, warning string) bool {
	for _, existing := range warnings {
		if existing == warning {
			return true
		}
	}
	return false
}

func explainHasActualRows(nodes []driver.ExplainNode) bool {
	for _, node := range nodes {
		if node.ActualRows != nil {
			return true
		}
		if explainHasActualRows(node.Children) {
			return true
		}
	}
	return false
}

// parsePostgresPlan decodes the JSON array produced by EXPLAIN (FORMAT JSON)
// into canonical nodes. PostgreSQL nests child plans under "Plans"; optional
// top-level timing values become details on the root node.
func parsePostgresPlan(raw []byte) ([]driver.ExplainNode, []string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, nil, errors.New("explain plan is empty")
	}
	var envelopes []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&envelopes); err != nil {
		return nil, nil, fmt.Errorf("decoding explain plan: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, nil, errors.New("decoding explain plan: unexpected trailing JSON")
		}
		return nil, nil, fmt.Errorf("decoding explain plan: %w", err)
	}
	if len(envelopes) == 0 {
		return nil, nil, errors.New("explain plan is empty")
	}
	nodes := make([]driver.ExplainNode, 0, len(envelopes))
	for _, envelope := range envelopes {
		planValue, ok := envelope["Plan"]
		if !ok || planValue == nil {
			return nil, nil, errors.New("explain plan is missing Plan object")
		}
		planMap, ok := planValue.(map[string]any)
		if !ok {
			return nil, nil, errors.New("explain Plan is not an object")
		}
		node, err := parseExplainNode(planMap, 0)
		if err != nil {
			return nil, nil, err
		}
		for _, key := range []string{"Planning Time", "Execution Time"} {
			value, ok := envelope[key]
			if !ok || value == nil {
				continue
			}
			text, include := explainDetailValue(key, value)
			if include {
				node.Details = append(node.Details, key+": "+text)
			}
		}
		nodes = append(nodes, node)
	}
	var warnings []string
	if !explainHasActualRows(nodes) {
		warnings = append(warnings, explainEstimateWarning)
	}
	return nodes, warnings, nil
}

func parseExplainNode(data map[string]any, depth int) (driver.ExplainNode, error) {
	if depth > sharedsql.MaxExplainDepth {
		return driver.ExplainNode{}, fmt.Errorf("explain plan exceeds depth %d", sharedsql.MaxExplainDepth)
	}
	nodeType, _ := data["Node Type"].(string)
	if strings.TrimSpace(nodeType) == "" {
		return driver.ExplainNode{}, errors.New("explain node is missing Node Type")
	}
	node := driver.ExplainNode{
		NodeType:  nodeType,
		Category:  explainCategory(nodeType),
		CostModel: driver.ExplainCostCumulative,
	}
	if relation, ok := data["Relation Name"].(string); ok {
		node.Relation = relation
	}
	if index, ok := data["Index Name"].(string); ok {
		node.Index = index
	}
	var err error
	if node.Cost, err = explainFloatField(data, "Total Cost"); err != nil {
		return driver.ExplainNode{}, err
	}
	if node.Rows, err = explainFloatField(data, "Plan Rows"); err != nil {
		return driver.ExplainNode{}, err
	}
	if node.ActualRows, err = explainFloatField(data, "Actual Rows"); err != nil {
		return driver.ExplainNode{}, err
	}
	if node.Width, err = explainFloatField(data, "Plan Width"); err != nil {
		return driver.ExplainNode{}, err
	}

	keys := make([]string, 0, len(data))
	for key := range data {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if explainCoreField(key) {
			continue
		}
		value, ok := data[key]
		if !ok || value == nil {
			continue
		}
		formatted, include := explainDetailValue(key, value)
		if !include || strings.TrimSpace(formatted) == "" {
			continue
		}
		node.Details = append(node.Details, key+": "+formatted)
	}

	if plansValue, ok := data["Plans"]; ok && plansValue != nil {
		plans, ok := plansValue.([]any)
		if !ok {
			return driver.ExplainNode{}, errors.New(`explain "Plans" is not an array`)
		}
		children := make([]driver.ExplainNode, 0, len(plans))
		for _, item := range plans {
			childData, ok := item.(map[string]any)
			if !ok {
				return driver.ExplainNode{}, errors.New("explain plan child is not an object")
			}
			child, err := parseExplainNode(childData, depth+1)
			if err != nil {
				return driver.ExplainNode{}, err
			}
			children = append(children, child)
		}
		node.Children = children
	}
	return node, nil
}

func explainCoreField(key string) bool {
	switch key {
	case "Node Type", "Relation Name", "Alias", "Index Name", "Total Cost", "Plan Rows", "Plan Width", "Actual Rows", "Plans":
		return true
	default:
		return false
	}
}

func explainFloatField(data map[string]any, key string) (*float64, error) {
	value, ok := data[key]
	if !ok || value == nil {
		return nil, nil
	}
	if number, ok := value.(json.Number); ok {
		parsed, err := strconv.ParseFloat(number.String(), 64)
		if err != nil {
			return nil, fmt.Errorf("explain field %q is not a number: %w", key, err)
		}
		return &parsed, nil
	}
	switch number := value.(type) {
	case float64:
		parsed := number
		return &parsed, nil
	case float32:
		parsed := float64(number)
		return &parsed, nil
	case int:
		parsed := float64(number)
		return &parsed, nil
	case int64:
		parsed := float64(number)
		return &parsed, nil
	default:
		return nil, fmt.Errorf("explain field %q is not a number", key)
	}
}

func explainDetailValue(key string, value any) (string, bool) {
	switch typed := value.(type) {
	case nil:
		return "", false
	case string:
		if strings.TrimSpace(typed) == "" {
			return "", false
		}
		if key == "Output" {
			return truncateExplainText(typed, maxRunes), true
		}
		return typed, true
	case json.Number:
		return formatExplainNumber(typed), true
	case float64, float32:
		return fmt.Sprint(typed), true
	case bool:
		return strconv.FormatBool(typed), true
	case []any:
		return explainDetailList(key, typed)
	case []string:
		items := make([]any, len(typed))
		for index, item := range typed {
			items[index] = item
		}
		return explainDetailList(key, items)
	case map[string]any:
		if len(typed) == 0 {
			return "", false
		}
		encoded, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed), true
		}
		return string(encoded), true
	default:
		text := fmt.Sprint(typed)
		if strings.TrimSpace(text) == "" {
			return "", false
		}
		return text, true
	}
}

func explainDetailList(key string, items []any) (string, bool) {
	if len(items) == 0 {
		return "", false
	}
	parts := make([]string, 0, len(items))
	for _, item := range items {
		text, include := explainDetailValue("", item)
		if !include || strings.TrimSpace(text) == "" {
			continue
		}
		parts = append(parts, text)
	}
	if len(parts) == 0 {
		return "", false
	}
	separator := ", "
	if key == "Output" {
		separator = "; "
	}
	text := strings.Join(parts, separator)
	if key == "Output" {
		text = truncateExplainText(text, maxRunes)
	}
	return text, true
}

func formatExplainNumber(number json.Number) string {
	if integer, err := number.Int64(); err == nil {
		return strconv.FormatInt(integer, 10)
	}
	if value, err := number.Float64(); err == nil {
		return fmt.Sprint(value)
	}
	return string(number)
}

func truncateExplainText(text string, limit int) string {
	if limit <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func explainCategory(nodeType string) driver.ExplainCategory {
	switch nodeType {
	case "Seq Scan", "Parallel Seq Scan", "Foreign Scan", "Parallel Foreign Scan", "Tid Scan", "Tid Range Scan":
		return driver.ExplainCategoryTableScan
	case "Index Scan", "Index Only Scan", "Index-Only Scan", "Parallel Index Scan", "Parallel Index Only Scan", "Index Scan Backward", "Bitmap Index Scan":
		return driver.ExplainCategoryIndexScan
	case "Bitmap Heap Scan":
		return driver.ExplainCategoryLookup
	case "Nested Loop", "Hash Join", "Merge Join":
		return driver.ExplainCategoryJoin
	case "Aggregate", "GroupAggregate", "HashAggregate", "Partial Aggregate", "Finalize Aggregate", "Finalize GroupAggregate", "Partial HashAggregate", "WindowAgg", "Group":
		return driver.ExplainCategoryAggregate
	case "Sort", "Incremental Sort":
		return driver.ExplainCategorySort
	case "Gather", "Gather Merge":
		return driver.ExplainCategoryExchange
	case "Hash", "Materialize", "Memoize", "CTE Scan", "WorkTable Scan", "Named Tuplestore Scan":
		return driver.ExplainCategoryMaterialize
	case "Result", "Limit", "Subquery Scan", "Append", "Merge Append", "Unique", "ProjectSet", "SetOp", "Values Scan", "Function Scan", "Table Function Scan", "Recursive Union":
		return driver.ExplainCategoryResult
	case "ModifyTable", "Insert", "Update", "Delete", "Merge":
		return driver.ExplainCategoryModify
	default:
		if strings.Contains(nodeType, "Join") {
			return driver.ExplainCategoryJoin
		}
		return driver.ExplainCategoryOther
	}
}
