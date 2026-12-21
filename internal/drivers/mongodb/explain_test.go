package mongodb

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func TestExplainOptions_readMethodsAdvertisePlannerAndStats(t *testing.T) {
	service := &Service{}
	want := []driver.ExplainMode{
		{ID: "queryPlanner", Label: "Explain (query planner)", Description: "Planner stages and index choices"},
		{ID: "executionStats", Label: "Explain (execution stats)", Description: "Runs the query plan and reports actual work", Analyze: true},
	}
	for _, statement := range []string{
		`db.restaurants.find({"borough": "Bronx"})`,
		`db.restaurants.findOne({"borough": "Bronx"})`,
		`db.restaurants.countDocuments({"borough": "Bronx"})`,
		`db.restaurants.estimatedDocumentCount()`,
		`db.restaurants.aggregate([{"$match": {"borough": "Bronx"}}])`,
		`db.restaurants.distinct("borough")`,
	} {
		modes, err := service.ExplainOptions(context.Background(), statement)
		if err != nil {
			t.Fatalf("ExplainOptions(%q) error = %v", statement, err)
		}
		if !reflect.DeepEqual(modes, want) {
			t.Fatalf("ExplainOptions(%q) = %#v, want %#v", statement, modes, want)
		}
	}
}

func TestExplainOptions_unsupportedAndInvalidReturnNoModes(t *testing.T) {
	service := &Service{}
	for _, statement := range []string{
		`db.restaurants.insertOne({"name": "Test"})`,
		`db.restaurants.updateOne({"name": "Test"}, {"$set": {"x": 1}})`,
		`db.restaurants.deleteMany({})`,
		`db.restaurants.drop()`,
		`db.restaurants.createIndex({"borough": 1})`,
		"show collections",
		"show dbs",
		"not a statement",
		"",
	} {
		modes, err := service.ExplainOptions(context.Background(), statement)
		if err != nil || modes != nil {
			t.Fatalf("ExplainOptions(%q) = (%#v, %v), want (nil, nil)", statement, modes, err)
		}
	}
}

func TestExplainOptions_canceledContextIsError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := (&Service{}).ExplainOptions(ctx, `db.restaurants.find()`)
	if err == nil {
		t.Fatal("ExplainOptions() error = nil, want cancellation error")
	}
	op, ok := err.(*driver.OperationError)
	if !ok || op.Kind != driver.KindCancelled {
		t.Fatalf("ExplainOptions() error = %#v, want cancelled OperationError", err)
	}
}

