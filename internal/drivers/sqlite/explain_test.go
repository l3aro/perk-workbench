package sqlite

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
	"github.com/l3aro/perk-workbench/internal/pluginsdk/server"
)

func stringPtr(value string) *string { return &value }

func planResult(columns []string, rows [][]*string) driver.Result {
	return driver.Result{Columns: columns, Rows: rows}
}

func TestExplainOptions(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()

	modes, err := service.ExplainOptions(ctx, "SELECT 1")
	if err != nil {
		t.Fatalf("ExplainOptions() error = %v", err)
	}
	want := []driver.ExplainMode{
		{ID: "query-plan", Label: "EXPLAIN QUERY PLAN"},
		{ID: "bytecode", Label: "EXPLAIN"},
	}
	if len(modes) != len(want) {
		t.Fatalf("modes = %#v, want %#v", modes, want)
	}
	for index := range want {
		if modes[index] != want[index] {
			t.Fatalf("mode[%d] = %#v, want %#v", index, modes[index], want[index])
		}
	}

	for _, statement := range []string{
		"",
		"   ",
		"-- just a comment",
		"EXPLAIN SELECT 1",
		"explain query plan SELECT 1",
		"SELECT 1; SELECT 2",
		"CREATE TRIGGER trg AFTER INSERT ON t BEGIN SELECT 1; END",
	} {
		modes, err := service.ExplainOptions(ctx, statement)
		if err != nil {
			t.Fatalf("ExplainOptions(%q) error = %v", statement, err)
		}
		if len(modes) != 0 {
			t.Fatalf("ExplainOptions(%q) modes = %#v, want none", statement, modes)
		}
	}
}

