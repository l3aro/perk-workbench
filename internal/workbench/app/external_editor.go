package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
	"github.com/l3aro/perk-workbench/third_party/huh"
)

type externalEditorTargetKind uint8

const (
	externalEditorTargetQuery externalEditorTargetKind = iota
	externalEditorTargetConnection
	externalEditorTargetColumn
	externalEditorTargetBrowse
	externalEditorTargetIndex
	externalEditorTargetForeignKey
	externalEditorTargetTable
)

type externalEditorLocation struct {
	kind externalEditorTargetKind
	key  string
}

type externalEditorTarget interface {
	ExternalEditorValue() string
	SetExternalEditorValue(string)
	Focus() tea.Cmd
}

type externalEditorFinishedMsg struct {
	tag      uint64
	location externalEditorLocation
	value    string
	err      error
}

func (m *Model) openExternalEditor() (tea.Cmd, bool) {
	target, location, ok := m.focusedExternalEditor()
	if !ok {
		return nil, false
	}
	m.queryLog.editorEditTag++
	command, err := externalEditorCommand(target.ExternalEditorValue(), m.queryLog.editorEditTag, location)
	if err != nil {
		m.setStatus(safeText(fmt.Sprintf("opening editor: %v", err)))
		return nil, true
	}
	return command, true
}

func (m *Model) focusedExternalEditor() (externalEditorTarget, externalEditorLocation, bool) {
	if m.queryEditorActive() && m.overlay.formMode.Editing() {
		return m.queryLog.editor, externalEditorLocation{kind: externalEditorTargetQuery}, true
	}
	if !m.overlay.formMode.Editing() {
		return nil, externalEditorLocation{}, false
	}

	var (
		form     *huh.Form
		location externalEditorLocation
	)
	switch {
	case m.browse.component.CellEditor != nil:
		return nil, externalEditorLocation{}, false
	case m.State == stateConnection && m.connection.component.Form.Focus == connectionFocusForm && m.connection.component.Form.Confirmation == nil:
		form, location.kind = m.connection.component.Form.Huh, externalEditorTargetConnection
	case m.schema.component.Structure.ColumnForm.Active() && !m.schema.component.Structure.ColumnForm.Confirming():
		form, location.kind = m.schema.component.Structure.ColumnForm.Form, externalEditorTargetColumn
	case m.browse.component.Form.Active() && !m.browse.component.Form.Confirming():
		form, location.kind = m.browse.component.Form.Form, externalEditorTargetBrowse
	case m.schema.component.Structure.IndexForm.Active() && !m.schema.component.Structure.IndexForm.Confirming():
		form, location.kind = m.schema.component.Structure.IndexForm.Form, externalEditorTargetIndex
	case m.schema.component.Structure.ForeignKeyForm.Active() && !m.schema.component.Structure.ForeignKeyForm.Confirming():
		form, location.kind = m.schema.component.Structure.ForeignKeyForm.Form, externalEditorTargetForeignKey
	case m.tableFormOpen():
		form, location.kind = m.schema.component.Structure.TableForm.Form, externalEditorTargetTable
	default:
		return nil, externalEditorLocation{}, false
	}
	if form == nil {
		return nil, externalEditorLocation{}, false
	}
	target, ok := form.GetFocusedField().(externalEditorTarget)
	if !ok {
		return nil, externalEditorLocation{}, false
	}
	location.key = form.GetFocusedField().GetKey()
	return target, location, true
}

func externalEditorCommand(value string, tag uint64, location externalEditorLocation) (tea.Cmd, error) {
	command, complete, err := externalEditorProcess(value, tag, location)
	if err != nil {
		return nil, err
	}
	return tea.Exec(command, complete), nil
}

func queryEditorProcess(value string, tag uint64) (*editorProcess, tea.ExecCallback, error) {
	return externalEditorProcess(value, tag, externalEditorLocation{kind: externalEditorTargetQuery})
}

func externalEditorProcess(value string, tag uint64, location externalEditorLocation) (*editorProcess, tea.ExecCallback, error) {
	editor := strings.Fields(os.Getenv("EDITOR"))
	if len(editor) == 0 {
		return nil, nil, fmt.Errorf("$EDITOR is not set")
	}
	extension := "txt"
	if location.kind == externalEditorTargetQuery {
		extension = "sql"
	}
	process := &editorProcess{editor: editor, initial: value, extension: extension}
	return process, func(runErr error) tea.Msg {
		return externalEditorFinishedMsg{tag: tag, location: location, value: process.updated, err: runErr}
	}, nil
}

// editorProcess creates the draft only once Exec actually starts. The file is
// removed before Run returns, including when the editor fails.
type editorProcess struct {
	editor                      []string
	initial, extension, updated string
	stdin                       io.Reader
	stdout, stderr              io.Writer
}

func (p *editorProcess) SetStdin(r io.Reader)  { p.stdin = r }
func (p *editorProcess) SetStdout(w io.Writer) { p.stdout = w }
func (p *editorProcess) SetStderr(w io.Writer) { p.stderr = w }

func (p *editorProcess) Run() (result error) {
	file, err := os.CreateTemp("", "perk-workbench-editor-*."+p.extension)
	if err != nil {
		return fmt.Errorf("creating editor file: %w", err)
	}
	name := file.Name()
	defer func() {
		if err := os.Remove(name); err != nil {
			result = errors.Join(result, fmt.Errorf("removing editor file: %w", err))
		}
	}()
	if _, err := file.WriteString(p.initial); err != nil {
		_ = file.Close()
		return fmt.Errorf("writing editor file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("closing editor file: %w", err)
	}
	command := exec.Command(p.editor[0], append(p.editor[1:], name)...)
	command.Stdin, command.Stdout, command.Stderr = p.stdin, p.stdout, p.stderr
	if err := command.Run(); err != nil {
		return err
	}
	updated, err := os.ReadFile(name)
	if err != nil {
		return fmt.Errorf("reading editor file: %w", err)
	}
	p.updated = string(updated)
	return nil
}

func (m Model) updateExternalEditor(message externalEditorFinishedMsg) (tea.Model, tea.Cmd) {
	target, location, ok := m.focusedExternalEditor()
	if message.tag != m.queryLog.editorEditTag || !ok || message.location != location {
		m.setStatus("editor target is no longer focused")
		return m, nil
	}
	if message.err != nil {
		m.setStatus(safeText(fmt.Sprintf("editor failed: %v", message.err)))
		return m, nil
	}
	target.SetExternalEditorValue(message.value)
	if target == m.queryLog.editor && m.queryLog.editor.value != message.value {
		m.queryLog.editorValidity = sqlValidityPending
		return m, tea.Batch(target.Focus(), m.scheduleSQLValidation())
	}
	return m, target.Focus()
}
