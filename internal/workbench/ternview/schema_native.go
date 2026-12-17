package ternview

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// SchemaChangeRequest is one native schema mutation executed by the host.
// Statement-based actions (table, database and schema DDL) carry the SQL;
// the remaining actions carry typed values and run through the driver's
// schema methods.
type SchemaChangeRequest struct {
	Action    string
	Item      SchemaItem
	Database  string
	Name      string
	Previous  string
	Statement string

	Column     *sharedsql.ColumnChange
	ColumnDef  *sharedsql.ColumnDef
	Index      *sharedsql.IndexChange
	ForeignKey *sharedsql.ForeignKeyChange
}

// SchemaChangeResult reports one executed schema mutation.
type SchemaChangeResult struct {
	Err       error
	Statement string
	Status    string
}

// SchemaChangeFunc executes one confirmed native schema mutation.
type SchemaChangeFunc func(context.Context, SchemaChangeRequest) SchemaChangeResult

// schemaChoiceKind is a picker over one inspection section.
type schemaChoiceKind string

const (
	choiceEditColumn schemaChoiceKind = "edit-column"
	choiceDropColumn schemaChoiceKind = "drop-column"
	choiceEditIndex  schemaChoiceKind = "edit-index"
	choiceDropIndex  schemaChoiceKind = "drop-index"
	choiceEditFK     schemaChoiceKind = "edit-fk"
	choiceDropFK     schemaChoiceKind = "drop-fk"
)

// schemaChoiceState is the modal list that picks the column, index or
// foreign key a form edits or drops.
type schemaChoiceState struct {
	kind    schemaChoiceKind
	title   string
	meta    string
	item    SchemaItem
	labels  []string
	columns []SchemaColumn
	indexes []SchemaIndex
	keys    []SchemaForeignKey
	cursor  int
}

// schemaPlan is the validated outcome of the open schema form.
type schemaPlan struct {
	// display is the confirmation line, a statement or a human summary.
	display     string
	destructive bool
	request     SchemaChangeRequest
}

func schemaFormDestructive(kind string) bool {
	switch kind {
	case "drop-table", "drop-database", "drop-schema", "drop-column", "drop-index", "drop-fk":
		return true
	}
	return false
}

func (v *viewer) schemaEditing() bool {
	return v.snapshot.SchemaChange != nil && !v.snapshot.ReadOnly
}

func (v *viewer) supportsCreateDatabase() bool {
	return v.snapshot.Product == "MySQL" || v.snapshot.Product == "PostgreSQL"
}

func (v *viewer) supportsSchemas() bool { return v.snapshot.Product == "PostgreSQL" }

// schemaCanCreateTable reports whether the selected item names a target
// for CREATE TABLE. PostgreSQL tables live in a schema, so a database root
// supplies no qualifier; MySQL and SQLite create tables in the database.
func (v *viewer) schemaCanCreateTable(item SchemaItem) bool {
	return !strings.EqualFold(item.Kind, "database") || !v.supportsSchemas()
}

// schemaTableTarget is the qualified table name used by the driver schema
// methods, matching the TUI's naming rules.
func (v *viewer) schemaTableTarget(item SchemaItem) string {
	if v.snapshot.Product == "MySQL" && item.Database != "" {
		return item.Database + "." + item.Name
	}
	return item.Name
}

func (v *viewer) schemaQuoteIdentifier() (func(string) string, error) {
	if v.snapshot.QuoteIdentifier == nil {
		return nil, errors.New("schema editing is unavailable")
	}
	return v.snapshot.QuoteIdentifier, nil
}

func (v *viewer) schemaQuoteTable() (string, error) {
	if v.snapshot.QuoteTable == nil {
		return "", errors.New("schema editing is unavailable")
	}
	return v.snapshot.QuoteTable(v.schemaForm.table), nil
}

// indexKindValue maps the segmented control to the typed index change.
func schemaIndexChange(name, columns, kind string) (sharedsql.IndexChange, error) {
	parts := strings.Split(columns, ",")
	for i, part := range parts {
		parts[i] = strings.TrimSpace(part)
	}
	change := sharedsql.IndexChange{Name: strings.TrimSpace(name), Columns: parts}
	switch kind {
	case "unique":
		change.Unique = true
	case "primary":
		change.Name, change.PrimaryKey = "PRIMARY", true
	}
	return change, sharedsql.ValidateIndexChange(change)
}

