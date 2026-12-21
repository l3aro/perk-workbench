package mongodb

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

const (
	explainModeQueryPlanner   = "queryPlanner"
	explainModeExecutionStats = "executionStats"
)

var explainModes = []driver.ExplainMode{
	{
		ID:          explainModeQueryPlanner,
		Label:       "Explain (query planner)",
		Description: "Planner stages and index choices",
	},
	{
		ID:          explainModeExecutionStats,
		Label:       "Explain (execution stats)",
		Description: "Runs the query plan and reports actual work",
		Analyze:     true,
	},
}

// ExplainOptions reports which explain modes apply to a mongosh statement.
// Statements that do not parse or that are not read queries return no modes:
// this is an availability check, not validation.
func (s *Service) ExplainOptions(ctx context.Context, statement string) ([]driver.ExplainMode, error) {
	if err := ctx.Err(); err != nil {
		return nil, classifyError(driver.KindCancelled, err)
	}
	st, err := parseStatement(statement)
	if err != nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, classifyError(driver.KindCancelled, err)
	}
	if !readMethods[st.method] {
		return nil, nil
	}
	modes := make([]driver.ExplainMode, len(explainModes))
	copy(modes, explainModes)
	return modes, nil
}

// Explain runs the MongoDB explain command for a read statement and turns the
// returned plan document into the shared visual plan tree.
func (s *Service) Explain(ctx context.Context, request driver.ExplainRequest) (driver.ExplainPlan, error) {
	if err := ctx.Err(); err != nil {
		return driver.ExplainPlan{}, classifyError(driver.KindCancelled, err)
	}
	st, err := parseStatement(request.Statement)
	if err != nil {
		return driver.ExplainPlan{}, validationError(err)
	}
	if !readMethods[st.method] {
		return driver.ExplainPlan{}, validationError(fmt.Errorf("explain is not supported for %q", st.method))
	}
	mode := request.Mode
	if mode == "" {
		mode = explainModeQueryPlanner
	}
	if mode != explainModeQueryPlanner && mode != explainModeExecutionStats {
		return driver.ExplainPlan{}, validationError(fmt.Errorf("unsupported explain mode %q", request.Mode))
	}
	if err := ctx.Err(); err != nil {
		return driver.ExplainPlan{}, classifyError(driver.KindCancelled, err)
	}
	command, err := buildExplainCommand(st, mode)
	if err != nil {
		return driver.ExplainPlan{}, validationError(err)
	}
	raw, err := s.db.RunCommand(ctx, command).Raw()
	if err != nil {
		return driver.ExplainPlan{}, operationError(err)
	}
	rawJSON, err := bson.MarshalExtJSONIndent(raw, false, false, "", "  ")
	if err != nil {
		return driver.ExplainPlan{}, operationError(err)
	}
	var planDocument bson.M
	if err := bson.Unmarshal(raw, &planDocument); err != nil {
		return driver.ExplainPlan{}, operationError(err)
	}
	nodes, err := parseMongoPlan(planDocument, mode)
	if err != nil {
		return driver.ExplainPlan{}, operationError(err)
	}
	return driver.ExplainPlan{
		Statement: request.Statement,
		Mode:      mode,
		Nodes:     nodes,
		Raw:       string(rawJSON),
		RawFormat: "json",
	}, nil
}

