package ternview

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/l3aro/perk-workbench/internal/workbench/schema"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

func (v *viewer) diagramVisible() bool {
	return (v.inspectOpen && v.tableDiagramActive() && !v.results && !v.logView && !v.browseView) || (v.scopeOpen && !v.results && !v.logView && !v.browseView)
}

func (v *viewer) diagramHeader(title string) ui.Text {
	d := &v.explorer
	summary := fmt.Sprintf("%d indexes", v.diagramCount())
	if !v.scopeOpen && v.inspectSection == SchemaIndexes {
		if v.diagramCount() == 1 {
			summary = "1 index"
		}
	} else {
		n := len(d.graph.Nodes)
		summary = fmt.Sprintf("%d tables · %d relationships", n, len(d.graph.Relations))
		if n == 1 {
			summary = strings.Replace(summary, "tables", "table", 1)
		}
		if len(d.graph.Relations) == 1 {
			summary = strings.Replace(summary, "relationships", "relationship", 1)
		}
	}
	if title == "" {
		return ui.Text{Spans: []ui.Span{{T: summary, S: "muted"}}}
	}
	return ui.Text{Text: title + " · " + summary}
}

func (v *viewer) diagramContent(title string) []tern.Element {
	d := &v.explorer
	v.prepareDiagram()
	out := []tern.Element{v.diagramHeader(title)}
	if !v.scopeOpen && v.inspectSection == SchemaIndexes && v.inspectDone != nil {
		out = append(out, ui.Text{Spans: []ui.Span{{T: "Loading indexes…", S: "muted"}}})
		return out
	}
	if v.scopeOpen {
		out = append(out, v.diagramScopeControls()...)
	} else {
		out = append(out, v.diagramTableControls())
	}
	if v.diagramCount() == 0 {
		empty := "No relationships to show."
		if !v.scopeOpen && v.inspectSection == SchemaIndexes {
			empty = "No indexes on this table."
		}
		out = append(out, ui.Text{Text: empty})
		return append(out, diagramButton("table", "Show as list", false))
	}
	if d.export {
		out = append(out, ui.Scroll{Common: ui.Common{Key: "erd-source", Role: "perk-erd-source", Max: &ui.Bounds{H: ui.Lines(20)}}, Children: tern.Nodes{ui.Code{Common: ui.Common{Key: "source"}, Text: d.source, Lang: "mermaid", Wrap: true}}})
		return append(out, ui.Row{Wrap: true, Children: tern.Nodes{diagramButton("export", "Diagram view", false), ui.Text{Spans: []ui.Span{{T: "Mermaid source · select to copy", S: "muted"}}}}})
	}
	if d.overview {
		out = append(out, v.diagramOverview()...)
	} else {
		p := v.diagramPair()
		narrow := v.narrow || d.zoom < 0 || d.fit
		out = append(out, ui.Scroll{Common: ui.Common{Key: "erd-canvas", Role: "perk-erd-scroll"}, Children: tern.Nodes{
			el.Div{Class: "perk-erd-viewport perk-erd-pan-" + strconv.Itoa(d.pan), Children: tern.Nodes{diagramCards(p, d.side, d.row, d.zoom, narrow)}},
		}})
	}
	targets := v.diagramTargets()
	if (d.loading == targets[0] || d.loading == targets[1]) && d.loading != (SchemaItem{}) {
		out = append(out, ui.Text{Spans: []ui.Span{{T: "Loading column details…", S: "muted"}}})
	} else {
		if data, ok := d.columns[targets[0]]; ok && data.err != nil {
			out = append(out, ui.Text{Text: "Column details unavailable: " + diagramName(data.err.Error())})
		}
		if targets[1] != targets[0] {
			if data, ok := d.columns[targets[1]]; ok && data.err != nil {
				out = append(out, ui.Text{Text: "Column details unavailable: " + diagramName(data.err.Error())})
			}
		}
	}
	out = append(out, ui.Text{Spans: []ui.Span{{T: v.diagramHelp(), S: "muted"}}})
	return out
}

func (v *viewer) diagramHelp() string {
	d := &v.explorer
	parts := []string{"↑↓ select column"}
	indexMode := !v.scopeOpen && v.inspectSection == SchemaIndexes
	if !indexMode {
		parts = append(parts, "Enter open table")
	}
	parts = append(parts, "Space show all columns")
	if v.diagramCount() > 1 {
		noun := "relationships"
		if indexMode {
			noun = "indexes"
		}
		parts = append(parts, "PgUp/PgDn "+noun)
	}
	if v.scopeOpen {
		return "↑↓ browse objects · Cards open on double-click · " + strings.Join(parts[2:], " · ")
	}
	if !indexMode {
		parts = append(parts, "{ } depth")
	}
	if d.zoom > 0 {
		parts = append(parts, "Shift+←→ pan")
	}
	return strings.Join(parts, " · ")
}

