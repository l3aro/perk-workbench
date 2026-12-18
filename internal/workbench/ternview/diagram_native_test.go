package ternview

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/l3aro/perk-workbench/internal/workbench/diagram"
	"github.com/stencil-hq/tern-sdk/go/tern"
)

func drainDiagramColumns(ctx context.Context, v *viewer) {
	for {
		v.syncDiagramColumns(ctx)
		if v.explorer.done == nil {
			return
		}
		result := <-v.explorer.done
		v.explorer.finishColumns(result)
	}
}

func TestNativeIndexKeepsCompositeColumnsMetadataAndZoom(t *testing.T) {
	ctx := context.Background()
	product := SchemaItem{Name: "products", Kind: "table"}
	graph := diagram.Graph{
		Direction: "LR",
		Nodes: []diagram.Node{
			{Key: "categories", Title: "categories"},
			{Key: "products", Title: "products", Hub: true},
		},
		Edges: []diagram.Edge{{From: "categories", To: "products", Cardinality: "1 : N"}},
		Relations: []diagram.Relation{{
			Parent: "categories", Child: "products", Cardinality: "1 : N",
			ParentColumns: []string{"category_id"}, ChildColumns: []string{"category_id"},
		}},
	}
	const indexName = "idx_products_category_sku_name_price_with_a_long_name"
	indexes := []SchemaIndex{{Name: indexName, Unique: true, Columns: []string{"category_id", "sku", "name", "price"}}}
	columns := []SchemaColumn{
		{Name: "category_id", Type: "INTEGER", PrimaryKey: 1},
		{Name: "sku", Type: "TEXT", PrimaryKey: 2},
		{Name: "name", Type: "TEXT"},
		{Name: "price", Type: "NUMERIC"},
		{Name: "description", Type: "TEXT"},
	}
	v := newViewer(Snapshot{
		Schema: []SchemaItem{product},
		TableDiagram: func(SchemaItem, int, bool) (diagram.Graph, bool) {
			return graph, true
		},
	})
	defer v.stop()
	v.inspect = func(_ context.Context, item SchemaItem, section SchemaSection) (SchemaInspection, error) {
		if item != product {
			return SchemaInspection{}, errors.New("unexpected table")
		}
		if section == SchemaIndexes {
			return SchemaInspection{Indexes: indexes}, nil
		}
		return SchemaInspection{Columns: columns}, nil
	}
	v.focus = 1
	if !v.startInspectItem(ctx, product, SchemaIndexes) {
		t.Fatal("inspect did not open")
	}
	v.finishInspect(<-v.inspectDone)
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "g"}); !changed || !v.indexDiagram {
		t.Fatal("g did not open the index explorer")
	}
	drainDiagramColumns(ctx, v)

	encoded := diagramJSON(t, v.structureView().Children...)
	for _, want := range []string{indexName, "category_id", "INTEGER", "sku", "name", "price", "NUMERIC", "PK", "01", "04"} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("index card missing %q: %s", want, encoded)
		}
	}
	if strings.Contains(encoded, "description") {
		t.Fatalf("unindexed column shown before expansion: %s", encoded)
	}
	pair := v.diagramPair()
	var names []string
	for _, row := range pair.Rows {
		names = append(names, row.Left.Name)
	}
	if got, want := strings.Join(names, ","), "category_id,sku,name,price"; got != want {
		t.Fatalf("composite column order = %q, want %q", got, want)
	}

	if changed, _ := v.input(ctx, nil, tern.Key{Name: "space"}); !changed || !v.explorer.expanded {
		t.Fatal("space did not expand all columns")
	}
	encoded = diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, "description") {
		t.Fatalf("unindexed description missing after expansion: %s", encoded)
	}

	if changed, _ := v.input(ctx, nil, tern.Key{Name: "right"}); !changed || v.explorer.side != 1 {
		t.Fatal("right did not select the index card")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "up"}); !changed || v.explorer.row != -1 {
		t.Fatalf("up row = %d", v.explorer.row)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "["}); !changed || v.explorer.zoom != -1 {
		t.Fatalf("zoom out = %d", v.explorer.zoom)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "]"}); !changed || v.explorer.zoom != 0 {
		t.Fatalf("zoom in = %d", v.explorer.zoom)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "]"}); !changed || v.explorer.zoom != 1 {
		t.Fatalf("second zoom in = %d", v.explorer.zoom)
	}
	encoded = diagramJSON(t, v.structureView().Children...)
	for _, want := range []string{`"data-zoom":"large"`, "erd-pan-right", `"data-narrow":"false"`} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("large card missing %q: %s", want, encoded)
		}
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-overview"}); !changed || !v.explorer.overview {
		t.Fatal("overview did not open")
	}
	encoded = diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, indexName) || strings.Contains(encoded, "categories → products") {
		t.Fatalf("index overview content wrong: %s", encoded)
	}
	if strings.Count(encoded, `"key":"erd-index-0"`) != 1 || strings.Contains(encoded, `"key":"erd-row-0"`) {
		t.Fatalf("index overview keys are not unique: %s", encoded)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-overview"}); !changed || v.explorer.overview {
		t.Fatal("overview did not close")
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-pan-right"}); !changed || v.explorer.pan != 1 {
		t.Fatalf("pan = %d", v.explorer.pan)
	}
	encoded = diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, "perk-erd-pan-1") {
		t.Fatalf("pan class missing: %s", encoded)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-zoom-out"}); !changed || v.explorer.zoom != 0 || v.explorer.pan != 0 {
		t.Fatalf("zoom out did not reset pan: zoom=%d pan=%d", v.explorer.zoom, v.explorer.pan)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-fit"}); !changed || !v.explorer.fit {
		t.Fatal("fit did not toggle")
	}
	encoded = diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, `"data-narrow":"true"`) {
		t.Fatalf("fit did not compact the cards: %s", encoded)
	}
}

