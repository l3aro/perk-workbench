package postgres

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func TestExplainOptionsRules(t *testing.T) {
	service := &Service{info: driver.DatabaseInfo{Product: "PostgreSQL", Version: "18"}}
	ctx := context.Background()

	wantBoth := []driver.ExplainMode{
		{ID: "plan", Label: "EXPLAIN"},
		{ID: "analyze", Label: "EXPLAIN ANALYZE", Analyze: true},
	}
	for _, statement := range []string{
		"SELECT 1",
		"select * from users",
		"WITH recent AS (SELECT * FROM orders) SELECT * FROM recent",
		"TABLE users",
		"VALUES (1, 'a')",
		"  -- leading comment\nSELECT 1",
		"/* block */\nSELECT 1",
	} {
		modes, err := service.ExplainOptions(ctx, statement)
		if err != nil {
			t.Fatalf("ExplainOptions(%q) error = %v", statement, err)
		}
		if !reflect.DeepEqual(modes, wantBoth) {
			t.Fatalf("ExplainOptions(%q) = %#v, want %#v", statement, modes, wantBoth)
		}
	}

	wantPlan := []driver.ExplainMode{{ID: "plan", Label: "EXPLAIN"}}
	for _, statement := range []string{
		"INSERT INTO items (name) VALUES ('x')",
		"UPDATE items SET name = 'y'",
		"DELETE FROM items",
		"MERGE INTO target t USING source s ON t.id = s.id WHEN MATCHED THEN DELETE",
	} {
		modes, err := service.ExplainOptions(ctx, statement)
		if err != nil {
			t.Fatalf("ExplainOptions(%q) error = %v", statement, err)
		}
		if !reflect.DeepEqual(modes, wantPlan) {
			t.Fatalf("ExplainOptions(%q) = %#v, want %#v", statement, modes, wantPlan)
		}
	}

	for _, statement := range []string{
		"",
		"   ",
		"-- only a comment",
		"SHOW server_version",
		"CREATE TABLE items (id int)",
		"EXPLAIN SELECT 1",
		"SELECT 1; SELECT 2",
		"CREATE TRIGGER trg AFTER INSERT ON items FOR EACH ROW EXECUTE FUNCTION f()",
	} {
		modes, err := service.ExplainOptions(ctx, statement)
		if err != nil {
			t.Fatalf("ExplainOptions(%q) error = %v", statement, err)
		}
		if len(modes) != 0 {
			t.Fatalf("ExplainOptions(%q) = %#v, want no modes", statement, modes)
		}
	}
}

func TestExplainContextCancellation(t *testing.T) {
	service := &Service{info: driver.DatabaseInfo{Product: "PostgreSQL", Version: "18"}}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := service.ExplainOptions(ctx, "SELECT 1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("ExplainOptions() error = %v, want context.Canceled", err)
	}
	if _, err := service.Explain(ctx, driver.ExplainRequest{Statement: "SELECT 1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Explain() error = %v, want context.Canceled", err)
	}
}

func TestServiceExplainValidatesModeAndSafetyBeforeQuery(t *testing.T) {
	service := &Service{info: driver.DatabaseInfo{Product: "PostgreSQL", Version: "18"}}
	for _, test := range []struct {
		name    string
		request driver.ExplainRequest
	}{
		{name: "empty statement", request: driver.ExplainRequest{}},
		{name: "unknown mode", request: driver.ExplainRequest{Statement: "SELECT 1", Mode: "bogus"}},
		{name: "analyze insert", request: driver.ExplainRequest{Statement: "INSERT INTO items VALUES (1)", Mode: "analyze"}},
		{name: "analyze update", request: driver.ExplainRequest{Statement: "UPDATE items SET a = 1", Mode: "analyze"}},
		{name: "analyze delete", request: driver.ExplainRequest{Statement: "DELETE FROM items", Mode: "analyze"}},
		{name: "analyze merge", request: driver.ExplainRequest{Statement: "MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN DELETE", Mode: "analyze"}},
		{name: "plan create", request: driver.ExplainRequest{Statement: "CREATE TABLE items (id int)"}},
		{name: "plan show", request: driver.ExplainRequest{Statement: "SHOW server_version"}},
		{name: "plan existing explain", request: driver.ExplainRequest{Statement: "EXPLAIN SELECT 1"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.Explain(context.Background(), test.request)
			if err == nil {
				t.Fatal("Explain() succeeded, want validation error")
			}
			var operation *driver.OperationError
			if !errors.As(err, &operation) {
				t.Fatalf("Explain() error = %T %v, want *driver.OperationError", err, err)
			}
			if operation.Kind != driver.KindValidation {
				t.Fatalf("Explain() error kind = %q, want %q", operation.Kind, driver.KindValidation)
			}
		})
	}
}

