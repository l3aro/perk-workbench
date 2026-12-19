package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/l3aro/perk-workbench/internal/core"
	"github.com/l3aro/perk-workbench/internal/database"
	"github.com/l3aro/perk-workbench/internal/lineage"
	"github.com/l3aro/perk-workbench/internal/schemadiff"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/connection"
	"github.com/l3aro/perk-workbench/internal/workbench/profile"
	"github.com/l3aro/perk-workbench/internal/workbench/uikit"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
	"github.com/l3aro/perk-workbench/third_party/huh"
)

// schemaDiffForm picks the other saved connection to compare against the
// active one.
type schemaDiffForm struct {
	form      *huh.Form
	profileID string
	profiles  map[string]profile.Profile
}

// sshTunnelHandle and schemaDiffDoneMsg complete the asynchronous compare.
type schemaDiffDoneMsg struct {
	otherName string
	report    schemadiff.Report
	err       error
}

// openTextViewer displays read-only multi-line text in the shared scrollable
// cell-viewer overlay. The title is prefixed by the viewer chrome.
func (m *Model) openTextViewer(title, content string) tea.Cmd {
	m.browse.component.CellViewer = uikit.NewCellViewer(title, content, max(m.layout.width-8, 1), max(m.layout.height-10, 1))
	return nil
}

// schemaObjectLabel renders a compact human label for one schema object.
func schemaObjectLabel(object sharedsql.SchemaObject) string {
	name := object.Name
	if object.Database != "" && !strings.Contains(name, ".") {
		name = object.Database + "." + name
	}
	if object.Type == "" {
		return name
	}
	return object.Type + " " + name
}

// openDefinitionViewer shows the stored SQL source of a view, trigger,
// routine, or sequence.
func (m *Model) openDefinitionViewer(object sharedsql.SchemaObject) tea.Cmd {
	if strings.TrimSpace(object.Definition) == "" {
		m.setStatus("no definition available for " + safeText(object.Name))
		return nil
	}
	return m.openTextViewer("definition — "+schemaObjectLabel(object), object.Definition)
}

// openDefinitionInEditor loads the object's SQL source into the query editor
// for review and editing. Nothing executes until the user runs it.
func (m Model) openDefinitionInEditor(object sharedsql.SchemaObject) (tea.Model, tea.Cmd) {
	if strings.TrimSpace(object.Definition) == "" {
		m.setStatus("no definition available for " + safeText(object.Name))
		return m, nil
	}
	m.queryLog.editor.setValue(object.Definition)
	m.Focus, m.Tab = focusWorkspace, tabQuery
	m.blurTables()
	m.queryLog.editorValidity = sqlValidityPending
	return m, tea.Batch(beginInsert(m.overlay.formMode, m.queryLog.editor), m.scheduleSQLValidation())
}

// schemaObjectByRef finds the loaded schema object matching the menu
// reference (database + qualified table/object name).
func (m Model) schemaObjectByRef(database, table string) (sharedsql.SchemaObject, bool) {
	for _, object := range m.schema.component.Objects {
		if object.Name != table {
			continue
		}
		if database != "" && object.Database != database {
			continue
		}
		return object, true
	}
	return sharedsql.SchemaObject{}, false
}

// openLineageViewer analyzes dependencies of the selected table or column
// through the loaded view/trigger/routine definitions.
func (m *Model) openLineageViewer() tea.Cmd {
	table := m.SelectedTable
	if table == "" || m.WorkspaceTarget.Kind != core.WorkspaceTable {
		m.setStatus("select a table to trace lineage")
		return nil
	}
	columns := make([]string, 0, len(m.schema.component.Structure.Columns))
	for _, column := range m.schema.component.Structure.Columns {
		columns = append(columns, column.Name)
	}
	targetColumn := ""
	if m.Tab == tabStructure {
		if column := m.schema.component.SelectedColumn(); column != nil {
			targetColumn = column.Name
		}
	}
	report := lineage.Analyze(m.schema.component.Objects, table, columns, targetColumn)
	title := "lineage — " + table
	if targetColumn != "" {
		title += "." + targetColumn
	}
	return m.openTextViewer(title, strings.Join(report.Lines, "\n"))
}

