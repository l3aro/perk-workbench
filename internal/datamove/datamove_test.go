package datamove

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func derefRows(rows [][]*string) [][]string {
	out := make([][]string, len(rows))
	for i, row := range rows {
		out[i] = make([]string, len(row))
		for j, cell := range row {
			if cell == nil {
				out[i][j] = "<nil>"
			} else {
				out[i][j] = *cell
			}
		}
	}
	return out
}

func TestParseFormat(t *testing.T) {
	cases := map[string]Format{
		"csv":      FormatCSV,
		" CSV ":    FormatCSV,
		"tsv":      FormatTSV,
		"\tTsV\n":  FormatTSV,
		"JSON":     FormatJSON,
		"  json  ": FormatJSON,
	}
	for raw, want := range cases {
		got, err := ParseFormat(raw)
		if err != nil {
			t.Fatalf("ParseFormat(%q) error: %v", raw, err)
		}
		if got != want {
			t.Errorf("ParseFormat(%q) = %q, want %q", raw, got, want)
		}
	}
	if _, err := ParseFormat("xml"); err == nil {
		t.Error("ParseFormat(xml) succeeded, want error")
	}
	if _, err := ParseFormat(""); err == nil {
		t.Error("ParseFormat(empty) succeeded, want error")
	}
}

func TestEncodeCSVQuotingAndCells(t *testing.T) {
	columns := []string{"id", "name", "note"}
	rows := [][]*string{
		{new("1"), new(`O'Brien, "Bob"`), new("line1\nline2")},
		{new("2"), nil, new("")},
	}
	got, err := Encode(FormatCSV, columns, rows)
	if err != nil {
		t.Fatalf("Encode CSV: %v", err)
	}
	want := "id,name,note\n" +
		"1,\"O'Brien, \"\"Bob\"\"\",\"line1\nline2\"\n" +
		"2,,\n"
	if string(got) != want {
		t.Errorf("CSV output:\n%q\nwant:\n%q", got, want)
	}
	if strings.Contains(string(got), "\r\n") {
		t.Error("CSV output uses CRLF; want LF only")
	}

	cols, decoded, err := Decode(FormatCSV, got)
	if err != nil {
		t.Fatalf("Decode CSV: %v", err)
	}
	if !reflect.DeepEqual(cols, columns) {
		t.Errorf("decoded columns = %v, want %v", cols, columns)
	}
	wantDecoded := [][]string{
		{"1", `O'Brien, "Bob"`, "line1\nline2"},
		{"2", "", ""},
	}
	if !reflect.DeepEqual(derefRows(decoded), wantDecoded) {
		t.Errorf("decoded rows = %v, want %v", derefRows(decoded), wantDecoded)
	}
	if decoded[1][1] == nil || decoded[1][2] == nil || *decoded[1][1] != "" || *decoded[1][2] != "" {
		t.Errorf("empty CSV cells should decode to pointers to empty string, got %v, %v", decoded[1][1], decoded[1][2])
	}
}

func TestEncodeTSV(t *testing.T) {
	columns := []string{"a", "b", "c"}
	rows := [][]*string{
		{new("x,y"), new(`say "hi"`), nil},
		{new("tab\there"), new("new\nline"), new("")},
	}
	got, err := Encode(FormatTSV, columns, rows)
	if err != nil {
		t.Fatalf("Encode TSV: %v", err)
	}
	if !strings.Contains(string(got), "a\tb\tc\n") {
		t.Errorf("TSV header missing: %q", got)
	}
	if !strings.Contains(string(got), "\"tab\there\"") {
		t.Errorf("TSV tab field not quoted: %q", got)
	}
	cols, decoded, err := Decode(FormatTSV, got)
	if err != nil {
		t.Fatalf("Decode TSV: %v", err)
	}
	if !reflect.DeepEqual(cols, columns) {
		t.Errorf("decoded columns = %v, want %v", cols, columns)
	}
	wantDecoded := [][]string{
		{"x,y", `say "hi"`, ""},
		{"tab\there", "new\nline", ""},
	}
	if !reflect.DeepEqual(derefRows(decoded), wantDecoded) {
		t.Errorf("decoded rows = %v, want %v", derefRows(decoded), wantDecoded)
	}
}