func TestNativeRelationSelectionExpansionAndBack(t *testing.T) {
	ctx := context.Background()
	product := SchemaItem{Name: "products", Kind: "table"}
	category := SchemaItem{Name: "categories", Kind: "table"}
	supplier := SchemaItem{Name: "suppliers", Kind: "table"}
	graph := diagram.Graph{
		Direction: "LR",
		Nodes: []diagram.Node{
			{Key: "categories", Title: "categories"},
			{Key: "suppliers", Title: "suppliers"},
			{Key: "products", Title: "products", Hub: true},
		},
		Edges: []diagram.Edge{
			{From: "categories", To: "products", Cardinality: "1 : N"},
			{From: "suppliers", To: "products", Cardinality: "1 : 1"},
		},
		Relations: []diagram.Relation{
			{Parent: "categories", Child: "products", Cardinality: "1 : N", ParentColumns: []string{"category_id"}, ChildColumns: []string{"category_id"}},
			{Parent: "suppliers", Child: "products", Cardinality: "1 : 1", ParentColumns: []string{"id", "region"}, ChildColumns: []string{"supplier_id", "supplier_region"}},
		},
	}
	columns := map[string][]SchemaColumn{
		"categories": {{Name: "category_id", Type: "INTEGER", PrimaryKey: 1}, {Name: "name", Type: "TEXT"}},
		"suppliers":  {{Name: "id", Type: "INTEGER", PrimaryKey: 1}, {Name: "region", Type: "TEXT"}},
		"products":   {{Name: "id", Type: "INTEGER", PrimaryKey: 1}, {Name: "category_id", Type: "INTEGER"}, {Name: "supplier_id", Type: "INTEGER"}, {Name: "supplier_region", Type: "TEXT"}, {Name: "description", Type: "TEXT"}},
	}
	v := newViewer(Snapshot{
		Schema: []SchemaItem{product, category, supplier},
		TableDiagram: func(item SchemaItem, depth int, indexMode bool) (diagram.Graph, bool) {
			if item != product || indexMode {
				return diagram.Graph{}, false
			}
			return graph, true
		},
	})
	defer v.stop()
	v.inspect = func(_ context.Context, item SchemaItem, section SchemaSection) (SchemaInspection, error) {
		switch section {
		case SchemaColumns:
			return SchemaInspection{Columns: columns[item.Name]}, nil
		case SchemaForeignKeys:
			return SchemaInspection{ForeignKeys: []SchemaForeignKey{{ReferenceTable: "categories", Columns: []string{"category_id"}, ReferenceColumns: []string{"category_id"}}}}, nil
		}
		return SchemaInspection{}, nil
	}
	v.focus = 1
	if !v.startInspectItem(ctx, product, SchemaForeignKeys) {
		t.Fatal("foreign-key inspect did not open")
	}
	v.finishInspect(<-v.inspectDone)
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "g"}); !changed || !v.relationshipDiagram {
		t.Fatal("g did not open the relationship explorer")
	}
	drainDiagramColumns(ctx, v)
	encoded := diagramJSON(t, v.structureView().Children...)
	for _, want := range []string{"categories", "products", "category_id", "1 : N", "INTEGER"} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("relationship card missing %q: %s", want, encoded)
		}
	}

	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-page-next"}); !changed || v.explorer.page != 1 {
		t.Fatalf("page after next = %d", v.explorer.page)
	}
	drainDiagramColumns(ctx, v)
	encoded = diagramJSON(t, v.structureView().Children...)
	for _, want := range []string{"suppliers", "id", "region", "supplier_id", "supplier_region", "1 : 1"} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("composite relationship missing %q: %s", want, encoded)
		}
	}

	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-pick-0-1"}); !changed || v.explorer.side != 0 || v.explorer.row != 1 {
		t.Fatalf("pick selected side=%d row=%d", v.explorer.side, v.explorer.row)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "space"}); !changed || !v.explorer.expanded {
		t.Fatal("space did not expand")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "down"}); !changed || v.explorer.row != 2 {
		t.Fatalf("down row = %d", v.explorer.row)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || v.scopeOpen || !v.inspectOpen || v.snapshot.Schema[v.inspectItem] != supplier {
		t.Fatalf("enter did not open supplier: open=%t inspect=%t item=%v", v.scopeOpen, v.inspectOpen, v.snapshot.Schema[v.inspectItem])
	}
	if v.explorer.back == nil {
		t.Fatal("back state missing")
	}
	v.finishInspect(<-v.inspectDone)
	encoded = diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, "Back to diagram") {
		t.Fatalf("open card has no back button: %s", encoded)
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed {
		t.Fatal("escape did not return to diagram")
	}
	if !v.inspectOpen || v.snapshot.Schema[v.inspectItem] != product || !v.relationshipDiagram {
		t.Fatalf("restore mismatch: inspect=%t item=%v rel=%t", v.inspectOpen, v.snapshot.Schema[v.inspectItem], v.relationshipDiagram)
	}
	if v.explorer.page != 1 || v.explorer.side != 0 || v.explorer.row != 2 || !v.explorer.expanded {
		t.Fatalf("position not restored: %#v", v.explorer.diagramPosition)
	}
	v.finishInspect(<-v.inspectDone)

	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-open-0-1"}); !changed || v.explorer.back == nil {
		t.Fatal("double-click action did not open the card")
	}
	v.finishInspect(<-v.inspectDone)
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-back"}); !changed || !v.relationshipDiagram {
		t.Fatal("back action did not restore the diagram")
	}
	v.finishInspect(<-v.inspectDone)

	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-table"}); !changed || v.relationshipDiagram {
		t.Fatal("table switch did not leave the diagram")
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-diagram"}); !changed || !v.relationshipDiagram {
		t.Fatal("diagram switch did not reopen the diagram")
	}
}

