package schemadiff

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
)

type Snapshot struct {
	Objects     []sharedsql.SchemaObject
	Tables      map[string][]sharedsql.ColumnInfo
	Indexes     map[string][]sharedsql.IndexInfo
	ForeignKeys map[string][]sharedsql.ForeignKeyInfo
	// Key returns the canonical name used to match objects/tables across snapshots.
	// When nil, object.Name is used.
	Key func(sharedsql.SchemaObject) string
}

type Report struct {
	Lines   []string
	Added   int
	Removed int
	Changed int
}

func (r Report) Empty() bool { return len(r.Lines) == 0 }

func (r Report) String() string {
	if r.Empty() {
		return "No schema differences."
	}
	return strings.Join(r.Lines, "\n")
}

const (
	groupData = "data"
	groupDef  = "def"
)

type objectID struct {
	group string
	key   string
}

type objectEntry struct {
	id   objectID
	kind string
	obj  sharedsql.SchemaObject
}

func Diff(left, right Snapshot) Report {
	var report Report
	leftObjects := indexObjects(left)
	rightObjects := indexObjects(right)
	ids := make([]objectID, 0, len(leftObjects)+len(rightObjects))
	seen := make(map[objectID]struct{}, len(leftObjects)+len(rightObjects))
	for id := range leftObjects {
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	for id := range rightObjects {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].key != ids[j].key {
			return ids[i].key < ids[j].key
		}
		if ids[i].group != ids[j].group {
			return ids[i].group < ids[j].group
		}
		return false
	})

	for _, id := range ids {
		leftObject, inLeft := leftObjects[id]
		rightObject, inRight := rightObjects[id]
		switch {
		case inLeft && !inRight:
			report.Lines = append(report.Lines, "- "+objectLabel(leftObject.kind, id.key))
			report.Removed++
		case !inLeft && inRight:
			report.Lines = append(report.Lines, "+ "+objectLabel(rightObject.kind, id.key))
			report.Added++
		default:
			diffCommon(&report, id, leftObject, rightObject, left, right)
		}
	}
	return report
}

func indexObjects(snapshot Snapshot) map[objectID]objectEntry {
	objects := make([]sharedsql.SchemaObject, len(snapshot.Objects))
	copy(objects, snapshot.Objects)
	sort.SliceStable(objects, func(i, j int) bool {
		leftGroup, leftKind, leftOK := classify(objects[i])
		rightGroup, rightKind, rightOK := classify(objects[j])
		if leftOK != rightOK {
			return !leftOK
		}
		if leftGroup != rightGroup {
			return leftGroup < rightGroup
		}
		if leftKind != rightKind {
			return leftKind < rightKind
		}
		leftKey := objectKey(snapshot, objects[i])
		rightKey := objectKey(snapshot, objects[j])
		if leftKey != rightKey {
			return leftKey < rightKey
		}
		if objects[i].Database != objects[j].Database {
			return objects[i].Database < objects[j].Database
		}
		return objects[i].Name < objects[j].Name
	})

	result := make(map[objectID]objectEntry, len(objects))
	for _, object := range objects {
		group, kind, ok := classify(object)
		if !ok {
			continue
		}
		id := objectID{group: group, key: objectKey(snapshot, object)}
		result[id] = objectEntry{id: id, kind: kind, obj: object}
	}
	return result
}

func classify(object sharedsql.SchemaObject) (group, kind string, ok bool) {
	kind = strings.ToLower(strings.TrimSpace(object.Type))
	switch kind {
	case "database", "schema":
		return "", "", false
	case "table", "view", "collection":
		return groupData, kind, true
	default:
		return groupDef, kind, true
	}
}

func objectKey(snapshot Snapshot, object sharedsql.SchemaObject) string {
	if snapshot.Key != nil {
		return snapshot.Key(object)
	}
	return object.Name
}

func objectLabel(kind, key string) string {
	switch {
	case kind == "":
		return key
	case key == "":
		return kind
	default:
		return kind + " " + key
	}
}

