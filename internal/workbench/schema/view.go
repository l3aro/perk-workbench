package schema

import (
	"strings"

	uv "github.com/charmbracelet/ultraviolet"
	"github.com/l3aro/perk-workbench/internal/chrome"
	"github.com/l3aro/perk-workbench/internal/core"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
	"github.com/l3aro/perk-workbench/third_party/huh"
)

// View renders the schema pane body: the persistent filter row above the
// schema list. The row is omitted when the pane is too narrow to show it.
func (m Model) View(layout uikit.Layout) string {
	if row := m.FilterRow(layout); row != "" {
		return row + "\n" + m.List.View()
	}
	return m.List.View()
}

// Draw renders nothing: the schema pane is a lipgloss pane; its overlays
// (confirmations, context menus) are drawn by the root from the shared
// uikit dialogs. The contract mirrors the other feature components.
func (m Model) Draw(canvas uv.ScreenBuffer, layout uikit.Layout) {}

// Resize refits the schema list and filter to the pane geometry. The
// equations mirror the root layout pass exactly: the list spans the pane
// body below the filter box (3 rows when the pane is wide enough).
func (m *Model) Resize(layout uikit.Layout) {
	contentHeight := max(layout.Height-4, 0)
	schemaListHeight := max(contentHeight-2, 0)
	if m.FilterShown(layout) {
		// The filter box takes 3 rows; the list must yield two of its own.
		schemaListHeight = max(schemaListHeight-2, 0)
	}
	// The pane body content is two cells narrower than the pane (border +
	// padding each side); sizing the list wider wraps every full-width row
	// onto a second line inside the bordered pane.
	m.List.SetSize(max(layout.ViewportWidth-6, 0), schemaListHeight)
	m.Filter.SetWidth(max(layout.ViewportWidth-6, 0))
}

// ResizeTables fits the structure, index, and foreign-key tables to the
// workspace viewport. The height equation is preserved from the root layout
// pass: the tab tables yield one row to the blank line that separates their
// status line from the mode/tab-hint footer.
func (m *Model) ResizeTables(width, height int) {
	uikit.ResizeResultsTable(&m.Structure.Table, width, height)
	uikit.ResizeResultsTable(&m.Structure.Indexes, width, height)
	uikit.ResizeResultsTable(&m.Structure.ForeignKeys, width, height)
}

// RefreshTheme re-applies the shared theme styles to the schema list and
// any open schema forms after the root switches the palette. The root calls
// it from its theme apply path, matching the pre-refactor list re-theming.
func (m *Model) RefreshTheme() {
	resetSchemaThemeStyles()
	m.List.SetDelegate(newSchemaItemDelegate())
	applyListTheme(&m.List)
	for _, form := range []*huh.Form{
		m.Structure.ColumnForm.Form,
		m.Structure.IndexForm.Form,
		m.Structure.ForeignKeyForm.Form,
	} {
		if form != nil {
			form.WithTheme(uikit.FormTheme)
		}
	}
}

// FilterRow renders the schema sidebar's filter input, omitted when the
// pane is too narrow to show it.
func (m Model) FilterRow(layout uikit.Layout) string {
	if !m.FilterShown(layout) {
		return ""
	}
	return uikit.FilterInputRow(m.Filter, max(layout.ViewportWidth-4, 0))
}

// StructureView renders the structure tab: the column form when active,
// otherwise the columns table with its filter status line.
func (m Model) StructureView(layout uikit.Layout, offset int) string {
	if m.Structure.ColumnForm.Active() {
		return viewportSlice(m.Structure.ColumnForm.View(), m.Structure.ColumnForm.ScrollOffset, layout)
	}
	return uikit.TableViewportViewWithAlignment(m.Structure.Table, nil, offset, layout.ViewportWidth, -1) + "\n" + chrome.PaneStatus(m.TableFilterStatus(core.TabStructure), "", layout.ViewportWidth)
}

// IndexesView renders the indexes tab: the index form when active, the
// indexes diagram when toggled, otherwise the indexes table with its
// filter status line.
func (m Model) IndexesView(layout uikit.Layout, offset int, snapshot Snapshot) string {
	if m.Structure.IndexForm.Active() {
		return viewportSlice(m.Structure.IndexForm.View(), m.Structure.IndexForm.ScrollOffset, layout)
	}
	if m.Structure.IndexDiagram {
		return m.IndexDiagramView(layout, snapshot)
	}
	return uikit.TableViewportViewWithAlignment(m.Structure.Indexes, nil, offset, layout.ViewportWidth, -1) + "\n" + chrome.PaneStatus(m.TableFilterStatus(core.TabIndexes), "", layout.ViewportWidth)
}

// ForeignKeysView renders the foreign-keys tab: the foreign-key form when
// active, the relationship diagram when toggled, otherwise the foreign-keys
// table with its filter status line.
func (m Model) ForeignKeysView(layout uikit.Layout, offset int, snapshot Snapshot) string {
	if m.Structure.ForeignKeyForm.Active() {
		return viewportSlice(m.Structure.ForeignKeyForm.View(), m.Structure.ForeignKeyForm.ScrollOffset, layout)
	}
	if m.Structure.RelationshipDiagram {
		return m.RelationshipView(layout, snapshot)
	}
	return uikit.TableViewportViewWithAlignment(m.Structure.ForeignKeys, nil, offset, layout.ViewportWidth, -1) + "\n" + chrome.PaneStatus(m.TableFilterStatus(core.TabForeignKeys), "", layout.ViewportWidth)
}

// viewportSlice clips a form view to the pane body height at the given
// scroll offset, matching the root formViewport helper.
func viewportSlice(view string, offset int, layout uikit.Layout) string {
	height := layout.PaneHeight
	lines := strings.Split(view, "\n")
	if len(lines) <= height {
		return view
	}
	offset = min(max(offset, 0), len(lines)-height)
	return strings.Join(lines[offset:offset+height], "\n")
}