func schemaForeignKeyChange(columns, referenceTable, referenceColumns, onDelete, onUpdate string) (sharedsql.ForeignKeyChange, error) {
	split := func(value string) []string {
		parts := strings.Split(value, ",")
		for i, part := range parts {
			parts[i] = strings.TrimSpace(part)
		}
		return parts
	}
	change := sharedsql.ForeignKeyChange{
		Columns:          split(columns),
		ReferenceTable:   strings.TrimSpace(referenceTable),
		ReferenceColumns: split(referenceColumns),
		OnDelete:         strings.ToUpper(strings.TrimSpace(onDelete)),
		OnUpdate:         strings.ToUpper(strings.TrimSpace(onUpdate)),
	}
	if change.OnDelete == "" {
		change.OnDelete = "NO ACTION"
	}
	if change.OnUpdate == "" {
		change.OnUpdate = "NO ACTION"
	}
	return change, sharedsql.ValidateForeignKeyChange(change)
}

func schemaFormColumnChange(form *schemaForm) (sharedsql.ColumnChange, error) {
	value := func(index int) string {
		if index < 0 || index >= len(form.values) {
			return ""
		}
		return strings.TrimSpace(form.values[index])
	}
	name, columnType := value(0), value(1)
	if name == "" {
		name = form.previous
	}
	change := sharedsql.ColumnChange{PreviousName: form.previous, Name: name, Type: columnType, Nullable: form.nullable}
	if fallback := value(2); fallback != "" {
		change.DefaultValue = &fallback
	}
	if attributes := value(3); attributes != "" {
		change.Attributes = &attributes
	}
	return change, sharedsql.ValidateColumnChange(change)
}

func schemaFormColumnDef(form *schemaForm) (sharedsql.ColumnDef, error) {
	value := func(index int) string {
		if index < 0 || index >= len(form.values) {
			return ""
		}
		return strings.TrimSpace(form.values[index])
	}
	def := sharedsql.ColumnDef{Name: value(0), Type: value(1), Nullable: form.nullable}
	if fallback := value(2); fallback != "" {
		def.DefaultValue = &fallback
	}
	if attributes := value(3); attributes != "" {
		def.Attributes = &attributes
	}
	return def, sharedsql.ValidateColumnDef(def)
}

