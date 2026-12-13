package postgres

import (
	"context"
	"math"
	"reflect"
	"testing"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func TestBrowseValuesPreserveKeys(t *testing.T) {
	binary := []byte{0, 255, 1}
	cases := []struct {
		input any
		typ   string
		want  driver.Value
	}{
		{nil, "INT8", driver.Value{Kind: driver.ValueNull}},
		{int64(9007199254740993), "INT8", driver.Value{Kind: driver.ValueIntegerText, String: "9007199254740993"}},
		{[]byte("12345678901234567890.123"), "NUMERIC", driver.Value{Kind: driver.ValueString, String: "12345678901234567890.123"}},
		{binary, "BYTEA", driver.Value{Kind: driver.ValueBytes, Bytes: []byte{0, 255, 1}}},
		{[]byte{255}, "TEXT", driver.Value{}},
		{math.NaN(), "FLOAT8", driver.Value{}},
	}
	for _, tc := range cases {
		got := postgresBrowseValue(tc.input, tc.typ)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: got %#v, want %#v", tc.typ, got, tc.want)
		}
		if got.Kind != "" && got.Kind != driver.ValueNull {
			if _, err := rowWriteArg(got); err != nil {
				t.Fatalf("%s: %v", tc.typ, err)
			}
		}
	}
	got := postgresBrowseValue(binary, "BYTEA")
	binary[0] = 42
	if got.Bytes[0] != 0 {
		t.Fatal("typed binary key aliases scan buffer")
	}
}

func TestMutationRejectsAmbiguousRelation(t *testing.T) {
	s := &Service{}
	if _, err := s.DeleteRow(context.Background(), "schema.with.dot.table", []driver.RowValue{{Name: "id", Value: driver.Value{Kind: driver.ValueInteger, Integer: 1}}}); err == nil {
		t.Fatal("ambiguous relation was accepted")
	}
}