func TestSessionServiceExplainForwardsValidationErrors(t *testing.T) {
	session := &sessionService{service: &Service{info: driver.DatabaseInfo{Product: "PostgreSQL", Version: "18"}}}
	_, err := session.Explain(context.Background(), driver.ExplainRequest{Statement: "DELETE FROM items", Mode: "analyze"})
	var operation *driver.OperationError
	if !errors.As(err, &operation) || operation.Kind != driver.KindValidation {
		t.Fatalf("session Explain() error = %v, want validation OperationError", err)
	}
	modes, err := session.ExplainOptions(context.Background(), "SELECT 1")
	if err != nil {
		t.Fatalf("session ExplainOptions() error = %v", err)
	}
	want := []driver.ExplainMode{
		{ID: "plan", Label: "EXPLAIN"},
		{ID: "analyze", Label: "EXPLAIN ANALYZE", Analyze: true},
	}
	if !reflect.DeepEqual(modes, want) {
		t.Fatalf("session ExplainOptions() = %#v, want %#v", modes, want)
	}
}

func TestFactoryCapabilitiesAdvertiseExplain(t *testing.T) {
	capabilities := (Factory{}).Capabilities()
	if err := driver.ValidateCapabilities(capabilities); err != nil {
		t.Fatalf("ValidateCapabilities() = %v", err)
	}
	if capabilities.Explain == nil {
		t.Fatal("explain capability is nil")
	}
	want := []driver.ExplainMode{
		{ID: "plan", Label: "EXPLAIN"},
		{ID: "analyze", Label: "EXPLAIN ANALYZE", Analyze: true},
	}
	if !reflect.DeepEqual(capabilities.Explain.Modes, want) {
		t.Fatalf("explain modes = %#v, want %#v", capabilities.Explain.Modes, want)
	}
}

const postgresNestedExplainFixture = `[
  {
    "Plan": {
      "Node Type": "Nested Loop",
      "Join Type": "Inner",
      "Startup Cost": 0.50,
      "Total Cost": 42.75,
      "Plan Rows": 10,
      "Plan Width": 32,
      "Actual Rows": 12,
      "Actual Loops": 1,
      "Subplan Name": "",
      "Output": null,
      "Plans": [
        {
          "Node Type": "Seq Scan",
          "Relation Name": "orders",
          "Alias": "o",
          "Startup Cost": 0.00,
          "Total Cost": 10.00,
          "Plan Rows": 100,
          "Plan Width": 16,
          "Actual Rows": 100,
          "Actual Loops": 1,
          "Filter": "(status = 'open'::text)",
          "Rows Removed by Filter": 5,
          "Output": ["id", "status"]
        },
        {
          "Node Type": "Index Scan",
          "Relation Name": "customers",
          "Alias": "c",
          "Index Name": "customers_pkey",
          "Startup Cost": 0.15,
          "Total Cost": 32.75,
          "Plan Rows": 1,
          "Plan Width": 16,
          "Actual Rows": 1,
          "Actual Loops": 1,
          "Index Cond": "(id = o.customer_id)",
          "Rows Removed by Index Recheck": 0
        }
      ]
    },
    "Planning Time": 0.123,
    "Execution Time": 0.456
  }
]`