// openSchemaDiffForm opens the saved-profile picker for schema comparison.
func (m *Model) openSchemaDiffForm() tea.Cmd {
	profiles := m.connection.component.Profiles
	options := make([]huh.Option[string], 0, len(profiles))
	byID := make(map[string]profile.Profile, len(profiles))
	for _, saved := range profiles {
		if saved.ID != "" && saved.ID == m.profileID {
			continue
		}
		label := saved.Name
		if label == "" {
			label = schemaDiffProfileLabel(saved)
		}
		if saved.Driver != "" {
			label += " (" + string(saved.Driver) + ")"
		}
		byID[saved.ID] = saved
		options = append(options, huh.NewOption(label, saved.ID))
	}
	if len(options) == 0 {
		m.setStatus("save another connection profile to compare schemas")
		return nil
	}
	diffForm := &schemaDiffForm{profileID: options[0].Value, profiles: byID}
	width := max(min(m.layout.tableViewportWidth, 72), 40)
	diffForm.form = newForm(huh.NewGroup(
		huh.NewSelect[string]().Key("profile").Title("Compare schema with").Options(options...).Value(&diffForm.profileID),
	)).WithShowHelp(width >= 40).WithWidth(width)
	m.overlay.schemaDiff = diffForm
	return diffForm.form.Init()
}

func schemaDiffProfileLabel(saved profile.Profile) string {
	if saved.Target != "" && saved.Driver != profile.DriverSQLite {
		return saved.Target
	}
	return string(saved.Driver)
}

// updateSchemaDiff routes the diff profile form.
func (m Model) updateSchemaDiff(message tea.Msg) (tea.Model, tea.Cmd) {
	diffForm := m.overlay.schemaDiff
	if diffForm == nil {
		return m, nil
	}
	if keyPress, ok := message.(tea.KeyPressMsg); ok && keyPress.Key().Code == tea.KeyEscape {
		m.overlay.schemaDiff = nil
		return m, nil
	}
	model, command := diffForm.form.Update(message)
	diffForm.form = model.(*huh.Form)
	if diffForm.form.State != huh.StateCompleted {
		return m, command
	}
	other, ok := diffForm.profiles[diffForm.profileID]
	m.overlay.schemaDiff = nil
	if !ok {
		m.setStatus("connection profile not found")
		return m, nil
	}
	if m.Database == nil {
		m.setStatus("connect to a database before comparing schemas")
		return m, nil
	}
	pluginID, target, plan, err := profileOpenSetup(other)
	if err != nil {
		m.setStatus(safeText("schema diff: " + err.Error()))
		return m, nil
	}
	currentProduct := m.databaseInfo.Product
	currentService := m.Database
	currentObjects := append([]sharedsql.SchemaObject(nil), m.schema.component.Objects...)
	currentDatabase := ""
	if currentProduct == "MySQL" {
		currentDatabase = strings.TrimSpace(m.connection.component.Form.Values.Target)
	}
	otherDatabase := ""
	if other.Driver == profile.DriverMySQL {
		otherDatabase = strings.TrimSpace(other.Target)
	}
	openDatabase := m.openDatabase
	appContext := m.appContext
	m.setStatus("comparing schema with " + safeText(other.Name))
	return m, func() tea.Msg {
		ctx, cancel := context.WithTimeout(appContext, 30*time.Second)
		defer cancel()
		left, err := buildSchemaSnapshot(ctx, currentService, currentProduct, currentObjects, currentDatabase)
		if err != nil {
			return schemaDiffDoneMsg{otherName: other.Name, err: fmt.Errorf("current schema: %w", err)}
		}
		opened, tunnel, err := openWithTunnelPlan(ctx, openDatabase, pluginID, target, plan)
		if err != nil {
			return schemaDiffDoneMsg{otherName: other.Name, err: err}
		}
		defer func() {
			if opened.Service != nil {
				_ = opened.Service.Close()
			}
			if tunnel != nil {
				tunnel.Close()
			}
		}()
		right, err := buildSchemaSnapshot(ctx, opened.Service, opened.Info.Product, opened.Objects, otherDatabase)
		if err != nil {
			return schemaDiffDoneMsg{otherName: other.Name, err: fmt.Errorf("%s schema: %w", other.Name, err)}
		}
		report := schemadiff.Diff(left, right)
		return schemaDiffDoneMsg{otherName: other.Name, report: report}
	}
}

