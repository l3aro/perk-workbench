package ternview

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestSchemaRelationshipDiagramOutgoingKeys(t *testing.T) {
	view := schemaRelationshipDiagram(SchemaItem{Name: "orders", Database: "shop"}, []SchemaForeignKey{
		{ID: "customer_fk", Columns: []string{"tenant_id", "customer_id"}, ReferenceTable: "customers", ReferenceSchema: "archive", ReferenceColumns: []string{"tenant_id", "id"}},
		{ID: "parent_fk", Columns: []string{"parent_id"}, ReferenceTable: "orders", ReferenceColumns: []string{"id"}},
	})
	if len(view.Children) != 4 {
		t.Fatalf("expected heading, limitation and two relationships, got %#v", view.Children)
	}
	limitation := view.Children[1].(ui.Text).Text
	if !strings.Contains(limitation, "Outgoing foreign keys only") || !strings.Contains(limitation, "cardinality") {
		t.Fatalf("missing scope limitation: %q", limitation)
	}
	first := view.Children[2].(ui.Text).Text
	for _, text := range []string{"customer_fk", "[archive / customers]", "Columns: tenant_id, id", "▼", "[shop / orders]", "Columns: tenant_id, customer_id"} {
		if !strings.Contains(first, text) {
			t.Errorf("relationship missing %q: %q", text, first)
		}
	}
	if strings.Index(first, "[archive / customers]") > strings.Index(first, "[shop / orders]") {
		t.Errorf("referenced parent must precede child: %q", first)
	}
	second := view.Children[3].(ui.Text).Text
	if !strings.Contains(second, "[orders]") || !strings.Contains(second, "[shop / orders]") || !strings.Contains(second, "parent_id") {
		t.Errorf("self-reference missing: %q", second)
	}
}

func TestScopeDiagramDuplicateNamesAndNavigation(t *testing.T) {
	ctx := context.Background()
	scope := SchemaItem{Name: "db", Kind: "database"}
	first := SchemaItem{Name: "one.users", Database: "db", Kind: "table"}
	second := SchemaItem{Name: "two.users", Database: "db", Kind: "table"}
	v := newViewer(Snapshot{Schema: []SchemaItem{scope, first, second}, ScopeDiagram: func(_ context.Context, got SchemaItem) (ScopeDiagramData, error) {
		if got != scope {
			return ScopeDiagramData{}, errors.New("wrong scope")
		}
		return ScopeDiagramData{Items: []SchemaItem{first, second}, Relationships: []ScopeRelationship{{Child: second, Key: SchemaForeignKey{ID: "fk", ReferenceTable: "one.users", Columns: []string{"owner"}, ReferenceColumns: []string{"id"}}}}}, nil
	}})
	defer v.stop()
	v.focus = 1
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "d"}); !changed {
		t.Fatal("diagram did not open")
	}
	v.finishScopeDiagram(<-v.scopeDone)
	view := v.scopeDiagramView()
	found := false
	for _, child := range view.Children {
		if text, ok := child.(ui.Text); ok && strings.Contains(text.Text, "[one.users]") && strings.Contains(text.Text, "[db / two.users]") {
			found = true
		}
	}
	if !found {
		t.Fatal("qualified relationship missing")
	}
	for _, step := range []struct {
		key   tern.Key
		focus int
	}{
		{tern.Key{Name: "tab"}, 2},
		{tern.Key{Name: "tab"}, 3},
		{tern.Key{Name: "tab"}, 0},
		{tern.Key{Name: "tab"}, 1},
		{tern.Key{Name: "tab"}, 9},
		{tern.Key{Name: "tab", Shift: true}, 1},
		{tern.Key{Name: "tab", Shift: true}, 0},
		{tern.Key{Name: "tab", Shift: true}, 3},
		{tern.Key{Name: "tab", Shift: true}, 2},
		{tern.Key{Name: "tab", Shift: true}, 9},
	} {
		if changed, _ := v.input(ctx, nil, step.key); !changed || v.focus != step.focus {
			t.Fatalf("tab navigation: got focus %d, want %d", v.focus, step.focus)
		}
	}
	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.scope-diagram.objects", Item: "main.scope-diagram.objects.item-1-1"}); !changed || v.scopeRow != 1 || v.focus != 9 {
		t.Fatal("mouse selection failed")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "enter"}); !changed || v.scopeOpen || v.selectedSchema() != 2 || v.focus != 1 {
		t.Fatal("selected the wrong duplicate object")
	}
}

