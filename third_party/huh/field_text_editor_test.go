package huh

import (
	"os"
	"path/filepath"
	"testing"

	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func setTextEditorTestTemp(t *testing.T, dir string) {
	t.Helper()
	// Unix uses TMPDIR; Windows selects TMP or TEMP through GetTempPath.
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	if filepath.Clean(os.TempDir()) != filepath.Clean(dir) {
		t.Skip("host temp directory cannot be overridden")
	}
}

func TestTextDeferredEditorDoesNotCreateDraft(t *testing.T) {
	dir := t.TempDir()
	setTextEditorTestTemp(t, dir)
	value := "sensitive draft"
	field := NewText().Value(&value).Editor("unused")
	field.WithKeyMap(NewDefaultKeyMap())
	_, cmd := field.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	if cmd == nil { t.Fatal("missing editor command") }
	_ = cmd()
	entries, err := os.ReadDir(dir)
	if err != nil { t.Fatal(err) }
	if len(entries) != 0 { t.Fatalf("deferred editor created files: %v", entries) }
}

// The test executable stands in for an editor, so the test works without a
// shell on every platform supported by Huh.
func TestTextEditorHelperProcess(t *testing.T) {
	if os.Getenv("HUH_EDITOR_TEST_HELPER") != "1" { return }
	args := os.Args
	for len(args) > 0 && args[0] != "--" { args = args[1:] }
	if len(args) != 4 || args[1] != "marker" || filepath.Ext(args[3]) != ".sql" { os.Exit(10) }
	content, err := os.ReadFile(args[3])
	if err != nil || string(content) != "sensitive draft\n" { os.Exit(11) }
	if err := os.WriteFile(args[3], []byte("edited"), 0o600); err != nil { os.Exit(12) }
	if args[2] == "failure" { os.Exit(7) }
	os.Exit(0)
}

func TestTextEditorProcessDraftLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name string
		wantErr bool
	}{
		{"success", false},
		{"failure", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			executable, err := os.Executable()
			if err != nil { t.Fatal(err) }
			setTextEditorTestTemp(t, dir)
			t.Setenv("HUH_EDITOR_TEST_HELPER", "1")
			p := &textEditorProcess{
				command: executable,
				args: []string{"-test.run=^TestTextEditorHelperProcess$", "--", "marker", tc.name},
				extension: "sql", initial: "sensitive draft\n",
			}
			err = p.Run()
			if (err != nil) != tc.wantErr { t.Fatalf("editor error = %v", err) }
			if !p.read || string(p.content) != "edited" { t.Fatalf("editor content = %q, read = %v", p.content, p.read) }
			entries, err := os.ReadDir(dir)
			if err != nil { t.Fatal(err) }
			if len(entries) != 0 { t.Fatalf("editor left files: %v", entries) }
		})
	}
}

func TestTextEditorProcessCreateFailurePreservesValue(t *testing.T) {
	setTextEditorTestTemp(t, filepath.Join(t.TempDir(), "missing"))
	p := &textEditorProcess{command: "unused", extension: "md", initial: "sensitive draft"}
	if err := p.Run(); err == nil { t.Fatal("expected draft creation error") }
	if p.read { t.Fatal("creation failure returned replacement content") }
}