func TestEncodeJSON(t *testing.T) {
	columns := []string{"id", "value", "id", "id_2"}
	rows := [][]*string{
		{new("001"), new("42"), nil, new("x")},
		{new("002"), nil, new("true"), new("")},
	}
	got, err := Encode(FormatJSON, columns, rows)
	if err != nil {
		t.Fatalf("Encode JSON: %v", err)
	}
	var parsed []map[string]any
	if err := json.Unmarshal(got, &parsed); err != nil {
		t.Fatalf("Encode JSON produced invalid JSON: %v\n%s", err, got)
	}
	if len(parsed) != 2 {
		t.Fatalf("got %d objects, want 2", len(parsed))
	}
	if parsed[0]["id"] != "001" {
		t.Errorf("id should remain string \"001\", got %#v", parsed[0]["id"])
	}
	if parsed[0]["value"] != "42" {
		t.Errorf("value should remain string \"42\", got %#v", parsed[0]["value"])
	}
	if parsed[0]["id_2"] != nil {
		t.Errorf("nil cell should be null, got %#v", parsed[0]["id_2"])
	}
	if parsed[0]["id_2_2"] != "x" {
		t.Errorf("fourth column should be id_2_2, got %#v", parsed[0]["id_2_2"])
	}
	if parsed[1]["value"] != nil {
		t.Errorf("nil cell should be null, got %#v", parsed[1]["value"])
	}
	if parsed[1]["id_2"] != "true" {
		t.Errorf("third column should be id_2, got map %v", parsed[1])
	}
	if parsed[1]["id_2_2"] != "" {
		t.Errorf("fourth column should be id_2_2, got map %v", parsed[1])
	}
	// Ensure key order matches column order with disambiguated names.
	dec := json.NewDecoder(strings.NewReader(string(got)))
	dec.UseNumber()
	var raw []map[string]any
	if err := dec.Decode(&raw); err != nil {
		t.Fatal(err)
	}
	// Check textual key order in first object.
	first := string(got)
	order := []string{`"id":`, `"value":`, `"id_2":`, `"id_2_2":`}
	last := -1
	for _, key := range order {
		idx := strings.Index(first, key)
		if idx < 0 {
			t.Fatalf("missing key %s in %s", key, first)
		}
		if idx <= last {
			t.Errorf("key %s appears out of order in %s", key, first)
		}
		last = idx
	}

	empty, err := Encode(FormatJSON, columns, nil)
	if err != nil {
		t.Fatalf("Encode JSON empty: %v", err)
	}
	if strings.TrimSpace(string(empty)) != "[]" {
		t.Errorf("zero rows JSON = %q, want []", empty)
	}
}

