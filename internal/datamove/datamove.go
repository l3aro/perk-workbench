// Package datamove provides data export/import codecs and file helpers.
package datamove

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Format identifies a supported export/import data format.
type Format string

const (
	FormatCSV  Format = "csv"
	FormatTSV  Format = "tsv"
	FormatJSON Format = "json"
)

// ParseFormat parses a case-insensitive, space-trimmed format name.
func ParseFormat(raw string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(FormatCSV):
		return FormatCSV, nil
	case string(FormatTSV):
		return FormatTSV, nil
	case string(FormatJSON):
		return FormatJSON, nil
	default:
		return "", fmt.Errorf("unsupported format %q: expected csv, tsv, or json", raw)
	}
}

// Encode serializes columns and rows into the requested format.
//
// For CSV and TSV, nil cells are encoded as empty strings. For JSON, nil cells
// are encoded as null and all other values are encoded as strings.
func Encode(format Format, columns []string, rows [][]*string) ([]byte, error) {
	switch format {
	case FormatCSV, FormatTSV:
		return encodeDelimited(format, columns, rows)
	case FormatJSON:
		return encodeJSON(columns, rows)
	default:
		return nil, fmt.Errorf("unsupported format %q: expected csv, tsv, or json", format)
	}
}

func encodeDelimited(format Format, columns []string, rows [][]*string) ([]byte, error) {
	comma := ','
	if format == FormatTSV {
		comma = '\t'
	}
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	w.Comma = comma
	if err := w.Write(columns); err != nil {
		return nil, fmt.Errorf("encode %s header: %w", format, err)
	}
	record := make([]string, len(columns))
	for i, row := range rows {
		if len(row) != len(columns) {
			return nil, fmt.Errorf("row %d has %d cells; expected %d to match columns", i+1, len(row), len(columns))
		}
		for j, cell := range row {
			if cell == nil {
				record[j] = ""
			} else {
				record[j] = *cell
			}
		}
		if err := w.Write(record); err != nil {
			return nil, fmt.Errorf("encode %s row %d: %w", format, i+1, err)
		}
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return nil, fmt.Errorf("encode %s: %w", format, err)
	}
	return buf.Bytes(), nil
}

func encodeJSON(columns []string, rows [][]*string) ([]byte, error) {
	names := disambiguateColumns(columns)
	if len(rows) == 0 {
		return []byte("[]\n"), nil
	}
	var buf bytes.Buffer
	buf.WriteString("[\n")
	for i, row := range rows {
		if len(row) != len(columns) {
			return nil, fmt.Errorf("row %d has %d cells; expected %d to match columns", i+1, len(row), len(columns))
		}
		if i > 0 {
			buf.WriteString(",\n")
		}
		buf.WriteString("  {")
		for j, name := range names {
			if j > 0 {
				buf.WriteByte(',')
			}
			key, err := quoteJSONString(name)
			if err != nil {
				return nil, fmt.Errorf("encode JSON column %d: %w", j+1, err)
			}
			buf.Write(key)
			buf.WriteByte(':')
			if row[j] == nil {
				buf.WriteString("null")
			} else {
				val, err := quoteJSONString(*row[j])
				if err != nil {
					return nil, fmt.Errorf("encode JSON row %d column %d: %w", i+1, j+1, err)
				}
				buf.Write(val)
			}
		}
		buf.WriteByte('}')
	}
	buf.WriteString("\n]\n")
	return buf.Bytes(), nil
}

func disambiguateColumns(columns []string) []string {
	used := make(map[string]bool, len(columns))
	names := make([]string, len(columns))
	for i, col := range columns {
		name := col
		if used[name] {
			for n := 2; ; n++ {
				candidate := fmt.Sprintf("%s_%d", col, n)
				if !used[candidate] {
					name = candidate
					break
				}
			}
		}
		used[name] = true
		names[i] = name
	}
	return names
}