// buildExplainCommand translates a parsed read statement into MongoDB's
// explain command document. It is pure so command construction can be tested
// without a live server.
func buildExplainCommand(st statement, mode string) (bson.D, error) {
	var body bson.D
	switch st.method {
	case "find", "findOne":
		filter := any(bson.D{})
		if len(st.args) > 0 {
			filter = st.args[0]
		}
		body = bson.D{
			{Key: "find", Value: st.collection},
			{Key: "filter", Value: filter},
		}
		if len(st.args) > 1 {
			body = append(body, bson.E{Key: "projection", Value: st.args[1]})
		} else if st.projection != nil {
			body = append(body, bson.E{Key: "projection", Value: st.projection})
		}
		if st.sort != nil {
			body = append(body, bson.E{Key: "sort", Value: st.sort})
		}
		if st.skip > 0 {
			body = append(body, bson.E{Key: "skip", Value: st.skip})
		}
		limit := st.limit
		if st.method == "findOne" {
			limit = 1
		}
		if limit > 0 {
			body = append(body, bson.E{Key: "limit", Value: limit})
		}
	case "aggregate":
		pipeline, ok := st.args[0].(bson.A)
		if !ok {
			return nil, fmt.Errorf("aggregate: pipeline must be an array")
		}
		body = bson.D{
			{Key: "aggregate", Value: st.collection},
			{Key: "pipeline", Value: pipeline},
			{Key: "cursor", Value: bson.D{}},
		}
	case "countDocuments":
		query := any(bson.D{})
		if len(st.args) > 0 {
			query = st.args[0]
		}
		body = bson.D{
			{Key: "count", Value: st.collection},
			{Key: "query", Value: query},
		}
	case "estimatedDocumentCount":
		body = bson.D{{Key: "count", Value: st.collection}}
	case "distinct":
		key, ok := st.args[0].(string)
		if !ok {
			return nil, fmt.Errorf("distinct: first argument must be a field name string")
		}
		query := any(bson.D{})
		if len(st.args) > 1 {
			query = st.args[1]
		}
		body = bson.D{
			{Key: "distinct", Value: st.collection},
			{Key: "key", Value: key},
			{Key: "query", Value: query},
		}
	default:
		return nil, fmt.Errorf("explain is not supported for %q", st.method)
	}
	return bson.D{
		{Key: "explain", Value: body},
		{Key: "verbosity", Value: mode},
	}, nil
}

var explainPlanChildKeys = []string{
	"inputStage",
	"inputStages",
	"thenStage",
	"elseStage",
	"outerStage",
	"innerStage",
	"stages",
	"shards",
	"winningPlan",
	"queryPlan",
}

var explainDetailSkipKeys = map[string]bool{
	"stage":             true,
	"inputStage":        true,
	"inputStages":       true,
	"thenStage":         true,
	"elseStage":         true,
	"outerStage":        true,
	"innerStage":        true,
	"stages":            true,
	"shards":            true,
	"winningPlan":       true,
	"queryPlan":         true,
	"queryPlanner":      true,
	"executionStats":    true,
	"executionStages":   true,
	"rejectedPlans":     true,
	"allPlansExecution": true,
	"slotBasedPlan":     true,
	"classicPlan":       true,
}

// parseMongoPlan converts a decoded MongoDB explain document into canonical
// visual plan nodes. It returns an empty (non-nil) slice when no stage can be
// found, which lets the host render its empty state.
func parseMongoPlan(root map[string]any, mode string) ([]driver.ExplainNode, error) {
	nodes := []driver.ExplainNode{}
	rootMap, ok := planMap(root)
	if !ok {
		return nodes, nil
	}

	if stagesValue, ok := rootMap["stages"]; ok {
		if stages, ok := planSlice(stagesValue); ok {
			pipeline := driver.ExplainNode{
				NodeType: "Aggregate pipeline",
				Title:    "Aggregate pipeline",
				Category: driver.ExplainCategoryResult,
			}
			for _, entry := range stages {
				pipeline.Children = append(pipeline.Children, parsePlanValue(entry, mode)...)
			}
			if executionStats, ok := planMap(rootMap["executionStats"]); ok && mode == explainModeExecutionStats {
				appendExecutionSummary(&pipeline, executionStats)
			}
			nodes = append(nodes, pipeline)
		}
	}

	var primaryNodes []driver.ExplainNode
	if mode == explainModeExecutionStats {
		if executionStats, ok := planMap(rootMap["executionStats"]); ok {
			if executionStages, ok := planMap(executionStats["executionStages"]); ok {
				if node, ok := parseStageObject(executionStages, mode); ok {
					appendExecutionSummary(&node, executionStats)
					primaryNodes = []driver.ExplainNode{node}
				}
			}
		}
	}
	if len(primaryNodes) == 0 {
		if queryPlanner, ok := planMap(rootMap["queryPlanner"]); ok {
			if winningPlan, ok := queryPlanner["winningPlan"]; ok {
				primaryNodes = parsePlanValue(winningPlan, mode)
			} else if queryPlan, ok := queryPlanner["queryPlan"]; ok {
				primaryNodes = parsePlanValue(queryPlan, mode)
			}
		}
	}
	if len(primaryNodes) == 0 {
		for _, key := range []string{"winningPlan", "queryPlan", "executionStages"} {
			if value, ok := rootMap[key]; ok {
				primaryNodes = parsePlanValue(value, mode)
				if len(primaryNodes) > 0 {
					break
				}
			}
		}
	}
	nodes = append(nodes, primaryNodes...)

	if shardsValue, ok := rootMap["shards"]; ok {
		nodes = append(nodes, parseShardPlans(shardsValue, mode)...)
	}
	return nodes, nil
}

