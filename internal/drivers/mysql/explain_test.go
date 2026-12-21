package mysql

import (
	"context"
	stdsql "database/sql"
	sqldriver "database/sql/driver"
	"errors"
	"io"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func TestExplainOptions(t *testing.T) {
	planMode := driver.ExplainMode{ID: "plan", Label: "EXPLAIN"}
	analyzeMode := driver.ExplainMode{ID: "analyze", Label: "EXPLAIN ANALYZE", Analyze: true}
	tests := []struct {
		name      string
		version   string
		statement string
		want      []driver.ExplainMode
		wantErr   bool
	}{
		{name: "select mysql 8.0.18", version: "8.0.18", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode, analyzeMode}},
		{name: "select mysql 8.0.17", version: "8.0.17", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode}},
		{name: "select mysql 8.0.18 suffix", version: "8.0.18-0ubuntu0.20.04.1", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode, analyzeMode}},
		{name: "select mysql 8.4.0", version: "8.4.0", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode, analyzeMode}},
		{name: "select mysql 9.0.1", version: "9.0.1", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode, analyzeMode}},
		{name: "select mysql 8.0", version: "8.0", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode}},
		{name: "select mysql 5.7", version: "5.7.44", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode}},
		{name: "select mariadb", version: "10.5.15-MariaDB", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode}},
		{name: "select mariadb lowercase", version: "10.11.6-mariadb", statement: "SELECT * FROM employees", want: []driver.ExplainMode{planMode}},
		{name: "leading comment lower case", version: "8.0.18", statement: " -- comment\n select * from employees", want: []driver.ExplainMode{planMode, analyzeMode}},
		{name: "with select", version: "8.0.18", statement: "WITH recent AS (SELECT 1) SELECT * FROM recent", want: []driver.ExplainMode{planMode, analyzeMode}},
		{name: "table statement", version: "8.0.18", statement: "TABLE employees", want: []driver.ExplainMode{planMode, analyzeMode}},
		{name: "insert statement", version: "8.0.18", statement: "INSERT INTO employees (name) VALUES ('a')", want: []driver.ExplainMode{planMode}},
		{name: "update statement", version: "8.0.18", statement: "UPDATE employees SET name = 'a'", want: []driver.ExplainMode{planMode}},
		{name: "delete statement", version: "8.0.18", statement: "DELETE FROM employees WHERE id = 1", want: []driver.ExplainMode{planMode}},
		{name: "replace statement", version: "8.0.18", statement: "REPLACE INTO employees (id) VALUES (1)", want: []driver.ExplainMode{planMode}},
		{name: "show not explainable", version: "8.0.18", statement: "SHOW TABLES", want: nil},
		{name: "create not explainable", version: "8.0.18", statement: "CREATE TABLE t (id INT)", want: nil},
		{name: "empty statement", version: "8.0.18", statement: "   ", wantErr: true},
		{name: "unsupported trigger", version: "8.0.18", statement: "CREATE TRIGGER trg BEFORE INSERT ON t FOR EACH ROW SET @a = 1", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			service := &Service{info: driver.DatabaseInfo{Product: "MySQL", Version: test.version}}
			got, err := service.ExplainOptions(context.Background(), test.statement)
			if test.wantErr {
				if err == nil {
					t.Fatal("ExplainOptions() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ExplainOptions() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("ExplainOptions() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestExplainOptionsRespectsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	service := &Service{info: driver.DatabaseInfo{Product: "MySQL", Version: "8.0.18"}}
	modes, err := service.ExplainOptions(ctx, "SELECT 1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("ExplainOptions() error = %v, want context.Canceled", err)
	}
	if modes != nil {
		t.Fatalf("ExplainOptions() modes = %#v, want nil", modes)
	}
}

func TestExplainValidation(t *testing.T) {
	service := &Service{info: driver.DatabaseInfo{Product: "MySQL", Version: "8.0.18"}}
	validate := func(t *testing.T, err error) {
		t.Helper()
		if err == nil {
			t.Fatal("Explain() error = nil, want validation error")
		}
		if got := driver.Normalize(err).Kind; got != driver.KindValidation {
			t.Fatalf("Explain() error kind = %q, want %q (err=%v)", got, driver.KindValidation, err)
		}
	}

	t.Run("unknown mode", func(t *testing.T) {
		_, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: "SELECT 1", Mode: "raw"})
		validate(t, err)
		if !strings.Contains(err.Error(), "unsupported explain mode") {
			t.Fatalf("Explain() error = %v, want unsupported mode", err)
		}
	})
	t.Run("not explainable", func(t *testing.T) {
		_, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: "SHOW TABLES", Mode: "plan"})
		validate(t, err)
	})
	t.Run("analyze non query", func(t *testing.T) {
		_, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: "INSERT INTO t VALUES (1)", Mode: "analyze"})
		validate(t, err)
	})
	t.Run("analyze old version", func(t *testing.T) {
		old := &Service{info: driver.DatabaseInfo{Product: "MySQL", Version: "8.0.17"}}
		_, err := old.Explain(context.Background(), driver.ExplainRequest{Statement: "SELECT 1", Mode: "analyze"})
		validate(t, err)
	})
	t.Run("analyze mariadb", func(t *testing.T) {
		mariadb := &Service{info: driver.DatabaseInfo{Product: "MySQL", Version: "10.5.15-MariaDB"}}
		_, err := mariadb.Explain(context.Background(), driver.ExplainRequest{Statement: "SELECT 1", Mode: "analyze"})
		validate(t, err)
	})
	t.Run("empty statement", func(t *testing.T) {
		_, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: " ", Mode: "plan"})
		validate(t, err)
	})
	t.Run("canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := service.Explain(ctx, driver.ExplainRequest{Statement: "SELECT 1", Mode: "plan"})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Explain() error = %v, want context.Canceled", err)
		}
	})
}

