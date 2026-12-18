package schema

import (
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

func TestFocusDiagramRelationsPreserveCompositeMultipleAndSelfKeys(t *testing.T) {
	model := New()
	snapshot := Snapshot{
		Database:      sharedsql.DatabaseInfo{Product: "PostgreSQL"},
		SelectedTable: "public.orders",
		ForeignKeysAll: map[string][]sharedsql.ForeignKeyInfo{
			"public.customers": {},
			"public.orders": {
				{ID: "orders_customer_fkey", Columns: []string{"tenant_id", "customer_id"}, ReferenceTable: "customers", ReferenceSchema: "public", ReferenceColumns: []string{"tenant_id", "id"}},
				{ID: "orders_billing_fkey", Columns: []string{"billing_customer_id"}, ReferenceTable: "public.customers", ReferenceColumns: []string{"id"}},
				{ID: "orders_parent_fkey", Columns: []string{"parent_order_id"}, ReferenceTable: "orders", ReferenceSchema: "public", ReferenceColumns: []string{"id"}},
			},
		},
		IndexesAll: map[string][]sharedsql.IndexInfo{
			"public.orders": {
				{Name: "orders_pkey", PrimaryKey: true, Columns: []string{"id"}},
				{Name: "orders_billing_uidx", Unique: true, Columns: []string{"billing_customer_id"}},
			},
		},
	}
	graph, ok := model.FocusDiagramGraph(snapshot, 1, false)
	if !ok {
		t.Fatal("focus diagram was not built")
	}
	for _, node := range graph.Nodes {
		if node.Key == "customers" || node.Key == "orders" {
			t.Fatalf("schema-qualified references produced an unqualified node %q", node.Key)
		}
	}
	if len(graph.Relations) != 3 {
		t.Fatalf("relations = %#v, want 3 per foreign key", graph.Relations)
	}
	byID := map[string]struct {
		parent, child, cardinality string
		parentCols, childCols      []string
	}{}
	for _, relation := range graph.Relations {
		columns := func(values []string) string { return strings.Join(values, ",") }
		byID[columns(relation.ChildColumns)] = struct {
			parent, child, cardinality string
			parentCols, childCols      []string
		}{relation.Parent, relation.Child, relation.Cardinality, relation.ParentColumns, relation.ChildColumns}
	}
	composite := byID["tenant_id,customer_id"]
	if composite.parent != "public.customers" || composite.child != "public.orders" || composite.cardinality != "1 : N" {
		t.Fatalf("composite relation = %#v", composite)
	}
	if strings.Join(composite.parentCols, ",") != "tenant_id,id" || strings.Join(composite.childCols, ",") != "tenant_id,customer_id" {
		t.Fatalf("composite columns = %#v -> %#v", composite.parentCols, composite.childCols)
	}
	billing := byID["billing_customer_id"]
	if billing.parent != "public.customers" || billing.cardinality != "1 : 1" || strings.Join(billing.parentCols, ",") != "id" {
		t.Fatalf("unique relation = %#v", billing)
	}
	self := byID["parent_order_id"]
	if self.parent != "public.orders" || self.child != "public.orders" || strings.Join(self.parentCols, ",") != "id" {
		t.Fatalf("self relation = %#v", self)
	}
	// Edges keep their aggregated Mermaid/terminal behavior; self references
	// stay on the node instead of drawing a self edge.
	foundPair := false
	for _, edge := range graph.Edges {
		if edge.From == "public.orders" && edge.To == "public.orders" {
			t.Fatal("self reference leaked into graph edges")
		}
		if edge.From == "public.customers" && edge.To == "public.orders" {
			foundPair = true
			if edge.Cardinality != "1 : N" {
				t.Fatalf("aggregated edge cardinality = %q, want 1 : N", edge.Cardinality)
			}
		}
	}
	if !foundPair {
		t.Fatalf("parent/child edge missing: %#v", graph.Edges)
	}
}