func TestExplain_rejectsUnsupportedAndInvalidRequests(t *testing.T) {
	service := &Service{}
	for _, request := range []driver.ExplainRequest{
		{Statement: `db.restaurants.insertOne({"name": "Test"})`},
		{Statement: "show collections"},
		{Statement: "SELECT * FROM restaurants"},
		{Statement: `db.restaurants.find()`, Mode: "unknown"},
	} {
		_, err := service.Explain(context.Background(), request)
		if err == nil {
			t.Fatalf("Explain(%q, %q) error = nil, want validation error", request.Statement, request.Mode)
		}
		op, ok := err.(*driver.OperationError)
		if !ok || op.Kind != driver.KindValidation {
			t.Fatalf("Explain(%q, %q) error = %#v, want validation OperationError", request.Statement, request.Mode, err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := service.Explain(ctx, driver.ExplainRequest{Statement: `db.restaurants.find()`})
	if err == nil {
		t.Fatal("Explain() canceled error = nil")
	}
	op, ok := err.(*driver.OperationError)
	if !ok || op.Kind != driver.KindCancelled {
		t.Fatalf("Explain() canceled error = %#v, want cancelled OperationError", err)
	}
}

func TestBuildExplainCommand(t *testing.T) {
	for _, test := range []struct {
		name      string
		statement string
		mode      string
		want      bson.D
	}{
		{
			name:      "find without arguments",
			statement: `db.restaurants.find()`,
			mode:      "queryPlanner",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "find", Value: "restaurants"},
					{Key: "filter", Value: bson.D{}},
				}},
				{Key: "verbosity", Value: "queryPlanner"},
			},
		},
		{
			name:      "find with filter projection sort skip limit",
			statement: `db.restaurants.find({"borough": "Bronx"}, {"name": 1}).sort({"name": -1}).skip(2).limit(5)`,
			mode:      "executionStats",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "find", Value: "restaurants"},
					{Key: "filter", Value: bson.D{{Key: "borough", Value: "Bronx"}}},
					{Key: "projection", Value: bson.D{{Key: "name", Value: int32(1)}}},
					{Key: "sort", Value: bson.D{{Key: "name", Value: int32(-1)}}},
					{Key: "skip", Value: int64(2)},
					{Key: "limit", Value: int64(5)},
				}},
				{Key: "verbosity", Value: "executionStats"},
			},
		},
		{
			name:      "find uses project chain",
			statement: `db.restaurants.find().project({"name": 1})`,
			mode:      "queryPlanner",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "find", Value: "restaurants"},
					{Key: "filter", Value: bson.D{}},
					{Key: "projection", Value: bson.D{{Key: "name", Value: int32(1)}}},
				}},
				{Key: "verbosity", Value: "queryPlanner"},
			},
		},
		{
			name:      "findOne forces limit one and keeps skip and sort",
			statement: `db.restaurants.findOne({"borough": "Bronx"}).sort({"name": 1}).skip(3).limit(9)`,
			mode:      "queryPlanner",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "find", Value: "restaurants"},
					{Key: "filter", Value: bson.D{{Key: "borough", Value: "Bronx"}}},
					{Key: "sort", Value: bson.D{{Key: "name", Value: int32(1)}}},
					{Key: "skip", Value: int64(3)},
					{Key: "limit", Value: int64(1)},
				}},
				{Key: "verbosity", Value: "queryPlanner"},
			},
		},
		{
			name:      "aggregate",
			statement: `db.restaurants.aggregate([{"$match": {"borough": "Queens"}}, {"$count": "total"}])`,
			mode:      "executionStats",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "aggregate", Value: "restaurants"},
					{Key: "pipeline", Value: bson.A{
						bson.D{{Key: "$match", Value: bson.D{{Key: "borough", Value: "Queens"}}}},
						bson.D{{Key: "$count", Value: "total"}},
					}},
					{Key: "cursor", Value: bson.D{}},
				}},
				{Key: "verbosity", Value: "executionStats"},
			},
		},
		{
			name:      "countDocuments default query",
			statement: `db.restaurants.countDocuments()`,
			mode:      "queryPlanner",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "count", Value: "restaurants"},
					{Key: "query", Value: bson.D{}},
				}},
				{Key: "verbosity", Value: "queryPlanner"},
			},
		},
		{
			name:      "countDocuments with filter",
			statement: `db.restaurants.countDocuments({"borough": "Bronx"})`,
			mode:      "executionStats",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "count", Value: "restaurants"},
					{Key: "query", Value: bson.D{{Key: "borough", Value: "Bronx"}}},
				}},
				{Key: "verbosity", Value: "executionStats"},
			},
		},
		{
			name:      "estimatedDocumentCount",
			statement: `db.restaurants.estimatedDocumentCount()`,
			mode:      "queryPlanner",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "count", Value: "restaurants"},
				}},
				{Key: "verbosity", Value: "queryPlanner"},
			},
		},
		{
			name:      "distinct default query",
			statement: `db.restaurants.distinct("borough")`,
			mode:      "queryPlanner",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "distinct", Value: "restaurants"},
					{Key: "key", Value: "borough"},
					{Key: "query", Value: bson.D{}},
				}},
				{Key: "verbosity", Value: "queryPlanner"},
			},
		},
		{
			name:      "distinct with filter",
			statement: `db.restaurants.distinct("cuisine", {"borough": "Bronx"})`,
			mode:      "executionStats",
			want: bson.D{
				{Key: "explain", Value: bson.D{
					{Key: "distinct", Value: "restaurants"},
					{Key: "key", Value: "cuisine"},
					{Key: "query", Value: bson.D{{Key: "borough", Value: "Bronx"}}},
				}},
				{Key: "verbosity", Value: "executionStats"},
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			st, err := parseStatement(test.statement)
			if err != nil {
				t.Fatalf("parseStatement() error = %v", err)
			}
			got, err := buildExplainCommand(st, test.mode)
			if err != nil {
				t.Fatalf("buildExplainCommand() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("buildExplainCommand() = %#v, want %#v", got, test.want)
			}
		})
	}
	if _, err := buildExplainCommand(statement{method: "insertOne"}, "queryPlanner"); err == nil {
		t.Fatal("buildExplainCommand() accepted a write method")
	}
	if _, err := buildExplainCommand(statement{method: "show collections"}, "queryPlanner"); err == nil {
		t.Fatal("buildExplainCommand() accepted a show statement")
	}
}