func TestParsePostgresPlanNestedFixture(t *testing.T) {
	nodes, warnings, err := parsePostgresPlan([]byte(postgresNestedExplainFixture))
	if err != nil {
		t.Fatalf("parsePostgresPlan() error = %v", err)
	}
	if len(warnings) != 0 {
		t.Fatalf("parsePostgresPlan() warnings = %#v, want none", warnings)
	}
	if len(nodes) != 1 {
		t.Fatalf("root nodes = %d, want 1", len(nodes))
	}
	root := nodes[0]
	if root.NodeType != "Nested Loop" || root.Category != driver.ExplainCategoryJoin {
		t.Fatalf("root = %#v", root)
	}
	if root.Cost == nil || *root.Cost != 42.75 || root.Rows == nil || *root.Rows != 10 ||
		root.ActualRows == nil || *root.ActualRows != 12 || root.Width == nil || *root.Width != 32 {
		t.Fatalf("root metrics = cost:%v rows:%v actual:%v width:%v", root.Cost, root.Rows, root.ActualRows, root.Width)
	}
	if root.CostModel != driver.ExplainCostCumulative {
		t.Fatalf("root cost model = %q, want cumulative", root.CostModel)
	}
	wantRootDetails := []string{
		"Actual Loops: 1",
		"Join Type: Inner",
		"Startup Cost: 0.5",
		"Planning Time: 0.123",
		"Execution Time: 0.456",
	}
	if !reflect.DeepEqual(root.Details, wantRootDetails) {
		t.Fatalf("root details = %#v, want %#v", root.Details, wantRootDetails)
	}
	if len(root.Children) != 2 {
		t.Fatalf("root children = %d, want 2", len(root.Children))
	}

	seq := root.Children[0]
	if seq.NodeType != "Seq Scan" || seq.Category != driver.ExplainCategoryTableScan || seq.Relation != "orders" || seq.Index != "" {
		t.Fatalf("seq scan node = %#v", seq)
	}
	if seq.Cost == nil || *seq.Cost != 10 || seq.Rows == nil || *seq.Rows != 100 ||
		seq.ActualRows == nil || *seq.ActualRows != 100 || seq.Width == nil || *seq.Width != 16 {
		t.Fatalf("seq scan metrics = cost:%v rows:%v actual:%v width:%v", seq.Cost, seq.Rows, seq.ActualRows, seq.Width)
	}
	wantSeqDetails := []string{
		"Actual Loops: 1",
		"Filter: (status = 'open'::text)",
		"Output: id; status",
		"Rows Removed by Filter: 5",
		"Startup Cost: 0",
	}
	if !reflect.DeepEqual(seq.Details, wantSeqDetails) {
		t.Fatalf("seq scan details = %#v, want %#v", seq.Details, wantSeqDetails)
	}

	index := root.Children[1]
	if index.NodeType != "Index Scan" || index.Category != driver.ExplainCategoryIndexScan ||
		index.Relation != "customers" || index.Index != "customers_pkey" {
		t.Fatalf("index scan node = %#v", index)
	}
	if index.Cost == nil || *index.Cost != 32.75 || index.Rows == nil || *index.Rows != 1 ||
		index.ActualRows == nil || *index.ActualRows != 1 || index.Width == nil || *index.Width != 16 {
		t.Fatalf("index scan metrics = cost:%v rows:%v actual:%v width:%v", index.Cost, index.Rows, index.ActualRows, index.Width)
	}
	wantIndexDetails := []string{
		"Actual Loops: 1",
		"Index Cond: (id = o.customer_id)",
		"Rows Removed by Index Recheck: 0",
		"Startup Cost: 0.15",
	}
	if !reflect.DeepEqual(index.Details, wantIndexDetails) {
		t.Fatalf("index scan details = %#v, want %#v", index.Details, wantIndexDetails)
	}
}