// parsePlanValue parses any plan-shaped value: one stage object, a wrapper
// holding queryPlanner/executionStats, an aggregate stage, or an array of
// those. Unrecognized values produce no nodes.
func parsePlanValue(value any, mode string) []driver.ExplainNode {
	if m, ok := planMap(value); ok {
		return parsePlanMap(m, mode)
	}
	if list, ok := planSlice(value); ok {
		var nodes []driver.ExplainNode
		for _, item := range list {
			nodes = append(nodes, parsePlanValue(item, mode)...)
		}
		return nodes
	}
	return nil
}

func parsePlanMap(m map[string]any, mode string) []driver.ExplainNode {
	if _, ok := planString(m, "stage"); ok {
		if node, ok := parseStageObject(m, mode); ok {
			return []driver.ExplainNode{node}
		}
	}
	if stageName, body, ok := singlePipelineStage(m); ok {
		node := driver.ExplainNode{
			NodeType: stageName,
			Title:    stageName,
			Category: explainCategoryForStage(stageName),
		}
		if bodyMap, ok := planMap(body); ok {
			appendStageDetails(&node, bodyMap)
			if executionStats, ok := planMap(bodyMap["executionStats"]); ok && mode == explainModeExecutionStats {
				appendExecutionSummary(&node, executionStats)
			}
			node.Children = append(node.Children, parsePlanValue(bodyMap, mode)...)
		} else if body != nil {
			node.Details = append(node.Details, sanitizeDisplay("value: "+formatExplainDetailValue(body), maxRunes))
		}
		return []driver.ExplainNode{node}
	}
	if mode == explainModeExecutionStats {
		if executionStats, ok := planMap(m["executionStats"]); ok {
			if executionStages, ok := planMap(executionStats["executionStages"]); ok {
				if node, ok := parseStageObject(executionStages, mode); ok {
					appendExecutionSummary(&node, executionStats)
					return []driver.ExplainNode{node}
				}
			}
		}
	}
	if queryPlanner, ok := planMap(m["queryPlanner"]); ok {
		if winningPlan, ok := queryPlanner["winningPlan"]; ok {
			if nodes := parsePlanValue(winningPlan, mode); len(nodes) > 0 {
				return nodes
			}
		}
		if queryPlan, ok := queryPlanner["queryPlan"]; ok {
			if nodes := parsePlanValue(queryPlan, mode); len(nodes) > 0 {
				return nodes
			}
		}
	}
	for _, key := range []string{"winningPlan", "queryPlan"} {
		if value, ok := m[key]; ok {
			if nodes := parsePlanValue(value, mode); len(nodes) > 0 {
				return nodes
			}
		}
	}
	if executionStats, ok := planMap(m["executionStats"]); ok {
		if executionStages, ok := planMap(executionStats["executionStages"]); ok {
			if node, ok := parseStageObject(executionStages, mode); ok {
				appendExecutionSummary(&node, executionStats)
				return []driver.ExplainNode{node}
			}
		}
	}
	if stagesValue, ok := m["stages"]; ok {
		if nodes := parsePlanValue(stagesValue, mode); len(nodes) > 0 {
			return nodes
		}
	}
	if shardsValue, ok := m["shards"]; ok {
		if nodes := parseShardPlans(shardsValue, mode); len(nodes) > 0 {
			return nodes
		}
	}
	return nil
}