func TestNativeDiagramIgnoresSupersededColumns(t *testing.T) {
	ctx := context.Background()
	hub := SchemaItem{Name: "hub", Kind: "table"}
	first := SchemaItem{Name: "first", Kind: "table"}
	second := SchemaItem{Name: "second", Kind: "table"}
	graph := diagram.Graph{
		Nodes: []diagram.Node{{Key: "first", Title: "first"}, {Key: "second", Title: "second"}, {Key: "hub", Title: "hub", Hub: true}},
		Relations: []diagram.Relation{
			{Parent: "first", Child: "hub", Cardinality: "1 : N", ParentColumns: []string{"id"}, ChildColumns: []string{"first_id"}},
			{Parent: "second", Child: "hub", Cardinality: "1 : N", ParentColumns: []string{"id"}, ChildColumns: []string{"second_id"}},
		},
	}
	type request struct {
		item    SchemaItem
		ctx     context.Context
		release chan struct{}
	}
	requests := make(chan request, 8)
	v := newViewer(Snapshot{
		Schema:       []SchemaItem{hub, first, second},
		TableDiagram: func(SchemaItem, int, bool) (diagram.Graph, bool) { return graph, true },
	})
	defer v.stop()
	v.inspect = func(ctx context.Context, item SchemaItem, section SchemaSection) (SchemaInspection, error) {
		if section == SchemaForeignKeys {
			return SchemaInspection{}, nil
		}
		release := make(chan struct{})
		requests <- request{item, ctx, release}
		select {
		case <-release:
			if item == first {
				return SchemaInspection{Columns: []SchemaColumn{{Name: "stale_column"}}}, nil
			}
			return SchemaInspection{Columns: []SchemaColumn{{Name: item.Name + "_id"}}}, nil
		case <-ctx.Done():
			return SchemaInspection{}, ctx.Err()
		}
	}
	v.focus = 1
	v.startInspectItem(ctx, hub, SchemaForeignKeys)
	v.finishInspect(<-v.inspectDone)
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "g"}); !changed || !v.relationshipDiagram {
		t.Fatal("diagram did not open")
	}
	oldDone := make(chan diagramColumns, 1)
	v.syncDiagramColumns(ctx)
	firstRequest := <-requests
	oldDone = v.explorer.done
	if firstRequest.item != first {
		t.Fatalf("first request = %v, want first", firstRequest.item)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-page-next"}); !changed {
		t.Fatal("page change failed")
	}
	v.syncDiagramColumns(ctx)
	secondRequest := <-requests
	if secondRequest.item != second {
		t.Fatalf("second request = %v, want second", secondRequest.item)
	}
	select {
	case <-firstRequest.ctx.Done():
	default:
		t.Fatal("stale column request was not canceled")
	}
	close(firstRequest.release)
	stale := <-oldDone
	if stale.err == nil || len(stale.columns) != 0 {
		t.Fatalf("canceled request returned data: %#v", stale)
	}
	if _, present := v.explorer.columns[first]; present {
		t.Fatal("detached response entered the column cache")
	}
	if v.explorer.done == nil {
		t.Fatal("active request was replaced by the stale channel")
	}
	close(secondRequest.release)
	active := <-v.explorer.done
	v.explorer.finishColumns(active)
	if got := v.explorer.columns[second].columns; len(got) != 1 || got[0].Name != "second_id" {
		t.Fatalf("current response = %#v", got)
	}
}