func TestParsePostgresPlanTruncatesOutputDetail(t *testing.T) {
	longOutput := fmt.Sprintf(`[{"Plan":{"Node Type":"Seq Scan","Output":[%q,%q,%q]}}]`,
		strings.Repeat("a", 140), strings.Repeat("b", 140), strings.Repeat("c", 140))
	nodes, _, err := parsePostgresPlan([]byte(longOutput))
	if err != nil {
		t.Fatalf("parsePostgresPlan() error = %v", err)
	}
	if len(nodes) != 1 || len(nodes[0].Details) != 1 {
		t.Fatalf("nodes = %#v", nodes)
	}
	detail := nodes[0].Details[0]
	if !strings.HasPrefix(detail, "Output: ") {
		t.Fatalf("detail = %q, want Output detail", detail)
	}
	value := strings.TrimPrefix(detail, "Output: ")
	if len([]rune(value)) != maxRunes {
		t.Fatalf("Output detail length = %d, want %d", len([]rune(value)), maxRunes)
	}
	if !strings.Contains(value, "; ") {
		t.Fatalf("Output detail = %q, want semicolon separator", value)
	}
}

func TestExplainWarningsAndRawArtifact(t *testing.T) {
	estimates := []byte(`[{"Plan":{"Node Type":"Seq Scan","Relation Name":"items","Total Cost":12.5,"Plan Rows":4,"Plan Width":8}}]`)
	if _, warnings, err := parsePostgresPlan(estimates); err != nil {
		t.Fatalf("parsePostgresPlan(estimates) error = %v", err)
	} else if len(warnings) != 1 || warnings[0] != explainEstimateWarning {
		t.Fatalf("parsePostgresPlan(estimates) warnings = %#v, want %q", warnings, explainEstimateWarning)
	}
	plan, err := buildExplainPlan("plan", "EXPLAIN (FORMAT JSON) SELECT * FROM items", estimates)
	if err != nil {
		t.Fatalf("buildExplainPlan(plan) error = %v", err)
	}
	if plan.Statement != "EXPLAIN (FORMAT JSON) SELECT * FROM items" || plan.Mode != "plan" || plan.RawFormat != "json" {
		t.Fatalf("plan metadata = %#v", plan)
	}
	if len(plan.Warnings) != 1 || plan.Warnings[0] != explainEstimateWarning {
		t.Fatalf("plan warnings = %#v, want %q", plan.Warnings, explainEstimateWarning)
	}
	if !strings.Contains(plan.Raw, "\n  {") || !strings.Contains(plan.Raw, "\"Plan\"") {
		t.Fatalf("plan raw = %q, want indented JSON", plan.Raw)
	}
	if len(plan.Nodes) != 1 || plan.Nodes[0].ActualRows != nil {
		t.Fatalf("plan nodes = %#v, want estimated node without actual rows", plan.Nodes)
	}

	analyzePlan, err := buildExplainPlan("analyze", "EXPLAIN (FORMAT JSON, ANALYZE) SELECT * FROM items", []byte(postgresNestedExplainFixture))
	if err != nil {
		t.Fatalf("buildExplainPlan(analyze) error = %v", err)
	}
	if analyzePlan.Mode != "analyze" || len(analyzePlan.Warnings) != 0 {
		t.Fatalf("analyze plan = %#v", analyzePlan)
	}
	if analyzePlan.Nodes[0].ActualRows == nil || *analyzePlan.Nodes[0].ActualRows != 12 {
		t.Fatalf("analyze root actual rows = %v, want 12", analyzePlan.Nodes[0].ActualRows)
	}
}