func parseStageObject(m map[string]any, mode string) (driver.ExplainNode, bool) {
	stageName, ok := planString(m, "stage")
	if !ok || stageName == "" {
		return driver.ExplainNode{}, false
	}
	relation, _ := planString(m, "collectionName")
	if relation == "" {
		relation, _ = planString(m, "collection")
	}
	indexName, _ := planString(m, "indexName")
	title := stageName
	if relation != "" {
		title += " on " + relation
	}
	if indexName != "" {
		title += " using " + indexName
	}
	node := driver.ExplainNode{
		NodeType: stageName,
		Title:    title,
		Category: explainCategoryForStage(stageName),
		Relation: relation,
		Index:    indexName,
	}
	if rows, ok := planNumber(m, "nReturned"); ok {
		node.ActualRows = &rows
	} else if rows, ok := planNumber(m, "advanced"); ok {
		node.ActualRows = &rows
	}
	appendStageDetails(&node, m)
	for _, key := range explainPlanChildKeys {
		value, ok := m[key]
		if !ok || value == nil {
			continue
		}
		node.Children = append(node.Children, parsePlanValue(value, mode)...)
	}
	node.Children = append(node.Children, parseEmbeddedExplain(m, mode)...)
	return node, true
}

// parseEmbeddedExplain handles plan wrappers that appear inside an aggregate
// pipeline stage such as $cursor ({queryPlanner, executionStats}).
func parseEmbeddedExplain(m map[string]any, mode string) []driver.ExplainNode {
	if mode == explainModeExecutionStats {
		if executionStats, ok := planMap(m["executionStats"]); ok {
			if executionStages, ok := planMap(executionStats["executionStages"]); ok {
				if node, ok := parseStageObject(executionStages, mode); ok {
					appendExecutionSummary(&node, executionStats)
					return []driver.ExplainNode{node}
				}
			}
		}
	}
	if queryPlanner, ok := planMap(m["queryPlanner"]); ok {
		if winningPlan, ok := queryPlanner["winningPlan"]; ok {
			return parsePlanValue(winningPlan, mode)
		}
		if queryPlan, ok := queryPlanner["queryPlan"]; ok {
			return parsePlanValue(queryPlan, mode)
		}
	}
	return nil
}

func parseShardPlans(value any, mode string) []driver.ExplainNode {
	if list, ok := planSlice(value); ok {
		var nodes []driver.ExplainNode
		for index, entry := range list {
			if node, ok := parseShardNode(entry, fmt.Sprintf("Shard %d", index+1), mode); ok {
				nodes = append(nodes, node)
			}
		}
		return nodes
	}
	if m, ok := planMap(value); ok {
		names := make([]string, 0, len(m))
		for name := range m {
			names = append(names, name)
		}
		sort.Strings(names)
		var nodes []driver.ExplainNode
		for _, name := range names {
			if node, ok := parseShardNode(m[name], name, mode); ok {
				nodes = append(nodes, node)
			}
		}
		return nodes
	}
	return nil
}

func parseShardNode(entry any, fallbackName, mode string) (driver.ExplainNode, bool) {
	m, ok := planMap(entry)
	if !ok {
		return driver.ExplainNode{}, false
	}
	name, _ := planString(m, "shardName")
	if name == "" {
		name, _ = planString(m, "shard")
	}
	if name == "" {
		name = fallbackName
	}
	node := driver.ExplainNode{
		NodeType: "Shard",
		Title:    name,
		Category: driver.ExplainCategoryExchange,
	}
	if _, hasStage := planString(m, "stage"); hasStage {
		if child, ok := parseStageObject(m, mode); ok {
			node.Children = append(node.Children, child)
		}
	} else {
		node.Children = parsePlanValue(m, mode)
	}
	return node, true
}