// profileOpenSetup builds the opener plugin, full target, and SSH tunnel plan
// for one saved connection profile.
func profileOpenSetup(saved profile.Profile) (string, string, *tunnelPlan, error) {
	pluginID := strings.TrimSpace(saved.Plugin)
	candidate := connection.New()
	candidate.LoadValues(saved)
	if pluginID == "" {
		if candidates := database.PluginsByDriver(string(saved.Driver)); len(candidates) == 1 {
			pluginID = candidates[0].PluginID
			candidate.Form.Values.Plugin = pluginID
			candidate.Form.Values.Driver = connection.Driver(candidates[0].Driver)
		}
	}
	if pluginID == "" {
		return "", "", nil, fmt.Errorf("profile %q has no selected plugin", saved.Name)
	}
	target := candidate.ConnectionTarget()
	plan, err := tunnelPlanForConnectionForm(candidate.Form)
	if err != nil {
		return "", "", nil, err
	}
	return pluginID, target, plan, nil
}

// buildSchemaSnapshot collects the object list and per-table metadata used
// by the schema diff engine.
func buildSchemaSnapshot(ctx context.Context, service sharedsql.Service, product string, objects []sharedsql.SchemaObject, databaseFilter string) (schemadiff.Snapshot, error) {
	snapshot := schemadiff.Snapshot{
		Tables:      map[string][]sharedsql.ColumnInfo{},
		Indexes:     map[string][]sharedsql.IndexInfo{},
		ForeignKeys: map[string][]sharedsql.ForeignKeyInfo{},
	}
	for _, object := range objects {
		objectType := strings.ToLower(object.Type)
		if objectType == "database" || objectType == "schema" {
			continue
		}
		if databaseFilter != "" && product == "MySQL" && object.Database != databaseFilter {
			continue
		}
		snapshot.Objects = append(snapshot.Objects, object)
		if product == "MongoDB" {
			continue
		}
		if objectType != "table" && objectType != "view" {
			continue
		}
		qualified := object.Name
		if product == "MySQL" {
			qualified = object.Database + "." + object.Name
		}
		if err := ctx.Err(); err != nil {
			return schemadiff.Snapshot{}, err
		}
		columns, err := service.TableInfo(ctx, qualified)
		if err != nil {
			return schemadiff.Snapshot{}, fmt.Errorf("table %s: %w", qualified, err)
		}
		snapshot.Tables[object.Name] = columns
		if objectType != "table" {
			continue
		}
		indexes, err := service.ListIndexes(ctx, qualified)
		if err != nil {
			return schemadiff.Snapshot{}, fmt.Errorf("indexes for %s: %w", qualified, err)
		}
		snapshot.Indexes[object.Name] = indexes
		keys, err := service.ListForeignKeys(ctx, qualified)
		if err != nil {
			return schemadiff.Snapshot{}, fmt.Errorf("foreign keys for %s: %w", qualified, err)
		}
		snapshot.ForeignKeys[object.Name] = keys
	}
	return snapshot, nil
}

// updateSchemaDiffDone displays the computed report.
func (m Model) updateSchemaDiffDone(message schemaDiffDoneMsg) (tea.Model, tea.Cmd) {
	if message.err != nil {
		m.setStatus(safeText("schema diff failed: " + message.err.Error()))
		return m, nil
	}
	content := message.report.String()
	if !message.report.Empty() {
		content = fmt.Sprintf("+%d added · -%d removed · ~%d changed\n\n%s", message.report.Added, message.report.Removed, message.report.Changed, content)
	}
	cmd := m.openTextViewer("schema diff — current vs "+message.otherName, content)
	return m, cmd
}
