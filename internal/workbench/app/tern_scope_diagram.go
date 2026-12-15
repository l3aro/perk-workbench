package app

import (
	"context"
	"fmt"
	"strings"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/schema"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

// ternScopeDiagram captures the schema and service belonging to one
// authoritative snapshot. The caller owns cancellation and revision checks.
func ternScopeDiagram(service sharedsql.Service, info sharedsql.DatabaseInfo, objects []ternview.SchemaItem, connectedDatabase string) func(context.Context, ternview.SchemaItem) (ternview.ScopeDiagramData, error) {
	if service == nil {
		return nil
	}
	return func(ctx context.Context, scope ternview.SchemaItem) (ternview.ScopeDiagramData, error) {
		var result ternview.ScopeDiagramData
		if err := ctx.Err(); err != nil {
			return result, err
		}
		database := scope.Database
		switch scope.Kind {
		case "database":
			if database == "" {
				database = scope.Name
			}
		case "schema":
		default:
			return result, fmt.Errorf("cannot diagram schema object of kind %q", scope.Kind)
		}
		if info.Product == "MongoDB" {
			return result, fmt.Errorf("relationship diagrams are unavailable for MongoDB collections")
		}
		if info.Product == "PostgreSQL" {
			connected := connectedDatabase
			if connected == "" {
				for _, item := range objects {
					if item.Kind == "schema" {
						connected = item.Database
						break
					}
				}
			}
			if connected == "" || database != connected {
				return result, fmt.Errorf("connect to database %q to load its relationship diagram", database)
			}
		}
		naming := schema.Model{}
		snapshot := schema.Snapshot{Database: info}
		counts := make(map[string]int)
		inside := make(map[string]bool)
		for _, item := range objects {
			if item.Kind != "table" && item.Kind != "view" {
				continue
			}
			name := naming.TableName(schema.Item{Name: item.Name, Database: item.Database}, snapshot)
			counts[name]++
			if item.Database != database {
				continue
			}
			if scope.Kind == "schema" {
				if !strings.HasPrefix(item.Name, scope.Name+".") {
					continue
				}
				for _, group := range objects {
					if group.Kind == "schema" && group.Database == database && group.Name != scope.Name && strings.HasPrefix(item.Name, group.Name+".") {
						return ternview.ScopeDiagramData{}, fmt.Errorf("cannot identify schema of %q uniquely", item.Name)
					}
				}
			}
			result.Items = append(result.Items, item)
			inside[name] = true
		}
		if len(result.Items) == 0 {
			return result, nil
		}
		for name := range inside {
			if counts[name] != 1 {
				return ternview.ScopeDiagramData{}, fmt.Errorf("cannot identify diagram object %q uniquely", name)
			}
		}
		keys, err := service.ListForeignKeysAll(ctx)
		if err != nil {
			return ternview.ScopeDiagramData{}, err
		}
		indexes, err := service.ListIndexesAll(ctx)
		if err != nil {
			return ternview.ScopeDiagramData{}, err
		}
		if err := ctx.Err(); err != nil {
			return ternview.ScopeDiagramData{}, err
		}
		for source, foreignKeys := range keys {
			if counts[source] != 0 {
				continue
			}
			for _, key := range foreignKeys {
				reference := key.ReferenceTable
				if key.ReferenceSchema != "" && !strings.HasPrefix(reference, key.ReferenceSchema+".") {
					reference = key.ReferenceSchema + "." + reference
				}
				if inside[reference] {
					return ternview.ScopeDiagramData{}, fmt.Errorf("cannot identify foreign-key source %q", source)
				}
			}
		}
		// Iterate sidebar order, not map order, preserving distinct constraint
		// identities even when multiple keys join the same pair of tables.
		for _, item := range objects {
			if item.Kind != "table" && item.Kind != "view" {
				continue
			}
			name := naming.TableName(schema.Item{Name: item.Name, Database: item.Database}, snapshot)
			for _, key := range keys[name] {
				reference := key.ReferenceTable
				if key.ReferenceSchema != "" && !strings.HasPrefix(reference, key.ReferenceSchema+".") {
					reference = key.ReferenceSchema + "." + reference
				}
				if !inside[name] && !inside[reference] {
					continue
				}
				if counts[name] != 1 {
					return ternview.ScopeDiagramData{}, fmt.Errorf("cannot identify foreign-key source %q uniquely", name)
				}
				if counts[reference] > 1 {
					return ternview.ScopeDiagramData{}, fmt.Errorf("cannot identify foreign-key target %q uniquely", reference)
				}
				result.Relationships = append(result.Relationships, ternview.ScopeRelationship{
					Child: item,
					Key: ternview.SchemaForeignKey{
						ID: key.ID, Columns: key.Columns, ReferenceTable: key.ReferenceTable, ReferenceSchema: key.ReferenceSchema,
						ReferenceColumns: key.ReferenceColumns, OnDelete: key.OnDelete, OnUpdate: key.OnUpdate,
					},
					Cardinality: scopeRelationshipCardinality(key.Columns, indexes[name]),
				})
			}
		}
		return result, nil
	}
}

// scopeRelationshipCardinality infers the parent-to-child cardinality from the
// child's indexes. A unique (or primary-key) index whose columns are a subset
// of the foreign-key columns allows at most one child row per referenced
// parent key, yielding one-to-one; otherwise the relationship is one-to-many.
func scopeRelationshipCardinality(columns []string, indexes []sharedsql.IndexInfo) string {
	if len(columns) == 0 {
		return "1 : N"
	}
	fkColumns := make(map[string]struct{}, len(columns))
	for _, column := range columns {
		fkColumns[strings.ToLower(column)] = struct{}{}
	}
	for _, index := range indexes {
		if (!index.Unique && !index.PrimaryKey) || len(index.Columns) == 0 {
			continue
		}
		covered := true
		for _, column := range index.Columns {
			if _, ok := fkColumns[strings.ToLower(column)]; !ok {
				covered = false
				break
			}
		}
		if covered {
			return "1 : 1"
		}
	}
	return "1 : N"
}