func TestParsePostgresPlanErrors(t *testing.T) {
	for _, raw := range []string{
		"",
		"   ",
		"not json",
		"null",
		"{}",
		"[]",
		"[{}]",
		`[{"Plan": null}]`,
		`[{"Plan": []}]`,
		`[{"Plan": {"Total Cost": 1}}]`,
		`[{"Plan": {"Node Type": "Seq Scan", "Total Cost": "cheap"}}]`,
		`[{"Plan": {"Node Type": "Seq Scan", "Plans": {}}}]`,
		`[{"Plan": {"Node Type": "Seq Scan"}}] trailing`,
	} {
		nodes, _, err := parsePostgresPlan([]byte(raw))
		if err == nil {
			t.Fatalf("parsePostgresPlan(%q) succeeded with nodes %#v, want error", raw, nodes)
		}
	}
}

func TestExplainCategoryMapping(t *testing.T) {
	for nodeType, want := range map[string]driver.ExplainCategory{
		"Seq Scan":                driver.ExplainCategoryTableScan,
		"Parallel Seq Scan":       driver.ExplainCategoryTableScan,
		"Foreign Scan":            driver.ExplainCategoryTableScan,
		"Index Scan":              driver.ExplainCategoryIndexScan,
		"Index Only Scan":         driver.ExplainCategoryIndexScan,
		"Index-Only Scan":         driver.ExplainCategoryIndexScan,
		"Index Scan Backward":     driver.ExplainCategoryIndexScan,
		"Bitmap Index Scan":       driver.ExplainCategoryIndexScan,
		"Bitmap Heap Scan":        driver.ExplainCategoryLookup,
		"Nested Loop":             driver.ExplainCategoryJoin,
		"Hash Join":               driver.ExplainCategoryJoin,
		"Merge Join":              driver.ExplainCategoryJoin,
		"Merge Left Join":         driver.ExplainCategoryJoin,
		"Aggregate":               driver.ExplainCategoryAggregate,
		"GroupAggregate":          driver.ExplainCategoryAggregate,
		"HashAggregate":           driver.ExplainCategoryAggregate,
		"Partial Aggregate":       driver.ExplainCategoryAggregate,
		"Finalize Aggregate":      driver.ExplainCategoryAggregate,
		"WindowAgg":               driver.ExplainCategoryAggregate,
		"Group":                   driver.ExplainCategoryAggregate,
		"Sort":                    driver.ExplainCategorySort,
		"Incremental Sort":        driver.ExplainCategorySort,
		"Gather":                  driver.ExplainCategoryExchange,
		"Gather Merge":            driver.ExplainCategoryExchange,
		"Hash":                    driver.ExplainCategoryMaterialize,
		"Materialize":             driver.ExplainCategoryMaterialize,
		"Memoize":                 driver.ExplainCategoryMaterialize,
		"CTE Scan":                driver.ExplainCategoryMaterialize,
		"WorkTable Scan":          driver.ExplainCategoryMaterialize,
		"Result":                  driver.ExplainCategoryResult,
		"Limit":                   driver.ExplainCategoryResult,
		"Subquery Scan":           driver.ExplainCategoryResult,
		"Append":                  driver.ExplainCategoryResult,
		"Merge Append":            driver.ExplainCategoryResult,
		"Unique":                  driver.ExplainCategoryResult,
		"ProjectSet":              driver.ExplainCategoryResult,
		"SetOp":                   driver.ExplainCategoryResult,
		"Values Scan":             driver.ExplainCategoryResult,
		"Function Scan":           driver.ExplainCategoryResult,
		"ModifyTable":             driver.ExplainCategoryModify,
		"Insert":                  driver.ExplainCategoryModify,
		"Update":                  driver.ExplainCategoryModify,
		"Delete":                  driver.ExplainCategoryModify,
		"Some Future Operator":    driver.ExplainCategoryOther,
		"Parallel Hash Join Test": driver.ExplainCategoryJoin,
	} {
		if got := explainCategory(nodeType); got != want {
			t.Errorf("explainCategory(%q) = %q, want %q", nodeType, got, want)
		}
	}
}
