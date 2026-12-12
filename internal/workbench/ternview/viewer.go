// Package ternview displays and edits workbench queries in a Tern surface.
package ternview

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// ErrConfirmationRequired asks the viewer to confirm a destructive statement.
var ErrConfirmationRequired = errors.New("destructive query requires confirmation")

// Snapshot is the schema, statement, and query result shown in the viewer.
type Snapshot struct {
	Schema    []SchemaItem
	Columns   []string
	Rows      [][]string
	Status    string
	Statement string
}

// SchemaItem is one entry in the schema list.
type SchemaItem struct{ Name, Kind string }

type queryResult struct {
	snapshot  Snapshot
	err       error
	statement string
}
type queryFunc func(context.Context, string, bool) (Snapshot, error)

type viewer struct {
	snapshot             Snapshot
	draft                []rune
	cursor               int
	focus                int // editor, schema, results
	results              bool
	schemaRow, resultRow int
	confirm              string
	message              string
	cancel               context.CancelFunc
	cancelling           bool
	done                 chan queryResult
}

func newViewer(s Snapshot) *viewer {
	draft := []rune(s.Statement)
	return &viewer{snapshot: s, draft: draft, cursor: len(draft)}
}

func (v *viewer) view() tern.View {
	active := "schema"
	if v.results {
		active = "results"
	}
	tabs := ui.Tabs{Common: ui.Common{Key: "tabs"}, Items: []ui.Tab{{ID: "schema", Label: ui.T("Schema")}, {ID: "results", Label: ui.T("Results")}}, Active: active}
	var content tern.Element = schemaList(v.snapshot.Schema, v.schemaRow)
	if v.results {
		content = resultTable(v.snapshot, v.resultRow)
	}
	cursor := len(utf16.Encode(v.draft[:v.cursor]))
	editor := ui.Editor{Common: ui.Common{Key: "editor"}, Field: ui.Field{Text: string(v.draft), Cursor: &cursor, Placeholder: ui.T("SQL or mongosh statement")}, MaxLines: 8}
	button := ui.Button{Common: ui.Common{Key: "run"}, Text: "Run", Variant: ui.ButtonPrimary, Keys: []string{"ctrl", "enter"}}
	if v.cancel != nil {
		button.Text = "Cancel"
		button.Keys = []string{"ctrl", "c"}
	}
	dock := tern.Nodes{editor, button}
	if v.confirm != "" {
		dock = append(dock, ui.Text{Text: "This statement may modify data. Run it?\n" + v.confirm}, ui.Button{Common: ui.Common{Key: "confirm"}, Text: "Confirm"}, ui.Button{Common: ui.Common{Key: "decline"}, Text: "Cancel"})
	}
	status := v.snapshot.Status
	if v.message != "" {
		status = v.message
	}
	dock = append(dock, ui.Text{Text: status}, ui.Text{Text: "Ctrl+Enter: run  Ctrl+C: cancel  Tab: focus  Esc: return"})
	return tern.View{Main: tern.Nodes{tabs, content}, Dock: dock}
}

func schemaList(items []SchemaItem, selected int) ui.List {
	list := ui.List{CommonWithoutMax: ui.CommonWithoutMax{Key: "schema"}, Empty: ui.T("No schema items"), Max: ui.MaxFrac(0.8)}
	for i, item := range items {
		list.Children = append(list.Children, ui.Item{Common: ui.Common{Key: "item" + strconv.Itoa(i)}, Label: ui.T(item.Name), Detail: ui.T(item.Kind)})
	}
	if len(items) > 0 {
		list.Selected = "main.schema.item" + strconv.Itoa(selected)
	}
	return list
}

func resultTable(snapshot Snapshot, selected int) ui.Table {
	table := ui.Table{Common: ui.Common{Key: "results"}, Selectable: true, Empty: ui.T("No rows")}
	for i, name := range snapshot.Columns {
		table.Cols = append(table.Cols, ui.Column{ID: "col" + strconv.Itoa(i), Head: ui.T(name), Grow: 1, Mono: true})
	}
	for i, row := range snapshot.Rows {
		cells := make(map[string]ui.Cell, len(snapshot.Columns))
		for j := range snapshot.Columns {
			if j < len(row) {
				cells["col"+strconv.Itoa(j)] = ui.T(row[j])
			}
		}
		table.Rows = append(table.Rows, ui.TableRow{ID: "row" + strconv.Itoa(i), Cells: cells})
	}
	if len(snapshot.Rows) > 0 {
		table.Selected = "row" + strconv.Itoa(selected)
	}
	return table
}

