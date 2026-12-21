package ternview

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	explainmodel "github.com/l3aro/perk-workbench/internal/explain"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// explainPlanCSS styles the native visual plan: category-colored node cards,
// cost-share heat badges, estimated/actual row mismatch flags, a selected-node
// detail panel, a flat summary table, and a raw plan viewer.
const explainPlanCSS = `
[data-role="perk-plan"] {
  --plan-fs: calc(var(--fs-chrome, 12.5px) * 0.96);
  --plan-fs-sm: calc(var(--plan-fs) * 0.82);
  --plan-line: var(--l2);
  --plan-surface: color-mix(in srgb, var(--t1) 4%, transparent);
  --plan-surface-head: color-mix(in srgb, var(--t1) 7%, transparent);
  --plan-accent-line: color-mix(in srgb, var(--accent) 60%, var(--plan-line));
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
  width: 100%;
  color: var(--t1);
  font-size: var(--plan-fs);
  line-height: 1.35;
}
.perk-plan-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
  padding-bottom: 5px;
  border-bottom: 1px solid var(--plan-line);
}
.perk-plan-title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-weight: 600;
}
.perk-plan-title-meta {
  color: var(--ink3);
  font-family: var(--mono, ui-monospace, monospace);
  font-size: var(--plan-fs-sm);
  font-weight: 500;
}
.perk-plan-tabs {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
}
.perk-plan-layout {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 286px;
  gap: 12px;
  align-items: start;
  min-width: 0;
}
.perk-plan-tree {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.perk-plan-children {
  display: flex;
  flex-direction: column;
  gap: 6px;
  margin-top: 4px;
  margin-left: calc(var(--plan-fs) * 1.15);
  padding-left: 10px;
  border-left: 1px dashed color-mix(in srgb, var(--t1) 24%, transparent);
}
.perk-plan-card {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  padding: calc(var(--plan-fs) * 0.42) calc(var(--plan-fs) * 0.66);
  border: 1px solid var(--plan-line);
  border-left: 3px solid var(--cat-color, var(--ink3));
  border-radius: calc(var(--plan-fs) * 0.55);
  background: var(--plan-surface);
  cursor: pointer;
  transition: border-color 0.12s ease, background-color 0.12s ease, box-shadow 0.12s ease;
}
.perk-plan-card:hover { background: var(--plan-surface-head); }
.perk-plan-card[data-selected="true"] {
  border-color: var(--plan-accent-line);
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--accent) 45%, transparent);
  background: color-mix(in srgb, var(--accent) 7%, var(--plan-surface));
}
.perk-plan-card[data-cat="result"] { --cat-color: #a78bfa; }
.perk-plan-card[data-cat="sort"] { --cat-color: #38bdf8; }
.perk-plan-card[data-cat="join"] { --cat-color: #f472b6; }
.perk-plan-card[data-cat="tscan"] { --cat-color: #fb923c; }
.perk-plan-card[data-cat="iscan"] { --cat-color: #34d399; }
.perk-plan-card[data-cat="lookup"] { --cat-color: #2dd4bf; }
.perk-plan-card[data-cat="mat"] { --cat-color: #94a3b8; }
.perk-plan-card[data-cat="agg"] { --cat-color: #c084fc; }
.perk-plan-card[data-cat="xchg"] { --cat-color: #facc15; }
.perk-plan-card[data-cat="mod"] { --cat-color: #f87171; }
.perk-plan-card[data-cat="other"] { --cat-color: var(--ink3); }
.perk-plan-card-top {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.perk-plan-glyph {
  flex: none;
  color: var(--cat-color, var(--ink3));
  font-size: calc(var(--plan-fs) * 1.05);
}
.perk-plan-op {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
}
.perk-plan-heat {
  flex: none;
  padding: 0 5px;
  border-radius: 4px;
  font-family: var(--mono, ui-monospace, monospace);
  font-size: var(--plan-fs-sm);
  font-weight: 700;
  font-variant-numeric: tabular-nums;
  color: var(--heat-color, var(--ink3));
  background: color-mix(in srgb, var(--heat-color, var(--ink3)) 14%, transparent);
}
.perk-plan-card[data-heat="cool"] { --heat-color: #22c55e; }
.perk-plan-card[data-heat="warm"] { --heat-color: #f59e0b; }
.perk-plan-card[data-heat="hot"] { --heat-color: #ef4444; }
.perk-plan-meta {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  color: var(--ink3);
  font-family: var(--mono, ui-monospace, monospace);
  font-size: var(--plan-fs-sm);
}
.perk-plan-meta .perk-plan-index { color: #34d399; }
.perk-plan-mismatch {
  color: #f59e0b;
  font-weight: 700;
  font-variant-numeric: tabular-nums;
}
.perk-plan-detail {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px;
  border: 1px solid var(--plan-line);
  border-radius: calc(var(--plan-fs) * 0.7);
  background: var(--plan-surface);
}
.perk-plan-detail-head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.perk-plan-detail-title {
  font-weight: 600;
  overflow-wrap: anywhere;
}
.perk-plan-detail-category {
  color: var(--cat-color, var(--accent));
  font-size: var(--plan-fs-sm);
  font-weight: 600;
}
.perk-plan-detail-target {
  color: var(--ink3);
  font-family: var(--mono, ui-monospace, monospace);
  font-size: var(--plan-fs-sm);
  overflow-wrap: anywhere;
}
.perk-plan-facts {
  display: grid;
  grid-template-columns: 1fr 1fr;
  border: 1px solid var(--plan-line);
  border-radius: 6px;
  overflow: hidden;
}
.perk-plan-fact {
  display: flex;
  flex-direction: column;
  gap: 1px;
  padding: 5px 7px;
  border-right: 1px solid var(--plan-line);
  border-bottom: 1px solid var(--plan-line);
  min-width: 0;
}
.perk-plan-fact:nth-child(2n) { border-right: 0; }
.perk-plan-fact-label {
  color: var(--ink3);
  font-size: calc(var(--plan-fs-sm) * 0.9);
  text-transform: uppercase;
  letter-spacing: 0.05em;
}
.perk-plan-fact-value {
  font-family: var(--mono, ui-monospace, monospace);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
.perk-plan-details {
  display: flex;
  flex-direction: column;
  gap: 3px;
  color: var(--ink3);
  font-family: var(--mono, ui-monospace, monospace);
  font-size: var(--plan-fs-sm);
  overflow-wrap: anywhere;
}
.perk-plan-empty,
.perk-plan-warnings {
  color: var(--ink3);
  font-size: var(--plan-fs-sm);
}
.perk-plan-raw {
  width: 100%;
  min-width: 0;
  font-size: var(--plan-fs-sm);
}
.perk-plan-summary {
  width: 100%;
  border-collapse: collapse;
  font-family: var(--mono, ui-monospace, monospace);
  font-size: var(--plan-fs-sm);
}
.perk-plan-summary th {
  position: sticky;
  top: 0;
  text-align: left;
  color: var(--ink3);
  font-weight: 600;
  padding: 4px 7px;
  border-bottom: 1px solid var(--plan-line);
  background: var(--plan-surface-head);
  white-space: nowrap;
}
.perk-plan-summary td {
  padding: 4px 7px;
  border-bottom: 1px solid color-mix(in srgb, var(--plan-line) 65%, transparent);
  white-space: nowrap;
}
.perk-plan-summary tr[data-selected="true"] td {
  background: color-mix(in srgb, var(--accent) 10%, transparent);
}
.perk-plan-summary td.perk-plan-num { text-align: right; font-variant-numeric: tabular-nums; }
.perk-plan-summary .perk-plan-mismatch { color: #f59e0b; }
@media (max-width: 900px) {
  .perk-plan-layout { grid-template-columns: minmax(0, 1fr); }
  .perk-plan-detail { order: -1; }
}
`