func TestParseMongoPlan_queryPlannerCollectionScan(t *testing.T) {
	plan := map[string]any{
		"queryPlanner": map[string]any{
			"winningPlan": map[string]any{
				"stage":          "COLLSCAN",
				"direction":      "forward",
				"collectionName": "restaurants",
			},
		},
	}
	nodes, err := parseMongoPlan(plan, "queryPlanner")
	if err != nil {
		t.Fatalf("parseMongoPlan() error = %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("nodes = %#v, want 1", nodes)
	}
	node := nodes[0]
	if node.NodeType != "COLLSCAN" || node.Category != driver.ExplainCategoryTableScan {
		t.Fatalf("node = %#v, want COLLSCAN/tscan", node)
	}
	if node.Title != "COLLSCAN on restaurants" || node.Relation != "restaurants" {
		t.Fatalf("node title/relation = %q/%q", node.Title, node.Relation)
	}
	if node.ActualRows != nil || node.Rows != nil || node.Cost != nil {
		t.Fatalf("node rows/cost should be nil: %#v", node)
	}
	wantDetails := []string{"collectionName: restaurants", "direction: forward"}
	if !reflect.DeepEqual(node.Details, wantDetails) {
		t.Fatalf("details = %#v, want %#v", node.Details, wantDetails)
	}
}

func TestParseMongoPlan_indexScanAndFetch(t *testing.T) {
	plan := map[string]any{
		"queryPlanner": map[string]any{
			"winningPlan": map[string]any{
				"stage":          "FETCH",
				"collectionName": "restaurants",
				"filter":         map[string]any{"borough": "Bronx"},
				"inputStage": map[string]any{
					"stage":          "IXSCAN",
					"collectionName": "restaurants",
					"indexName":      "borough_1",
					"indexBounds":    map[string]any{"borough": []any{`["Bronx", "Bronx"]`}},
				},
			},
		},
	}
	nodes, err := parseMongoPlan(plan, "queryPlanner")
	if err != nil {
		t.Fatalf("parseMongoPlan() error = %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("nodes = %#v, want 1", nodes)
	}
	root := nodes[0]
	if root.NodeType != "FETCH" || root.Category != driver.ExplainCategoryLookup {
		t.Fatalf("root = %#v, want FETCH/lookup", root)
	}
	if !hasDetailPrefix(root.Details, "filter: ") {
		t.Fatalf("root details = %#v, want filter detail", root.Details)
	}
	if len(root.Children) != 1 {
		t.Fatalf("root children = %#v, want 1 IXSCAN", root.Children)
	}
	scan := root.Children[0]
	if scan.NodeType != "IXSCAN" || scan.Category != driver.ExplainCategoryIndexScan {
		t.Fatalf("scan = %#v, want IXSCAN/iscan", scan)
	}
	if scan.Relation != "restaurants" || scan.Index != "borough_1" {
		t.Fatalf("scan relation/index = %q/%q", scan.Relation, scan.Index)
	}
	if scan.Title != "IXSCAN on restaurants using borough_1" {
		t.Fatalf("scan title = %q", scan.Title)
	}
	if !hasDetailPrefix(scan.Details, "indexBounds: ") || !hasDetailPrefix(scan.Details, "indexName: borough_1") {
		t.Fatalf("scan details = %#v, want index details", scan.Details)
	}
}

func TestParseMongoPlan_executionStatsActualRowsAndSummary(t *testing.T) {
	plan := map[string]any{
		"queryPlanner": map[string]any{
			"winningPlan": map[string]any{
				"stage": "COLLSCAN",
			},
		},
		"executionStats": map[string]any{
			"nReturned":           int32(2),
			"executionTimeMillis": int32(3),
			"totalKeysExamined":   int32(2),
			"totalDocsExamined":   int32(2),
			"executionStages": map[string]any{
				"stage":                       "FETCH",
				"collectionName":              "restaurants",
				"nReturned":                   int32(2),
				"docsExamined":                int32(2),
				"executionTimeMillisEstimate": int32(0),
				"inputStage": map[string]any{
					"stage":          "IXSCAN",
					"collectionName": "restaurants",
					"indexName":      "borough_1",
					"nReturned":      int32(2),
					"keysExamined":   int32(2),
				},
			},
		},
	}
	nodes, err := parseMongoPlan(plan, "executionStats")
	if err != nil {
		t.Fatalf("parseMongoPlan() error = %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("nodes = %#v, want 1", nodes)
	}
	root := nodes[0]
	if root.NodeType != "FETCH" || root.ActualRows == nil || *root.ActualRows != 2 {
		t.Fatalf("root = %#v, want FETCH with 2 actual rows", root)
	}
	for _, want := range []string{
		"docsExamined: 2",
		"executionTimeMillisEstimate: 0",
		"nReturned: 2",
		"executionTimeMillis: 3",
		"totalDocsExamined: 2",
		"totalKeysExamined: 2",
	} {
		if !hasExactDetail(root.Details, want) {
			t.Fatalf("root details = %#v, want %q", root.Details, want)
		}
	}
	if countDetailPrefix(root.Details, "nReturned: ") != 1 {
		t.Fatalf("root details = %#v, nReturned should not be duplicated", root.Details)
	}
	if len(root.Children) != 1 {
		t.Fatalf("root children = %#v, want IXSCAN", root.Children)
	}
	scan := root.Children[0]
	if scan.NodeType != "IXSCAN" || scan.ActualRows == nil || *scan.ActualRows != 2 {
		t.Fatalf("scan = %#v, want IXSCAN with 2 actual rows", scan)
	}
	if !hasExactDetail(scan.Details, "keysExamined: 2") {
		t.Fatalf("scan details = %#v, want keysExamined", scan.Details)
	}
}

func TestParseMongoPlan_advancedFallbackAndNestedQueryPlan(t *testing.T) {
	plan := map[string]any{
		"queryPlanner": map[string]any{
			"winningPlan": map[string]any{
				"queryPlan": map[string]any{
					"stage":    "COLLSCAN",
					"advanced": int64(4),
				},
			},
		},
	}
	nodes, err := parseMongoPlan(plan, "queryPlanner")
	if err != nil {
		t.Fatalf("parseMongoPlan() error = %v", err)
	}
	if len(nodes) != 1 || nodes[0].NodeType != "COLLSCAN" {
		t.Fatalf("nodes = %#v, want nested COLLSCAN", nodes)
	}
	if nodes[0].ActualRows == nil || *nodes[0].ActualRows != 4 {
		t.Fatalf("actual rows = %v, want advanced fallback 4", nodes[0].ActualRows)
	}
}

func TestParseMongoPlan_aggregatePipelineStages(t *testing.T) {
	plan := map[string]any{
		"stages": []any{
			map[string]any{
				"$cursor": map[string]any{
					"queryPlanner": map[string]any{
						"winningPlan": map[string]any{
							"stage":          "COLLSCAN",
							"collectionName": "restaurants",
						},
					},
				},
			},
			map[string]any{
				"$group": map[string]any{"_id": "$cuisine"},
			},
			map[string]any{
				"stage":       "$sort",
				"sortPattern": map[string]any{"name": int32(1)},
			},
		},
	}
	nodes, err := parseMongoPlan(plan, "queryPlanner")
	if err != nil {
		t.Fatalf("parseMongoPlan() error = %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("nodes = %#v, want 1 aggregate root", nodes)
	}
	root := nodes[0]
	if root.NodeType != "Aggregate pipeline" || root.Category != driver.ExplainCategoryResult {
		t.Fatalf("root = %#v, want Aggregate pipeline/result", root)
	}
	if len(root.Children) != 3 {
		t.Fatalf("children = %#v, want 3 stages", root.Children)
	}
	cursor := root.Children[0]
	if cursor.NodeType != "$cursor" || len(cursor.Children) != 1 || cursor.Children[0].NodeType != "COLLSCAN" {
		t.Fatalf("cursor stage = %#v, want nested COLLSCAN", cursor)
	}
	group := root.Children[1]
	if group.NodeType != "$group" || group.Category != driver.ExplainCategoryAggregate {
		t.Fatalf("group stage = %#v, want $group/agg", group)
	}
	sortStage := root.Children[2]
	if sortStage.NodeType != "$sort" || sortStage.Category != driver.ExplainCategorySort {
		t.Fatalf("sort stage = %#v, want $sort/sort", sortStage)
	}
	if !hasDetailPrefix(sortStage.Details, "sortPattern: ") {
		t.Fatalf("sort details = %#v, want sortPattern", sortStage.Details)
	}
}

func TestParseMongoPlan_shardsAndEmptyPlans(t *testing.T) {
	plan := map[string]any{
		"queryPlanner": map[string]any{
			"winningPlan": map[string]any{"stage": "SHARD_MERGE"},
		},
		"shards": []any{
			map[string]any{
				"shardName": "shard01",
				"winningPlan": map[string]any{
					"stage":          "COLLSCAN",
					"collectionName": "restaurants",
				},
			},
		},
	}
	nodes, err := parseMongoPlan(plan, "queryPlanner")
	if err != nil {
		t.Fatalf("parseMongoPlan() error = %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("nodes = %#v, want root and shard", nodes)
	}
	shard := nodes[1]
	if shard.NodeType != "Shard" || shard.Title != "shard01" || len(shard.Children) != 1 || shard.Children[0].NodeType != "COLLSCAN" {
		t.Fatalf("shard = %#v", shard)
	}

	empty, err := parseMongoPlan(map[string]any{"queryPlanner": map[string]any{}}, "queryPlanner")
	if err != nil {
		t.Fatalf("parseMongoPlan(empty) error = %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("parseMongoPlan(empty) = %#v, want non-nil empty slice", empty)
	}
}

func TestExplainCategoryForStage(t *testing.T) {
	for stage, want := range map[string]driver.ExplainCategory{
		"COLLSCAN":    driver.ExplainCategoryTableScan,
		"IXSCAN":      driver.ExplainCategoryIndexScan,
		"COUNT_SCAN":  driver.ExplainCategoryIndexScan,
		"FETCH":       driver.ExplainCategoryLookup,
		"IDHACK":      driver.ExplainCategoryLookup,
		"IXSEEK":      driver.ExplainCategoryLookup,
		"SORT":        driver.ExplainCategorySort,
		"GROUP":       driver.ExplainCategoryAggregate,
		"AGGREGATE":   driver.ExplainCategoryAggregate,
		"LIMIT":       driver.ExplainCategoryResult,
		"SKIP":        driver.ExplainCategoryResult,
		"PROJECTION":  driver.ExplainCategoryResult,
		"EXPRESS":     driver.ExplainCategoryResult,
		"$lookup":     driver.ExplainCategoryJoin,
		"MATERIALIZE": driver.ExplainCategoryMaterialize,
		"OR":          driver.ExplainCategoryOther,
		"AND":         driver.ExplainCategoryOther,
		"SUBPLAN":     driver.ExplainCategoryOther,
		"EXISTS":      driver.ExplainCategoryOther,
		"$match":      driver.ExplainCategoryOther,
	} {
		if got := explainCategoryForStage(stage); got != want {
			t.Errorf("explainCategoryForStage(%q) = %q, want %q", stage, got, want)
		}
	}
}

func TestFactoryCapabilities_advertiseExplain(t *testing.T) {
	capabilities := (Factory{}).Capabilities()
	if err := driver.ValidateCapabilities(capabilities); err != nil {
		t.Fatalf("ValidateCapabilities() = %v", err)
	}
	if capabilities.Explain == nil || len(capabilities.Explain.Modes) != 2 {
		t.Fatalf("explain capability = %#v, want 2 modes", capabilities.Explain)
	}
	if capabilities.Explain.Modes[0].ID != "queryPlanner" || capabilities.Explain.Modes[0].Analyze {
		t.Fatalf("first mode = %#v, want non-analyzing queryPlanner", capabilities.Explain.Modes[0])
	}
	if capabilities.Explain.Modes[1].ID != "executionStats" || !capabilities.Explain.Modes[1].Analyze {
		t.Fatalf("second mode = %#v, want analyzing executionStats", capabilities.Explain.Modes[1])
	}
}

func hasExactDetail(details []string, want string) bool {
	for _, detail := range details {
		if detail == want {
			return true
		}
	}
	return false
}

func hasDetailPrefix(details []string, prefix string) bool {
	for _, detail := range details {
		if strings.HasPrefix(detail, prefix) {
			return true
		}
	}
	return false
}

func countDetailPrefix(details []string, prefix string) int {
	count := 0
	for _, detail := range details {
		if strings.HasPrefix(detail, prefix) {
			count++
		}
	}
	return count
}