func TestDecodeJSONArray(t *testing.T) {
	data := []byte(`[
		{"a":"hello","b":null,"n":123.450,"flag":true},
		{"b":"world","c":{"x":1,"y":[1,2]},"a":"again","missing":null}
	]`)
	cols, rows, err := Decode(FormatJSON, data)
	if err != nil {
		t.Fatalf("Decode JSON: %v", err)
	}
	wantCols := []string{"a", "b", "n", "flag", "c", "missing"}
	if !reflect.DeepEqual(cols, wantCols) {
		t.Errorf("columns = %v, want %v", cols, wantCols)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	want0 := []string{"hello", "<nil>", "123.450", "true", "<nil>", "<nil>"}
	if got := derefRows(rows)[0]; !reflect.DeepEqual(got, want0) {
		t.Errorf("row 0 = %v, want %v", got, want0)
	}
	want1 := []string{"again", "world", "<nil>", "<nil>", `{"x":1,"y":[1,2]}`, "<nil>"}
	if got := derefRows(rows)[1]; !reflect.DeepEqual(got, want1) {
		t.Errorf("row 1 = %v, want %v", got, want1)
	}
}

func TestDecodeJSONNDJSON(t *testing.T) {
	data := []byte("\n{\"b\":2,\"a\":\"first\"}\n\n{\"a\":null,\"c\":false}\n")
	cols, rows, err := Decode(FormatJSON, data)
	if err != nil {
		t.Fatalf("Decode NDJSON: %v", err)
	}
	wantCols := []string{"b", "a", "c"}
	if !reflect.DeepEqual(cols, wantCols) {
		t.Errorf("columns = %v, want %v", cols, wantCols)
	}
	wantRows := [][]string{
		{"2", "first", "<nil>"},
		{"<nil>", "<nil>", "false"},
	}
	if !reflect.DeepEqual(derefRows(rows), wantRows) {
		t.Errorf("rows = %v, want %v", derefRows(rows), wantRows)
	}
	if rows[1][1] != nil {
		t.Errorf("null cell should be nil, got %q", *rows[1][1])
	}
	if rows[0][2] != nil {
		t.Errorf("missing cell should be nil, got %q", *rows[0][2])
	}
}

func TestDecodeJSONErrors(t *testing.T) {
	bad := []string{
		"",
		"   \n\t",
		`[{"a":1}, 2]`,
		`[{"a":1}] trailing`,
		`{"a":1`,
		`{"a":1} {"b":2}`,
		`[{"a":1},]`,
		`123`,
	}
	for _, input := range bad {
		if _, _, err := Decode(FormatJSON, []byte(input)); err == nil {
			t.Errorf("Decode(%q) succeeded, want error", input)
		}
	}
}

func TestDecodeCSVBOMAndMalformed(t *testing.T) {
	data := []byte("\xEF\xBB\xBFname,age\nAlice,30\n")
	cols, rows, err := Decode(FormatCSV, data)
	if err != nil {
		t.Fatalf("Decode CSV with BOM: %v", err)
	}
	if !reflect.DeepEqual(cols, []string{"name", "age"}) {
		t.Errorf("BOM not stripped from header: %q", cols[0])
	}
	want := [][]string{{"Alice", "30"}}
	if !reflect.DeepEqual(derefRows(rows), want) {
		t.Errorf("rows = %v, want %v", derefRows(rows), want)
	}

	// Header-only is valid and yields zero rows.
	cols, rows, err = Decode(FormatCSV, []byte("a,b\n"))
	if err != nil {
		t.Fatalf("header-only CSV error: %v", err)
	}
	if !reflect.DeepEqual(cols, []string{"a", "b"}) || len(rows) != 0 {
		t.Errorf("header-only decode = %v, %d rows", cols, len(rows))
	}

	bad := []struct {
		name  string
		input string
		want  string
	}{
		{"empty", "", "empty"},
		{"blank header", "a,,c\n1,2,3\n", "blank"},
		{"ragged", "a,b\n1\n", "record 2"},
		{"extra field", "a,b\n1,2,3\n", "record 2"},
		{"bad quote", "a,b\n\"unterminated,2\n", "record"},
	}
	for _, tc := range bad {
		_, _, err := Decode(FormatCSV, []byte(tc.input))
		if err == nil {
			t.Errorf("%s: expected error", tc.name)
			continue
		}
		if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.want)) {
			t.Errorf("%s: error %q does not mention %q", tc.name, err, tc.want)
		}
	}
	if _, _, err := Decode(FormatTSV, []byte("")); err == nil {
		t.Error("empty TSV should error")
	}
	if _, _, err := Decode("xml", []byte("a\n")); err == nil {
		t.Error("unknown format should error")
	}
}