func TestExplainSQLBuilders(t *testing.T) {
	if got, want := explainJSONStatement("SELECT 1"), "EXPLAIN FORMAT=JSON SELECT 1"; got != want {
		t.Fatalf("explainJSONStatement() = %q, want %q", got, want)
	}
	if got, want := explainTabularStatement("SELECT 1"), "EXPLAIN SELECT 1"; got != want {
		t.Fatalf("explainTabularStatement() = %q, want %q", got, want)
	}
	if got, want := explainAnalyzeStatement("SELECT 1"), "EXPLAIN ANALYZE SELECT 1"; got != want {
		t.Fatalf("explainAnalyzeStatement() = %q, want %q", got, want)
	}
}

func TestParseMySQLJSONPlanTableScan(t *testing.T) {
	raw := []byte(`{
		"query_block": {
			"select_id": 1,
			"cost_info": {"query_cost": "0.35"},
			"table": {
				"table_name": "employees",
				"access_type": "ALL",
				"possible_keys": ["idx_dept"],
				"key": null,
				"rows_examined_per_scan": 10,
				"rows_produced_per_join": 2,
				"filtered": "20.00",
				"using_filesort": true,
				"cost_info": {
					"read_cost": "0.25",
					"eval_cost": "0.05",
					"prefix_cost": "0.30",
					"data_read_per_join": "320"
				}
			}
		}
	}`)
	nodes, err := parseMySQLJSONPlan(raw)
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() error = %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("parseMySQLJSONPlan() nodes = %d, want 1", len(nodes))
	}
	root := nodes[0]
	if root.NodeType != "Query block" || root.Category != driver.ExplainCategoryResult {
		t.Fatalf("root = %#v, want Query block result", root)
	}
	if root.Cost != nil || root.CostModel != driver.ExplainCostUnknown {
		t.Fatalf("root cost = %v model=%q, want nil/unknown", root.Cost, root.CostModel)
	}
	if !detailsContain(root.Details, "query_cost=0.35") || !detailsContain(root.Details, "select_id=1") {
		t.Fatalf("root details = %#v, want query cost and select id", root.Details)
	}
	if len(root.Children) != 1 {
		t.Fatalf("root children = %d, want 1", len(root.Children))
	}
	table := root.Children[0]
	if table.NodeType != "Table scan on employees" || table.Category != driver.ExplainCategoryTableScan {
		t.Fatalf("table node = %q/%q, want Table scan on employees/tscan", table.NodeType, table.Category)
	}
	if table.Relation != "employees" || table.Index != "" {
		t.Fatalf("table relation=%q index=%q, want employees/empty", table.Relation, table.Index)
	}
	if table.Rows == nil || *table.Rows != 10 {
		t.Fatalf("table rows = %v, want 10", table.Rows)
	}
	if table.Cost == nil || math.Abs(*table.Cost-0.30) > 1e-9 {
		t.Fatalf("table cost = %v, want 0.30", table.Cost)
	}
	if table.CostModel != driver.ExplainCostSelf {
		t.Fatalf("table cost model = %q, want self", table.CostModel)
	}
	wantDetails := []string{
		"access_type=ALL", "possible_keys=idx_dept", "rows_examined_per_scan=10",
		"rows_produced_per_join=2", "filtered=20.00", "read_cost=0.25", "eval_cost=0.05",
		"prefix_cost=0.30", "data_read_per_join=320", "using_filesort=true",
	}
	for _, want := range wantDetails {
		if !detailsContain(table.Details, want) {
			t.Errorf("table details = %#v, want %q", table.Details, want)
		}
	}
}