func explainPlanSignature(plan sharedsql.ExplainPlan) string {
	var builder strings.Builder
	builder.WriteString(plan.Statement)
	builder.WriteByte(0)
	builder.WriteString(plan.Mode)
	builder.WriteByte(0)
	builder.WriteString(plan.Raw)
	builder.WriteByte(0)
	builder.WriteString(strconv.Itoa(len(plan.Nodes)))
	return builder.String()
}

func hottestPlanNode(model explainmodel.Model) int {
	if len(model.Nodes) == 0 {
		return -1
	}
	best, bestShare := 0, -1.0
	for index, node := range model.Nodes {
		if node.CostShare != nil && *node.CostShare > bestShare {
			best, bestShare = index, *node.CostShare
		}
	}
	return best
}

func (v *viewer) syncExplainPlan() {
	if v.snapshot.ExplainPlan == nil {
		v.planModel = explainmodel.Model{}
		v.planSignature = ""
		v.planSelected = -1
		v.planVisible = false
		return
	}
	signature := explainPlanSignature(*v.snapshot.ExplainPlan)
	if signature == v.planSignature {
		return
	}
	v.planModel = explainmodel.Build(*v.snapshot.ExplainPlan)
	v.planSignature = signature
	v.planView = "graph"
	v.planSelected = hottestPlanNode(v.planModel)
	v.planVisible = true
}

