package postgres

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

// postgresBrowseValue leaves unsupported values untyped so they cannot become keys.
func postgresBrowseValue(value any, columnType string) driver.Value {
	switch v := value.(type) {
	case nil:
		return driver.Value{Kind: driver.ValueNull}
	case int64:
		return driver.Value{Kind: driver.ValueIntegerText, String: strconv.FormatInt(v, 10)}
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			return driver.Value{Kind: driver.ValueFloat, Float: v}
		}
	case bool:
		return driver.Value{Kind: driver.ValueBool, Bool: v}
	case string:
		if utf8.ValidString(v) {
			return driver.Value{Kind: driver.ValueString, String: v}
		}
	case []byte:
		if strings.EqualFold(columnType, "BYTEA") {
			return driver.Value{Kind: driver.ValueBytes, Bytes: append([]byte{}, v...)}
		}
		if utf8.Valid(v) {
			return driver.Value{Kind: driver.ValueString, String: string(v)}
		}
	}
	return driver.Value{}
}