func TestParseMySQLJSONPlanAccessTypes(t *testing.T) {
	tests := []struct {
		access    string
		key       string
		wantType  string
		wantCat   driver.ExplainCategory
		wantIndex string
	}{
		{access: "index", key: "idx_dept", wantType: "Index scan on employees", wantCat: driver.ExplainCategoryIndexScan, wantIndex: "idx_dept"},
		{access: "range", key: "idx_dept", wantType: "Index lookup on employees", wantCat: driver.ExplainCategoryIndexScan, wantIndex: "idx_dept"},
		{access: "ref", key: "idx_dept", wantType: "Index lookup on employees", wantCat: driver.ExplainCategoryLookup, wantIndex: "idx_dept"},
		{access: "eq_ref", key: "PRIMARY", wantType: "Index lookup on employees", wantCat: driver.ExplainCategoryLookup, wantIndex: "PRIMARY"},
		{access: "const", key: "PRIMARY", wantType: "Index lookup on employees", wantCat: driver.ExplainCategoryLookup, wantIndex: "PRIMARY"},
		{access: "system", key: "", wantType: "Index lookup on employees", wantCat: driver.ExplainCategoryLookup},
	}
	for _, test := range tests {
		t.Run(test.access, func(t *testing.T) {
			raw := []byte(`{"query_block":{"select_id":1,"table":{"table_name":"employees","access_type":"` + test.access + `","key":"` + test.key + `","rows_examined_per_scan":3}}}`)
			nodes, err := parseMySQLJSONPlan(raw)
			if err != nil {
				t.Fatalf("parseMySQLJSONPlan() error = %v", err)
			}
			table := nodes[0].Children[0]
			if table.NodeType != test.wantType || table.Category != test.wantCat {
				t.Fatalf("node = %q/%q, want %q/%q", table.NodeType, table.Category, test.wantType, test.wantCat)
			}
			if table.Index != test.wantIndex {
				t.Fatalf("index = %q, want %q", table.Index, test.wantIndex)
			}
			if table.Rows == nil || *table.Rows != 3 {
				t.Fatalf("rows = %v, want 3", table.Rows)
			}
			if table.Cost != nil || table.CostModel != "" {
				t.Fatalf("cost = %v model=%q, want nil/empty", table.Cost, table.CostModel)
			}
		})
	}
}

func TestParseMySQLJSONPlanNestedLoop(t *testing.T) {
	t.Run("multiple tables", func(t *testing.T) {
		raw := []byte(`{"query_block":{"select_id":1,"nested_loop":[
			{"table":{"table_name":"orders","access_type":"ALL","rows_examined_per_scan":100}},
			{"table":{"table_name":"customers","access_type":"eq_ref","key":"PRIMARY","rows_examined_per_scan":1}}
		]}}`)
		nodes, err := parseMySQLJSONPlan(raw)
		if err != nil {
			t.Fatalf("parseMySQLJSONPlan() error = %v", err)
		}
		if len(nodes[0].Children) != 1 {
			t.Fatalf("query block children = %d, want 1", len(nodes[0].Children))
		}
		join := nodes[0].Children[0]
		if join.NodeType != "Nested loop" || join.Category != driver.ExplainCategoryJoin {
			t.Fatalf("join = %q/%q, want Nested loop/join", join.NodeType, join.Category)
		}
		if len(join.Children) != 2 {
			t.Fatalf("join children = %d, want 2", len(join.Children))
		}
		if got := join.Children[0]; got.NodeType != "Table scan on orders" || got.Category != driver.ExplainCategoryTableScan {
			t.Fatalf("first child = %q/%q", got.NodeType, got.Category)
		}
		if got := join.Children[1]; got.NodeType != "Index lookup on customers" || got.Category != driver.ExplainCategoryLookup {
			t.Fatalf("second child = %q/%q", got.NodeType, got.Category)
		}
	})
	t.Run("single table unwrapped", func(t *testing.T) {
		raw := []byte(`{"query_block":{"select_id":1,"nested_loop":[
			{"table":{"table_name":"orders","access_type":"ALL","rows_examined_per_scan":100}}
		]}}`)
		nodes, err := parseMySQLJSONPlan(raw)
		if err != nil {
			t.Fatalf("parseMySQLJSONPlan() error = %v", err)
		}
		if len(nodes[0].Children) != 1 {
			t.Fatalf("query block children = %d, want 1", len(nodes[0].Children))
		}
		if got := nodes[0].Children[0]; got.NodeType != "Table scan on orders" {
			t.Fatalf("child = %q, want table scan", got.NodeType)
		}
	})
}

func TestParseMySQLJSONPlanOrderingGrouping(t *testing.T) {
	raw := []byte(`{"query_block":{"select_id":1,"grouping_operation":{
		"using_temporary_table":true,
		"using_filesort":true,
		"ordering_operation":{
			"using_filesort":true,
			"table":{"table_name":"sales","access_type":"index","key":"idx_date","rows_examined_per_scan":7}
		}
	}}}`)
	nodes, err := parseMySQLJSONPlan(raw)
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() error = %v", err)
	}
	aggregate := nodes[0].Children[0]
	if aggregate.NodeType != "Aggregate" || aggregate.Category != driver.ExplainCategoryAggregate {
		t.Fatalf("aggregate = %q/%q", aggregate.NodeType, aggregate.Category)
	}
	if !detailsContain(aggregate.Details, "using_temporary_table=true") || !detailsContain(aggregate.Details, "using_filesort=true") {
		t.Fatalf("aggregate details = %#v", aggregate.Details)
	}
	sort := aggregate.Children[0]
	if sort.NodeType != "Sort" || sort.Category != driver.ExplainCategorySort {
		t.Fatalf("sort = %q/%q", sort.NodeType, sort.Category)
	}
	if !detailsContain(sort.Details, "using_filesort=true") {
		t.Fatalf("sort details = %#v", sort.Details)
	}
	scan := sort.Children[0]
	if scan.NodeType != "Index scan on sales" || scan.Category != driver.ExplainCategoryIndexScan || scan.Index != "idx_date" {
		t.Fatalf("scan = %#v", scan)
	}
}

