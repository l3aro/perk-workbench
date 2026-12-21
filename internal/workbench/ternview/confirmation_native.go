package ternview

import (
	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

// confirmSpec is one native modal confirmation. Tern draws the overlay and
// its backdrop; the viewer keeps routing keys and actions by the overlay's
// stable node key.
type confirmSpec struct {
	Key         string
	Title       string
	Meta        string
	Icon        ui.IconName
	Body        []tern.Element
	AcceptLabel string
	CancelLabel string
	AcceptKey   string
	Danger      bool
	Size        ui.Size
}

// actionID is the layer action a footer button sends. Buttons are keyed
// "accept" and "cancel" inside the overlay.
func (c confirmSpec) actionID(button string) string {
	return "layer." + c.Key + ".foot." + button
}

// overlay renders the modal confirmation. A centered card over a dimmed,
// pointer-blocking backdrop, with its actions in the footer bar.
func (c confirmSpec) overlay() tern.Element {
	acceptVariant := ui.ButtonPrimary
	if c.Danger {
		acceptVariant = ui.ButtonDanger
	}
	acceptLabel, cancelLabel := c.AcceptLabel, c.CancelLabel
	if acceptLabel == "" {
		acceptLabel = "Confirm"
	}
	if cancelLabel == "" {
		cancelLabel = "Cancel"
	}
	var acceptKeys []string
	if c.AcceptKey != "" {
		acceptKeys = []string{c.AcceptKey}
	}
	foot := ui.Row{
		Common:  ui.Common{Key: "foot"},
		Gap:     ui.GapSM,
		Justify: ui.JustifyEnd,
		Children: tern.Nodes{
			ui.Button{Common: ui.Common{Key: "cancel"}, Text: cancelLabel, Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
			ui.Button{Common: ui.Common{Key: "accept"}, Text: acceptLabel, Variant: acceptVariant, Keys: acceptKeys},
		},
	}
	size := c.Size
	if size == "" {
		size = ui.SizeSM
	}
	return ui.Overlay{
		Common:   ui.Common{Key: c.Key},
		Modal:    true,
		Size:     size,
		Icon:     c.Icon,
		Head:     ui.T(c.Title),
		Meta:     ui.T(c.Meta),
		Foot:     foot,
		Children: c.Body,
	}
}

// confirmSQL renders a SQL statement or preview as a highlighted code block.
func confirmSQL(text string) tern.Element {
	return confirmCodeLang(text, "sql")
}

// confirmJSON renders a JSON document preview as a highlighted code block.
func confirmJSON(text string) tern.Element {
	return confirmCodeLang(text, "json")
}

func confirmCodeLang(text, lang string) tern.Element {
	return ui.Code{Text: text, Lang: lang, Wrap: true}
}
