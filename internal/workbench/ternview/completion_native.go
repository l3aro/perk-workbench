package ternview

import (
	"strconv"
	"strings"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

const completionPopupLimit = 8

// openCompletion opens the Ctrl+Space completion list at the caret. The
// inline ghost keeps offering the strongest candidate; the popup lets the
// user pick another one.
func (v *viewer) openCompletion() bool {
	if v.focus != 0 || v.selecting || v.vimMode && !v.vimInsert {
		return false
	}
	start, prefix := v.completionSpan()
	if prefix == "" {
		start = v.cursor
	}
	lower := strings.ToLower(prefix)
	var items []string
	for _, candidate := range v.completionCandidates() {
		if strings.EqualFold(candidate, prefix) {
			continue
		}
		if lower != "" && !strings.HasPrefix(strings.ToLower(candidate), lower) {
			continue
		}
		items = append(items, candidate)
		if len(items) == 50 {
			break
		}
	}
	if len(items) == 0 {
		v.message = "No completions"
		return false
	}
	v.completionOpen, v.completionPrefixStart, v.completionIndex = true, start, 0
	v.completionItems = items
	return true
}

func (v *viewer) closeCompletion() {
	v.completionOpen = false
	v.completionItems = nil
	v.completionPrefixStart, v.completionIndex = 0, 0
}

func (v *viewer) completionDown(delta int) {
	if !v.completionOpen || len(v.completionItems) == 0 {
		return
	}
	v.completionIndex = (v.completionIndex + delta + len(v.completionItems)) % len(v.completionItems)
}

// acceptCompletionChoice replaces the typed prefix with the selected entry.
func (v *viewer) acceptCompletionChoice() bool {
	if !v.completionOpen || v.completionIndex < 0 || v.completionIndex >= len(v.completionItems) {
		return false
	}
	item := v.completionItems[v.completionIndex]
	start := v.completionPrefixStart
	if start < 0 || start > v.cursor || v.cursor > len(v.draft) {
		v.closeCompletion()
		return false
	}
	v.closeCompletion()
	v.anchor, v.selecting = start, true
	v.replaceSelection([]rune(item))
	return true
}

// completionKey owns the popup keys and closes the list on any other key so
// normal editing continues.
func (v *viewer) completionKey(e tern.Key) (bool, bool) {
	switch {
	case e.Is("escape"):
		v.closeCompletion()
		return true, false
	case e.Is("up"), e.Is("ctrl+p"):
		v.completionDown(-1)
		return true, false
	case e.Is("down"), e.Is("ctrl+n"):
		v.completionDown(1)
		return true, false
	case e.Is("tab"), e.Is("enter"):
		v.acceptCompletionChoice()
		return true, false
	}
	v.closeCompletion()
	return false, false
}

func (v *viewer) completionOverlay() tern.Element {
	visible := min(len(v.completionItems), completionPopupLimit)
	start := 0
	if v.completionIndex >= visible {
		start = v.completionIndex - visible + 1
	}
	rows := tern.Nodes{}
	for i := start; i < start+visible; i++ {
		variant := ui.ButtonQuiet
		if i == v.completionIndex {
			variant = ui.ButtonPrimary
		}
		rows = append(rows, ui.Button{Common: ui.Common{Key: "option-" + strconv.Itoa(i), Grow: 1}, Text: v.completionItems[i], Variant: variant})
	}
	return ui.Overlay{
		Common: ui.Common{Key: "completion"},
		Modal:  true,
		Size:   ui.SizeSM,
		Icon:   ui.IconKeyboard,
		Head:   ui.T("Complete"),
		Meta:   ui.T(strconv.Itoa(len(v.completionItems)) + " matches"),
		Foot: ui.Row{Common: ui.Common{Key: "foot"}, Justify: ui.JustifyEnd, Children: tern.Nodes{
			ui.Text{Spans: []ui.Span{{T: "Tab/Enter accept · ↑/↓ choose · Esc close", S: "muted"}}},
		}},
		Children: rows,
	}
}