func pagerButton(action, label string, disabled bool) ui.Button {
	b := compactButton(ui.Button{Common: ui.Common{Key: action, Role: "perk-erd-btn-" + action, Actions: &ui.Actions{Click: "erd-" + action}}, Text: label})
	b.Disabled = disabledUnless(!disabled)
	return b
}

func (v *viewer) diagramTableControls() ui.Row {
	d := &v.explorer
	children := []tern.Element{}
	if !v.scopeOpen && v.inspectSection != SchemaIndexes {
		children = append(children,
			pagerButton("depth-down", "−", d.depth <= 1),
			ui.Text{Text: fmt.Sprintf("Depth %d", d.depth)},
			pagerButton("depth-up", "+", d.depth >= schema.MaxDiagramDepth))
	}
	children = append(children, v.diagramPager()...)
	children = append(children, diagramButton("overview", func() string {
		if d.overview {
			return "Cards"
		}
		return fmt.Sprintf("All %d", v.diagramCount())
	}(), d.overview))
	if d.zoom > 0 {
		children = append(children,
			diagramButton("pan-left", "‹", d.pan <= 0),
			diagramButton("pan-right", "›", d.pan >= 4))
	}
	children = append(children,
		diagramButton("expand", "More columns", d.expanded),
		pagerButton("zoom-out", "−", d.zoom <= -1),
		diagramButton("fit", "Fit", d.fit || d.zoom < 0),
		pagerButton("zoom-in", "+", d.zoom >= 1),
		diagramButton("export", "</> Source", d.export))
	return ui.Row{Wrap: true, Common: ui.Common{Role: "perk-erd-controls"}, Children: children}
}

func (v *viewer) diagramScopeControls() []tern.Element {
	d := &v.explorer
	children := []tern.Element{}
	children = append(children, v.diagramPager()...)
	children = append(children, diagramButton("overview", func() string {
		if d.overview {
			return "Cards"
		}
		return fmt.Sprintf("All %d", v.diagramCount())
	}(), d.overview))
	if d.zoom > 0 {
		children = append(children,
			diagramButton("pan-left", "‹", d.pan <= 0),
			diagramButton("pan-right", "›", d.pan >= 4))
	}
	children = append(children,
		diagramButton("expand", "More columns", d.expanded),
		pagerButton("zoom-out", "−", d.zoom <= -1),
		diagramButton("fit", "Fit", d.fit || d.zoom < 0),
		pagerButton("zoom-in", "+", d.zoom >= 1),
		diagramButton("export", "</> Source", d.export))
	if b := d.back; b != nil {
		children = append(children, diagramButton("back", "Back to diagram", false))
	}
	return []tern.Element{ui.Row{Wrap: true, Common: ui.Common{Role: "perk-erd-controls"}, Children: children}}
}

func (v *viewer) diagramPager() []tern.Element {
	d := &v.explorer
	n := v.diagramCount()
	if n <= 1 {
		return nil
	}
	return []tern.Element{pagerButton("page-prev", "←", d.page <= 0), ui.Text{Text: fmt.Sprintf("%d / %d", d.page+1, n)}, pagerButton("page-next", "→", d.page >= n-1)}
}

func (v *viewer) diagramOverview() []tern.Element {
	d := &v.explorer
	indexMode := !v.scopeOpen && v.inspectSection == SchemaIndexes
	out := []tern.Element{ui.Text{Spans: []ui.Span{{T: "Select an index", S: "muted"}}}}
	if indexMode {
		for i, idx := range v.inspection.Indexes {
			kind := "Index"
			if idx.PrimaryKey {
				kind = "Primary key"
			} else if idx.Unique {
				kind = "Unique"
			}
			label := fmt.Sprintf("%s · %s", idx.Name, kind)
			if len(idx.Columns) > 0 {
				label += " (" + strings.Join(idx.Columns, ", ") + ")"
			}
			out = append(out, compactButton(ui.Button{Common: ui.Common{
				Key:     "erd-index-" + strconv.Itoa(i),
				Actions: &ui.Actions{Click: "erd-page-" + strconv.Itoa(i)},
			}, Text: label}))
		}
		return out
	}
	out[0] = ui.Text{Spans: []ui.Span{{T: "Select a relationship", S: "muted"}}}
	for i, r := range d.graph.Relations {
		caption := r.Cardinality
		if caption == "" {
			caption = "Relationship"
		}
		out = append(out, compactButton(ui.Button{Common: ui.Common{
			Key:     "erd-relation-" + strconv.Itoa(i),
			Actions: &ui.Actions{Click: "erd-page-" + strconv.Itoa(i)},
		}, Text: fmt.Sprintf("%s → %s  ·  %s", d.title(r.Parent), d.title(r.Child), caption)}))
	}
	return out
}