func (v *viewer) startExplain(ctx context.Context, statement string, mode sharedsql.ExplainMode) {
	if v.cancel != nil || v.confirm != "" {
		v.message = "Finish the current query first"
		return
	}
	if v.snapshot.Explain == nil {
		v.message = "Explain is unavailable for this statement"
		return
	}
	v.message = "Explaining query…"
	queryCtx, cancel := context.WithCancel(ctx)
	v.cancel, v.cancelling = cancel, false
	v.done = make(chan queryResult, 1)
	done := v.done
	explain := v.snapshot.Explain
	go func() {
		snapshot, err := explain(queryCtx, statement, mode.ID)
		done <- queryResult{snapshot: snapshot, err: err, statement: statement}
	}()
}

// planActive reports whether the plan occupies the workspace result area.
func (v *viewer) planActive() bool {
	return v.snapshot.ExplainPlan != nil && v.planVisible &&
		v.results && !v.logView && !v.browseView && !v.chatView && !v.inspectOpen && !v.scopeOpen
}

// planShortcut applies the plan shortcuts that stay available while the SQL
// editor is in normal mode (where plain keys normally never type) as well as
// while the result pane is focused.
func (v *viewer) planShortcut(key tern.Key) bool {
	if !v.planActive() {
		return false
	}
	switch {
	case key.Is("p"):
		switch v.planView {
		case "graph":
			v.planView = "summary"
		case "summary":
			v.planView = "raw"
		default:
			v.planView = "graph"
		}
		return true
	case key.Is("e"):
		v.openExplain(v.explainEditorStatement())
		return true
	}
	return false
}

func (v *viewer) planKey(key tern.Key) bool {
	if !v.planActive() {
		return false
	}
	if v.planShortcut(key) {
		return true
	}
	if v.planView != "graph" {
		return false
	}
	page := max(resultPageRows, 1)
	switch {
	case key.Is("up"), key.Is("k"):
		if v.planSelected > 0 {
			v.planSelected--
		}
		return true
	case key.Is("down"), key.Is("j"):
		if v.planSelected+1 < len(v.planModel.Nodes) {
			v.planSelected++
		}
		return true
	case key.Is("page_up"):
		v.planSelected = max(0, v.planSelected-page)
		return true
	case key.Is("page_down"):
		v.planSelected = min(max(0, len(v.planModel.Nodes)-1), v.planSelected+page)
		return true
	case key.Is("home"):
		v.planSelected = 0
		return true
	case key.Is("end"):
		v.planSelected = max(0, len(v.planModel.Nodes)-1)
		return true
	}
	return false
}

// planAction handles clicks inside the native plan view. Click actions use
// the "exp-" prefix so they never collide with diagram or editor actions.
func (v *viewer) planAction(act string) (bool, bool) {
	if !strings.HasPrefix(act, "exp-") {
		return false, false
	}
	if v.snapshot.ExplainPlan == nil {
		return false, true
	}
	switch {
	case act == "exp-toggle":
		v.planVisible = !v.planVisible
		v.results, v.logView, v.focus = true, false, 2
		return true, true
	case act == "exp-view-graph":
		v.planView, v.planVisible = "graph", true
		v.results, v.logView, v.focus = true, false, 2
		return true, true
	case act == "exp-view-summary":
		v.planView, v.planVisible = "summary", true
		v.results, v.logView, v.focus = true, false, 2
		return true, true
	case act == "exp-view-raw":
		v.planView, v.planVisible = "raw", true
		v.results, v.logView, v.focus = true, false, 2
		return true, true
	case strings.HasPrefix(act, "exp-pick-"):
		index, err := strconv.Atoi(strings.TrimPrefix(act, "exp-pick-"))
		if err == nil && index >= 0 && index < len(v.planModel.Nodes) {
			v.planSelected, v.planVisible = index, true
			v.results, v.logView, v.focus = true, false, 2
			return true, true
		}
		return false, true
	}
	return false, true
}

