package plugin

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func TestForeignKeyReferenceSchemaPluginTransport(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, schema string
	}{
		{"qualified", "archive"},
		{"legacy", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire, err := json.Marshal([]driver.ForeignKeyInfo{{ID: "fk", Columns: []string{"customer_id"}, ReferenceTable: "customers", ReferenceSchema: tc.schema, ReferenceColumns: []string{"id"}, OnDelete: "CASCADE", OnUpdate: "RESTRICT"}})
			if err != nil {
				t.Fatal(err)
			}
			var object []map[string]any
			if err := json.Unmarshal(wire, &object); err != nil {
				t.Fatal(err)
			}
			if _, present := object[0]["reference_schema"]; present != (tc.schema != "") {
				t.Fatalf("unexpected optional field in %s", wire)
			}
			t.Setenv("PERK_PLUGIN_HELPER", "1")
			t.Setenv("PERK_PLUGIN_FOREIGN_KEYS", string(wire))
			client, err := spawn(executable, spawnArgs...)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			proxy := &sessionProxy{client: client, sessionID: 1}
			keys, err := proxy.ListForeignKeys(context.Background(), "shop.orders")
			if err != nil || len(keys) != 1 {
				t.Fatalf("keys = %#v, error = %v", keys, err)
			}
			if keys[0].ReferenceSchema != tc.schema || keys[0].ReferenceTable != "customers" || len(keys[0].ReferenceColumns) != 1 || keys[0].ReferenceColumns[0] != "id" {
				t.Fatalf("transport changed reference: %#v", keys[0])
			}
		})
	}
}