func (v *viewer) start(ctx context.Context, query queryFunc, confirmed bool) {
	if v.cancel != nil {
		return
	}
	statement := string(v.draft)
	if confirmed {
		statement = v.confirm
	}
	if strings.TrimSpace(statement) == "" {
		v.message = "Enter a statement to run"
		return
	}
	v.confirm = ""
	v.message = "Running query…"
	queryCtx, cancel := context.WithCancel(ctx)
	v.cancel = cancel
	v.cancelling = false
	v.done = make(chan queryResult, 1)
	done := v.done
	go func() {
		snapshot, err := query(queryCtx, statement, confirmed)
		done <- queryResult{snapshot, err, statement}
	}()
}

func (v *viewer) finish(result queryResult) {
	v.cancel()
	v.cancel = nil
	v.done = nil
	switch {
	case v.cancelling && errors.Is(result.err, ErrConfirmationRequired):
		v.message = "Cancelled"
	case errors.Is(result.err, ErrConfirmationRequired):
		v.confirm = result.statement
		v.message = "Confirmation required"
	case result.err != nil:
		v.message = result.err.Error()
	default:
		v.snapshot = result.snapshot
		v.resultRow = 0
		v.results = true
		v.message = ""
	}
}

func (v *viewer) stop() {
	if v.cancel != nil {
		v.cancel()
		<-v.done
		v.cancel = nil
		v.done = nil
	}
}

func (v *viewer) insert(text string) {
	r := []rune(text)
	v.draft = append(v.draft, make([]rune, len(r))...)
	copy(v.draft[v.cursor+len(r):], v.draft[v.cursor:len(v.draft)-len(r)])
	copy(v.draft[v.cursor:], r)
	v.cursor += len(r)
	v.confirm = ""
}

func (v *viewer) key(key tern.Key) bool {
	if key.Is("tab") || key.Is("shift+tab") {
		if key.Shift {
			v.focus = (v.focus + 2) % 3
		} else {
			v.focus = (v.focus + 1) % 3
		}
		if v.focus > 0 {
			v.results = v.focus == 2
		}
		return true
	}
	if v.focus != 0 {
		row, count := &v.schemaRow, len(v.snapshot.Schema)
		if v.results {
			row, count = &v.resultRow, len(v.snapshot.Rows)
		}
		switch {
		case key.Is("up"), key.Is("k"):
			if *row > 0 {
				*row--
			}
			return true
		case key.Is("down"), key.Is("j"):
			if *row+1 < count {
				*row++
			}
			return true
		}
		return false
	}
	switch {
	case key.Is("left"):
		v.cursor = max(0, v.cursor-1)
	case key.Is("right"):
		v.cursor = min(len(v.draft), v.cursor+1)
	case key.Is("home"), key.Is("ctrl+a"):
		v.cursor = 0
	case key.Is("end"), key.Is("ctrl+e"):
		v.cursor = len(v.draft)
	case key.Is("backspace"):
		if v.cursor > 0 {
			v.draft = append(v.draft[:v.cursor-1], v.draft[v.cursor:]...)
			v.cursor--
			v.confirm = ""
		}
	case key.Is("delete"):
		if v.cursor < len(v.draft) {
			v.draft = append(v.draft[:v.cursor], v.draft[v.cursor+1:]...)
			v.confirm = ""
		}
	case key.Is("enter"):
		v.insert("\n")
	case key.Name == "paste" || key.Text != "" && !key.Ctrl && !key.Alt && !key.Meta:
		v.insert(key.Text)
	default:
		return false
	}
	return true
}

// runeOffset converts a UTF-16 boundary to a rune offset.
func runeOffset(text []rune, units int) (int, bool) {
	if units < 0 {
		return 0, false
	}
	for i, r := range text {
		if units == 0 {
			return i, true
		}
		units--
		if r > 0xffff {
			units--
		}
		if units < 0 {
			return 0, false
		}
	}
	return len(text), units == 0
}

func (v *viewer) edit(e *tern.Edit) bool {
	if e.ID != "dock.editor" || e.Len != len(utf16.Encode(v.draft)) {
		return false
	}
	from, ok := runeOffset(v.draft, e.From)
	if !ok {
		return false
	}
	to, ok := runeOffset(v.draft, e.To)
	if !ok || to < from {
		return false
	}
	next := append(append(append([]rune(nil), v.draft[:from]...), []rune(e.Text)...), v.draft[to:]...)
	cursor, ok := runeOffset(next, e.Cursor)
	if !ok {
		return false
	}
	v.draft, v.cursor, v.confirm = next, cursor, ""
	v.focus = 0
	return true
}