func TestNativeDiagramLoadingAndEmptyStates(t *testing.T) {
	ctx := context.Background()
	product := SchemaItem{Name: "products", Kind: "table"}
	v := newViewer(Snapshot{
		Schema: []SchemaItem{product},
		TableDiagram: func(SchemaItem, int, bool) (diagram.Graph, bool) {
			return diagram.Graph{Nodes: []diagram.Node{{Key: "products", Title: "products", Hub: true}}}, true
		},
	})
	defer v.stop()
	v.focus, v.inspectOpen, v.inspectItem, v.inspectSection, v.indexDiagram = 1, true, 0, SchemaIndexes, true
	v.inspectDone = make(chan inspectResult, 1)
	encoded := diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, "Loading indexes") {
		t.Fatalf("loading state missing: %s", encoded)
	}
	v.inspectDone = nil
	encoded = diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, "No indexes on this table.") {
		t.Fatalf("empty index state missing: %s", encoded)
	}
	v.indexDiagram = false
	v.relationshipDiagram = true
	v.inspectSection = SchemaForeignKeys
	encoded = diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, "No relationships to show.") {
		t.Fatalf("empty relationship state missing: %s", encoded)
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-table"}); !changed || v.relationshipDiagram {
		t.Fatal("empty state did not return to the table list")
	}
}

func TestNativeDiagramUsesLoadedForeignKeysWithoutSchemaCache(t *testing.T) {
	ctx := context.Background()
	product := SchemaItem{Name: "products", Kind: "table"}
	v := newViewer(Snapshot{
		Schema: []SchemaItem{product},
		TableDiagram: func(SchemaItem, int, bool) (diagram.Graph, bool) {
			return diagram.Graph{Nodes: []diagram.Node{{Key: "products", Title: "products", Hub: true}}}, true
		},
	})
	defer v.stop()
	v.inspect = func(_ context.Context, _ SchemaItem, section SchemaSection) (SchemaInspection, error) {
		if section != SchemaForeignKeys {
			return SchemaInspection{}, nil
		}
		return SchemaInspection{ForeignKeys: []SchemaForeignKey{
			{ReferenceTable: "categories", Columns: []string{"category_id"}, ReferenceColumns: []string{"id"}},
			{ReferenceTable: "products", Columns: []string{"parent_id"}, ReferenceColumns: []string{"id"}},
		}}, nil
	}
	v.focus = 1
	if !v.startInspectItem(ctx, product, SchemaForeignKeys) {
		t.Fatal("inspect did not open")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "g"}); !changed || !v.relationshipDiagram {
		t.Fatal("diagram did not open before inspection completed")
	}
	if v.diagramCount() != 0 {
		t.Fatalf("relations before inspection = %d", v.diagramCount())
	}
	v.finishInspect(<-v.inspectDone)
	encoded := diagramJSON(t, v.structureView().Children...)
	for _, want := range []string{"2 relationships", "categories", "products", "category_id"} {
		if !strings.Contains(encoded, want) {
			t.Fatalf("fallback relations missing %q: %s", want, encoded)
		}
	}
	if changed, _ := v.input(ctx, nil, &tern.Action{Act: "erd-page-next"}); !changed || v.explorer.page != 1 {
		t.Fatal("fallback second relation is unreachable")
	}
	encoded = diagramJSON(t, v.structureView().Children...)
	if !strings.Contains(encoded, "Self reference") || !strings.Contains(encoded, "parent_id") {
		t.Fatalf("self relation not rendered: %s", encoded)
	}
}
