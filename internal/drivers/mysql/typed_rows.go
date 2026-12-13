package mysql

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	driver "github.com/l3aro/perk-workbench/internal/pluginsdk/driver"
)

// mysqlBrowseValue leaves unsupported values untyped so they cannot become keys.
func mysqlBrowseValue(value any, columnType string) driver.Value {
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
		t := strings.ToUpper(columnType)
		integerType := strings.TrimSuffix(strings.TrimPrefix(t, "UNSIGNED "), " UNSIGNED")
		switch integerType {
		case "TINYINT", "SMALLINT", "MEDIUMINT", "INT", "INTEGER", "BIGINT", "YEAR":
			text := string(v)
			if n, err := strconv.ParseInt(text, 10, 64); err == nil && strconv.FormatInt(n, 10) == text {
				return driver.Value{Kind: driver.ValueIntegerText, String: text}
			}
			if n, err := strconv.ParseUint(text, 10, 64); err == nil && strconv.FormatUint(n, 10) == text {
				return driver.Value{Kind: driver.ValueIntegerText, String: text}
			}
			return driver.Value{}
		}
		if strings.Contains(t, "BINARY") || strings.Contains(t, "BLOB") || t == "BIT" {
			return driver.Value{Kind: driver.ValueBytes, Bytes: append([]byte{}, v...)}
		}
		if utf8.Valid(v) {
			return driver.Value{Kind: driver.ValueString, String: string(v)}
		}
	}
	return driver.Value{}
}