func planModeLabel(mode string) string {
	return explainmodel.ModeLabel(mode)
}

func planTabButton(act, key, label string, active bool) ui.Button {
	button := compactButton(ui.Button{
		Common: ui.Common{Key: key, Role: "perk-plan-tab-" + key, Actions: &ui.Actions{Click: act}},
		Text:   label,
	})
	button.On = active
	if active {
		button.Variant = ui.ButtonPrimary
	}
	return button
}

func (v *viewer) explainPlanContent() tern.Element {
	plan := v.snapshot.ExplainPlan
	if plan == nil {
		return ui.Text{Text: "No explain plan"}
	}
	root := el.Div{
		Common: ui.Common{Key: "explain-plan", Role: "perk-plan"},
		Class:  "perk-plan",
		Attrs:  map[string]any{"data-role": "perk-plan", "data-view": v.planView},
	}
	meta := fmt.Sprintf("%d nodes", len(v.planModel.Nodes))
	if label := planModeLabel(plan.Mode); label != "" {
		meta = label + " · " + meta
	}
	tabs := tern.Nodes{
		planTabButton("exp-view-graph", "graph", "Graph", v.planView == "graph"),
		planTabButton("exp-view-summary", "summary", "Summary", v.planView == "summary"),
		planTabButton("exp-view-raw", "raw", "Raw", v.planView == "raw"),
	}
	if len(v.snapshot.Columns) > 0 || len(v.snapshot.Rows) > 0 {
		label := "Query results"
		if !v.planVisible {
			label = "Plan"
		}
		tabs = append(tabs, compactButton(ui.Button{
			Common: ui.Common{Key: "toggle-results", Role: "perk-plan-tab-results", Actions: &ui.Actions{Click: "exp-toggle"}},
			Text:   label,
		}))
	}
	root.Children = append(root.Children, el.Div{
		Class: "perk-plan-head",
		Children: tern.Nodes{
			el.Div{Class: "perk-plan-title", Children: tern.Nodes{
				el.Span{Text: "◆ Plan"},
				el.Span{Class: "perk-plan-title-meta", Text: meta},
			}},
			el.Div{Common: ui.Common{Key: "tabs"}, Class: "perk-plan-tabs", Children: tabs},
		},
	})
	if len(plan.Warnings) > 0 {
		root.Children = append(root.Children, el.Div{Class: "perk-plan-warnings", Text: "! " + strings.Join(plan.Warnings, " · ")})
	}
	if len(v.planModel.Nodes) == 0 {
		root.Children = append(root.Children, el.Div{Class: "perk-plan-empty", Text: "No plan nodes returned."})
		return root
	}
	switch v.planView {
	case "summary":
		root.Children = append(root.Children, v.explainPlanSummary())
	case "raw":
		raw := plan.Raw
		if strings.TrimSpace(raw) == "" {
			raw = "(no raw plan)"
		}
		lang := "plaintext"
		switch strings.ToLower(plan.RawFormat) {
		case "json":
			lang = "json"
		case "xml":
			lang = "xml"
		}
		root.Children = append(root.Children, ui.Scroll{
			Common: ui.Common{Key: "explain-raw", Role: "perk-plan-raw-scroll"},
			Children: tern.Nodes{el.Div{
				Class:    "perk-plan-raw",
				Children: tern.Nodes{ui.Code{Common: ui.Common{Key: "raw"}, Text: raw, Lang: lang, Wrap: true}},
			}},
		})
	default:
		layout := el.Div{Class: "perk-plan-layout"}
		tree := el.Div{Class: "perk-plan-tree"}
		for _, rootIndex := range v.planModel.Roots {
			tree.Children = append(tree.Children, v.explainPlanNode(rootIndex))
		}
		layout.Children = append(layout.Children, tree)
		if detail := v.explainPlanDetail(); detail != nil {
			layout.Children = append(layout.Children, detail)
		}
		root.Children = append(root.Children, layout)
	}
	return root
}

