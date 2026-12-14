package ternview

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/stencil-hq/tern-sdk/go/tern"
	"github.com/stencil-hq/tern-sdk/go/tern/el"
	"github.com/stencil-hq/tern-sdk/go/tern/ui"
)

const notificationPageSize = 10

// A persisted ID can arrive after the entry was shown. Its displayed fields
// remain stable across that transition, so use them to preserve selection.
func sameNotification(a, b NotificationEntry) bool {
	if a.ID != 0 && b.ID != 0 {
		return a.ID == b.ID
	}
	a.ID, b.ID = 0, 0
	return a == b
}

func (v *viewer) remapNotificationSelection(entries []NotificationEntry) {
	v.notificationGeneration++
	if v.notificationRow < 0 || v.notificationRow >= len(v.snapshot.Notifications) {
		if len(v.snapshot.Notifications) == 0 && !v.notificationsOpen {
			v.notificationRow = 0
		} else {
			v.notificationRow = -1
		}
		return
	}
	selected := v.snapshot.Notifications[v.notificationRow]
	v.notificationRow = -1
	for i, entry := range entries {
		if sameNotification(selected, entry) {
			v.notificationRow = i
			break
		}
	}
}

// openNotifications opens the notifications sheet. The sheet is an overlay,
// never a workspace tab, so the workspace keeps its own tabs and content.
func (v *viewer) openNotifications(popup bool) {
	v.notificationsOpen, v.paletteOpen = true, false
	if popup && v.snapshot.NotificationPopup != nil {
		v.notificationRow = -1
		for i, entry := range v.snapshot.Notifications {
			if sameNotification(entry, *v.snapshot.NotificationPopup) {
				v.notificationRow = i
				break
			}
		}
	} else if v.notificationRow < 0 && len(v.snapshot.Notifications) > 0 {
		v.notificationRow = 0
	}
}

func (v *viewer) closeNotifications() {
	v.notificationsOpen = false
}

func (v *viewer) moveNotificationPage(delta int) {
	if count := len(v.snapshot.Notifications); count > 0 {
		page := min(max(max(v.notificationRow, 0)/notificationPageSize+delta, 0), (count-1)/notificationPageSize)
		v.notificationRow = page * notificationPageSize
	}
}

func (v *viewer) selectNotification(item string) bool {
	if !v.notificationsOpen {
		return false
	}
	prefix := fmt.Sprintf("layer.notifications.list.item-%d-", v.notificationGeneration)
	n, ok := strings.CutPrefix(item, prefix)
	i, err := strconv.Atoi(n)
	if !ok || err != nil || i < 0 || i >= len(v.snapshot.Notifications) {
		return false
	}
	v.notificationRow = i
	return true
}

// notificationKey drives the notifications sheet while it is open. The sheet
// is modal, so every other key is swallowed instead of reaching the workspace
// behind it.
func (v *viewer) notificationKey(key tern.Key) (bool, bool) {
	switch {
	case key.Is("escape"), key.Is("tab"), key.Is("shift+tab"):
		v.closeNotifications()
		return true, true
	case key.Is("up"), key.Is("k"):
		v.notificationRow = max(0, v.notificationRow-1)
	case key.Is("down"), key.Is("j"):
		v.notificationRow = min(max(0, len(v.snapshot.Notifications)-1), v.notificationRow+1)
	case key.Is("home"):
		v.notificationRow = 0
	case key.Is("end"):
		v.notificationRow = max(0, len(v.snapshot.Notifications)-1)
	case key.Is("page_up"), key.Is("p"):
		v.moveNotificationPage(-1)
	case key.Is("page_down"), key.Is("n"):
		v.moveNotificationPage(1)
	default:
		return false, true
	}
	return true, true
}

// notificationLevel resolves an entry's level to the icon, tone and span
// style the sheet renders for it.
func notificationLevel(level string) (ui.IconName, ui.Tone, string) {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "error":
		return ui.IconXCircle, ui.ToneError, "error"
	case "warning", "warn":
		return ui.IconWarn, ui.ToneWarning, "warning"
	case "debug":
		return ui.IconNote, ui.ToneMuted, "muted"
	case "info":
		return ui.IconInfo, ui.ToneInfo, "info"
	}
	return "", ui.ToneNeutral, "muted"
}

