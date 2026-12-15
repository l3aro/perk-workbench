package ternview

import (
	"context"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/stencil-hq/tern-sdk/go/tern"
)

func TestBrowseLimitControlReloadsAndPages(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 4)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			return Snapshot{Columns: []string{"id"}, Rows: [][]string{{"1"}}}, true, nil
		},
	})
	defer v.stop()
	if !v.startBrowse(ctx) {
		t.Fatal("browse did not start")
	}
	if options := <-requests; options.Limit != browsePageSize || options.Offset != 0 {
		t.Fatalf("initial options = %#v", options)
	}
	v.finishBrowse(<-v.browseDone)
	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.browse.filter-limit", Item: "25"}); !changed {
		t.Fatal("limit select ignored")
	}
	if options := <-requests; options.Limit != 25 || options.Offset != 0 {
		t.Fatalf("limit reload options = %#v", options)
	}
	v.finishBrowse(<-v.browseDone)
	if !v.moveBrowsePage(ctx, true) {
		t.Fatal("next page ignored")
	}
	if options := <-requests; options.Limit != 25 || options.Offset != 25 {
		t.Fatalf("next page options = %#v", options)
	}
	v.finishBrowse(<-v.browseDone)
	if v.browseLimitValue() != 25 {
		t.Fatalf("limit = %d", v.browseLimitValue())
	}
}