func (v *viewer) explainPlanNode(index int) tern.Element {
	node := v.planModel.Nodes[index]
	cat := string(node.Category)
	if cat == "" {
		cat = string(sharedsql.ExplainCategoryOther)
	}
	heat := string(node.Heat)
	if heat == "" {
		heat = string(explainmodel.HeatNone)
	}
	top := tern.Nodes{
		el.Span{Class: "perk-plan-glyph", Text: explainmodel.CategoryGlyph(node.Category), Attrs: map[string]any{"aria-hidden": "true"}},
		el.Span{Class: "perk-plan-op", Text: explainmodel.NodeTitle(node)},
	}
	if node.CostShare != nil {
		top = append(top, el.Span{Class: "perk-plan-heat", Text: explainmodel.FormatCostShare(node.CostShare)})
	}
	meta := tern.Nodes{}
	if node.Relation != "" {
		meta = append(meta, el.Span{Text: node.Relation})
	}
	if node.Index != "" {
		meta = append(meta, el.Span{Class: "perk-plan-index", Text: "[" + node.Index + "]"})
	}
	if node.Rows != nil {
		meta = append(meta, el.Span{Text: "est " + explainmodel.FormatNumber(node.Rows)})
	}
	if node.ActualRows != nil {
		meta = append(meta, el.Span{Text: "actual " + explainmodel.FormatNumber(node.ActualRows)})
	}
	if node.RowMismatch != nil {
		meta = append(meta, el.Span{Class: "perk-plan-mismatch", Text: explainmodel.FormatMismatch(node.RowMismatch)})
	}
	if node.Details != nil && len(node.Details) > 0 && node.Relation == "" && node.Index == "" && node.Rows == nil && node.ActualRows == nil {
		meta = append(meta, el.Span{Text: node.Details[0]})
	}
	cardChildren := tern.Nodes{el.Div{Class: "perk-plan-card-top", Children: top}}
	if len(meta) > 0 {
		cardChildren = append(cardChildren, el.Div{Class: "perk-plan-meta", Children: meta})
	}
	card := el.Div{
		Common: ui.Common{
			Key:     "plan-node-" + strconv.Itoa(index),
			Role:    "perk-plan-card",
			Aria:    explainmodel.NodeTitle(node),
			Actions: &ui.Actions{Click: "exp-pick-" + strconv.Itoa(index)},
		},
		Class: "perk-plan-card",
		Attrs: map[string]any{
			"data-cat":      cat,
			"data-heat":     heat,
			"data-selected": index == v.planSelected,
			"aria-selected": index == v.planSelected,
		},
		Children: cardChildren,
	}
	wrapper := el.Div{
		Common:   ui.Common{Key: "plan-wrap-" + strconv.Itoa(index)},
		Class:    "perk-plan-node",
		Children: tern.Nodes{card},
	}
	if len(node.Children) > 0 {
		children := el.Div{Class: "perk-plan-children"}
		for _, child := range node.Children {
			children.Children = append(children.Children, v.explainPlanNode(child))
		}
		wrapper.Children = append(wrapper.Children, children)
	}
	return wrapper
}