// notificationSummary is the entry's useful line. Status entries carry a
// fixed "Notification" title, and log entries a level title, so the captured
// message is the headline; the title is only a fallback when it is all there
// is. Whitespace collapses so multiline messages stay one row.
func notificationSummary(entry NotificationEntry) string {
	text := strings.TrimSpace(entry.Description)
	if text == "" {
		text = strings.TrimSpace(entry.Title)
	}
	return strings.Join(strings.Fields(text), " ")
}

// notificationsOverlay is the notifications sheet: the retained entries on
// top and the selected entry's message below, with paging in the foot.
func (v *viewer) notificationsOverlay() tern.Element {
	entries, selected := v.snapshot.Notifications, v.notificationRow
	count := len(entries)
	head := ui.T("Notifications")
	if count > 0 {
		head = ui.Spans(ui.Span{T: "Notifications"}, ui.Span{T: fmt.Sprintf(" · %d", count), S: "muted"})
	}

	list := ui.List{
		CommonWithoutMax: ui.CommonWithoutMax{Key: "list"},
		Empty:            ui.T("No notifications"),
		Max:              ui.MaxFrac(0.5),
	}
	start := max(selected, 0) / notificationPageSize * notificationPageSize
	for i := start; i < min(start+notificationPageSize, count); i++ {
		entry := entries[i]
		icon, tone, _ := notificationLevel(entry.Level)
		item := ui.Item{
			Common: ui.Common{Key: logActionKey("item", v.notificationGeneration, i), Tone: tone, Title: notificationSummary(entry)},
			Label:  ui.T(notificationSummary(entry)),
			Value:  ui.Spans(ui.Span{T: entry.Time, S: "muted"}),
		}
		if icon != "" {
			item.Icon = icon
		}
		list.Children = append(list.Children, item)
	}
	if selected >= 0 && selected < count {
		list.Selected = "layer.notifications.list." + logActionKey("item", v.notificationGeneration, selected)
	}

	body := tern.Nodes{list}
	if selected >= 0 && selected < count {
		body = append(body, v.notificationDetail(entries[selected]))
	}
	foot := tern.Nodes{}
	if count > 0 {
		foot = append(foot, ui.Text{Spans: []ui.Span{{T: fmt.Sprintf("page %d/%d", selected/notificationPageSize+1, (count-1)/notificationPageSize+1), S: "muted"}}})
	}
	foot = append(foot, ui.Row{Gap: ui.GapSM, Children: tern.Nodes{
		ui.Button{Common: ui.Common{Key: "prevpage"}, Text: "Prev", Icon: ui.IconChevUp, Variant: ui.ButtonQuiet, Size: ui.SizeSM},
		ui.Button{Common: ui.Common{Key: "nextpage"}, Text: "Next", Icon: ui.IconChev, Variant: ui.ButtonQuiet, Size: ui.SizeSM},
		ui.Button{Common: ui.Common{Key: "close"}, Text: "Close", Variant: ui.ButtonQuiet, Keys: []string{"escape"}},
	}})
	return ui.Overlay{
		Common:   ui.Common{Key: "notifications"},
		Modal:    true,
		Side:     ui.SideRight,
		Variant:  ui.OverlayInset,
		SizeFrac: 0.38,
		Icon:     ui.IconBell,
		Head:     head,
		Foot:     ui.Row{Common: ui.Common{Key: "foot"}, Justify: ui.JustifyBetween, Align: ui.AlignCenter, Children: foot},
		Children: body,
	}
}

// notificationDetail renders the selected entry: its severity and time, the
// title, and the message itself in a read-only well with a copy button.
func (v *viewer) notificationDetail(entry NotificationEntry) tern.Element {
	// Routine statuses carry Debug/Info; their badge would only add noise, so
	// the severity badge appears for warnings and errors alone. The entry's
	// time is already on its row, so the detail never repeats it.
	rows := tern.Nodes{}
	switch strings.ToLower(strings.TrimSpace(entry.Level)) {
	case "warning", "warn", "error":
		_, tone, _ := notificationLevel(entry.Level)
		rows = append(rows, ui.Badge{Common: ui.Common{Key: "level", Tone: tone}, Text: entry.Level})
	}
	if entry.Description != "" {
		rows = append(rows, ui.Editor{
			Common:   ui.Common{Key: "description", Aria: "Notification description"},
			Field:    ui.Field{Text: entry.Description, Readonly: true, Variant: ui.InputWell, Buttons: []ui.FieldButton{{Act: "copy", Text: "Copy", Icon: ui.IconCopy, Title: "Copy notification description"}}},
			MaxLines: 8,
		})
	}
	return el.Div{Common: ui.Common{Key: "detail", Grow: 1}, Children: rows}
}