func quoteJSONString(s string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// Decode parses serialized data into columns and rows.
func Decode(format Format, data []byte) (columns []string, rows [][]*string, err error) {
	switch format {
	case FormatCSV, FormatTSV:
		return decodeDelimited(format, data)
	case FormatJSON:
		return decodeJSONTable(data)
	default:
		return nil, nil, fmt.Errorf("unsupported format %q: expected csv, tsv, or json", format)
	}
}

func decodeDelimited(format Format, data []byte) ([]string, [][]*string, error) {
	data = bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})
	if len(data) == 0 {
		return nil, nil, fmt.Errorf("%s input is empty: expected a header record", format)
	}
	comma := ','
	if format == FormatTSV {
		comma = '\t'
	}
	r := csv.NewReader(bytes.NewReader(data))
	r.Comma = comma
	r.FieldsPerRecord = -1
	header, err := r.Read()
	if err == io.EOF {
		return nil, nil, fmt.Errorf("%s input is empty: expected a header record", format)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("parse %s header: %w", format, err)
	}
	for i, name := range header {
		if strings.TrimSpace(name) == "" {
			return nil, nil, fmt.Errorf("%s header column %d is blank: header names must not be empty", format, i+1)
		}
	}
	var rows [][]*string
	recordNo := 1
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		recordNo++
		if err != nil {
			return nil, nil, fmt.Errorf("parse %s record %d: %w", format, recordNo, err)
		}
		if len(rec) != len(header) {
			return nil, nil, fmt.Errorf("%s record %d has %d fields; expected %d to match the %d-column header", format, recordNo, len(rec), len(header), len(header))
		}
		row := make([]*string, len(rec))
		for i, field := range rec {
			v := field
			row[i] = &v
		}
		rows = append(rows, row)
	}
	return header, rows, nil
}

type orderedObject struct {
	keys   []string
	values [][]byte
}

func decodeObject(dec *json.Decoder) (orderedObject, error) {
	tok, err := dec.Token()
	if err != nil {
		return orderedObject{}, err
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return orderedObject{}, fmt.Errorf("expected a JSON object")
	}
	return decodeObjectBody(dec)
}

// decodeObjectBody parses an object body after its opening '{' has been consumed.
func decodeObjectBody(dec *json.Decoder) (orderedObject, error) {
	var obj orderedObject
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return orderedObject{}, err
		}
		key, ok := keyTok.(string)
		if !ok {
			return orderedObject{}, fmt.Errorf("expected JSON object key")
		}
		raw, err := decodeValueRaw(dec)
		if err != nil {
			return orderedObject{}, err
		}
		obj.keys = append(obj.keys, key)
		obj.values = append(obj.values, raw)
	}
	endTok, err := dec.Token()
	if err != nil {
		return orderedObject{}, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return orderedObject{}, fmt.Errorf("expected '}' to close JSON object")
	}
	return obj, nil
}

func decodeValueRaw(dec *json.Decoder) ([]byte, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			var buf bytes.Buffer
			buf.WriteByte('{')
			first := true
			for dec.More() {
				keyTok, err := dec.Token()
				if err != nil {
					return nil, err
				}
				key, ok := keyTok.(string)
				if !ok {
					return nil, fmt.Errorf("expected JSON object key")
				}
				if !first {
					buf.WriteByte(',')
				}
				first = false
				kb, err := quoteJSONString(key)
				if err != nil {
					return nil, err
				}
				buf.Write(kb)
				buf.WriteByte(':')
				vb, err := decodeValueRaw(dec)
				if err != nil {
					return nil, err
				}
				buf.Write(vb)
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
				return nil, fmt.Errorf("expected '}' to close JSON object")
			}
			buf.WriteByte('}')
			return buf.Bytes(), nil
		case '[':
			var buf bytes.Buffer
			buf.WriteByte('[')
			first := true
			for dec.More() {
				if !first {
					buf.WriteByte(',')
				}
				first = false
				vb, err := decodeValueRaw(dec)
				if err != nil {
					return nil, err
				}
				buf.Write(vb)
			}
			endTok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			if delim, ok := endTok.(json.Delim); !ok || delim != ']' {
				return nil, fmt.Errorf("expected ']' to close JSON array")
			}
			buf.WriteByte(']')
			return buf.Bytes(), nil
		default:
			return nil, fmt.Errorf("unexpected JSON delimiter %q", t)
		}
	case string:
		return quoteJSONString(t)
	case json.Number:
		return []byte(t.String()), nil
	case bool:
		return []byte(strconv.FormatBool(t)), nil
	case nil:
		return []byte("null"), nil
	default:
		return nil, fmt.Errorf("unexpected JSON token %v", tok)
	}
}

func parseObjects(data []byte) ([]orderedObject, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("no JSON input: expected a JSON array of objects or newline-delimited JSON objects")
	}
	if trimmed[0] == '[' {
		return parseObjectArray(trimmed)
	}
	return parseNDJSON(trimmed)
}