func TestDecodeDocuments(t *testing.T) {
	arrayInput := []byte(`[ {"b": 2, "a": [1, true]}, {"c": "x"} ]`)
	docs, err := DecodeDocuments(arrayInput)
	if err != nil {
		t.Fatalf("DecodeDocuments array: %v", err)
	}
	if len(docs) != 2 {
		t.Fatalf("got %d docs, want 2", len(docs))
	}
	if string(docs[0]) != `{"b":2,"a":[1,true]}` {
		t.Errorf("doc 0 = %s", docs[0])
	}
	if string(docs[1]) != `{"c":"x"}` {
		t.Errorf("doc 1 = %s", docs[1])
	}
	for _, doc := range docs {
		var v any
		if err := json.Unmarshal(doc, &v); err != nil {
			t.Errorf("doc is not valid compact JSON: %v (%s)", err, doc)
		}
	}

	ndjson := []byte("\n{\"b\":2,\"a\":\"x\"}\n\n{\"c\":null}\n")
	docs, err = DecodeDocuments(ndjson)
	if err != nil {
		t.Fatalf("DecodeDocuments NDJSON: %v", err)
	}
	if len(docs) != 2 || string(docs[0]) != `{"b":2,"a":"x"}` || string(docs[1]) != `{"c":null}` {
		t.Errorf("NDJSON docs = %#v", docs)
	}

	emptyArray, err := DecodeDocuments([]byte("[]"))
	if err != nil {
		t.Errorf("empty array should be valid: %v", err)
	}
	if len(emptyArray) != 0 {
		t.Errorf("empty array produced %d docs", len(emptyArray))
	}

	bad := []string{
		"",
		"  \n ",
		"123",
		`[{"a":1}, "notobject"]`,
		`{"a":1` + "\n",
		`[{"a":1}] extra`,
	}
	for _, input := range bad {
		if _, err := DecodeDocuments([]byte(input)); err == nil {
			t.Errorf("DecodeDocuments(%q) succeeded, want error", input)
		}
	}
}

func TestExpandPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ExpandPath("~/data/out.csv")
	if err != nil {
		t.Fatalf("ExpandPath ~/...: %v", err)
	}
	if want := filepath.Join(home, "data", "out.csv"); got != want {
		t.Errorf("ExpandPath = %q, want %q", got, want)
	}
	got, err = ExpandPath("~")
	if err != nil {
		t.Fatalf("ExpandPath ~: %v", err)
	}
	if got != home {
		t.Errorf("ExpandPath(~) = %q, want %q", got, home)
	}
	rel := filepath.Join("tmp", "file.csv")
	if got, err := ExpandPath(rel); err != nil || got != rel {
		t.Errorf("ExpandPath(%q) = %q, %v; want unchanged", rel, got, err)
	}
	if got, err := ExpandPath("~other/x"); err != nil || got != "~other/x" {
		t.Errorf("ExpandPath(~other/x) = %q, %v; want unchanged", got, err)
	}
	for _, blank := range []string{"", "   ", "\t\n"} {
		if _, err := ExpandPath(blank); err == nil {
			t.Errorf("ExpandPath(%q) succeeded, want error", blank)
		}
	}
}

func TestWriteReadFileRoundTripAndMode(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out.csv")
	payload := []byte("a,b\n1,2\n")

	if err := WriteFile(target, payload); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := ReadFile(target)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(got) != string(payload) {
		t.Errorf("ReadFile = %q, want %q", got, payload)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %o, want 600", info.Mode().Perm())
	}

	// Overwrite existing file atomically and verify no temp files remain.
	payload2 := []byte("updated\n")
	if err := WriteFile(target, payload2); err != nil {
		t.Fatalf("WriteFile overwrite: %v", err)
	}
	got, err = ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload2) {
		t.Errorf("overwritten content = %q, want %q", got, payload2)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "out.csv" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("leftover temp files in dir: %v", names)
	}
}

func TestWriteFileErrors(t *testing.T) {
	dir := t.TempDir()

	// Refuses directory target.
	sub := filepath.Join(dir, "adir")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(sub, []byte("x")); err == nil {
		t.Error("WriteFile on directory succeeded, want error")
	} else if !strings.Contains(err.Error(), "directory") {
		t.Errorf("directory error = %q, want mention of directory", err)
	}

	// Missing parent directory is an error and is not created.
	missing := filepath.Join(dir, "missing", "file.txt")
	if err := WriteFile(missing, []byte("x")); err == nil {
		t.Error("WriteFile with missing parent succeeded, want error")
	} else if !strings.Contains(err.Error(), "parent directory") {
		t.Errorf("missing parent error = %q", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "missing")); !os.IsNotExist(err) {
		t.Errorf("missing parent directory was created (stat err = %v)", err)
	}

	if err := WriteFile("   ", []byte("x")); err == nil {
		t.Error("WriteFile blank path succeeded, want error")
	}
	if _, err := ReadFile(filepath.Join(dir, "nope")); err == nil {
		t.Error("ReadFile missing file succeeded, want error")
	}
}