func TestScopeDiagramStaleResponseAndRetry(t *testing.T) {
	ctx := context.Background()
	scope := SchemaItem{Name: "db", Kind: "database"}
	started, release := make(chan struct{}), make(chan struct{})
	calls := 0
	v := newViewer(Snapshot{Schema: []SchemaItem{scope}, ScopeDiagram: func(_ context.Context, _ SchemaItem) (ScopeDiagramData, error) {
		calls++
		if calls == 1 {
			close(started)
			<-release
			return ScopeDiagramData{Items: []SchemaItem{{Name: "stale"}}}, nil
		}
		return ScopeDiagramData{}, errors.New("unavailable")
	}})
	defer v.stop()
	v.startScopeDiagram(ctx)
	<-started
	old := v.scopeDone
	v.loadScopeDiagram(ctx)
	v.finishScopeDiagram(<-v.scopeDone)
	if v.scopeErr == nil || !strings.Contains(v.scopeDiagramView().Children[1].(ui.Text).Text, "unavailable") {
		t.Fatal("error state missing")
	}
	close(release)
	<-old
	if len(v.scopeData.Items) != 0 || v.scopeErr == nil {
		t.Fatal("superseded response replaced current state")
	}
	v.snapshot.ScopeDiagram = func(context.Context, SchemaItem) (ScopeDiagramData, error) { return ScopeDiagramData{}, nil }
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "r"}); !changed {
		t.Fatal("retry failed")
	}
	v.finishScopeDiagram(<-v.scopeDone)
	if text := v.scopeDiagramView().Children[1].(ui.Text).Text; text != "No objects in this scope" {
		t.Fatalf("empty state: %q", text)
	}
	snapshot := v.snapshot
	snapshot.Revision++
	v.updateSnapshot(snapshot)
	if !v.scopeOpen {
		t.Fatal("unrelated snapshot update closed diagram")
	}
	snapshot.ScopeDiagramRevision++
	v.updateSnapshot(snapshot)
	if v.scopeOpen || v.focus != 1 {
		t.Fatal("scope change did not invalidate diagram")
	}
}

func TestScopeDiagramGlobalQueryShortcuts(t *testing.T) {
	ctx := context.Background()
	scope := SchemaItem{Name: "main", Database: "main", Kind: "database"}
	v := newViewer(Snapshot{Schema: []SchemaItem{scope}, Statement: "select 1", ScopeDiagram: func(context.Context, SchemaItem) (ScopeDiagramData, error) {
		return ScopeDiagramData{}, nil
	}})
	defer v.stop()
	v.startScopeDiagram(ctx)
	v.finishScopeDiagram(<-v.scopeDone)
	if title := v.scopeDiagramView().Children[0].(ui.Text).Text; title != "Relationship diagram: main · read-only" {
		t.Fatalf("diagram title: %q", title)
	}
	started := make(chan struct{})
	query := func(ctx context.Context, _ string, _ bool) (Snapshot, error) {
		close(started)
		<-ctx.Done()
		return Snapshot{}, ctx.Err()
	}
	if changed, _ := v.input(ctx, query, tern.Key{Name: "enter", Ctrl: true}); !changed || v.cancel == nil {
		t.Fatal("run shortcut was swallowed")
	}
	<-started
	if changed, _ := v.input(ctx, query, tern.Key{Name: "c", Ctrl: true}); !changed || !v.cancelling {
		t.Fatal("cancel shortcut was swallowed")
	}
	v.finish(<-v.done)
}

func TestScopeDiagramRevisionCancelsLoading(t *testing.T) {
	scope := SchemaItem{Name: "db", Kind: "database"}
	started, canceled := make(chan struct{}), make(chan struct{})
	v := newViewer(Snapshot{Revision: 1, Schema: []SchemaItem{scope}, ScopeDiagram: func(ctx context.Context, _ SchemaItem) (ScopeDiagramData, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return ScopeDiagramData{}, ctx.Err()
	}})
	defer v.stop()
	if !v.startScopeDiagram(context.Background()) {
		t.Fatal("diagram did not open")
	}
	<-started
	old := v.scopeDone
	snapshot := v.snapshot
	snapshot.ScopeDiagramRevision++
	v.updateSnapshot(snapshot)
	<-canceled
	<-old
	if v.scopeOpen || v.scopeDone != nil || v.focus != 1 {
		t.Fatal("revision did not cancel and discard pending load")
	}
}

func TestSchemaRelationshipDiagramEmptyAndIncomplete(t *testing.T) {
	empty := schemaRelationshipDiagram(SchemaItem{Name: "items"}, nil)
	if text := empty.Children[2].(ui.Text).Text; text != "No outgoing foreign keys" {
		t.Fatalf("empty diagram: %q", text)
	}
	view := schemaRelationshipDiagram(SchemaItem{Name: "items\nforged"}, []SchemaForeignKey{{ID: "fk\x1b[31m", Columns: []string{"child\ncolumn"}}})
	text := view.Children[2].(ui.Text).Text
	for _, want := range []string{"(unknown referenced table)", "Reference namespace not supplied separately", "Columns: unspecified", "[items forged]", "Columns: child column"} {
		if !strings.Contains(text, want) {
			t.Errorf("diagram missing %q: %q", want, text)
		}
	}
	if strings.ContainsRune(text, '\x1b') {
		t.Errorf("diagram contains terminal escape: %q", text)
	}
}