func diffCommon(report *Report, id objectID, left, right objectEntry, leftSnapshot, rightSnapshot Snapshot) {
	kind := left.kind
	if kind == "" {
		kind = right.kind
	}
	label := objectLabel(kind, id.key)

	if id.group == groupData {
		var details []string
		if left.kind != right.kind {
			details = append(details, fmt.Sprintf("  ~ type: %s → %s", left.kind, right.kind))
		}
		details = append(details, diffColumns(leftSnapshot.Tables[id.key], rightSnapshot.Tables[id.key])...)
		details = append(details, diffIndexes(leftSnapshot.Indexes[id.key], rightSnapshot.Indexes[id.key])...)
		details = append(details, diffForeignKeys(leftSnapshot.ForeignKeys[id.key], rightSnapshot.ForeignKeys[id.key])...)
		if len(details) > 0 {
			report.Lines = append(report.Lines, "~ "+label)
			report.Changed++
			for _, detail := range details {
				report.Lines = append(report.Lines, detail)
				switch {
				case strings.HasPrefix(detail, "  + "):
					report.Added++
				case strings.HasPrefix(detail, "  - "):
					report.Removed++
				default:
					report.Changed++
				}
			}
		}
	}

	if definitionDiffers(left.obj.Definition, right.obj.Definition) {
		report.Lines = append(report.Lines, fmt.Sprintf("~ %s definition differs", label))
		report.Changed++
	}
}

func definitionDiffers(left, right string) bool {
	return (left != "" || right != "") && left != right
}

func diffColumns(left, right []sharedsql.ColumnInfo) []string {
	leftByName := make(map[string]sharedsql.ColumnInfo, len(left))
	rightByName := make(map[string]sharedsql.ColumnInfo, len(right))
	names := make(map[string]struct{}, len(left)+len(right))
	for _, column := range left {
		leftByName[column.Name] = column
		names[column.Name] = struct{}{}
	}
	for _, column := range right {
		rightByName[column.Name] = column
		names[column.Name] = struct{}{}
	}
	sortedNames := make([]string, 0, len(names))
	for name := range names {
		sortedNames = append(sortedNames, name)
	}
	sort.Strings(sortedNames)

	var lines []string
	for _, name := range sortedNames {
		leftColumn, inLeft := leftByName[name]
		rightColumn, inRight := rightByName[name]
		switch {
		case inLeft && !inRight:
			lines = append(lines, "  - "+columnLabel(leftColumn))
		case !inLeft && inRight:
			lines = append(lines, "  + "+columnLabel(rightColumn))
		default:
			var changes []string
			if leftColumn.Type != rightColumn.Type {
				changes = append(changes, fmt.Sprintf("type %s → %s", leftColumn.Type, rightColumn.Type))
			}
			if leftColumn.Nullable != rightColumn.Nullable {
				changes = append(changes, fmt.Sprintf("nullable %t → %t", leftColumn.Nullable, rightColumn.Nullable))
			}
			if !stringPointerEqual(leftColumn.DefaultValue, rightColumn.DefaultValue) {
				changes = append(changes, fmt.Sprintf("default %s → %s", renderDefault(leftColumn.DefaultValue), renderDefault(rightColumn.DefaultValue)))
			}
			if leftColumn.Attributes != rightColumn.Attributes {
				changes = append(changes, fmt.Sprintf("attributes %q → %q", leftColumn.Attributes, rightColumn.Attributes))
			}
			if leftColumn.PrimaryKey != rightColumn.PrimaryKey {
				changes = append(changes, fmt.Sprintf("primary key %d → %d", leftColumn.PrimaryKey, rightColumn.PrimaryKey))
			}
			if len(changes) > 0 {
				lines = append(lines, fmt.Sprintf("  ~ column %s: %s", name, strings.Join(changes, ", ")))
			}
		}
	}
	return lines
}

func columnLabel(column sharedsql.ColumnInfo) string {
	if column.Type == "" {
		return "column " + column.Name
	}
	return "column " + column.Name + " " + column.Type
}

