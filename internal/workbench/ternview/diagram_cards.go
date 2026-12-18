package ternview

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// diagramCardsCSS styles the native relationship cards: two cards aligned by
// mapping row, joined by a horizontal connector, sized from the theme's chrome
// font so zoom steps stay proportional.
const diagramCardsCSS = `
[data-role="perk-erd"] {
  --erd-fs: calc(var(--fs-chrome, 12.5px) * 0.96);
  --erd-fs-sm: calc(var(--erd-fs) * 0.82);
  --erd-gap: calc(var(--erd-fs) * 3);
  --erd-px: calc(var(--erd-fs) * 0.9);
  --erd-py: calc(var(--erd-fs) * 0.58);
  --erd-radius: calc(var(--erd-fs) * 1);
  --erd-line: var(--l2);
  --erd-surface: color-mix(in srgb, var(--t1) 4%, transparent);
  --erd-surface-head: color-mix(in srgb, var(--t1) 7%, transparent);
  --erd-accent-soft: color-mix(in srgb, var(--accent) 8%, var(--erd-surface));
  --erd-accent-mid: color-mix(in srgb, var(--accent) 16%, transparent);
  --erd-accent-line: color-mix(in srgb, var(--accent) 60%, var(--erd-line));
  display: flex;
  flex-direction: column;
  width: 100%;
  max-width: 1080px;
  min-width: 0;
  margin: 0 auto;
  box-sizing: border-box;
  color: var(--t1);
  font-size: var(--erd-fs);
  line-height: 1.35;
}
[data-role="perk-erd"][data-zoom="compact"] { --erd-fs: calc(var(--fs-chrome, 12.5px) * 0.82); }
[data-role="perk-erd"][data-zoom="normal"] { --erd-fs: calc(var(--fs-chrome, 12.5px) * 0.96); }
[data-role="perk-erd"][data-zoom="large"] { --erd-fs: calc(var(--fs-chrome, 12.5px) * 1.16); }
[data-role="perk-erd"][data-narrow="true"] {
  --erd-gap: calc(var(--erd-fs) * 1.9);
  --erd-px: calc(var(--erd-fs) * 0.58);
  --erd-py: calc(var(--erd-fs) * 0.42);
  --erd-radius: calc(var(--erd-fs) * 0.8);
}
.perk-erd-caption {
  display: flex;
  justify-content: center;
  margin: 0 0 calc(var(--erd-py) + 4px);
}
.perk-erd-caption-text {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 10px;
  border: 1px solid var(--erd-line);
  border-radius: 999px;
  background: var(--erd-surface-head);
  color: var(--ink3);
  font-size: var(--erd-fs-sm);
  font-weight: 600;
  letter-spacing: 0.06em;
  text-transform: uppercase;
}
.perk-erd-caption-text::before {
  content: "";
  width: 5px;
  height: 5px;
  border-radius: 50%;
  background: var(--accent);
}
.perk-erd-grid {
  display: flex;
  flex-direction: column;
  width: 100%;
  min-width: 0;
}
.perk-erd-headrow,
.perk-erd-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) var(--erd-gap) minmax(0, 1fr);
  align-items: stretch;
  width: 100%;
  min-width: 0;
}
.perk-erd-card {
  min-width: 0;
  box-sizing: border-box;
  background: var(--erd-surface);
  border: 1px solid var(--erd-line);
  transition: background-color 0.12s ease, border-color 0.12s ease, box-shadow 0.12s ease;
}
.perk-erd-card[data-side-selected="true"][data-side="0"] { border-left-color: var(--erd-accent-line); }
.perk-erd-card[data-side-selected="true"][data-side="1"] { border-right-color: var(--erd-accent-line); }
.perk-erd-headrow:last-child .perk-erd-header { border-radius: var(--erd-radius); }
.perk-erd-header {
  display: flex;
  align-items: center;
  gap: 7px;
  padding: calc(var(--erd-py) + 1px) var(--erd-px);
  border-radius: var(--erd-radius) var(--erd-radius) 0 0;
  background: var(--erd-surface-head);
  font-weight: 600;
  cursor: pointer;
  overflow-wrap: anywhere;
  word-break: break-word;
}
.perk-erd-header *,
.perk-erd-field * { pointer-events: none; }
.perk-erd-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow-wrap: anywhere;
  word-break: break-word;
}
.perk-erd-current-dot {
  flex: none;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--accent);
  box-shadow: 0 0 0 3px color-mix(in srgb, var(--accent) 18%, transparent);
}
.perk-erd-flag {
  flex: none;
  padding: 1px 6px;
  border-radius: 999px;
  background: var(--erd-accent-mid);
  color: var(--accent);
  font-size: var(--erd-fs-sm);
  font-weight: 600;
  line-height: 1.3;
  white-space: nowrap;
}
.perk-erd-header[data-current="true"] {
  background-color: color-mix(in srgb, var(--accent) 8%, var(--erd-surface-head));
  background-image: linear-gradient(var(--accent), var(--accent));
  background-size: 100% 2px;
  background-position: 0 0;
  background-repeat: no-repeat;
  border-color: color-mix(in srgb, var(--accent) 45%, var(--erd-line));
}
.perk-erd-header[data-side-selected="true"]:not([data-selected="true"]) {
  border-bottom-color: var(--erd-accent-line);
  background-color: color-mix(in srgb, var(--accent) 5%, var(--erd-surface-head));
}
.perk-erd-header:hover {
  background-color: color-mix(in srgb, var(--accent) 8%, var(--erd-surface-head));
  border-color: color-mix(in srgb, var(--accent) 38%, var(--erd-line));
}
.perk-erd-header[data-selected="true"] {
  background-color: var(--erd-accent-mid);
  box-shadow: inset 0 0 0 2px var(--accent);
}
.perk-erd-field {
  display: flex;
  align-items: flex-start;
  gap: 8px;
  padding: var(--erd-py) var(--erd-px);
  border-top: 0;
  cursor: pointer;
  overflow-wrap: anywhere;
  word-break: break-word;
}
.perk-erd-row:last-child .perk-erd-field {
  border-radius: 0 0 var(--erd-radius) var(--erd-radius);
}
.perk-erd-field[data-side="0"] { border-left-color: var(--erd-line); }
.perk-erd-field[data-side="1"] { border-right-color: var(--erd-line); }
.perk-erd-field[data-side-selected="true"]:not([data-selected="true"]) {
  background: color-mix(in srgb, var(--accent) 4%, var(--erd-surface));
}
.perk-erd-field.is-empty { background: color-mix(in srgb, var(--t1) 2%, transparent); }
.perk-erd-field:hover,
.perk-erd-row:hover .perk-erd-field,
.perk-erd-row:hover .perk-erd-field.is-empty { background: var(--erd-accent-soft); }
.perk-erd-row[data-selected="true"] .perk-erd-field {
  background: color-mix(in srgb, var(--accent) 8%, var(--erd-surface));
}
.perk-erd-row .perk-erd-field[data-selected="true"] {
  background: var(--erd-accent-mid);
  box-shadow: inset 0 0 0 2px var(--accent);
}
.perk-erd-row:hover .perk-erd-field[data-selected="true"] {
  background: color-mix(in srgb, var(--accent) 18%, transparent);
}
.perk-erd-ord {
  flex: none;
  min-width: 1.9em;
  padding-top: 1px;
  color: var(--ink3);
  font-family: var(--mono);
  font-size: calc(var(--erd-fs-sm) * 0.95);
  font-variant-numeric: tabular-nums;
  text-align: right;
}
.perk-erd-body {
  display: flex;
  flex: 1 1 auto;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.perk-erd-headline {
  display: flex;
  align-items: flex-start;
  gap: 6px;
  min-width: 0;
}
.perk-erd-name {
  flex: 1 1 auto;
  min-width: 0;
  font-weight: 600;
  overflow-wrap: anywhere;
  word-break: break-word;
}
.perk-erd-type {
  color: var(--ink3);
  font-family: var(--mono);
  font-size: var(--erd-fs-sm);
  overflow-wrap: anywhere;
  word-break: break-word;
}
.perk-erd-badge {
  flex: none;
  padding: 1px 5px;
  border: 1px solid var(--erd-line);
  border-radius: 4px;
  background: color-mix(in srgb, var(--t1) 5%, transparent);
  color: var(--ink3);
  font-family: var(--mono);
  font-size: calc(var(--erd-fs-sm) * 0.9);
  font-weight: 600;
  line-height: 1.25;
  letter-spacing: 0.02em;
  white-space: nowrap;
}
.perk-erd-badge.is-pk {
  border-color: color-mix(in srgb, var(--accent) 45%, transparent);
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  color: var(--accent);
}
.perk-erd-badge.is-fk {
  border-color: color-mix(in srgb, var(--accent) 30%, var(--erd-line));
  background: color-mix(in srgb, var(--accent) 7%, transparent);
  color: color-mix(in srgb, var(--accent) 75%, var(--t1));
}
.perk-erd-badge.is-uq {
  border-color: color-mix(in srgb, var(--ink3) 40%, var(--erd-line));
  color: var(--t1);
}
.perk-erd-badge.is-ordinal { font-variant-numeric: tabular-nums; }
.perk-erd-empty {
  color: var(--ink3);
  opacity: 0.55;
}
.perk-erd-connector {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 3px;
  min-width: 0;
  padding: 0 2px;
  border-radius: 6px;
  pointer-events: none;
  transition: background-color 0.12s ease;
}
.perk-erd-connector::before,
.perk-erd-connector::after {
  content: "";
  flex: 1 1 0;
  min-width: 2px;
  height: 1px;
  background: var(--erd-line);
  transition: background-color 0.12s ease, border-color 0.12s ease;
}
.perk-erd-connector.is-unlinked::before,
.perk-erd-connector.is-unlinked::after {
  height: 0;
  border-top: 1px dashed var(--erd-line);
  background: none;
}
.perk-erd-arrow {
  flex: none;
  color: var(--ink3);
  font-size: calc(var(--erd-fs) * 1.05);
  line-height: 1;
}
.perk-erd-connector.is-unlinked .perk-erd-arrow { opacity: 0.55; }
.perk-erd-headconnector::before,
.perk-erd-headconnector::after { display: none; }
.perk-erd-row:hover .perk-erd-connector {
  background: color-mix(in srgb, var(--accent) 5%, transparent);
}
.perk-erd-row:hover .perk-erd-connector::before,
.perk-erd-row:hover .perk-erd-connector::after { background: var(--erd-accent-line); }
.perk-erd-row:hover .perk-erd-connector.is-unlinked::before,
.perk-erd-row:hover .perk-erd-connector.is-unlinked::after {
  border-top-color: var(--erd-accent-line);
  background: none;
}
.perk-erd-row:hover .perk-erd-arrow { color: var(--accent); }
.perk-erd-row[data-selected="true"] .perk-erd-connector::before,
.perk-erd-row[data-selected="true"] .perk-erd-connector::after { background: var(--erd-accent-line); }
.perk-erd-row[data-selected="true"] .perk-erd-connector.is-unlinked::before,
.perk-erd-row[data-selected="true"] .perk-erd-connector.is-unlinked::after {
  border-top-color: var(--erd-accent-line);
  background: none;
}
.perk-erd-row[data-selected="true"] .perk-erd-arrow { color: var(--accent); }
[data-role="perk-erd"][data-narrow="true"] .perk-erd-flag { display: none; }
[data-role="perk-erd"][data-narrow="true"] .perk-erd-header { gap: 5px; }
[data-role="perk-erd"][data-narrow="true"] .perk-erd-field { gap: 6px; }
[data-role="perk-erd"][data-narrow="true"] .perk-erd-ord { min-width: 1.4em; }
[data-role="perk-erd"][data-narrow="true"] .perk-erd-connector { gap: 1px; padding: 0; }
@media (max-width: 720px) {
  [data-role="perk-erd"] {
    --erd-gap: calc(var(--erd-fs) * 1.9);
    --erd-px: calc(var(--erd-fs) * 0.58);
    --erd-py: calc(var(--erd-fs) * 0.42);
    --erd-radius: calc(var(--erd-fs) * 0.8);
  }
}
`

