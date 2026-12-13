package mysql

import (
	"math"
	"reflect"
	"testing"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

func TestUnsignedBigintKeyUsesExactComparison(t *testing.T) {
	value := mysqlBrowseValue([]byte("18446744073709551615"), "UNSIGNED BIGINT")
	where, args, err := mysqlKeyCondition([]driver.RowValue{{Name: "id", Value: value}})
	if err != nil || where != "`id` = CAST(? AS UNSIGNED)" || len(args) != 1 || args[0] != "18446744073709551615" {
		t.Fatalf("condition = %q, args = %#v, error = %v", where, args, err)
	}
}

func TestBrowseValuesPreserveKeys(t *testing.T) {
	binary := []byte{0, 255, 1}
	cases := []struct {
		input any
		typ   string
		want  driver.Value
	}{
		{nil, "INT", driver.Value{Kind: driver.ValueNull}},
		{int64(9007199254740993), "BIGINT", driver.Value{Kind: driver.ValueIntegerText, String: "9007199254740993"}},
		{[]byte("18446744073709551615"), "UNSIGNED BIGINT", driver.Value{Kind: driver.ValueIntegerText, String: "18446744073709551615"}},
		{[]byte("12345678901234567890.123"), "DECIMAL", driver.Value{Kind: driver.ValueString, String: "12345678901234567890.123"}},
		{binary, "BLOB", driver.Value{Kind: driver.ValueBytes, Bytes: []byte{0, 255, 1}}},
		{[]byte{255}, "TEXT", driver.Value{}},
		{math.NaN(), "DOUBLE", driver.Value{}},
	}
	for _, tc := range cases {
		got := mysqlBrowseValue(tc.input, tc.typ)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("%s: got %#v, want %#v", tc.typ, got, tc.want)
		}
		if got.Kind != "" && got.Kind != driver.ValueNull {
			if _, err := rowWriteArg(got); err != nil {
				t.Fatalf("%s: %v", tc.typ, err)
			}
		}
	}
	got := mysqlBrowseValue(binary, "BLOB")
	binary[0] = 42
	if got.Bytes[0] != 0 {
		t.Fatal("typed binary key aliases scan buffer")
	}
}