func TestParseMySQLJSONPlanDistinctAndWindow(t *testing.T) {
	raw := []byte(`{"query_block":{"select_id":1,"duplicates_removal":{"table":{"table_name":"t1","access_type":"ALL"}}}}`)
	nodes, err := parseMySQLJSONPlan(raw)
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() error = %v", err)
	}
	distinct := nodes[0].Children[0]
	if distinct.NodeType != "Distinct" || distinct.Category != driver.ExplainCategorySort || len(distinct.Children) != 1 {
		t.Fatalf("distinct = %#v", distinct)
	}

	raw = []byte(`{"query_block":{"select_id":1,"windowing":{"table":{"table_name":"t2","access_type":"ALL"}}}}`)
	nodes, err = parseMySQLJSONPlan(raw)
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() error = %v", err)
	}
	window := nodes[0].Children[0]
	if window.NodeType != "Window" || window.Category != driver.ExplainCategoryOther || len(window.Children) != 1 {
		t.Fatalf("window = %#v", window)
	}
}

func TestParseMySQLJSONPlanSubqueries(t *testing.T) {
	raw := []byte(`{"query_block":{"select_id":1,"table":{
		"table_name":"employees",
		"access_type":"ALL",
		"rows_examined_per_scan":1,
		"materialized_from_subquery":{
			"using_temporary_table":true,
			"query_block":{"select_id":3,"table":{"table_name":"mat_t","access_type":"ALL","rows_examined_per_scan":3}}
		},
		"attached_subqueries":[{
			"dependent":true,
			"query_block":{"select_id":2,"table":{"table_name":"inner_t","access_type":"ALL","rows_examined_per_scan":2}}
		}],
		"select_list_subqueries":[{
			"query_block":{"select_id":4,"table":{"table_name":"select_t","access_type":"ALL"}}
		}],
		"optimized_away_subqueries":[{
			"query_block":{"select_id":5,"table":{"table_name":"away_t","access_type":"ALL"}}
		}]
	}}}`)
	nodes, err := parseMySQLJSONPlan(raw)
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() error = %v", err)
	}
	table := nodes[0].Children[0]
	byType := map[string]driver.ExplainNode{}
	for _, child := range table.Children {
		byType[child.NodeType] = child
	}
	checks := []struct {
		nodeType string
		category driver.ExplainCategory
		inner    string
	}{
		{"Materialized subquery", driver.ExplainCategoryMaterialize, "mat_t"},
		{"Attached subqueries", driver.ExplainCategoryOther, "inner_t"},
		{"Select list subqueries", driver.ExplainCategoryOther, "select_t"},
		{"Optimized away subqueries", driver.ExplainCategoryOther, "away_t"},
	}
	for _, check := range checks {
		wrapper, ok := byType[check.nodeType]
		if !ok {
			t.Fatalf("missing wrapper %q in %#v", check.nodeType, table.Children)
		}
		if wrapper.Category != check.category {
			t.Fatalf("wrapper %q category = %q, want %q", check.nodeType, wrapper.Category, check.category)
		}
		if len(wrapper.Children) != 1 || wrapper.Children[0].NodeType != "Query block" {
			t.Fatalf("wrapper %q children = %#v", check.nodeType, wrapper.Children)
		}
		if inner := wrapper.Children[0].Children; len(inner) != 1 || inner[0].Relation != check.inner {
			t.Fatalf("wrapper %q inner = %#v, want relation %q", check.nodeType, inner, check.inner)
		}
	}
}