// schemaFormPlan validates the open form and builds its request. Service
// actions carry typed values; statement actions carry the SQL to execute.
func (v *viewer) schemaFormPlan() (schemaPlan, error) {
	form := v.schemaForm
	if form == nil {
		return schemaPlan{}, errors.New("schema form is closed")
	}
	if !v.schemaEditing() {
		return schemaPlan{}, errors.New("connection is read-only")
	}
	value := func(index int) string {
		if index < 0 || index >= len(form.values) {
			return ""
		}
		return strings.TrimSpace(form.values[index])
	}
	item := form.table
	base := SchemaChangeRequest{Action: form.kind, Item: item, Previous: form.previous}
	plan := schemaPlan{request: base}
	quote, err := v.schemaQuoteIdentifier()
	if err != nil {
		return schemaPlan{}, err
	}
	switch form.kind {
	case "create-table":
		name := value(0)
		if name == "" {
			return schemaPlan{}, errors.New("table name is required")
		}
		target := name
		kind := strings.ToLower(item.Kind)
		switch {
		case kind == "database" || kind == "schema":
			if item.Name != "" {
				target = item.Name + "." + name
			}
		case kind == "table":
			qualifier := ""
			switch v.snapshot.Product {
			case "MySQL":
				qualifier = item.Database
			case "PostgreSQL":
				if schema, _, found := strings.Cut(item.Name, "."); found {
					qualifier = schema
				}
			}
			if qualifier != "" {
				target = qualifier + "." + name
			}
		}
		plan.display = "CREATE TABLE " + quoteQualified(quote, target) + " (id INTEGER PRIMARY KEY)"
		plan.request.Statement = plan.display
		return plan, nil
	case "rename-table", "drop-table":
		table, err := v.schemaQuoteTable()
		if err != nil {
			return schemaPlan{}, err
		}
		if form.kind == "drop-table" {
			plan.display, plan.destructive = "DROP TABLE "+table, true
			plan.request.Statement = plan.display
			return plan, nil
		}
		name := value(0)
		if name == "" {
			return schemaPlan{}, errors.New("new table name is required")
		}
		target := quote(name)
		if v.snapshot.Product == "MySQL" && item.Database != "" {
			target = quote(item.Database) + "." + quote(name)
		}
		plan.display = "ALTER TABLE " + table + " RENAME TO " + target
		plan.request.Statement = plan.display
		return plan, nil
	case "create-database":
		name := value(0)
		if name == "" {
			return schemaPlan{}, errors.New("database name is required")
		}
		if !v.supportsCreateDatabase() {
			return schemaPlan{}, errors.New("this database cannot create databases")
		}
		plan.display = "CREATE DATABASE " + quote(name)
		plan.request.Statement = plan.display
		return plan, nil
	case "rename-database":
		if !v.supportsSchemas() {
			return schemaPlan{}, errors.New("database rename is only supported by PostgreSQL")
		}
		name := value(0)
		if name == "" {
			return schemaPlan{}, errors.New("new database name is required")
		}
		previous := form.previous
		if previous == "" {
			previous = item.Name
		}
		plan.display = "ALTER DATABASE " + quote(previous) + " RENAME TO " + quote(name)
		plan.request.Statement = plan.display
		return plan, nil
	case "drop-database":
		name := form.previous
		if name == "" {
			name = item.Name
		}
		if name == "" {
			return schemaPlan{}, errors.New("database name is required")
		}
		plan.display, plan.destructive = "DROP DATABASE "+quote(name), true
		plan.request.Statement = plan.display
		return plan, nil
	case "create-schema":
		if !v.supportsSchemas() {
			return schemaPlan{}, errors.New("this database has no schemas")
		}
		name := value(0)
		if name == "" {
			return schemaPlan{}, errors.New("schema name is required")
		}
		plan.display = "CREATE SCHEMA " + quote(name)
		plan.request.Statement = plan.display
		return plan, nil
	case "rename-schema":
		if !v.supportsSchemas() {
			return schemaPlan{}, errors.New("this database has no schemas")
		}
		name := value(0)
		if name == "" {
			return schemaPlan{}, errors.New("new schema name is required")
		}
		previous := form.previous
		if previous == "" {
			previous = item.Name
		}
		plan.display = "ALTER SCHEMA " + quote(previous) + " RENAME TO " + quote(name)
		plan.request.Statement = plan.display
		return plan, nil
	case "drop-schema":
		if !v.supportsSchemas() {
			return schemaPlan{}, errors.New("this database has no schemas")
		}
		name := form.previous
		if name == "" {
			name = item.Name
		}
		plan.display, plan.destructive = "DROP SCHEMA "+quote(name)+" RESTRICT", true
		plan.request.Statement = plan.display
		return plan, nil
	case "add-column":
		def, err := schemaFormColumnDef(form)
		if err != nil {
			return schemaPlan{}, err
		}
		plan.request.Action = "add-column"
		plan.request.ColumnDef = &def
		table, _ := v.schemaQuoteTable()
		plan.display = "ALTER TABLE " + table + " ADD COLUMN " + quote(def.Name) + " " + def.Type
		return plan, nil
	case "alter-column":
		if strings.TrimSpace(form.previous) == "" {
			return schemaPlan{}, errors.New("column name is required")
		}
		change, err := schemaFormColumnChange(form)
		if err != nil {
			return schemaPlan{}, err
		}
		plan.request.Action = "alter-column"
		plan.request.Column = &change
		table, _ := v.schemaQuoteTable()
		plan.display = "ALTER TABLE " + table + " ALTER COLUMN " + quote(change.PreviousName) + " TYPE " + change.Type
		return plan, nil
	case "drop-column":
		if strings.TrimSpace(form.previous) == "" {
			return schemaPlan{}, errors.New("select a column to drop")
		}
		table, _ := v.schemaQuoteTable()
		plan.display, plan.destructive = "ALTER TABLE "+table+" DROP COLUMN "+quote(form.previous), true
		plan.request.Action = "drop-column"
		plan.request.Previous = form.previous
		return plan, nil
	case "create-index", "replace-index":
		change, err := schemaIndexChange(value(0), value(1), form.indexKind)
		if err != nil {
			return schemaPlan{}, err
		}
		table, _ := v.schemaQuoteTable()
		kind, _ := v.schemaQuoteIdentifier()
		columns := make([]string, len(change.Columns))
		for i, column := range change.Columns {
			columns[i] = kind(column)
		}
		unique := ""
		if change.Unique {
			unique = "UNIQUE "
		}
		plan.request.Index = &change
		plan.request.Action = form.kind
		plan.display = "CREATE " + unique + "INDEX " + kind(change.Name) + " ON " + table + " (" + strings.Join(columns, ", ") + ")"
		if form.kind == "replace-index" && form.previous != "" && form.previous != change.Name {
			plan.display = "DROP INDEX " + kind(form.previous) + "; " + plan.display
		}
		return plan, nil
	case "drop-index":
		if strings.TrimSpace(form.previous) == "" {
			return schemaPlan{}, errors.New("select an index to drop")
		}
		plan.request.Action = "drop-index"
		plan.request.Previous = form.previous
		if v.snapshot.Product == "MySQL" {
			table, _ := v.schemaQuoteTable()
			plan.display = "DROP INDEX " + quote(form.previous) + " ON " + table
		} else {
			plan.display = "DROP INDEX " + quote(form.previous)
		}
		plan.destructive = true
		return plan, nil
	case "create-fk", "replace-fk":
		change, err := schemaForeignKeyChange(value(0), value(1), value(2), value(3), value(4))
		if err != nil {
			return schemaPlan{}, err
		}
		plan.request.ForeignKey = &change
		plan.request.Action = form.kind
		table, _ := v.schemaQuoteTable()
		plan.display = "ALTER TABLE " + table + " ADD FOREIGN KEY (" + strings.Join(change.Columns, ", ") + ") REFERENCES " + change.ReferenceTable + " (" + strings.Join(change.ReferenceColumns, ", ") + ") ON DELETE " + change.OnDelete + " ON UPDATE " + change.OnUpdate
		if form.kind == "replace-fk" && form.previous != "" {
			plan.display = "DROP CONSTRAINT " + form.previous + "; " + plan.display
		}
		return plan, nil
	case "drop-fk":
		if strings.TrimSpace(form.previous) == "" {
			return schemaPlan{}, errors.New("select a foreign key to drop")
		}
		table, _ := v.schemaQuoteTable()
		plan.request.Action = "drop-fk"
		plan.request.Previous = form.previous
		if v.snapshot.Product == "PostgreSQL" {
			plan.display = "ALTER TABLE " + table + " DROP CONSTRAINT " + quote(form.previous)
		} else {
			plan.display = "ALTER TABLE " + table + " DROP FOREIGN KEY " + quote(form.previous)
		}
		plan.destructive = true
		return plan, nil
	}
	return schemaPlan{}, fmt.Errorf("unsupported schema action %q", form.kind)
}