func TestExplainOptionsContextCancellation(t *testing.T) {
	service := newMemoryService(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := service.ExplainOptions(ctx, "SELECT 1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("ExplainOptions() error = %v, want context.Canceled", err)
	}
}

func TestParseQueryPlanTreeAndCategories(t *testing.T) {
	columns := []string{"id", "parent", "notused", "detail"}
	rows := [][]*string{
		{stringPtr("2"), stringPtr("0"), stringPtr("0"), stringPtr("LIST SUBQUERY 1")},
		{stringPtr("4"), stringPtr("2"), stringPtr("0"), stringPtr("SEARCH orders USING INDEX idx_x (a=?)")},
		{stringPtr("5"), stringPtr("2"), stringPtr("0"), stringPtr("SCAN items")},
		{stringPtr("6"), stringPtr("0"), stringPtr("0"), stringPtr("SEARCH customers USING COVERING INDEX idx_c")},
		{stringPtr("7"), stringPtr("0"), stringPtr("0"), stringPtr("SEARCH freeform")},
		{stringPtr("8"), stringPtr("0"), stringPtr("0"), stringPtr("SCAN CONSTANT ROW")},
		{stringPtr("9"), stringPtr("0"), stringPtr("0"), stringPtr("USE TEMP B-TREE FOR ORDER BY")},
		{stringPtr("10"), stringPtr("0"), stringPtr("0"), stringPtr("USE TEMP B-TREE FOR GROUP BY")},
		{stringPtr("11"), stringPtr("0"), stringPtr("0"), stringPtr("CO-ROUTINE cte")},
		{stringPtr("12"), stringPtr("0"), stringPtr("0"), stringPtr("MATERIALIZE cte")},
		{stringPtr("13"), stringPtr("0"), stringPtr("0"), stringPtr("SCAN orders USING COVERING INDEX idx_o")},
		{stringPtr("14"), stringPtr("0"), stringPtr("0"), stringPtr("UNION ALL")},
		{stringPtr("15"), stringPtr("0"), stringPtr("0"), stringPtr("CORRELATED SCALAR SUBQUERY 1")},
		{stringPtr("16"), stringPtr("0"), stringPtr("0"), stringPtr("BLOOM FILTER")},
	}

	nodes, raw, err := parseQueryPlan(planResult(columns, rows))
	if err != nil {
		t.Fatalf("parseQueryPlan() error = %v", err)
	}
	if len(nodes) != 12 {
		t.Fatalf("root nodes = %d, want 12", len(nodes))
	}
	subquery := nodes[0]
	if subquery.NodeType != "LIST SUBQUERY 1" || subquery.Category != driver.ExplainCategoryResult || subquery.ID != "2" {
		t.Fatalf("subquery node = %#v", subquery)
	}
	if len(subquery.Children) != 2 {
		t.Fatalf("subquery children = %d, want 2", len(subquery.Children))
	}
	search := subquery.Children[0]
	if search.Category != driver.ExplainCategoryIndexScan || search.Relation != "orders" || search.Index != "idx_x" {
		t.Fatalf("search node = %#v", search)
	}
	if len(search.Details) != 1 || search.Details[0] != "SEARCH orders USING INDEX idx_x (a=?)" {
		t.Fatalf("search details = %#v", search.Details)
	}
	scan := subquery.Children[1]
	if scan.Category != driver.ExplainCategoryTableScan || scan.Relation != "items" || scan.Index != "" {
		t.Fatalf("scan node = %#v", scan)
	}

	wantRest := []struct {
		category driver.ExplainCategory
		relation string
		index    string
	}{
		{driver.ExplainCategoryIndexScan, "customers", "idx_c"},
		{driver.ExplainCategoryLookup, "freeform", ""},
		{driver.ExplainCategoryTableScan, "", ""},
		{driver.ExplainCategorySort, "", ""},
		{driver.ExplainCategoryAggregate, "", ""},
		{driver.ExplainCategoryMaterialize, "", ""},
		{driver.ExplainCategoryMaterialize, "", ""},
		{driver.ExplainCategoryTableScan, "orders", "idx_o"},
		{driver.ExplainCategoryResult, "", ""},
		{driver.ExplainCategoryResult, "", ""},
		{driver.ExplainCategoryOther, "", ""},
	}
	for index, want := range wantRest {
		node := nodes[index+1]
		if node.Category != want.category || node.Relation != want.relation || node.Index != want.index {
			t.Fatalf("node[%d] = %#v, want category=%q relation=%q index=%q", index+1, node, want.category, want.relation, want.index)
		}
	}

	wantRaw := strings.Join([]string{
		"LIST SUBQUERY 1",
		"  SEARCH orders USING INDEX idx_x (a=?)",
		"  SCAN items",
		"SEARCH customers USING COVERING INDEX idx_c",
		"SEARCH freeform",
		"SCAN CONSTANT ROW",
		"USE TEMP B-TREE FOR ORDER BY",
		"USE TEMP B-TREE FOR GROUP BY",
		"CO-ROUTINE cte",
		"MATERIALIZE cte",
		"SCAN orders USING COVERING INDEX idx_o",
		"UNION ALL",
		"CORRELATED SCALAR SUBQUERY 1",
		"BLOOM FILTER",
	}, "\n")
	if raw != wantRaw {
		t.Fatalf("raw =\n%s\nwant\n%s", raw, wantRaw)
	}
}

func TestParseQueryPlanEmpty(t *testing.T) {
	nodes, raw, err := parseQueryPlan(planResult([]string{"id", "parent", "notused", "detail"}, nil))
	if err != nil {
		t.Fatalf("parseQueryPlan() error = %v", err)
	}
	if len(nodes) != 0 || raw != "" {
		t.Fatalf("parseQueryPlan() = nodes %#v raw %q, want empty", nodes, raw)
	}
}

func TestParseBytecode(t *testing.T) {
	columns := []string{"addr", "opcode", "p1", "p2", "p3", "p4", "p5", "comment"}
	rows := [][]*string{
		{stringPtr("0"), stringPtr("Init"), stringPtr("0"), stringPtr("9"), stringPtr("0"), stringPtr("0"), stringPtr("0"), stringPtr("")},
		{stringPtr("1"), stringPtr("OpenRead"), stringPtr("0"), stringPtr("2"), stringPtr("0"), stringPtr("2"), stringPtr("0"), nil},
		{stringPtr("2"), stringPtr("SeekGE"), stringPtr("0"), stringPtr("2"), stringPtr("3"), stringPtr("1"), stringPtr("0"), stringPtr("eq")},
		{stringPtr("3"), stringPtr("SorterOpen"), stringPtr("1"), nil, stringPtr("0"), nil, nil, nil},
		{stringPtr("4"), stringPtr("AggStep"), stringPtr("0"), stringPtr("1"), stringPtr("0"), nil, nil, nil},
		{stringPtr("5"), stringPtr("ResultRow"), stringPtr("1"), stringPtr("2"), stringPtr("0"), nil, nil, nil},
		{stringPtr("6"), stringPtr("Insert"), stringPtr("0"), stringPtr("1"), stringPtr("2"), nil, nil, nil},
		{stringPtr("7"), stringPtr("Goto"), stringPtr("0"), stringPtr("1"), nil, nil, nil, nil},
	}

	nodes, raw, err := parseBytecode(planResult(columns, rows))
	if err != nil {
		t.Fatalf("parseBytecode() error = %v", err)
	}
	if len(nodes) != 1 {
		t.Fatalf("root nodes = %d, want 1", len(nodes))
	}
	root := nodes[0]
	if root.NodeType != "Bytecode program" || root.Category != driver.ExplainCategoryResult || len(root.Children) != len(rows) {
		t.Fatalf("root = %#v", root)
	}
	wantCategories := []driver.ExplainCategory{
		driver.ExplainCategoryOther,
		driver.ExplainCategoryTableScan,
		driver.ExplainCategoryIndexScan,
		driver.ExplainCategorySort,
		driver.ExplainCategoryAggregate,
		driver.ExplainCategoryResult,
		driver.ExplainCategoryModify,
		driver.ExplainCategoryOther,
	}
	for index, wantCategory := range wantCategories {
		child := root.Children[index]
		if child.ID != *rows[index][0] || child.NodeType != *rows[index][1] || child.Category != wantCategory {
			t.Fatalf("child[%d] = %#v, want id=%q opcode=%q category=%q", index, child, *rows[index][0], *rows[index][1], wantCategory)
		}
		if len(child.Details) != 1 {
			t.Fatalf("child[%d] details = %#v", index, child.Details)
		}
	}
	if got, want := root.Children[1].Details[0], "1 OpenRead 0 2 0 2 0"; got != want {
		t.Fatalf("OpenRead detail = %q, want %q", got, want)
	}
	if got, want := root.Children[2].Details[0], "2 SeekGE 0 2 3 1 0 eq"; got != want {
		t.Fatalf("SeekGE detail = %q, want %q", got, want)
	}
	if !strings.Contains(raw, "OpenRead 0 2 0 2 0") {
		t.Fatalf("raw = %q, want bytecode lines", raw)
	}
}

func TestServiceExplainIntegration(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()
	for _, statement := range []string{
		"CREATE TABLE orders (id INTEGER PRIMARY KEY, status TEXT, amount REAL)",
		"CREATE INDEX idx_orders_status ON orders(status)",
	} {
		if _, err := service.Execute(ctx, statement); err != nil {
			t.Fatalf("setup Execute(%q) error = %v", statement, err)
		}
	}

	statement := "SELECT * FROM orders WHERE status = 'paid'"
	plan, err := service.Explain(ctx, driver.ExplainRequest{Statement: statement})
	if err != nil {
		t.Fatalf("Explain() error = %v", err)
	}
	if plan.Mode != "query-plan" || plan.Statement != "EXPLAIN QUERY PLAN "+statement || plan.RawFormat != "text" {
		t.Fatalf("plan metadata = %#v", plan)
	}
	if len(plan.Nodes) == 0 {
		t.Fatalf("plan nodes = %#v, want at least one", plan.Nodes)
	}
	found := false
	var walk func([]driver.ExplainNode)
	walk = func(nodes []driver.ExplainNode) {
		for _, node := range nodes {
			if node.Relation == "orders" && node.Index == "idx_orders_status" && node.Category == driver.ExplainCategoryIndexScan {
				found = true
			}
			walk(node.Children)
		}
	}
	walk(plan.Nodes)
	if !found {
		t.Fatalf("plan nodes = %#v, want index search on orders", plan.Nodes)
	}
	if !strings.Contains(plan.Raw, "SEARCH orders USING") {
		t.Fatalf("plan raw = %q, want SEARCH orders", plan.Raw)
	}

	bytecode, err := service.Explain(ctx, driver.ExplainRequest{Statement: statement, Mode: "bytecode"})
	if err != nil {
		t.Fatalf("Explain(bytecode) error = %v", err)
	}
	if bytecode.Mode != "bytecode" || bytecode.Statement != "EXPLAIN "+statement || bytecode.RawFormat != "text" {
		t.Fatalf("bytecode metadata = %#v", bytecode)
	}
	if len(bytecode.Nodes) != 1 || bytecode.Nodes[0].NodeType != "Bytecode program" {
		t.Fatalf("bytecode nodes = %#v", bytecode.Nodes)
	}
	if len(bytecode.Nodes[0].Children) == 0 {
		t.Fatalf("bytecode children = %#v, want opcodes", bytecode.Nodes[0].Children)
	}
}

func TestServiceExplainInvalidRequests(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()
	if _, err := service.Explain(ctx, driver.ExplainRequest{Statement: "SELECT 1", Mode: "bogus"}); err == nil {
		t.Fatal("Explain() unknown mode error = nil, want error")
	}
	if _, err := service.Explain(ctx, driver.ExplainRequest{Statement: " "}); err == nil {
		t.Fatal("Explain() blank statement error = nil, want error")
	}
	if _, err := service.Explain(ctx, driver.ExplainRequest{Statement: "EXPLAIN SELECT 1"}); err == nil {
		t.Fatal("Explain() EXPLAIN statement error = nil, want error")
	}
}

func TestServiceExplainTruncatedWarning(t *testing.T) {
	service := newMemoryService(t)
	ctx := context.Background()
	if _, err := service.Execute(ctx, "CREATE TABLE t (a INTEGER, b INTEGER)"); err != nil {
		t.Fatalf("setup error = %v", err)
	}
	var builder strings.Builder
	builder.WriteString("SELECT ")
	for index := 0; index < 520; index++ {
		if index > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString("1")
	}
	statement := builder.String()
	plan, err := service.Explain(ctx, driver.ExplainRequest{Statement: statement, Mode: "bytecode"})
	if err != nil {
		t.Fatalf("Explain() error = %v", err)
	}
	if len(plan.Warnings) != 1 || plan.Warnings[0] != explainTruncatedWarning {
		t.Fatalf("warnings = %#v, want truncation warning", plan.Warnings)
	}
}

func TestSessionServiceExplainValidationErrors(t *testing.T) {
	service := newMemoryService(t)
	session := &sessionService{service: service}
	ctx := context.Background()
	if _, err := session.Explain(ctx, driver.ExplainRequest{Statement: " ", Mode: "query-plan"}); driver.Normalize(err).Kind != driver.KindValidation {
		t.Fatalf("Explain() error = %v, want validation", err)
	}
	if _, err := session.Explain(ctx, driver.ExplainRequest{Statement: "SELECT 1", Mode: "bogus"}); driver.Normalize(err).Kind != driver.KindValidation {
		t.Fatalf("Explain() unknown mode error = %v, want validation", err)
	}
}

func TestServerOpenAcceptsExplainCapability(t *testing.T) {
	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"perk/v1/initialize","params":{"protocol_version":1,"workbench_version":"test"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"perk/v1/open","params":{"target":":memory:"}}`,
	}, "\n") + "\n"
	var output bytes.Buffer
	if err := server.Run(&slowEOFReader{Reader: bytes.NewReader([]byte(requests))}, &output, Factory{}); err != nil {
		t.Fatalf("server.Run() error = %v", err)
	}
	responses := map[float64]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(output.String()), "\n") {
		if line == "" {
			continue
		}
		var response map[string]any
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("response %q is invalid JSON: %v", line, err)
		}
		if rawErr, ok := response["error"]; ok {
			t.Fatalf("response id %v error = %#v", response["id"], rawErr)
		}
		id, _ := response["id"].(float64)
		responses[id] = response
	}
	if result, ok := responses[2]["result"].(map[string]any); !ok || result["session_id"] != float64(1) {
		t.Fatalf("open response = %#v", responses[2])
	}
}

type slowEOFReader struct {
	*bytes.Reader
	delayed bool
}

func (r *slowEOFReader) Read(data []byte) (int, error) {
	n, err := r.Reader.Read(data)
	if err == io.EOF && !r.delayed {
		r.delayed = true
		time.Sleep(50 * time.Millisecond)
	}
	return n, err
}