const diagramPanCSS = `
.perk-erd-viewport { min-width: 0; overflow-x: hidden; }
.perk-erd-pan-1 .perk-erd { transform: translateX(-96px); }
.perk-erd-pan-2 .perk-erd { transform: translateX(-192px); }
.perk-erd-pan-3 .perk-erd { transform: translateX(-288px); }
.perk-erd-pan-4 .perk-erd { transform: translateX(-384px); }
[data-role="perk-erd"][data-zoom="large"] { min-width: min(880px, 100%); }
`

// diagramAction handles pointer events emitted by cards and diagram controls.
func (v *viewer) diagramAction(ctx context.Context, act string) (bool, bool) {
	if !strings.HasPrefix(act, "erd-") || (!v.diagramVisible() && act != "erd-diagram" && !(act == "erd-back" && v.explorer.back != nil)) {
		return false, false
	}
	if v.scopeOpen {
		v.focus = 9
	} else {
		v.focus = 1
	}
	// A clicked button keeps DOM focus and would swallow Space/Enter as a
	// second click. Diagram shortcuts own the keyboard after any pointer action.
	v.focusRequest = &emptyFocus
	d := &v.explorer
	if v.tableDiagramActive() && !d.export {
		v.prepareDiagram()
	}
	switch {
	case act == "erd-table":
		if d.back != nil {
			return false, false
		}
		v.relationshipDiagram, v.indexDiagram = false, false
		d.reset()
		return true, true
	case act == "erd-diagram":
		if v.inspectSection == SchemaIndexes {
			v.indexDiagram = true
			v.relationshipDiagram = false
		}
		if v.inspectSection == SchemaForeignKeys {
			v.relationshipDiagram = true
			v.indexDiagram = false
		}
		d.page = 0
		return true, true
	case act == "erd-back":
		return v.restoreDiagram(ctx), true
	case act == "erd-export":
		d.export = !d.export
		d.overview = false
		return true, true
	case act == "erd-overview":
		d.overview = !d.overview
		d.export = false
		return true, true
	case act == "erd-expand":
		d.expanded = !d.expanded
		return true, true
	case act == "erd-depth-up":
		if v.diagramDepth >= schema.MaxDiagramDepth {
			return false, true
		}
		v.diagramDepth++
		d.reload()
		return true, true
	case act == "erd-depth-down":
		if v.diagramDepth <= 1 {
			return false, true
		}
		v.diagramDepth--
		d.reload()
		return true, true
	case act == "erd-page-prev":
		d.page = max(0, d.page-1)
		d.row = -1
		d.overview = false
		return true, true
	case act == "erd-page-next":
		d.page = min(v.diagramCount()-1, d.page+1)
		d.row = -1
		d.overview = false
		return true, true
	case strings.HasPrefix(act, "erd-page-"):
		i, err := strconv.Atoi(strings.TrimPrefix(act, "erd-page-"))
		if err != nil {
			return false, true
		}
		d.page = max(0, min(v.diagramCount()-1, i))
		d.overview = false
		d.row = -1
		return true, true
	case act == "erd-zoom-in":
		d.zoom = min(1, d.zoom+1)
		d.fit = false
		return true, true
	case act == "erd-zoom-out":
		d.zoom = max(-1, d.zoom-1)
		if d.zoom <= 0 {
			d.pan = 0
		}
		return true, true
	case act == "erd-fit":
		d.fit = !d.fit
		return true, true
	case act == "erd-pan-left":
		d.pan = max(0, d.pan-1)
		return true, true
	case act == "erd-pan-right":
		d.pan = min(4, d.pan+1)
		return true, true
	case strings.HasPrefix(act, "erd-pick-") || strings.HasPrefix(act, "erd-open-"):
		rest := strings.TrimPrefix(act, "erd-pick-")
		rest = strings.TrimPrefix(rest, "erd-open-")
		parts := strings.SplitN(rest, "-", 2)
		if len(parts) != 2 {
			return false, true
		}
		side, err1 := strconv.Atoi(parts[0])
		row, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil || side < 0 || side > 1 {
			return false, true
		}
		d.side, d.row = side, row
		if strings.HasPrefix(act, "erd-open-") {
			return v.openDiagramCard(ctx, side), true
		}
		return true, true
	}
	return false, true
}

