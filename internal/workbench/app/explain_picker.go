package app

import (
	"strings"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
	"github.com/l3aro/perk-workbench/third_party/huh"
)

type explainPicker struct {
	form      *huh.Form
	modes     []sharedsql.ExplainMode
	selection string
	statement string
}

// newExplainPicker presents the driver-advertised explain modes for one
// statement. Availability and dialect rules belong to the driver's
// ExplainProvider, never to the workbench.
func newExplainPicker(modes []sharedsql.ExplainMode, statement string, width int) *explainPicker {
	if len(modes) == 0 || strings.TrimSpace(statement) == "" {
		return nil
	}
	picker := &explainPicker{modes: append([]sharedsql.ExplainMode(nil), modes...), selection: modes[0].ID, statement: statement}
	choices := make([]huh.Option[string], len(modes))
	for index, mode := range modes {
		label := mode.Label
		if mode.Description != "" {
			label += " — " + mode.Description
		}
		choices[index] = huh.NewOption(label, mode.ID)
	}
	picker.form = newForm(huh.NewGroup(
		huh.NewSelect[string]().Key("explain").Title("Explain query with").Options(choices...).Value(&picker.selection),
	)).WithShowHelp(width >= 40).WithWidth(max(width, 1))
	return picker
}

func (p *explainPicker) Update(message tea.Msg) tea.Cmd {
	form, command := p.form.Update(message)
	p.form = form.(*huh.Form)
	return command
}

func (p *explainPicker) completed() bool { return p.form.State == huh.StateCompleted }

func (p *explainPicker) setWidth(width int) {
	p.form.WithWidth(max(width, 1)).WithShowHelp(width >= 40)
}

func (p *explainPicker) selectedMode() (sharedsql.ExplainMode, bool) {
	for _, mode := range p.modes {
		if mode.ID == p.selection {
			return mode, true
		}
	}
	return sharedsql.ExplainMode{}, false
}
