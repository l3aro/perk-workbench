package explain

import (
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

func TestBuildComputesCumulativeSelfCostAndHeat(t *testing.T) {
	plan := sharedsql.ExplainPlan{Nodes: []sharedsql.ExplainNode{{
		NodeType: "Nested Loop", Cost: new(float64(100)),
		Children: []sharedsql.ExplainNode{
			{NodeType: "Seq Scan", Relation: "orders", Cost: new(float64(80)), Rows: new(float64(1000)), ActualRows: new(float64(2500))},
			{NodeType: "Index Scan", Relation: "users", Index: "users_pkey", Cost: new(float64(20)), Rows: new(float64(1)), ActualRows: new(float64(1))},
		},
	}}}
	model := Build(plan)
	if !model.HasCost {
		t.Fatal("HasCost is false")
	}
	if len(model.Nodes) != 3 {
		t.Fatalf("nodes = %d", len(model.Nodes))
	}
	root := model.Nodes[0]
	if root.CostShare == nil || *root.CostShare != 0 {
		t.Fatalf("root cost share = %v, want 0", root.CostShare)
	}
	scan := model.Nodes[1]
	if scan.CostShare == nil || *scan.CostShare < 0.79 || *scan.CostShare > 0.81 {
		t.Fatalf("scan cost share = %v, want 0.8", scan.CostShare)
	}
	if scan.Heat != HeatHot {
		t.Fatalf("scan heat = %q, want hot", scan.Heat)
	}
	if scan.Category != sharedsql.ExplainCategoryTableScan || model.Nodes[2].Category != sharedsql.ExplainCategoryIndexScan {
		t.Fatalf("categories = %q, %q", scan.Category, model.Nodes[2].Category)
	}
	if scan.RowMismatch == nil || *scan.RowMismatch != 2.5 {
		t.Fatalf("row mismatch = %v, want 2.5", scan.RowMismatch)
	}
	if model.Nodes[2].RowMismatch != nil {
		t.Fatalf("matching row estimate flagged: %v", *model.Nodes[2].RowMismatch)
	}
}

func TestBuildUsesSelfCostModelAndUnknownSuppressesAttribution(t *testing.T) {
	plan := sharedsql.ExplainPlan{Nodes: []sharedsql.ExplainNode{{
		NodeType: "Query block", Cost: new(float64(999)), CostModel: sharedsql.ExplainCostUnknown,
		Children: []sharedsql.ExplainNode{
			{NodeType: "Table scan", Cost: new(float64(10)), CostModel: sharedsql.ExplainCostSelf},
			{NodeType: "Index lookup", Cost: new(float64(30)), CostModel: sharedsql.ExplainCostSelf},
		},
	}}}
	model := Build(plan)
	if model.Nodes[0].CostShare != nil {
		t.Fatalf("unknown cost attributed: %v", *model.Nodes[0].CostShare)
	}
	if got := *model.Nodes[1].CostShare; got != 0.25 {
		t.Fatalf("table share = %v, want 0.25", got)
	}
	if got := *model.Nodes[2].CostShare; got != 0.75 {
		t.Fatalf("index share = %v, want 0.75", got)
	}
}

func TestCategorizeCoversSupportedDrivers(t *testing.T) {
	tests := map[string]sharedsql.ExplainCategory{
		"Seq Scan":                          sharedsql.ExplainCategoryTableScan,
		"Index Only Scan":                   sharedsql.ExplainCategoryIndexScan,
		"Hash Join":                         sharedsql.ExplainCategoryJoin,
		"Sort":                              sharedsql.ExplainCategorySort,
		"HashAggregate":                     sharedsql.ExplainCategoryAggregate,
		"Gather":                            sharedsql.ExplainCategoryExchange,
		"COLLSCAN":                          sharedsql.ExplainCategoryTableScan,
		"IXSCAN":                            sharedsql.ExplainCategoryIndexScan,
		"SEARCH orders USING INDEX idx_id":  sharedsql.ExplainCategoryIndexScan,
		"SCAN orders":                       sharedsql.ExplainCategoryTableScan,
		"USE TEMP B-TREE FOR ORDER BY":      sharedsql.ExplainCategorySort,
		"Materialize":                       sharedsql.ExplainCategoryMaterialize,
		"Insert":                            sharedsql.ExplainCategoryModify,
		"unknown operator without keywords": sharedsql.ExplainCategoryOther,
	}
	for operator, want := range tests {
		if got := Categorize(operator); got != want {
			t.Errorf("Categorize(%q) = %q, want %q", operator, got, want)
		}
	}
}

func TestFormatNumber(t *testing.T) {
	tests := []struct {
		value float64
		want  string
	}{
		{12, "12"}, {1200, "1.2K"}, {2500000, "2.5M"}, {1000000000, "1B"},
	}
	for _, test := range tests {
		if got := FormatNumber(&test.value); got != test.want {
			t.Errorf("FormatNumber(%v) = %q, want %q", test.value, got, test.want)
		}
	}
	if got := FormatNumber(nil); got != "—" {
		t.Errorf("FormatNumber(nil) = %q", got)
	}
}