func stringPointerEqual(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func renderDefault(value *string) string {
	if value == nil {
		return "<none>"
	}
	return fmt.Sprintf("%q", *value)
}

func diffIndexes(left, right []sharedsql.IndexInfo) []string {
	leftByName := make(map[string]sharedsql.IndexInfo, len(left))
	rightByName := make(map[string]sharedsql.IndexInfo, len(right))
	names := make(map[string]struct{}, len(left)+len(right))
	for _, index := range left {
		leftByName[index.Name] = index
		names[index.Name] = struct{}{}
	}
	for _, index := range right {
		rightByName[index.Name] = index
		names[index.Name] = struct{}{}
	}
	sortedNames := make([]string, 0, len(names))
	for name := range names {
		sortedNames = append(sortedNames, name)
	}
	sort.Strings(sortedNames)

	var lines []string
	for _, name := range sortedNames {
		leftIndex, inLeft := leftByName[name]
		rightIndex, inRight := rightByName[name]
		switch {
		case inLeft && !inRight:
			lines = append(lines, "  - index "+indexLabel(leftIndex))
		case !inLeft && inRight:
			lines = append(lines, "  + index "+indexLabel(rightIndex))
		default:
			var changes []string
			if leftIndex.Unique != rightIndex.Unique {
				changes = append(changes, fmt.Sprintf("unique %t → %t", leftIndex.Unique, rightIndex.Unique))
			}
			if leftIndex.PrimaryKey != rightIndex.PrimaryKey {
				changes = append(changes, fmt.Sprintf("primary key %t → %t", leftIndex.PrimaryKey, rightIndex.PrimaryKey))
			}
			if !slices.Equal(leftIndex.Columns, rightIndex.Columns) {
				changes = append(changes, fmt.Sprintf("columns %s → %s", renderList(leftIndex.Columns), renderList(rightIndex.Columns)))
			}
			if len(changes) > 0 {
				lines = append(lines, fmt.Sprintf("  ~ index %s: %s", name, strings.Join(changes, ", ")))
			}
		}
	}
	return lines
}

func indexLabel(index sharedsql.IndexInfo) string {
	columns := "(" + strings.Join(index.Columns, ", ") + ")"
	if index.Name == "" {
		return columns
	}
	return index.Name + " " + columns
}

func renderList(values []string) string {
	return "[" + strings.Join(values, ", ") + "]"
}

type foreignKeyEvent struct {
	sortKey string
	line    string
}

func diffForeignKeys(left, right []sharedsql.ForeignKeyInfo) []string {
	leftSorted := append([]sharedsql.ForeignKeyInfo(nil), left...)
	rightSorted := append([]sharedsql.ForeignKeyInfo(nil), right...)
	sort.SliceStable(leftSorted, func(i, j int) bool { return foreignKeySortKey(leftSorted[i]) < foreignKeySortKey(leftSorted[j]) })
	sort.SliceStable(rightSorted, func(i, j int) bool { return foreignKeySortKey(rightSorted[i]) < foreignKeySortKey(rightSorted[j]) })

	matchedRight := make([]bool, len(rightSorted))
	var events []foreignKeyEvent

	for _, leftFK := range leftSorted {
		match := -1
		if leftFK.ID != "" {
			for index, rightFK := range rightSorted {
				if !matchedRight[index] && rightFK.ID == leftFK.ID {
					match = index
					break
				}
			}
		}
		if match < 0 {
			composite := foreignKeyComposite(leftFK)
			for index, rightFK := range rightSorted {
				if matchedRight[index] {
					continue
				}
				if leftFK.ID != "" && rightFK.ID != "" {
					continue
				}
				if foreignKeyComposite(rightFK) == composite {
					match = index
					break
				}
			}
		}
		if match < 0 {
			events = append(events, foreignKeyEvent{
				sortKey: foreignKeySortKey(leftFK),
				line:    "  - foreign key " + foreignKeyDescription(leftFK),
			})
			continue
		}
		matchedRight[match] = true
		rightFK := rightSorted[match]
		changes := foreignKeyChanges(leftFK, rightFK)
		if len(changes) > 0 {
			events = append(events, foreignKeyEvent{
				sortKey: foreignKeySortKey(leftFK),
				line:    fmt.Sprintf("  ~ foreign key %s: %s", foreignKeyLabel(leftFK, rightFK), strings.Join(changes, ", ")),
			})
		}
	}
	for index, rightFK := range rightSorted {
		if matchedRight[index] {
			continue
		}
		events = append(events, foreignKeyEvent{
			sortKey: foreignKeySortKey(rightFK),
			line:    "  + foreign key " + foreignKeyDescription(rightFK),
		})
	}
	sort.SliceStable(events, func(i, j int) bool {
		if events[i].sortKey != events[j].sortKey {
			return events[i].sortKey < events[j].sortKey
		}
		return events[i].line < events[j].line
	})
	lines := make([]string, len(events))
	for index, event := range events {
		lines[index] = event.line
	}
	return lines
}

func foreignKeyIdentity(fk sharedsql.ForeignKeyInfo) string {
	if fk.ID != "" {
		return "id\x00" + fk.ID
	}
	return "composite\x00" + foreignKeyComposite(fk)
}

func foreignKeySortKey(fk sharedsql.ForeignKeyInfo) string {
	return foreignKeyIdentity(fk)
}

func foreignKeyComposite(fk sharedsql.ForeignKeyInfo) string {
	return strings.Join([]string{
		strings.Join(fk.Columns, "\x1e"),
		fk.ReferenceTable,
		fk.ReferenceSchema,
		strings.Join(fk.ReferenceColumns, "\x1e"),
	}, "\x1f")
}

func foreignKeyDescription(fk sharedsql.ForeignKeyInfo) string {
	columns := "(" + strings.Join(fk.Columns, ", ") + ")"
	reference := foreignKeyReference(fk)
	referenceColumns := "(" + strings.Join(fk.ReferenceColumns, ", ") + ")"
	if fk.ID != "" {
		return fmt.Sprintf("%s %s → %s %s", fk.ID, columns, reference, referenceColumns)
	}
	return fmt.Sprintf("%s → %s %s", columns, reference, referenceColumns)
}

func foreignKeyReference(fk sharedsql.ForeignKeyInfo) string {
	table := fk.ReferenceTable
	if fk.ReferenceSchema != "" {
		table = fk.ReferenceSchema + "." + table
	}
	return table
}

func foreignKeyLabel(left, right sharedsql.ForeignKeyInfo) string {
	if left.ID != "" {
		return left.ID
	}
	if right.ID != "" {
		return right.ID
	}
	return "(" + strings.Join(left.Columns, ", ") + ") → " + foreignKeyReference(left)
}

func foreignKeyChanges(left, right sharedsql.ForeignKeyInfo) []string {
	var changes []string
	if !slices.Equal(left.Columns, right.Columns) {
		changes = append(changes, fmt.Sprintf("columns %s → %s", renderList(left.Columns), renderList(right.Columns)))
	}
	if left.ReferenceSchema != right.ReferenceSchema {
		changes = append(changes, fmt.Sprintf("reference schema %s → %s", renderText(left.ReferenceSchema), renderText(right.ReferenceSchema)))
	}
	if left.ReferenceTable != right.ReferenceTable {
		changes = append(changes, fmt.Sprintf("reference table %s → %s", renderText(left.ReferenceTable), renderText(right.ReferenceTable)))
	}
	if !slices.Equal(left.ReferenceColumns, right.ReferenceColumns) {
		changes = append(changes, fmt.Sprintf("reference columns %s → %s", renderList(left.ReferenceColumns), renderList(right.ReferenceColumns)))
	}
	if left.OnDelete != right.OnDelete {
		changes = append(changes, fmt.Sprintf("on delete %s → %s", renderText(left.OnDelete), renderText(right.OnDelete)))
	}
	if left.OnUpdate != right.OnUpdate {
		changes = append(changes, fmt.Sprintf("on update %s → %s", renderText(left.OnUpdate), renderText(right.OnUpdate)))
	}
	return changes
}

func renderText(value string) string {
	if value == "" {
		return "<none>"
	}
	return value
}