// singlePipelineStage recognizes aggregate explain stage entries shaped as a
// single-key document: {$cursor: {...}}, {$group: {...}}, and so on.
func singlePipelineStage(m map[string]any) (string, any, bool) {
	var name string
	var body any
	count := 0
	for key, value := range m {
		if strings.HasPrefix(key, "$") {
			name = key
			body = value
			count++
		}
	}
	if count != 1 {
		return "", nil, false
	}
	return name, body, true
}

func explainCategoryForStage(stageName string) driver.ExplainCategory {
	switch strings.ToUpper(stageName) {
	case "COLLSCAN":
		return driver.ExplainCategoryTableScan
	case "IXSCAN", "COUNT_SCAN":
		return driver.ExplainCategoryIndexScan
	case "FETCH", "IDHACK", "IXSEEK":
		return driver.ExplainCategoryLookup
	case "SORT", "$SORT":
		return driver.ExplainCategorySort
	case "GROUP", "AGGREGATE", "$GROUP", "$COUNT":
		return driver.ExplainCategoryAggregate
	case "LIMIT", "SKIP", "PROJECTION", "EXPRESS", "$LIMIT", "$SKIP", "$PROJECT":
		return driver.ExplainCategoryResult
	case "$LOOKUP", "$UNIONWITH":
		return driver.ExplainCategoryJoin
	case "MATERIALIZE", "$MATERIALIZE":
		return driver.ExplainCategoryMaterialize
	default:
		return driver.ExplainCategoryOther
	}
}

func appendStageDetails(node *driver.ExplainNode, m map[string]any) {
	keys := make([]string, 0, len(m))
	for key := range m {
		if explainDetailSkipKeys[key] {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		line := key + ": " + formatExplainDetailValue(m[key])
		node.Details = append(node.Details, sanitizeDisplay(line, maxRunes))
	}
}

func appendExecutionSummary(node *driver.ExplainNode, executionStats map[string]any) {
	for _, key := range []string{"executionTimeMillis", "totalDocsExamined", "totalKeysExamined", "nReturned"} {
		value, ok := executionStats[key]
		if !ok {
			continue
		}
		if detailKeyPresent(node, key) {
			continue
		}
		node.Details = append(node.Details, sanitizeDisplay(key+": "+formatExplainDetailValue(value), maxRunes))
	}
}

func detailKeyPresent(node *driver.ExplainNode, key string) bool {
	prefix := key + ": "
	for _, detail := range node.Details {
		if strings.HasPrefix(detail, prefix) {
			return true
		}
	}
	return false
}

func formatExplainDetailValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "null"
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int32:
		return strconv.FormatInt(int64(v), 10)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return formatValue(v)
	}
	if _, ok := planMap(value); ok {
		return stringify(value)
	}
	if _, ok := planSlice(value); ok {
		return stringify(value)
	}
	return formatValue(value)
}

func planMap(value any) (map[string]any, bool) {
	switch v := value.(type) {
	case map[string]any:
		return v, true
	case bson.M:
		return map[string]any(v), true
	case bson.D:
		m := make(map[string]any, len(v))
		for _, elem := range v {
			m[elem.Key] = elem.Value
		}
		return m, true
	}
	return nil, false
}

func planSlice(value any) ([]any, bool) {
	switch v := value.(type) {
	case bson.A:
		return []any(v), true
	case []any:
		return v, true
	}
	rv := reflect.ValueOf(value)
	if !rv.IsValid() || (rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array) {
		return nil, false
	}
	items := make([]any, rv.Len())
	for i := range items {
		items[i] = rv.Index(i).Interface()
	}
	return items, true
}

func planString(m map[string]any, key string) (string, bool) {
	value, ok := m[key]
	if !ok {
		return "", false
	}
	text, ok := value.(string)
	return text, ok
}

func planNumber(m map[string]any, key string) (float64, bool) {
	value, ok := m[key]
	if !ok {
		return 0, false
	}
	switch v := value.(type) {
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case float32:
		return float64(v), true
	case float64:
		return v, true
	case uint:
		return float64(v), true
	case uint32:
		return float64(v), true
	case uint64:
		return float64(v), true
	}
	return 0, false
}
