package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func TestModel_ctrlEEditsFocusedText(t *testing.T) {
	// Given
	editor := filepath.Join(t.TempDir(), "editor.sh")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\nprintf 'SELECT 2' > \"$1\"\n"), 0o700); err != nil {
		t.Fatalf("writing editor script: %v", err)
	}
	t.Setenv("EDITOR", editor)
	t.Setenv("TMPDIR", t.TempDir())
	model := readyModel(t)
	model.Focus, model.Tab = focusWorkspace, tabQuery
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
	model = updated.(Model)

	// When
	updated, command := model.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	model = updated.(Model)
	if command == nil {
		t.Fatal("SQL Huh Text Ctrl+E returned no editor command")
	}
	process, complete, err := queryEditorProcess(model.queryLog.editor.value, model.queryLog.editorEditTag)
	if err != nil {
		t.Fatalf("creating SQL editor process: %v", err)
	}
	updated, _ = model.Update(complete(process.Run()))
	model = updated.(Model)

	// Then
	if got := model.queryLog.editor.value; got != "SELECT 2" {
		t.Fatalf("SQL Huh Text editor value = %q, want SELECT 2", got)
	}
}

func TestModel_sqlEditorCompletionReportsError(t *testing.T) {
	// Given
	model := readyModel(t)
	model.Focus, model.Tab = focusWorkspace, tabQuery
	beginInsert(model.overlay.formMode, model.queryLog.editor)
	model.queryLog.editorEditTag = 1

	// When
	updated, _ := model.Update(externalEditorFinishedMsg{tag: 1, err: errors.New("editor failed")})
	model = updated.(Model)

	// Then
	if !strings.Contains(model.Status, "editor failed") {
		t.Fatalf("editor error status = %q", model.Status)
	}
}

func TestModel_sqlEditorCompletionReportsStaleTarget(t *testing.T) {
	// Given
	model := readyModel(t)
	model.Focus, model.Tab = focusWorkspace, tabQuery
	beginInsert(model.overlay.formMode, model.queryLog.editor)
	model.queryLog.editorEditTag = 1
	model.Focus = focusSchema

	// When
	updated, _ := model.Update(externalEditorFinishedMsg{tag: 1, value: "SELECT 2"})
	model = updated.(Model)

	// Then
	if got := model.Status; got != "editor target is no longer focused" {
		t.Fatalf("stale editor status = %q", got)
	}
}

func TestModel_ctrlEEditsFocusedHuhInput(t *testing.T) {
	// Given
	editor := filepath.Join(t.TempDir(), "editor.sh")
	if err := os.WriteFile(editor, []byte("#!/bin/sh\nprintf 'after' > \"$1\"\n"), 0o700); err != nil {
		t.Fatalf("writing editor script: %v", err)
	}
	t.Setenv("EDITOR", editor)
	t.Setenv("TMPDIR", t.TempDir())
	model := readyModel(t)
	model.State = stateConnection
	model.connection.component.Form.SetFocus(connectionFocusForm)
	model.connection.component.Form.Values.Name = "before"
	model.overlay.formMode.BeginHuh(model.connection.component.Form.FocusForm())
	updated, _ := model.Update(model.connection.component.Form.Huh.NextField()())
	model = updated.(Model)

	// When
	updated, command := model.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})
	model = updated.(Model)
	if command == nil {
		t.Fatal("connection Huh Input Ctrl+E returned no editor command")
	}
	process, complete, err := externalEditorProcess("before", model.queryLog.editorEditTag, externalEditorLocation{kind: externalEditorTargetConnection, key: "name"})
	if err != nil {
		t.Fatalf("creating connection editor process: %v", err)
	}
	updated, _ = model.Update(complete(process.Run()))
	model = updated.(Model)

	// Then
	if got := model.connection.component.Form.Values.Name; got != "after" {
		t.Fatalf("connection editor value = %q, want after", got)
	}
}

type editorPanicTrigger struct{}
type editorPanicModel struct{}

func (editorPanicModel) Init() tea.Cmd { return nil }
func (m editorPanicModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if _, ok := msg.(editorPanicTrigger); ok {
		return m, func() tea.Msg { panic("editor shutdown test") }
	}
	return m, nil
}
func (editorPanicModel) View() tea.View { return tea.NewView("") }

func TestDeferredEditorCommandPanicLeavesNoDraft(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("EDITOR", "true")
	command, err := externalEditorCommand("sensitive draft", 1, externalEditorLocation{kind: externalEditorTargetQuery})
	if err != nil {
		t.Fatal(err)
	}

	p := tea.NewProgram(editorPanicModel{}, tea.WithInput(nil), tea.WithOutput(io.Discard), tea.WithoutSignalHandler())
	done := make(chan error, 1)
	go func() { _, err := p.Run(); done <- err }()
	started := make(chan struct{})
	go func() {
		_ = p.WithTerminal(func(ctx context.Context, _ io.Reader, _ io.Writer) error {
			close(started)
			<-ctx.Done()
			return ctx.Err()
		})
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("terminal owner did not start")
	}
	p.Send(command())
	p.Send(editorPanicTrigger{})
	select {
	case err := <-done:
		if !errors.Is(err, tea.ErrProgramPanic) {
			t.Fatalf("program error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("program did not terminate")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("discarded editor left files: %v", entries)
	}
}

func TestExternalEditorDraftLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name    string
		script  string
		wantErr bool
	}{
		{"success", "#!/bin/sh\nprintf 'edited' > \"$1\"\n", false},
		{"editor failure", "#!/bin/sh\nexit 7\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			editor := filepath.Join(t.TempDir(), "editor.sh")
			if err := os.WriteFile(editor, []byte(tc.script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("EDITOR", editor)
			t.Setenv("TMPDIR", dir)
			process, complete, err := queryEditorProcess("sensitive draft", 1)
			if err != nil {
				t.Fatal(err)
			}
			assertNoDraft := func() {
				t.Helper()
				entries, err := os.ReadDir(dir)
				if err != nil {
					t.Fatal(err)
				}
				if len(entries) != 0 {
					t.Fatalf("editor left files: %v", entries)
				}
			}
			// A deferred or discarded Exec must never create the draft.
			assertNoDraft()
			err = process.Run()
			if (err != nil) != tc.wantErr {
				t.Fatalf("editor error = %v", err)
			}
			assertNoDraft()
			msg := complete(err).(externalEditorFinishedMsg)
			if !tc.wantErr && msg.value != "edited" {
				t.Fatalf("edited value = %q", msg.value)
			}
			if tc.wantErr && msg.err == nil {
				t.Fatal("missing editor error")
			}
		})
	}
}

func TestModel_ctrlEIgnoresFocusedHuhSelect(t *testing.T) {
	// Given
	t.Setenv("EDITOR", "true")
	model := readyModel(t)
	model.State = stateConnection
	model.connection.component.Form.SetFocus(connectionFocusForm)
	model.overlay.formMode.BeginHuh(model.connection.component.Form.FocusForm())

	// When
	_, command := model.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModCtrl})

	// Then
	if command != nil {
		t.Fatal("connection Huh Select Ctrl+E returned an editor command")
	}
}