func TestParseMySQLJSONPlanQuerySpecificationsAndUnion(t *testing.T) {
	raw := []byte(`{"query_block":{"select_id":1,"query_specifications":[{
		"query_block":{"select_id":2,"table":{"table_name":"spec_t","access_type":"ALL"}}
	}]}}`)
	nodes, err := parseMySQLJSONPlan(raw)
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() error = %v", err)
	}
	specs := nodes[0].Children[0]
	if specs.NodeType != "Query specifications" || specs.Category != driver.ExplainCategoryResult {
		t.Fatalf("specs = %q/%q", specs.NodeType, specs.Category)
	}
	if len(specs.Children) != 1 || specs.Children[0].NodeType != "Query block" {
		t.Fatalf("specs children = %#v", specs.Children)
	}

	raw = []byte(`{"query_block":{"select_id":1,"union_result":{
		"using_temporary_table":true,
		"query_specifications":[
			{"dependent":false,"query_block":{"select_id":2,"table":{"table_name":"a","access_type":"ALL"}}},
			{"dependent":false,"query_block":{"select_id":3,"table":{"table_name":"b","access_type":"index","key":"idx_b"}}}
		]
	}}}`)
	nodes, err = parseMySQLJSONPlan(raw)
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() error = %v", err)
	}
	union := nodes[0].Children[0]
	if union.NodeType != "Union" || union.Category != driver.ExplainCategoryResult {
		t.Fatalf("union = %q/%q", union.NodeType, union.Category)
	}
	if !detailsContain(union.Details, "using_temporary_table=true") {
		t.Fatalf("union details = %#v", union.Details)
	}
	if len(union.Children) != 2 {
		t.Fatalf("union children = %d, want 2", len(union.Children))
	}
	if got := union.Children[0]; got.NodeType != "Query block" || len(got.Children) != 1 || got.Children[0].Relation != "a" {
		t.Fatalf("first union child = %#v", got)
	}
	if got := union.Children[1]; len(got.Children) != 1 || got.Children[0].NodeType != "Index scan on b" {
		t.Fatalf("second union child = %#v", got)
	}
}

func TestParseMySQLJSONPlanInvalidAndUnknown(t *testing.T) {
	if _, err := parseMySQLJSONPlan([]byte(`{`)); err == nil {
		t.Fatal("parseMySQLJSONPlan() invalid JSON error = nil, want error")
	}
	if _, err := parseMySQLJSONPlan([]byte(`null`)); err == nil {
		t.Fatal("parseMySQLJSONPlan() null error = nil, want error")
	}
	raw := []byte(`{"query_block":{"select_id":1,"mystery":{"nested":{"deep":1}},"table":{"table_name":"t","access_type":"ALL","extra_object":{"x":1}}}}`)
	nodes, err := parseMySQLJSONPlan(raw)
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() unknown object error = %v", err)
	}
	if len(nodes) != 1 || len(nodes[0].Children) != 1 || nodes[0].Children[0].NodeType != "Table scan on t" {
		t.Fatalf("parseMySQLJSONPlan() unknown object nodes = %#v", nodes)
	}
	empty, err := parseMySQLJSONPlan([]byte(`{}`))
	if err != nil {
		t.Fatalf("parseMySQLJSONPlan() empty object error = %v", err)
	}
	if empty == nil || len(empty) != 0 {
		t.Fatalf("parseMySQLJSONPlan() empty object = %#v, want empty non-nil", empty)
	}
}

func TestParseMySQLTreePlan(t *testing.T) {
	lines := []string{
		"-> Nested loop inner join  (cost=0.70 rows=1) (actual time=0.041..0.044 rows=1 loops=1)",
		"    -> Table scan on users  (cost=0.35 rows=2) (actual time=0.013..0.020 rows=2 loops=1)",
		"    -> Single-row index lookup on orders using idx_user_id (user_id=users.id)  (cost=0.35 rows=1) (actual time=0.008..0.010 rows=1 loops=2)",
	}
	nodes := parseMySQLTreePlan(strings.Join(lines, "\n"))
	if len(nodes) != 1 {
		t.Fatalf("parseMySQLTreePlan() nodes = %d, want 1", len(nodes))
	}
	root := nodes[0]
	if root.NodeType != "Nested loop inner join" || root.Category != driver.ExplainCategoryJoin {
		t.Fatalf("root = %q/%q", root.NodeType, root.Category)
	}
	if root.Cost == nil || math.Abs(*root.Cost-0.70) > 1e-9 {
		t.Fatalf("root cost = %v, want 0.70", root.Cost)
	}
	if root.Rows == nil || *root.Rows != 1 || root.ActualRows == nil || *root.ActualRows != 1 {
		t.Fatalf("root rows=%v actual=%v, want 1/1", root.Rows, root.ActualRows)
	}
	for _, want := range []string{"cost=0.70", "rows=1", "actual time=0.041..0.044", "loops=1", lines[0]} {
		if !detailsContain(root.Details, want) {
			t.Errorf("root details = %#v, want %q", root.Details, want)
		}
	}
	if len(root.Children) != 2 {
		t.Fatalf("root children = %d, want 2", len(root.Children))
	}
	scan := root.Children[0]
	if scan.NodeType != "Table scan on users" || scan.Category != driver.ExplainCategoryTableScan || scan.Relation != "users" || scan.Index != "" {
		t.Fatalf("scan = %#v", scan)
	}
	if scan.Cost == nil || math.Abs(*scan.Cost-0.35) > 1e-9 || scan.Rows == nil || *scan.Rows != 2 {
		t.Fatalf("scan cost=%v rows=%v", scan.Cost, scan.Rows)
	}
	if scan.ActualRows == nil || *scan.ActualRows != 2 {
		t.Fatalf("scan actual rows = %v, want 2", scan.ActualRows)
	}
	if !detailsContain(scan.Details, lines[1]) {
		t.Fatalf("scan details = %#v, want raw line", scan.Details)
	}
	lookup := root.Children[1]
	if lookup.NodeType != "Single-row index lookup on orders using idx_user_id (user_id=users.id)" || lookup.Category != driver.ExplainCategoryLookup {
		t.Fatalf("lookup node = %q/%q", lookup.NodeType, lookup.Category)
	}
	if lookup.Relation != "orders" || lookup.Index != "idx_user_id" {
		t.Fatalf("lookup relation=%q index=%q", lookup.Relation, lookup.Index)
	}
	if lookup.ActualRows == nil || *lookup.ActualRows != 1 {
		t.Fatalf("lookup actual rows = %v, want 1", lookup.ActualRows)
	}
	for _, want := range []string{"cost=0.35", "rows=1", "actual time=0.008..0.010", "actual rows=1", "loops=2", lines[2]} {
		if !detailsContain(lookup.Details, want) {
			t.Errorf("lookup details = %#v, want %q", lookup.Details, want)
		}
	}
}

