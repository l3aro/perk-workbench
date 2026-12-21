package ternview

import (
	"context"
	"errors"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/stencil-hq/tern-sdk/go/tern"
)

func writePage() Snapshot {
	id, name := "1", "one"
	return Snapshot{
		Columns:         []string{"id", "name"},
		RawRows:         [][]*string{{&id, &name}},
		Rows:            [][]string{{id, name}},
		BrowseWriteInfo: &BrowseWriteInfo{Enabled: true, Columns: []BrowseColumn{{Name: "id", Type: "INTEGER", PrimaryKey: 1}, {Name: "name", Type: "TEXT", Nullable: true}}},
		BrowseKeys: []BrowseRowKey{{
			{Name: "id", Value: sharedsql.Value{Kind: sharedsql.ValueIntegerText, String: "1"}},
		}},
	}
}

func newWriteViewer(t *testing.T, page Snapshot, execute BrowseWriteFunc) *viewer {
	t.Helper()
	v := newViewer(Snapshot{
		Schema: []SchemaItem{{Name: "items", Database: "main", Kind: "table"}},
		Browse: func(context.Context, SchemaItem, sharedsql.BrowseOptions) (Snapshot, bool, error) {
			return page, false, nil
		},
		BrowseWrite: execute,
	})
	ctx := context.Background()
	if !v.startBrowse(ctx) {
		t.Fatal("browse did not start")
	}
	v.finishBrowse(<-v.browseDone)
	return v
}

func TestBrowseWriteInsertUsesDefaultsAndTypedValues(t *testing.T) {
	var got BrowseWriteRequest
	v := newWriteViewer(t, writePage(), func(_ context.Context, request BrowseWriteRequest) BrowseWriteResult {
		got = request
		return BrowseWriteResult{Status: "ok", Changed: 1}
	})
	ctx := context.Background()
	v.browseRow, v.browseCol = 0, 1
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.write-insert"}); !changed || v.browseWrite == nil {
		t.Fatal("insert did not open")
	}
	// The id field stays on DEFAULT; only the name column gets a value.
	// Tern delivers typing in a native field as keys, not edits.
	v.input(ctx, nil, &tern.Focus{ID: "main.browse.write-field-1"})
	for _, r := range "widget" {
		v.input(ctx, nil, tern.Key{Name: string(r), Text: string(r)})
	}
	v.input(ctx, nil, &tern.Action{ID: "main.browse.write-review"})
	if !v.browseWrite.Confirming {
		t.Fatalf("write did not reach confirmation: %#v", v.browseWrite)
	}
	v.input(ctx, nil, &tern.Action{ID: "layer.browse-confirm.foot.accept"})
	result := <-v.browseWriteDone
	if result.result.Err != nil {
		t.Fatalf("write failed: %v", result.result.Err)
	}
	v.finishBrowseWrite(ctx, result)
	<-v.browseDone
	if len(got.Key) != 0 || got.Action != "insert" {
		t.Fatalf("request = %#v, want insert without a key", got)
	}
	if len(got.Values) != 1 || got.Values[0].Name != "name" || got.Values[0].Value.Kind != sharedsql.ValueString || got.Values[0].Value.String != "widget" {
		t.Fatalf("values = %#v", got.Values)
	}
	if v.browseWrite != nil {
		t.Fatal("write form stayed open after success")
	}
}

func TestBrowseWriteEditCellCarriesTypedKeyAndNull(t *testing.T) {
	var got BrowseWriteRequest
	v := newWriteViewer(t, writePage(), func(_ context.Context, request BrowseWriteRequest) BrowseWriteResult {
		got = request
		return BrowseWriteResult{Changed: 1}
	})
	ctx := context.Background()
	v.browseRow, v.browseCol = 0, 1
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.write-edit"}); !changed || v.browseWrite == nil {
		t.Fatal("edit did not open")
	}
	if v.browseWrite.Values[0] != "one" {
		t.Fatalf("edit value = %q", v.browseWrite.Values[0])
	}
	if text := tern.Plain(v.view(), 100); !strings.Contains(text, "Edit name") || !strings.Contains(text, "Save") || !strings.Contains(text, "Cancel") || !strings.Contains(text, "Null") || !strings.Contains(text, "Value") {
		t.Fatalf("cell editor modal not rendered:\n%s", text)
	}
	v.input(ctx, nil, &tern.Select{ID: "layer.cell-edit.mode", Item: "null"})
	v.input(ctx, nil, &tern.Action{ID: "layer.cell-edit.foot.save"})
	if !v.browseWrite.Confirming {
		t.Fatalf("save did not ask for confirmation: %#v", v.browseWrite)
	}
	v.input(ctx, nil, &tern.Action{ID: "layer.browse-confirm.foot.accept"})
	result := <-v.browseWriteDone
	if result.result.Err != nil {
		t.Fatalf("write failed: %v", result.result.Err)
	}
	v.finishBrowseWrite(ctx, result)
	<-v.browseDone
	if got.Action != "update" || len(got.Key) != 1 || got.Key[0].Name != "id" || got.Key[0].Value.Kind != sharedsql.ValueIntegerText || got.Key[0].Value.String != "1" {
		t.Fatalf("key = %#v", got.Key)
	}
	if len(got.Values) != 1 || got.Values[0].Name != "name" || got.Values[0].Value.Kind != sharedsql.ValueNull {
		t.Fatalf("values = %#v", got.Values)
	}
}