// schemaChangeSection reports the structure section a mutation affects.
func schemaChangeSection(action string) SchemaSection {
	switch action {
	case "add-column", "alter-column", "drop-column":
		return SchemaColumns
	case "create-index", "replace-index", "drop-index":
		return SchemaIndexes
	case "create-fk", "replace-fk", "drop-fk":
		return SchemaForeignKeys
	}
	return ""
}

// runSchemaStatement validates the form, asks for confirmation when the
// action destroys data, then executes it through the host.
func (v *viewer) runSchemaStatement(ctx context.Context, _ queryFunc) {
	form := v.schemaForm
	if form == nil {
		return
	}
	plan, err := v.schemaFormPlan()
	if err != nil {
		form.err, form.confirming = err.Error(), false
		return
	}
	if plan.destructive && !form.confirming {
		form.confirming = true
		return
	}
	item, section := form.table, schemaChangeSection(form.kind)
	result := v.snapshot.SchemaChange(ctx, plan.request)
	if result.Err != nil {
		form.err, form.confirming = result.Err.Error(), false
		return
	}
	v.schemaForm = nil
	v.focus, v.results = 1, false
	v.message = result.Status
	if v.message == "" {
		v.message = "Schema updated"
	}
	if v.inspectOpen && section != "" && v.inspectItem >= 0 && v.inspectItem < len(v.snapshot.Schema) && v.snapshot.Schema[v.inspectItem] == item {
		v.loadInspectSection(ctx, section)
	}
}

// requestSchemaRun validates the form before opening the confirmation or
// running the mutation.
func (v *viewer) requestSchemaRun(ctx context.Context, query queryFunc) {
	if v.schemaForm == nil {
		return
	}
	plan, err := v.schemaFormPlan()
	if err != nil {
		v.schemaForm.err = err.Error()
		return
	}
	if plan.destructive {
		v.schemaForm.confirming = true
		return
	}
	v.runSchemaStatement(ctx, query)
}