func TestParseMySQLTreePlanCategories(t *testing.T) {
	raw := strings.Join([]string{
		"-> Sort  (cost=2.00 rows=2) (actual time=0.100..0.100 rows=2 loops=1)",
		"    -> Aggregate  (cost=1.50 rows=2) (actual time=0.050..0.050 rows=2 loops=1)",
		"        -> Covering index scan on employees using idx_dept  (cost=0.70 rows=3) (actual time=0.010..0.020 rows=3 loops=1)",
		"-> Materialize  (cost=1.00 rows=1) (actual time=0.001..0.002 rows=1 loops=1)",
		"    -> Index range scan on employees using idx_date  (cost=0.50 rows=5) (actual time=0.000..0.001 rows=5 loops=1)",
	}, "\n")
	nodes := parseMySQLTreePlan(raw)
	if len(nodes) != 2 {
		t.Fatalf("parseMySQLTreePlan() roots = %d, want 2", len(nodes))
	}
	sortNode := nodes[0]
	aggregate := sortNode.Children[0]
	indexScan := aggregate.Children[0]
	if sortNode.Category != driver.ExplainCategorySort || aggregate.Category != driver.ExplainCategoryAggregate || indexScan.Category != driver.ExplainCategoryIndexScan {
		t.Fatalf("categories = %q/%q/%q", sortNode.Category, aggregate.Category, indexScan.Category)
	}
	if indexScan.Relation != "employees" || indexScan.Index != "idx_dept" {
		t.Fatalf("index scan relation=%q index=%q", indexScan.Relation, indexScan.Index)
	}
	materialize := nodes[1]
	if materialize.Category != driver.ExplainCategoryMaterialize {
		t.Fatalf("materialize category = %q, want mat", materialize.Category)
	}
	rangeScan := materialize.Children[0]
	if rangeScan.Category != driver.ExplainCategoryIndexScan || rangeScan.Relation != "employees" || rangeScan.Index != "idx_date" {
		t.Fatalf("range scan = %#v", rangeScan)
	}
	empty := parseMySQLTreePlan("")
	if empty == nil || len(empty) != 0 {
		t.Fatalf("parseMySQLTreePlan(\"\") = %#v, want empty non-nil", empty)
	}
}

func TestParseMySQLTabularPlan(t *testing.T) {
	columns := []string{"id", "select_type", "table", "type", "possible_keys", "key", "key_len", "ref", "rows", "filtered", "Extra"}
	rows := [][]string{
		{"1", "SIMPLE", "employees", "ALL", "idx_dept", "NULL", "NULL", "NULL", "42", "20.00", "Using where"},
		{"2", "SIMPLE", "departments", "eq_ref", "PRIMARY", "PRIMARY", "4", "db.employees.dept_id", "1", "100.00", ""},
	}
	nodes := parseMySQLTabularPlan(columns, rows)
	if len(nodes) != 2 {
		t.Fatalf("parseMySQLTabularPlan() nodes = %d, want 2", len(nodes))
	}
	first := nodes[0]
	if first.NodeType != "Table scan on employees" || first.Category != driver.ExplainCategoryTableScan {
		t.Fatalf("first = %q/%q", first.NodeType, first.Category)
	}
	if first.Relation != "employees" || first.Index != "" || first.Rows == nil || *first.Rows != 42 {
		t.Fatalf("first relation=%q index=%q rows=%v", first.Relation, first.Index, first.Rows)
	}
	for _, want := range []string{"id=1", "select_type=SIMPLE", "type=ALL", "possible_keys=idx_dept", "key=NULL", "Extra=Using where"} {
		if !detailsContain(first.Details, want) {
			t.Errorf("first details = %#v, want %q", first.Details, want)
		}
	}
	second := nodes[1]
	if second.NodeType != "Index lookup on departments" || second.Category != driver.ExplainCategoryLookup {
		t.Fatalf("second = %q/%q", second.NodeType, second.Category)
	}
	if second.Relation != "departments" || second.Index != "PRIMARY" || second.Rows == nil || *second.Rows != 1 {
		t.Fatalf("second relation=%q index=%q rows=%v", second.Relation, second.Index, second.Rows)
	}
	raw := formatMySQLTabularRaw(columns, rows)
	if !strings.Contains(raw, "id\tselect_type\ttable") || !strings.Contains(raw, "1\tSIMPLE\temployees") {
		t.Fatalf("formatMySQLTabularRaw() = %q", raw)
	}
	empty := parseMySQLTabularPlan(columns, nil)
	if empty == nil || len(empty) != 0 {
		t.Fatalf("parseMySQLTabularPlan() empty = %#v, want empty non-nil", empty)
	}
}