func TestBrowseGridDoubleClickOpensCellEditorModal(t *testing.T) {
	v := newWriteViewer(t, writePage(), func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		return BrowseWriteResult{}
	})
	ctx := context.Background()
	v.browseRow, v.browseCol = 0, 0
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.results.cell-0-1", Act: "open-detail"}); !changed {
		t.Fatal("double-click was not handled")
	}
	if v.browseWrite == nil || v.browseWrite.Mode != "edit" || v.browseWrite.Column != 1 {
		t.Fatalf("double-click did not open the cell editor: %#v", v.browseWrite)
	}
	if v.cellDetail != nil {
		t.Fatal("double-click fell back to the read-only detail")
	}
	if v.browseCol != 1 {
		t.Fatalf("double-click selected column %d, want 1", v.browseCol)
	}
	if got := v.focusTarget(); got != "layer.cell-edit.value" {
		t.Fatalf("focus target = %q, want the modal field", got)
	}
}

func TestBrowseCellEditorModalOwnsKeysAndSave(t *testing.T) {
	v := newWriteViewer(t, writePage(), func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		return BrowseWriteResult{}
	})
	ctx := context.Background()
	v.browseRow, v.browseCol = 0, 1
	if !v.openBrowseEdit() {
		t.Fatal("edit did not open")
	}
	// Typing reaches the modal value, not the grid behind it.
	v.input(ctx, nil, tern.Key{Name: "x", Text: "x"})
	if v.browseWrite.Values[0] != "onex" {
		t.Fatalf("typed value = %q, want onex", v.browseWrite.Values[0])
	}
	// Tab stays inside the modal and moves focus to Save.
	focus := v.focus
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "tab"}); !changed || v.browseWrite == nil || v.focus != focus {
		t.Fatalf("tab escaped the modal: changed=%v state=%#v focus=%d", changed, v.browseWrite, v.focus)
	}
	if v.focusRequest == nil || *v.focusRequest != "layer.cell-edit.foot.save" {
		t.Fatalf("tab focus request = %v", v.focusRequest)
	}
	if !v.cellEditSaveFocus {
		t.Fatal("tab did not focus Save")
	}
	// Enter on Save asks for confirmation, like the button.
	v.input(ctx, nil, tern.Key{Name: "enter"})
	if !v.browseWrite.Confirming {
		t.Fatalf("save Enter did not reach the confirmation: %#v", v.browseWrite)
	}
	// Escape from the confirmation returns to the editor, then the Save
	// chord and the value-focus Escape both work.
	v.input(ctx, nil, tern.Key{Name: "escape"})
	if v.browseWrite == nil || v.browseWrite.Confirming || v.cellEditSaveFocus {
		t.Fatalf("confirmation escape did not return to the editor: %#v", v.browseWrite)
	}
	v.input(ctx, nil, tern.Key{Name: "enter", Ctrl: true})
	if !v.browseWrite.Confirming {
		t.Fatalf("ctrl+enter did not reach the confirmation: %#v", v.browseWrite)
	}
	v.input(ctx, nil, tern.Key{Name: "escape"})
	v.input(ctx, nil, tern.Key{Name: "escape"})
	if v.browseWrite != nil {
		t.Fatalf("escape did not close the editor: %#v", v.browseWrite)
	}
}

func TestBrowseGridDoubleClickReadOnlyShowsDetail(t *testing.T) {
	page := writePage()
	page.BrowseWriteInfo = &BrowseWriteInfo{ReadOnly: true, Reason: "connection is read-only"}
	v := newWriteViewer(t, page, func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		t.Fatal("read-only view executed a write")
		return BrowseWriteResult{}
	})
	ctx := context.Background()
	v.browseRow, v.browseCol = 0, 0
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.results.cell-0-1", Act: "open-detail"}); !changed {
		t.Fatal("double-click was not handled")
	}
	if v.browseWrite != nil {
		t.Fatalf("read-only double-click opened a write: %#v", v.browseWrite)
	}
	if v.cellDetail == nil || !strings.Contains(v.cellDetail.value, "one") {
		t.Fatalf("read-only double-click detail = %#v", v.cellDetail)
	}
}

