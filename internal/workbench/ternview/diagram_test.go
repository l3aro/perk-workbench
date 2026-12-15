package ternview

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func TestScopeDiagramDuplicateNamesAndNavigation(t *testing.T) {
	ctx := context.Background()
	scope := SchemaItem{Name: "db", Kind: "database"}
	first := SchemaItem{Name: "one.users", Database: "db", Kind: "table"}
	second := SchemaItem{Name: "two.users", Database: "db", Kind: "table"}
	v := newViewer(Snapshot{Schema: []SchemaItem{scope, first, second}, ScopeDiagram: func(_ context.Context, got SchemaItem) (ScopeDiagramData, error) {
		if got != scope {
			return ScopeDiagramData{}, errors.New("wrong scope")
		}
		return ScopeDiagramData{Items: []SchemaItem{first, second}, Relationships: []ScopeRelationship{{Child: second, Key: SchemaForeignKey{ID: "fk", ReferenceTable: "one.users", Columns: []string{"owner"}, ReferenceColumns: []string{"id"}}, Cardinality: "1 : N"}}}, nil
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
			if !strings.Contains(text.Text, "1 : N") {
				t.Fatalf("relationship cardinality missing: %q", text.Text)
			}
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
		{tern.Key{Name: "tab"}, 1},
		{tern.Key{Name: "tab"}, 9},
		{tern.Key{Name: "tab", Shift: true}, 1},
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