func TestExplainPlanJSONAndAnalyzeAgainstFakeDatabase(t *testing.T) {
	const statement = "SELECT id FROM employees"
	t.Run("json plan", func(t *testing.T) {
		var queries []string
		service := newExplainTestService(t, "8.0.18", func(_ context.Context, query string) ([]string, [][]sqldriver.Value, error) {
			queries = append(queries, query)
			raw := []byte(`{"query_block":{"select_id":1,"table":{"table_name":"employees","access_type":"ALL","rows_examined_per_scan":4}}}`)
			return []string{"EXPLAIN"}, [][]sqldriver.Value{{raw}}, nil
		})
		plan, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: statement})
		if err != nil {
			t.Fatalf("Explain() error = %v", err)
		}
		if len(queries) != 1 || queries[0] != "EXPLAIN FORMAT=JSON "+statement {
			t.Fatalf("queries = %#v", queries)
		}
		if plan.Statement != "EXPLAIN FORMAT=JSON "+statement || plan.Mode != "plan" {
			t.Fatalf("plan statement=%q mode=%q", plan.Statement, plan.Mode)
		}
		if plan.RawFormat != "json" || !strings.Contains(plan.Raw, "\n") {
			t.Fatalf("plan raw format=%q raw=%q, want indented json", plan.RawFormat, plan.Raw)
		}
		if len(plan.Nodes) != 1 || len(plan.Nodes[0].Children) != 1 || plan.Nodes[0].Children[0].NodeType != "Table scan on employees" {
			t.Fatalf("plan nodes = %#v", plan.Nodes)
		}
	})

	t.Run("tabular fallback", func(t *testing.T) {
		var queries []string
		service := newExplainTestService(t, "8.0.18", func(_ context.Context, query string) ([]string, [][]sqldriver.Value, error) {
			queries = append(queries, query)
			if strings.HasPrefix(query, "EXPLAIN FORMAT=JSON") {
				return nil, nil, errors.New("format json unsupported")
			}
			return []string{"id", "select_type", "table", "type", "possible_keys", "key", "key_len", "ref", "rows", "filtered", "Extra"},
				[][]sqldriver.Value{{"1", "SIMPLE", "employees", "ALL", "NULL", "NULL", "NULL", "NULL", int64(4), "100.00", "Using where"}}, nil
		})
		plan, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: statement})
		if err != nil {
			t.Fatalf("Explain() error = %v", err)
		}
		if len(queries) != 2 || queries[0] != "EXPLAIN FORMAT=JSON "+statement || queries[1] != "EXPLAIN "+statement {
			t.Fatalf("queries = %#v", queries)
		}
		if plan.Statement != "EXPLAIN "+statement || plan.RawFormat != "text" {
			t.Fatalf("plan statement=%q raw_format=%q", plan.Statement, plan.RawFormat)
		}
		if len(plan.Nodes) != 1 || plan.Nodes[0].NodeType != "Table scan on employees" {
			t.Fatalf("plan nodes = %#v", plan.Nodes)
		}
		if !strings.Contains(plan.Raw, "select_type") || !strings.Contains(plan.Raw, "employees") {
			t.Fatalf("plan raw = %q", plan.Raw)
		}
	})

	t.Run("fallback failure returns fallback error", func(t *testing.T) {
		service := newExplainTestService(t, "8.0.18", func(_ context.Context, query string) ([]string, [][]sqldriver.Value, error) {
			if strings.HasPrefix(query, "EXPLAIN FORMAT=JSON") {
				return nil, nil, errors.New("format json unsupported")
			}
			return nil, nil, errors.New("table explain failed")
		})
		_, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: statement})
		if err == nil || !strings.Contains(err.Error(), "table explain failed") {
			t.Fatalf("Explain() error = %v, want fallback failure", err)
		}
	})

	t.Run("canceled json query does not fall back", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		var queries []string
		service := newExplainTestService(t, "8.0.18", func(_ context.Context, query string) ([]string, [][]sqldriver.Value, error) {
			queries = append(queries, query)
			cancel()
			return nil, nil, context.Canceled
		})
		_, err := service.Explain(ctx, driver.ExplainRequest{Statement: statement})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Explain() error = %v, want context.Canceled", err)
		}
		if len(queries) != 1 {
			t.Fatalf("queries = %#v, want only JSON query", queries)
		}
	})

	t.Run("analyze plan", func(t *testing.T) {
		lines := []string{
			"-> Table scan on employees  (cost=0.35 rows=4) (actual time=0.010..0.020 rows=4 loops=1)",
		}
		var queries []string
		service := newExplainTestService(t, "8.0.18", func(_ context.Context, query string) ([]string, [][]sqldriver.Value, error) {
			queries = append(queries, query)
			rows := make([][]sqldriver.Value, 0, len(lines))
			for _, line := range lines {
				rows = append(rows, []sqldriver.Value{[]byte(line)})
			}
			return []string{"EXPLAIN"}, rows, nil
		})
		plan, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: statement, Mode: "analyze"})
		if err != nil {
			t.Fatalf("Explain() error = %v", err)
		}
		if len(queries) != 1 || queries[0] != "EXPLAIN ANALYZE "+statement {
			t.Fatalf("queries = %#v", queries)
		}
		if plan.Statement != "EXPLAIN ANALYZE "+statement || plan.Mode != "analyze" || plan.RawFormat != "text" || plan.Raw != lines[0] {
			t.Fatalf("plan = %#v", plan)
		}
		if len(plan.Nodes) != 1 || plan.Nodes[0].NodeType != "Table scan on employees" || plan.Nodes[0].ActualRows == nil || *plan.Nodes[0].ActualRows != 4 {
			t.Fatalf("plan nodes = %#v", plan.Nodes)
		}
	})

	t.Run("empty rows return empty plans", func(t *testing.T) {
		service := newExplainTestService(t, "8.0.18", func(_ context.Context, query string) ([]string, [][]sqldriver.Value, error) {
			if strings.HasPrefix(query, "EXPLAIN ANALYZE") {
				return []string{"EXPLAIN"}, nil, nil
			}
			return []string{"EXPLAIN"}, nil, nil
		})
		plan, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: statement, Mode: "plan"})
		if err != nil {
			t.Fatalf("Explain(plan) error = %v", err)
		}
		if plan.Nodes == nil || len(plan.Nodes) != 0 {
			t.Fatalf("Explain(plan) nodes = %#v, want empty non-nil", plan.Nodes)
		}
		analysis, err := service.Explain(context.Background(), driver.ExplainRequest{Statement: statement, Mode: "analyze"})
		if err != nil {
			t.Fatalf("Explain(analyze) error = %v", err)
		}
		if analysis.Nodes == nil || len(analysis.Nodes) != 0 {
			t.Fatalf("Explain(analyze) nodes = %#v, want empty non-nil", analysis.Nodes)
		}
	})
}