func TestBrowseWriteDeleteKeepsFormOnFailure(t *testing.T) {
	v := newWriteViewer(t, writePage(), func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		return BrowseWriteResult{Err: errors.New("constraint failed")}
	})
	ctx := context.Background()
	v.browseRow = 0
	if changed, _ := v.input(ctx, nil, &tern.Action{ID: "main.browse.write-delete"}); !changed || v.browseWrite == nil || !v.browseWrite.Confirming {
		t.Fatal("delete did not ask for confirmation")
	}
	v.input(ctx, nil, &tern.Action{ID: "layer.browse-confirm.foot.accept"})
	result := <-v.browseWriteDone
	v.finishBrowseWrite(ctx, result)
	if v.browseWrite == nil || v.browseWrite.Err != "constraint failed" {
		t.Fatalf("failure did not keep the form: %#v", v.browseWrite)
	}
	if v.browseWrite.Saving {
		t.Fatal("form stayed in the saving state after a failure")
	}
}

func TestBrowseWriteHotkeysOpenForms(t *testing.T) {
	v := newWriteViewer(t, writePage(), func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		return BrowseWriteResult{}
	})
	ctx := context.Background()
	v.browseRow, v.browseCol = 0, 1
	for _, step := range []struct {
		key  string
		mode string
	}{
		{"a", "insert"},
		{"e", "row"},
		{"i", "edit"},
		{"d", "delete"},
	} {
		if changed, _ := v.input(ctx, nil, tern.Key{Name: step.key, Text: step.key}); !changed || v.browseWrite == nil || v.browseWrite.Mode != step.mode {
			t.Fatalf("%q opened %#v, want %q", step.key, v.browseWrite, step.mode)
		}
		v.cancelBrowseWrite()
	}
	v.focus = 1
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "a", Text: "a"}); changed || v.browseWrite != nil {
		t.Fatal("hotkey fired outside the browse grid")
	}
}

func TestBrowseWriteRowEditSendsOnlyChanges(t *testing.T) {
	var got BrowseWriteRequest
	v := newWriteViewer(t, writePage(), func(_ context.Context, request BrowseWriteRequest) BrowseWriteResult {
		got = request
		return BrowseWriteResult{Changed: 1}
	})
	ctx := context.Background()
	v.browseRow = 0
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "e", Text: "e"}); !changed || v.browseWrite == nil || v.browseWrite.Mode != "row" {
		t.Fatalf("row edit did not open: %#v", v.browseWrite)
	}
	if v.browseWrite.Values[0] != "1" || v.browseWrite.Values[1] != "one" {
		t.Fatalf("prefill = %#v", v.browseWrite.Values)
	}
	v.input(ctx, nil, &tern.Action{ID: "main.browse.write-review"})
	if v.browseWrite.Confirming || v.browseWrite.Err != "no changes to save" {
		t.Fatalf("unchanged row = %#v", v.browseWrite)
	}
	v.browseWrite.Values[1] = "two"
	v.browseWrite.Cursors[1] = 3
	v.input(ctx, nil, &tern.Action{ID: "main.browse.write-review"})
	if !v.browseWrite.Confirming {
		t.Fatalf("row edit did not reach confirmation: %#v", v.browseWrite)
	}
	if preview := v.browseWritePreview(); !strings.Contains(preview, "UPDATE items\nSET name = 'two'") || !strings.Contains(preview, "WHERE id = 1") || strings.Contains(preview, "SET id =") {
		t.Fatalf("preview = %q", preview)
	}
	v.input(ctx, nil, &tern.Action{ID: "layer.browse-confirm.foot.accept"})
	result := <-v.browseWriteDone
	if result.result.Err != nil {
		t.Fatalf("write failed: %v", result.result.Err)
	}
	v.finishBrowseWrite(ctx, result)
	<-v.browseDone
	if got.Action != "update" || len(got.Key) != 1 || got.Key[0].Name != "id" {
		t.Fatalf("request = %#v", got)
	}
	if len(got.Values) != 1 || got.Values[0].Name != "name" || got.Values[0].Value.String != "two" {
		t.Fatalf("values = %#v", got.Values)
	}
}