// diagramCards renders a pair of table or index cards. Rows align one mapping
// field on the left with its partner on the right, joined by the connector
// column; the header row uses row -1 for its selection actions.
func diagramCards(p diagramPair, selectedSide, selectedRow, zoom int, narrow bool) tern.Element {
	zoomAttr := "normal"
	switch {
	case zoom < 0:
		zoomAttr = "compact"
	case zoom > 0:
		zoomAttr = "large"
	}
	rootAttrs := map[string]any{
		"data-zoom":          zoomAttr,
		"data-narrow":        strconv.FormatBool(narrow),
		"data-selected-side": "-1",
	}
	if selectedSide == 0 || selectedSide == 1 {
		rootAttrs["data-selected-side"] = strconv.Itoa(selectedSide)
	}

	badgeClass := func(badge string) string {
		upper := strings.ToUpper(strings.TrimSpace(badge))
		switch {
		case strings.Contains(upper, "PK"):
			return "perk-erd-badge is-pk"
		case strings.Contains(upper, "FK"):
			return "perk-erd-badge is-fk"
		case strings.Contains(upper, "UQ"), strings.Contains(upper, "UNI"):
			return "perk-erd-badge is-uq"
		case upper != "" && strings.Trim(upper, "0123456789") == "":
			return "perk-erd-badge is-ordinal"
		default:
			return "perk-erd-badge"
		}
	}

	headerCell := func(side int, label string, current bool) el.Div {
		if label == "" {
			if side == 0 {
				label = "Left"
			} else {
				label = "Right"
			}
		}
		sideSelected := selectedSide == side
		selected := sideSelected && selectedRow == -1
		class := "perk-erd-card perk-erd-header"
		if current {
			class += " is-current"
		}
		if sideSelected {
			class += " is-side-selected"
		}
		if selected {
			class += " is-selected"
		}
		parts := tern.Nodes{}
		if current {
			parts = append(parts, el.Span{Class: "perk-erd-current-dot", Attrs: map[string]any{"aria-hidden": "true"}})
		}
		parts = append(parts, el.Span{Class: "perk-erd-title", Text: label})
		if current {
			parts = append(parts, el.Span{Class: "perk-erd-flag", Text: "current"})
		}
		return el.Div{
			Common: ui.Common{
				Aria: label,
				Actions: &ui.Actions{
					Click:    fmt.Sprintf("erd-pick-%d-%d", side, -1),
					DblClick: fmt.Sprintf("erd-open-%d-%d", side, -1),
				},
			},
			Class: class,
			Attrs: map[string]any{
				"data-side":          strconv.Itoa(side),
				"data-row":           "-1",
				"data-current":       strconv.FormatBool(current),
				"data-side-selected": strconv.FormatBool(sideSelected),
				"data-selected":      strconv.FormatBool(selected),
				"aria-selected":      selected,
			},
			Children: parts,
		}
	}

	fieldCell := func(side, row int, field diagramField, linked bool) el.Div {
		sideSelected := selectedSide == side
		selected := sideSelected && selectedRow == row
		empty := field.Name == "" && field.Type == "" && field.Badge == ""
		class := "perk-erd-card perk-erd-field"
		if empty {
			class += " is-empty"
		}
		if sideSelected {
			class += " is-side-selected"
		}
		if selected {
			class += " is-selected"
		}
		body := tern.Nodes{}
		if empty {
			body = append(body, el.Span{Class: "perk-erd-empty", Text: "—"})
		} else {
			headline := tern.Nodes{}
			name := field.Name
			if name == "" {
				name = "—"
			}
			headline = append(headline, el.Span{Class: "perk-erd-name", Text: name})
			if field.Badge != "" {
				headline = append(headline, el.Span{Class: badgeClass(field.Badge), Text: field.Badge})
			}
			body = append(body, el.Div{Class: "perk-erd-headline", Children: headline})
			if field.Type != "" {
				body = append(body, el.Span{Class: "perk-erd-type", Text: field.Type})
			}
		}
		return el.Div{
			Common: ui.Common{
				Actions: &ui.Actions{
					Click:    fmt.Sprintf("erd-pick-%d-%d", side, row),
					DblClick: fmt.Sprintf("erd-open-%d-%d", side, row),
				},
			},
			Class: class,
			Attrs: map[string]any{
				"data-side":          strconv.Itoa(side),
				"data-row":           strconv.Itoa(row),
				"data-linked":        strconv.FormatBool(linked),
				"data-side-selected": strconv.FormatBool(sideSelected),
				"data-selected":      strconv.FormatBool(selected),
				"aria-selected":      selected,
			},
			Children: func() tern.Nodes {
				parts := tern.Nodes{}
				if !empty {
					parts = append(parts, el.Span{Class: "perk-erd-ord", Text: fmt.Sprintf("%02d", row+1)})
				}
				parts = append(parts, el.Div{Class: "perk-erd-body", Children: body})
				return parts
			}(),
		}
	}

	root := el.Div{
		Common: ui.Common{Role: "perk-erd"},
		Class:  "perk-erd",
		Attrs:  rootAttrs,
	}
	if p.Caption != "" {
		root.Children = append(root.Children, el.Div{
			Class:    "perk-erd-caption",
			Children: tern.Nodes{el.Span{Class: "perk-erd-caption-text", Text: p.Caption}},
		})
	}

	grid := el.Div{Class: "perk-erd-grid"}
	headConnector := el.Div{
		Class:    "perk-erd-connector perk-erd-headconnector",
		Children: tern.Nodes{el.Span{Class: "perk-erd-arrow", Text: "→"}},
	}
	grid.Children = append(grid.Children, el.Div{
		Class: "perk-erd-headrow",
		Children: tern.Nodes{
			headerCell(0, p.Left, p.LeftCurrent),
			headConnector,
			headerCell(1, p.Right, p.RightCurrent),
		},
	})

	for i, line := range p.Rows {
		rowSelected := (selectedSide == 0 || selectedSide == 1) && selectedRow == i
		rowClass := "perk-erd-row"
		if rowSelected {
			rowClass += " is-selected"
		}
		connectorClass := "perk-erd-connector"
		glyph := "→"
		if !line.Linked {
			rowClass += " is-unlinked"
			connectorClass += " is-unlinked"
			glyph = "·"
		}
		grid.Children = append(grid.Children, el.Div{
			Class: rowClass,
			Attrs: map[string]any{
				"data-row":      strconv.Itoa(i),
				"data-linked":   strconv.FormatBool(line.Linked),
				"data-selected": strconv.FormatBool(rowSelected),
			},
			Children: tern.Nodes{
				fieldCell(0, i, line.Left, line.Linked),
				el.Div{
					Class:    connectorClass,
					Children: tern.Nodes{el.Span{Class: "perk-erd-arrow", Text: glyph}},
				},
				fieldCell(1, i, line.Right, line.Linked),
			},
		})
	}
	root.Children = append(root.Children, grid)
	return root
}