func detailsContain(details []string, want string) bool {
	for _, detail := range details {
		if detail == want || strings.Contains(detail, want) {
			return true
		}
	}
	return false
}

type explainTestConnector struct {
	handler func(context.Context, string) ([]string, [][]sqldriver.Value, error)
}

func (connector explainTestConnector) Connect(context.Context) (sqldriver.Conn, error) {
	return explainTestConn{connector: connector}, nil
}

func (explainTestConnector) Driver() sqldriver.Driver { return explainTestDriver{} }

type explainTestDriver struct{}

func (explainTestDriver) Open(string) (sqldriver.Conn, error) {
	return nil, errors.New("explain test driver requires OpenDB")
}

type explainTestConn struct {
	connector explainTestConnector
}

func (explainTestConn) Prepare(string) (sqldriver.Stmt, error) {
	return nil, errors.New("explain test prepare is not supported")
}

func (conn explainTestConn) QueryContext(ctx context.Context, query string, _ []sqldriver.NamedValue) (sqldriver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	columns, rows, err := conn.connector.handler(ctx, query)
	if err != nil {
		return nil, err
	}
	return &explainTestRows{columns: columns, rows: rows}, nil
}

func (explainTestConn) Close() error { return nil }

func (explainTestConn) Begin() (sqldriver.Tx, error) {
	return nil, errors.New("explain test transactions are not supported")
}

type explainTestRows struct {
	columns []string
	rows    [][]sqldriver.Value
	index   int
}

func (rows *explainTestRows) Columns() []string { return rows.columns }

func (rows *explainTestRows) Close() error { return nil }

func (rows *explainTestRows) Next(dest []sqldriver.Value) error {
	if rows.index >= len(rows.rows) {
		return io.EOF
	}
	copy(dest, rows.rows[rows.index])
	rows.index++
	return nil
}

func newExplainTestService(t *testing.T, version string, handler func(context.Context, string) ([]string, [][]sqldriver.Value, error)) *Service {
	t.Helper()
	db := stdsql.OpenDB(explainTestConnector{handler: handler})
	t.Cleanup(func() { _ = db.Close() })
	return &Service{db: db, info: driver.DatabaseInfo{Product: "MySQL", Version: version}}
}