func (v *viewer) input(ctx context.Context, query queryFunc, input tern.Input) (changed, stop bool) {
	switch e := input.(type) {
	case tern.Key:
		switch {
		case e.Is("escape"):
			if v.confirm != "" {
				v.confirm = ""
				v.message = "Cancelled"
				return true, false
			}
			return false, true
		case e.Is("ctrl+c"):
			if v.cancel != nil {
				v.cancel()
				v.cancelling = true
				v.message = "Cancelling query…"
			} else if v.confirm != "" {
				v.confirm = ""
				v.message = "Cancelled"
			}
			return true, false
		case e.Is("ctrl+enter"), e.Is("f5"):
			if v.confirm != "" {
				v.start(ctx, query, true)
			} else {
				v.start(ctx, query, false)
			}
			return true, false
		}
		return v.key(e), false
	case *tern.Edit:
		return v.edit(e), false
	case *tern.Focus:
		if e.ID == "dock.editor" {
			v.focus = 0
			return true, false
		}
	case *tern.Select:
		switch e.ID {
		case "main.tabs":
			if e.Item == "schema" {
				v.results = false
				v.focus = 1
				return true, false
			}
			if e.Item == "results" {
				v.results = true
				v.focus = 2
				return true, false
			}
		case "main.schema":
			i, err := strconv.Atoi(strings.TrimPrefix(e.Item, "main.schema.item"))
			if err == nil && i >= 0 && i < len(v.snapshot.Schema) {
				v.schemaRow = i
				v.focus = 1
				v.results = false
				return true, false
			}
		case "main.results":
			i, err := strconv.Atoi(strings.TrimPrefix(e.Item, "row"))
			if err == nil && i >= 0 && i < len(v.snapshot.Rows) {
				v.resultRow = i
				v.focus = 2
				v.results = true
				return true, false
			}
		}
	case *tern.Action:
		switch e.ID {
		case "dock.run":
			if v.cancel != nil {
				v.cancel()
				v.cancelling = true
				v.message = "Cancelling query…"
			} else if v.confirm == "" {
				v.start(ctx, query, false)
			}
			return true, false
		case "dock.confirm":
			if v.confirm != "" {
				v.start(ctx, query, true)
			}
			return true, false
		case "dock.decline":
			v.confirm = ""
			v.message = "Cancelled"
			return true, false
		}
	}
	return false, false
}

// Run displays the viewer until closed, returning the final editor draft.
// The caller must release any other terminal UI before invoking it.
func Run(ctx context.Context, snapshot Snapshot, query func(context.Context, string, bool) (Snapshot, error), in io.Reader, out io.Writer) (draft string, err error) {
	v := newViewer(snapshot)
	defer func() { v.stop(); draft = string(v.draft) }()
	session, err := tern.Connect(ctx, tern.Options{App: "perk-workbench", Features: []string{tern.FeatureEdit}, In: in, Out: out})
	if err != nil {
		return draft, fmt.Errorf("connect Tern viewer: %w", err)
	}
	defer func() { err = errors.Join(err, session.Close()) }()
	surface, err := session.Open(tern.SurfaceOptions{Mode: tern.Screen, Title: "Perk Workbench", Font: tern.FontSans, Discard: true})
	if err != nil {
		return draft, fmt.Errorf("open Tern viewer: %w", err)
	}
	defer func() { err = errors.Join(err, surface.Close()) }()
	if err := surface.Render(v.view()); err != nil {
		return draft, fmt.Errorf("render Tern viewer: %w", err)
	}
	if err := surface.Focus("dock.editor"); err != nil {
		return draft, fmt.Errorf("focus Tern editor: %w", err)
	}

	inputCtx, cancel := context.WithCancel(ctx)
	type nextInput struct {
		input tern.Input
		err   error
	}
	inputs := make(chan nextInput)
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		for {
			input, err := session.Next(inputCtx)
			select {
			case inputs <- nextInput{input, err}:
			case <-inputCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() { cancel(); <-inputDone }()
	for {
		var changed bool
		select {
		case <-ctx.Done():
			return draft, ctx.Err()
		case result := <-v.done:
			v.finish(result)
			changed = true
		case next := <-inputs:
			if next.err != nil {
				return draft, next.err
			}
			oldFocus := v.focus
			var stop bool
			changed, stop = v.input(ctx, query, next.input)
			if stop {
				return draft, nil
			}
			_, requestedFocus := next.input.(*tern.Focus)
			if oldFocus != v.focus || requestedFocus {
				id := ""
				if v.focus == 0 {
					id = "dock.editor"
				}
				if err := surface.Focus(id); err != nil {
					return draft, fmt.Errorf("focus Tern viewer: %w", err)
				}
			}
		}
		if changed {
			if err := surface.Render(v.view()); err != nil {
				return draft, fmt.Errorf("render Tern viewer: %w", err)
			}
		}
	}
}