func TestBrowseWriteReadOnlyHasNoActions(t *testing.T) {
	page := writePage()
	page.BrowseWriteInfo = &BrowseWriteInfo{ReadOnly: true, Reason: "connection is read-only"}
	v := newWriteViewer(t, page, func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		t.Fatal("read-only view executed a write")
		return BrowseWriteResult{}
	})
	if v.openBrowseInsert() || v.openBrowseEdit() || v.openBrowseDelete() {
		t.Fatal("read-only browse opened a write form")
	}
}

func TestBrowseWriteFormRendersFieldsAndModes(t *testing.T) {
	v := newWriteViewer(t, writePage(), func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		return BrowseWriteResult{}
	})
	if !v.openBrowseInsert() {
		t.Fatal("insert did not open")
	}
	text := tern.Plain(v.view(), 100)
	for _, want := range []string{"Insert row", "items", "id", "INTEGER", "name", "TEXT", "Value", "Null", "Default", "Save"} {
		if !strings.Contains(text, want) {
			t.Fatalf("form text missing %q:\n%s", want, text)
		}
	}
	for _, old := range []string{"VALUE", "DEFAULT", "Value is ignored", "Close browse"} {
		if strings.Contains(text, old) {
			t.Fatalf("form text still has %q:\n%s", old, text)
		}
	}
	at := strings.Index(text, "id  INTEGER")
	if at < 0 {
		t.Fatalf("form text has no id label:\n%s", text)
	}
	first := text[at:]
	if strings.Index(first, "Default") > strings.Index(first, "Value") {
		t.Fatalf("Default should precede Value:\n%s", first)
	}
	v.cancelBrowseWrite()
	v.browseRow, v.browseCol = 0, 1
	if !v.openBrowseEdit() {
		t.Fatal("edit did not open")
	}
	text = tern.Plain(v.view(), 100)
	if !strings.Contains(text, "Edit name") || !strings.Contains(text, "Null") || strings.Contains(text, "Default") {
		t.Fatalf("edit form text:\n%s", text)
	}
	v.cancelBrowseWrite()
	if !v.openBrowseRowEdit() {
		t.Fatal("row edit did not open")
	}
	text = tern.Plain(v.view(), 100)
	if !strings.Contains(text, "Edit row") || !strings.Contains(text, "one") || strings.Contains(text, "Default") {
		t.Fatalf("row form text:\n%s", text)
	}
}

func TestBrowseWriteModeSelectSwitchesStates(t *testing.T) {
	v := newWriteViewer(t, writePage(), func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		return BrowseWriteResult{}
	})
	ctx := context.Background()
	if !v.openBrowseInsert() {
		t.Fatal("insert did not open")
	}
	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.browse.write-mode-1", Item: "value"}); !changed {
		t.Fatal("value mode did not switch")
	}
	if v.browseWrite.Defaults[1] || v.browseWrite.Nulls[1] {
		t.Fatalf("value mode state = %#v", v.browseWrite)
	}
	if v.focusRequest == nil || *v.focusRequest != "main.browse.write-field-1" {
		t.Fatalf("value mode focus = %v", v.focusRequest)
	}
	v.focusRequest = nil
	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.browse.write-mode-1", Item: "null"}); !changed {
		t.Fatal("null mode did not switch")
	}
	if !v.browseWrite.Nulls[1] || v.browseWrite.Defaults[1] {
		t.Fatalf("null mode state = %#v", v.browseWrite)
	}
	if v.focusRequest == nil || *v.focusRequest != "" {
		t.Fatalf("null mode focus = %v", v.focusRequest)
	}
	if changed, _ := v.input(ctx, nil, &tern.Select{ID: "main.browse.write-mode-0", Item: "null"}); changed {
		t.Fatal("non-nullable column accepted null")
	}
	if v.browseWrite.Nulls[0] || !v.browseWrite.Defaults[0] {
		t.Fatalf("rejected null changed the state: %#v", v.browseWrite)
	}
}

func TestBrowseWriteEscapeCancelsFormOnly(t *testing.T) {
	v := newWriteViewer(t, writePage(), func(context.Context, BrowseWriteRequest) BrowseWriteResult {
		return BrowseWriteResult{}
	})
	ctx := context.Background()
	if !v.openBrowseInsert() {
		t.Fatal("insert did not open")
	}
	if changed, _ := v.input(ctx, nil, tern.Key{Name: "escape"}); !changed {
		t.Fatal("escape did not cancel the form")
	}
	if v.browseWrite != nil || !v.browseView {
		t.Fatalf("escape closed browse: write=%v view=%v", v.browseWrite, v.browseView)
	}
}