func (v *viewer) explainPlanDetail() tern.Element {
	if v.planSelected < 0 || v.planSelected >= len(v.planModel.Nodes) {
		return nil
	}
	node := v.planModel.Nodes[v.planSelected]
	cat := string(node.Category)
	if cat == "" {
		cat = string(sharedsql.ExplainCategoryOther)
	}
	head := el.Div{
		Common: ui.Common{Key: "detail-head"},
		Class:  "perk-plan-detail-head",
		Attrs:  map[string]any{"data-cat": cat},
		Children: tern.Nodes{
			el.Span{Class: "perk-plan-glyph", Text: explainmodel.CategoryGlyph(node.Category)},
			el.Div{Class: "perk-plan-detail-title", Text: explainmodel.NodeTitle(node)},
		},
	}
	facts := el.Div{Class: "perk-plan-facts"}
	addFact := func(label, value string) {
		if value == "" || value == "—" {
			return
		}
		facts.Children = append(facts.Children, el.Div{
			Class: "perk-plan-fact",
			Children: tern.Nodes{
				el.Span{Class: "perk-plan-fact-label", Text: label},
				el.Span{Class: "perk-plan-fact-value", Text: value},
			},
		})
	}
	addFact("category", explainmodel.CategoryLabel(node.Category))
	addFact("relation", node.Relation)
	addFact("index", node.Index)
	addFact("cost share", explainmodel.FormatCostShare(node.CostShare))
	addFact("total cost", explainmodel.FormatNumber(node.Cost))
	addFact("est rows", explainmodel.FormatNumber(node.Rows))
	addFact("actual rows", explainmodel.FormatNumber(node.ActualRows))
	addFact("width", explainmodel.FormatNumber(node.Width))
	if node.RowMismatch != nil {
		addFact("row ratio", explainmodel.FormatMismatch(node.RowMismatch))
	}
	children := tern.Nodes{head}
	if node.Relation != "" || node.Index != "" {
		target := node.Relation
		if node.Index != "" {
			target += " [" + node.Index + "]"
		}
		children = append(children, el.Div{Class: "perk-plan-detail-target", Text: target})
	}
	if len(facts.Children) > 0 {
		children = append(children, facts)
	}
	if len(node.Details) > 0 {
		details := el.Div{Class: "perk-plan-details"}
		for _, detail := range node.Details {
			details.Children = append(details.Children, el.Span{Text: detail})
		}
		children = append(children, details)
	}
	return el.Div{
		Common:   ui.Common{Key: "plan-detail", Role: "perk-plan-detail"},
		Class:    "perk-plan-detail",
		Children: children,
	}
}

func (v *viewer) explainPlanSummary() tern.Element {
	head := el.Tr{Children: tern.Nodes{
		el.Th{Text: "#"},
		el.Th{Text: "Operator"},
		el.Th{Text: "Relation"},
		el.Th{Text: "Index"},
		el.Th{Text: "Cost"},
		el.Th{Text: "Est rows"},
		el.Th{Text: "Actual"},
		el.Th{Text: "Δ"},
	}}
	body := el.Tbody{Common: ui.Common{Key: "summary-body"}}
	for index, node := range v.planModel.Nodes {
		operator := strings.Repeat("  ", node.Depth) + explainmodel.NodeTitle(node)
		cells := tern.Nodes{
			el.Td{Class: "perk-plan-num", Text: strconv.Itoa(index + 1)},
			el.Td{Common: ui.Common{Key: "summary-op-" + strconv.Itoa(index)}, Text: operator},
			el.Td{Text: node.Relation},
			el.Td{Text: node.Index},
			el.Td{Class: "perk-plan-num", Text: explainmodel.FormatCostShare(node.CostShare)},
			el.Td{Class: "perk-plan-num", Text: explainmodel.FormatNumber(node.Rows)},
			el.Td{Class: "perk-plan-num", Text: explainmodel.FormatNumber(node.ActualRows)},
		}
		mismatch := el.Td{Class: "perk-plan-num", Text: explainmodel.FormatMismatch(node.RowMismatch)}
		if node.RowMismatch != nil {
			mismatch.Class += " perk-plan-mismatch"
		}
		cells = append(cells, mismatch)
		row := el.Tr{
			Common: ui.Common{
				Key:     "summary-row-" + strconv.Itoa(index),
				Actions: &ui.Actions{Click: "exp-pick-" + strconv.Itoa(index)},
			},
			Attrs: map[string]any{
				"data-selected": index == v.planSelected,
				"aria-selected": index == v.planSelected,
			},
			Children: cells,
		}
		body.Children = append(body.Children, row)
	}
	table := el.Table{
		Common: ui.Common{Key: "summary-table"},
		Class:  "perk-plan-summary",
		Children: tern.Nodes{
			el.Thead{Children: tern.Nodes{head}},
			body,
		},
	}
	return ui.Scroll{
		Common:   ui.Common{Key: "explain-summary", Role: "perk-plan-summary-scroll"},
		Children: tern.Nodes{table},
	}
}