func parseObjectArray(trimmed []byte) ([]orderedObject, error) {
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("parse JSON array: %w", err)
	}
	var objects []orderedObject
	for index := 1; dec.More(); index++ {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("parse JSON array entry %d: %w", index, err)
		}
		delim, ok := tok.(json.Delim)
		if !ok || delim != '{' {
			return nil, fmt.Errorf("JSON array entry %d is not an object", index)
		}
		obj, err := decodeObjectBody(dec)
		if err != nil {
			return nil, fmt.Errorf("parse JSON array entry %d: %w", index, err)
		}
		objects = append(objects, obj)
	}
	if _, err := dec.Token(); err != nil {
		return nil, fmt.Errorf("parse JSON array: %w", err)
	}
	if tok, err := dec.Token(); err != io.EOF {
		if err != nil {
			return nil, fmt.Errorf("parse JSON after array: %w", err)
		}
		return nil, fmt.Errorf("unexpected trailing JSON token %v after array", tok)
	}
	return objects, nil
}

func parseNDJSON(trimmed []byte) ([]orderedObject, error) {
	var objects []orderedObject
	for lineNo, line := range bytes.Split(trimmed, []byte("\n")) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		obj, err := decodeObject(dec)
		if err != nil {
			return nil, fmt.Errorf("parse NDJSON line %d: %w", lineNo+1, err)
		}
		if tok, err := dec.Token(); err != io.EOF {
			if err != nil {
				return nil, fmt.Errorf("parse NDJSON line %d: %w", lineNo+1, err)
			}
			return nil, fmt.Errorf("parse NDJSON line %d: unexpected trailing JSON token %v", lineNo+1, tok)
		}
		objects = append(objects, obj)
	}
	return objects, nil
}

func decodeJSONTable(data []byte) ([]string, [][]*string, error) {
	objects, err := parseObjects(data)
	if err != nil {
		return nil, nil, err
	}
	var columns []string
	colIndex := make(map[string]int)
	for _, obj := range objects {
		for _, key := range obj.keys {
			if _, ok := colIndex[key]; !ok {
				colIndex[key] = len(columns)
				columns = append(columns, key)
			}
		}
	}
	rows := make([][]*string, 0, len(objects))
	for _, obj := range objects {
		row := make([]*string, len(columns))
		for i, key := range obj.keys {
			row[colIndex[key]] = rawValueToCell(obj.values[i])
		}
		rows = append(rows, row)
	}
	return columns, rows, nil
}

func rawValueToCell(raw []byte) *string {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return &s
		}
	}
	s := string(trimmed)
	return &s
}

// DecodeDocuments parses input containing a JSON array of objects or
// newline-delimited JSON objects and returns each object as compact JSON.
func DecodeDocuments(data []byte) ([]json.RawMessage, error) {
	objects, err := parseObjects(data)
	if err != nil {
		return nil, err
	}
	docs := make([]json.RawMessage, 0, len(objects))
	for _, obj := range objects {
		var buf bytes.Buffer
		buf.WriteByte('{')
		for i, key := range obj.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := quoteJSONString(key)
			if err != nil {
				return nil, err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			buf.Write(obj.values[i])
		}
		buf.WriteByte('}')
		docs = append(docs, json.RawMessage(buf.Bytes()))
	}
	return docs, nil
}

// ExpandPath expands a leading ~ or ~/ using the current user's home directory.
func ExpandPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("path is empty")
	}
	if path == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory for %q: %w", path, err)
		}
		return home, nil
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory for %q: %w", path, err)
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

// ReadFile reads a file after expanding a leading ~.
func ReadFile(path string) ([]byte, error) {
	expanded, err := ExpandPath(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(expanded)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", expanded, err)
	}
	return data, nil
}

// WriteFile atomically writes data to path after expanding a leading ~.
// It writes a temporary file in the destination directory and renames it into
// place with mode 0600. Missing parent directories are not created.
func WriteFile(path string, data []byte) error {
	expanded, err := ExpandPath(path)
	if err != nil {
		return err
	}
	if info, err := os.Stat(expanded); err == nil {
		if info.IsDir() {
			return fmt.Errorf("write %q: target is a directory", expanded)
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("write %q: %w", expanded, err)
	}
	dir := filepath.Dir(expanded)
	dirInfo, err := os.Stat(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("write %q: parent directory %q does not exist", expanded, dir)
		}
		return fmt.Errorf("write %q: inspect parent directory %q: %w", expanded, dir, err)
	}
	if !dirInfo.IsDir() {
		return fmt.Errorf("write %q: parent path %q is not a directory", expanded, dir)
	}
	tmp, err := os.CreateTemp(dir, ".datamove-*.tmp")
	if err != nil {
		return fmt.Errorf("write %q: create temporary file in %q: %w", expanded, dir, err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("write %q: set temporary file mode: %w", expanded, err)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("write %q: write temporary file: %w", expanded, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("write %q: sync temporary file: %w", expanded, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("write %q: close temporary file: %w", expanded, err)
	}
	if err := os.Rename(tmpName, expanded); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("write %q: replace target: %w", expanded, err)
	}
	return nil
}
