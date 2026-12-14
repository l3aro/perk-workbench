package ternview

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExternalEditorReadsUpdatedDraft(t *testing.T) {
	dir := t.TempDir()
	editor := filepath.Join(dir, "editor")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\nprintf 'select 2' > \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("EDITOR", editor)
	v := newViewer(Snapshot{Statement: "select 1"})
	if !v.startExternalEditor() {
		t.Fatal("external editor did not start")
	}
	result := <-v.externalEditor
	if result.err != nil || result.value != "select 2" {
		t.Fatalf("result = %+v", result)
	}
}