func schemaChoiceSection(kind schemaChoiceKind) SchemaSection {
	switch kind {
	case choiceEditColumn, choiceDropColumn:
		return SchemaColumns
	case choiceEditIndex, choiceDropIndex:
		return SchemaIndexes
	case choiceEditFK, choiceDropFK:
		return SchemaForeignKeys
	}
	return ""
}

// openSchemaChoice starts a picker over the inspected section, loading the
// section on demand.
func (v *viewer) openSchemaChoice(ctx context.Context, kind schemaChoiceKind) bool {
	item, ok := v.selectedSchemaItem()
	if !ok || !v.schemaEditing() || !strings.EqualFold(item.Kind, "table") {
		v.message = "Schema editing is unavailable here"
		return false
	}
	section := schemaChoiceSection(kind)
	if section == "" {
		return false
	}
	var itemIndex int
	if v.inspectOpen {
		itemIndex = v.inspectItem
	}
	if itemIndex < 0 || itemIndex >= len(v.snapshot.Schema) || v.snapshot.Schema[itemIndex] != item || v.inspectSection != section || v.inspectDone != nil || v.inspectErr != nil {
		v.pendingSchemaChoice = string(kind)
		v.startInspectSection(ctx, section)
		v.message = "Loading " + string(section) + "…"
		return true
	}
	return v.showSchemaChoice(kind, item, section)
}

// showSchemaChoice builds the modal list from the loaded inspection.
func (v *viewer) showSchemaChoice(kind schemaChoiceKind, item SchemaItem, section SchemaSection) bool {
	choice := &schemaChoiceState{kind: kind, item: item, meta: item.Name}
	switch section {
	case SchemaColumns:
		choice.title = "Choose a column"
		choice.columns = v.inspection.Columns
		for _, column := range choice.columns {
			label := column.Name + "  " + column.Type
			if !column.Nullable {
				label += "  NOT NULL"
			}
			choice.labels = append(choice.labels, label)
		}
	case SchemaIndexes:
		choice.title = "Choose an index"
		choice.indexes = v.inspection.Indexes
		for _, index := range choice.indexes {
			choice.labels = append(choice.labels, index.Name+"  ("+strings.Join(index.Columns, ", ")+")")
		}
	case SchemaForeignKeys:
		choice.title = "Choose a foreign key"
		choice.keys = v.inspection.ForeignKeys
		for _, key := range choice.keys {
			choice.labels = append(choice.labels, key.ID+"  → "+key.ReferenceTable+" ("+strings.Join(key.ReferenceColumns, ", ")+")")
		}
	}
	if len(choice.labels) == 0 {
		v.message = "No " + string(section) + " to choose"
		return true
	}
	v.schemaChoice = choice
	return true
}

// finishPendingSchemaChoice opens the picker after its section loads.
func (v *viewer) finishPendingSchemaChoice() {
	kind := schemaChoiceKind(v.pendingSchemaChoice)
	if kind == "" {
		return
	}
	v.pendingSchemaChoice = ""
	if v.inspectErr != nil || v.inspectItem < 0 || v.inspectItem >= len(v.snapshot.Schema) {
		return
	}
	if v.inspectSection != schemaChoiceSection(kind) {
		return
	}
	v.showSchemaChoice(kind, v.snapshot.Schema[v.inspectItem], v.inspectSection)
}

