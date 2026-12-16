package ternview

import (
	"context"
	"strings"
	"testing"
	"time"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/stencil-hq/tern-sdk/go/tern"
)

func renderedButtonID(t *testing.T, view tern.View, suffix string) string {
	t.Helper()
	ops, err := tern.NewReconciler("perk-test").Diff(view)
	if err != nil {
		t.Fatal(err)
	}
	var walk func(nodes []tern.WireNode) string
	walk = func(nodes []tern.WireNode) string {
		for _, node := range nodes {
			if node.K == "button" && strings.HasSuffix(node.ID, suffix) {
				return node.ID
			}
			if id := walk(node.C); id != "" {
				return id
			}
		}
		return ""
	}
	for _, op := range ops {
		if len(op) < 5 || op[0] != "add" {
			continue
		}
		if node, ok := op[4].(tern.WireNode); ok {
			if id := walk([]tern.WireNode{node}); id != "" {
				return id
			}
		}
	}
	t.Fatalf("rendered view has no button ending in %q", suffix)
	return ""
}

func waitBrowseOptions(t *testing.T, requests <-chan sharedsql.BrowseOptions, wantOffset int) {
	t.Helper()
	select {
	case options := <-requests:
		if options.Offset != wantOffset {
			t.Fatalf("requested offset = %d, want %d", options.Offset, wantOffset)
		}
	case <-time.After(time.Second):
		t.Fatalf("no browse request with offset %d", wantOffset)
	}
}

func TestBrowsePagerClicksFromRenderedIDs(t *testing.T) {
	ctx := context.Background()
	requests := make(chan sharedsql.BrowseOptions, 4)
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Kind: "table"}},
		Browse: func(_ context.Context, _ SchemaItem, options sharedsql.BrowseOptions) (Snapshot, bool, error) {
			requests <- options
			return Snapshot{
				Columns: []string{"id", "name"},
				Rows:    [][]string{{"1", "one"}, {"2", "two"}},
			}, options.Offset == 0, nil
		},
	})
	defer v.stop()
	v.setViewport(60)
	if !v.startBrowse(ctx) {
		t.Fatal("browse did not start")
	}
	waitBrowseOptions(t, requests, 0)
	v.finishBrowse(<-v.browseDone)

	nextID := renderedButtonID(t, v.view(), ".nextpage")
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: nextID, Act: "click"}); !changed {
		t.Fatalf("clicking rendered next button %q did nothing", nextID)
	}
	waitBrowseOptions(t, requests, browsePageSize)
	v.finishBrowse(<-v.browseDone)

	prevID := renderedButtonID(t, v.view(), ".prevpage")
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: prevID, Act: "click"}); !changed {
		t.Fatalf("clicking rendered prev button %q did nothing", prevID)
	}
	waitBrowseOptions(t, requests, 0)
	v.finishBrowse(<-v.browseDone)
}

func TestQueryLogPagerAndDetailClicksFromRenderedIDs(t *testing.T) {
	ctx := context.Background()
	entries := make([]QueryLogEntry, 40)
	for i := range entries {
		entries[i] = QueryLogEntry{
			Statement:    "select 1",
			Status:       "success",
			Message:      "one row",
			Duration:     "1ms",
			Time:         "10:00",
			Replayable:   true,
			DirectReplay: true,
		}
	}
	v := newViewer(Snapshot{QueryLog: entries})
	v.setViewport(120)

	detailID := renderedButtonID(t, v.view(), ".detail-0-0")
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: detailID, Act: "click"}); !changed {
		t.Fatalf("clicking rendered query log detail button %q did nothing", detailID)
	}
	if v.logDetail == nil || v.focus != 12 {
		t.Fatalf("query log detail not opened: detail=%v focus=%d", v.logDetail, v.focus)
	}
	v.closeDetails()

	nextID := renderedButtonID(t, v.view(), ".nextpage")
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: nextID, Act: "click"}); !changed {
		t.Fatalf("clicking rendered query log next button %q did nothing", nextID)
	}
	if v.logRow == 0 {
		t.Fatalf("clicking rendered query log next button %q did not advance the page", nextID)
	}

	prevID := renderedButtonID(t, v.view(), ".prevpage")
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: prevID, Act: "click"}); !changed {
		t.Fatalf("clicking rendered query log prev button %q did nothing", prevID)
	}
	if v.logRow != 0 {
		t.Fatalf("clicking rendered query log prev button %q left row %d", prevID, v.logRow)
	}
}