func (v *viewer) diagramKey(ctx context.Context, e tern.Key) (bool, bool) {
	if !v.diagramVisible() {
		return false, false
	}
	d := &v.explorer
	if d.export {
		if e.Is("escape") {
			d.export = false
			return true, true
		}
		return false, false
	}
	v.prepareDiagram()
	if v.scopeOpen && v.focus == 9 {
		switch {
		case e.Is("pageup"):
			return v.diagramAction(ctx, "erd-page-prev")
		case e.Is("pagedown"):
			return v.diagramAction(ctx, "erd-page-next")
		case e.Is("space"):
			return v.diagramAction(ctx, "erd-expand")
		case e.Is("o"):
			return v.diagramAction(ctx, "erd-overview")
		case e.Is("["):
			return v.diagramAction(ctx, "erd-zoom-out")
		case e.Is("]"):
			return v.diagramAction(ctx, "erd-zoom-in")
		case e.Is("f"):
			return v.diagramAction(ctx, "erd-fit")
		}
		return false, false
	}
	if v.focus != 1 || v.results || v.logView || v.browseView {
		return false, false
	}
	rows := len(v.diagramPair().Rows)
	switch {
	case e.Is("up"):
		d.row = max(-1, d.row-1)
		d.side = 0
		return true, true
	case e.Is("down"):
		d.row = min(rows-1, d.row+1)
		return true, true
	case e.Is("left"):
		d.side = 0
		return true, true
	case e.Is("right"):
		d.side = 1
		return true, true
	case e.Is("space"):
		d.expanded = !d.expanded
		return true, true
	case e.Is("o"):
		return v.diagramAction(ctx, "erd-overview")
	case e.Is("enter"):
		return v.openDiagramCard(ctx, d.side), true
	case e.Is("pageup"):
		return v.diagramAction(ctx, "erd-page-prev")
	case e.Is("pagedown"):
		return v.diagramAction(ctx, "erd-page-next")
	case e.Is("["):
		return v.diagramAction(ctx, "erd-zoom-out")
	case e.Is("]"):
		return v.diagramAction(ctx, "erd-zoom-in")
	case e.Is("shift+left"):
		return v.diagramAction(ctx, "erd-pan-left")
	case e.Is("shift+right"):
		return v.diagramAction(ctx, "erd-pan-right")
	}
	return false, false
}

func (v *viewer) openDiagramCard(ctx context.Context, side int) bool {
	if !v.diagramVisible() {
		return false
	}
	d := &v.explorer
	if !v.scopeOpen && v.inspectSection == SchemaIndexes {
		return false
	}
	targets := v.diagramTargets()
	if v.diagramCount() == 0 {
		return false
	}
	item := targets[side]
	i := slices.Index(v.snapshot.Schema, item)
	if i < 0 {
		return false
	}
	back := &diagramReturn{item: v.diagramScope(), section: v.inspectSection, depth: v.diagramDepth, scopeRow: v.scopeRow, position: d.diagramPosition}
	saved := d.back
	v.suppressAutoInspect = true
	v.schemaRow = i
	if v.scopeOpen {
		v.closeScopeDiagram()
	} else {
		v.closeInspect()
	}
	// startInspectItem resets the diagram; keep navigation context on the
	// newly opened structure so Escape can return to the same card.
	v.explorer.back = back
	if !v.startInspectItem(ctx, item, SchemaColumns) {
		v.explorer.back = saved
		return false
	}
	v.explorer.back = back
	return true
}

func (v *viewer) diagramScope() SchemaItem {
	if v.scopeOpen {
		return v.scopeItem
	}
	return v.snapshot.Schema[v.inspectItem]
}

func (v *viewer) restoreDiagram(ctx context.Context) bool {
	d := &v.explorer
	if d.back == nil {
		return false
	}
	back := *d.back
	d.back = nil
	i := slices.Index(v.snapshot.Schema, back.item)
	if i < 0 {
		return false
	}
	v.suppressAutoInspect = true
	v.schemaRow = i
	pos := back.position
	if back.section == "" {
		v.closeInspect()
		if !v.startScopeDiagramItem(ctx, back.item) {
			return false
		}
		v.scopeRow = back.scopeRow
		v.explorer.diagramPosition = pos
		return true
	}
	v.closeScopeDiagram()
	if !v.startInspectItem(ctx, back.item, back.section) {
		return false
	}
	v.diagramDepth = back.depth
	v.relationshipDiagram = back.section == SchemaForeignKeys
	v.indexDiagram = back.section == SchemaIndexes
	if !v.relationshipDiagram && !v.indexDiagram {
		v.relationshipDiagram = true
	}
	v.explorer.diagramPosition = pos
	return true
}