func (v *viewer) schemaChoiceOverlay() tern.Element {
	choice := v.schemaChoice
	items := tern.Nodes{}
	for i, label := range choice.labels {
		variant := ui.ButtonQuiet
		if i == choice.cursor {
			variant = ui.ButtonPrimary
		}
		items = append(items, ui.Button{Common: ui.Common{Key: "option-" + strconv.Itoa(i), Grow: 1}, Text: label, Variant: variant})
	}
	return ui.Overlay{
		Common: ui.Common{Key: "schema-choice"},
		Modal:  true,
		Size:   ui.SizeSM,
		Icon:   ui.IconList,
		Head:   ui.T(choice.title),
		Meta:   ui.T(choice.meta),
		Foot: ui.Row{Common: ui.Common{Key: "foot"}, Justify: ui.JustifyEnd, Children: tern.Nodes{
			ui.Button{Common: ui.Common{Key: "cancel"}, Text: "Cancel", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
		}},
		Children: items,
	}
}

func (v *viewer) schemaChoiceInput(input tern.Input) bool {
	choice := v.schemaChoice
	if choice == nil {
		return false
	}
	choose := func(index int) bool {
		v.schemaChoice = nil
		return v.chooseSchemaEntity(choice, index)
	}
	switch e := input.(type) {
	case tern.Key:
		switch {
		case e.Is("escape"):
			v.schemaChoice = nil
			v.focus = 1
		case e.Is("up"), e.Is("k"):
			choice.cursor = max(0, choice.cursor-1)
		case e.Is("down"), e.Is("j"):
			choice.cursor = min(len(choice.labels)-1, choice.cursor+1)
		case e.Is("enter"):
			choose(choice.cursor)
		}
		return true
	case *tern.Action:
		if e.ID == "layer.schema-choice.foot.cancel" {
			v.schemaChoice = nil
			v.focus = 1
			return true
		}
		if index, ok := strings.CutPrefix(e.ID, "layer.schema-choice.option-"); ok {
			if i, err := strconv.Atoi(index); err == nil && i >= 0 && i < len(choice.labels) {
				choose(i)
			}
			return true
		}
	}
	return false
}

// chooseSchemaEntity opens the form for the picked column, index or key.
func (v *viewer) chooseSchemaEntity(choice *schemaChoiceState, index int) bool {
	if index < 0 || index >= len(choice.labels) {
		return false
	}
	v.focus, v.results = 1, false
	switch choice.kind {
	case choiceEditColumn:
		if index >= len(choice.columns) {
			return false
		}
		column := choice.columns[index]
		fallback := ""
		if column.Default != nil {
			fallback = *column.Default
		}
		form := &schemaForm{
			kind: "alter-column", table: choice.item, title: "Edit column",
			previous: column.Name, nullable: column.Nullable,
			fields: []schemaField{{"name", "Column name", "name"}, {"type", "Type", "TEXT"}, {"default", "Default", "NULL"}, {"attributes", "Attributes", ""}},
			values: []string{column.Name, column.Type, fallback, column.Attributes},
		}
		v.schemaForm = form
		return true
	case choiceDropColumn:
		if index >= len(choice.columns) {
			return false
		}
		form := &schemaForm{kind: "drop-column", table: choice.item, title: "Drop column", previous: choice.columns[index].Name}
		v.schemaForm = form
		return true
	case choiceEditIndex:
		if index >= len(choice.indexes) {
			return false
		}
		entity := choice.indexes[index]
		kind := "normal"
		if entity.PrimaryKey {
			kind = "primary"
		} else if entity.Unique {
			kind = "unique"
		}
		v.schemaForm = &schemaForm{
			kind: "replace-index", table: choice.item, title: "Edit index",
			previous: entity.Name, indexKind: kind,
			fields: []schemaField{{"name", "Index name", "idx_name"}, {"columns", "Columns (comma separated)", "column"}},
			values: []string{entity.Name, strings.Join(entity.Columns, ", ")},
		}
		return true
	case choiceDropIndex:
		if index >= len(choice.indexes) {
			return false
		}
		v.schemaForm = &schemaForm{kind: "drop-index", table: choice.item, title: "Drop index", previous: choice.indexes[index].Name}
		return true
	case choiceEditFK:
		if index >= len(choice.keys) {
			return false
		}
		entity := choice.keys[index]
		onDelete, onUpdate := entity.OnDelete, entity.OnUpdate
		if onDelete == "" {
			onDelete = "NO ACTION"
		}
		if onUpdate == "" {
			onUpdate = "NO ACTION"
		}
		v.schemaForm = &schemaForm{
			kind: "replace-fk", table: choice.item, title: "Edit foreign key", previous: entity.ID,
			fields: []schemaField{
				{"columns", "Columns (comma separated)", "column"},
				{"reference", "Referenced table", "table"},
				{"reference_columns", "Referenced columns (comma separated)", "column"},
				{"on_delete", "On delete", "NO ACTION"},
				{"on_update", "On update", "NO ACTION"},
			},
			values: []string{strings.Join(entity.Columns, ", "), entity.ReferenceTable, strings.Join(entity.ReferenceColumns, ", "), onDelete, onUpdate},
		}
		return true
	case choiceDropFK:
		if index >= len(choice.keys) {
			return false
		}
		v.schemaForm = &schemaForm{kind: "drop-fk", table: choice.item, title: "Drop foreign key", previous: choice.keys[index].ID}
		return true
	}
	return false
}
