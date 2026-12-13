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
		if len(v.snapshot.Notifications) == 0 && !v.notificationView {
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
	if v.notificationRow < 0 && v.notificationView && v.focus == 8 {
		v.focus = 7
	}
}

func (v *viewer) openNotifications(popup bool) {
	v.chatView = false
	v.notificationView, v.results, v.logView, v.browseView = true, false, false, false
	v.focus = 7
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

func (v *viewer) moveNotificationPage(delta int) {
	if count := len(v.snapshot.Notifications); count > 0 {
		page := min(max(max(v.notificationRow, 0)/notificationPageSize+delta, 0), (count-1)/notificationPageSize)
		v.notificationRow = page * notificationPageSize
	}
}

func (v *viewer) selectNotification(item string) bool {
	if !v.notificationView {
		return false
	}
	prefix := fmt.Sprintf("main.notifications.list.item-%d-", v.notificationGeneration)
	n, ok := strings.CutPrefix(item, prefix)
	i, err := strconv.Atoi(n)
	if !ok || err != nil || i < 0 || i >= len(v.snapshot.Notifications) {
		return false
	}
	v.notificationRow, v.focus = i, 7
	return true
}

func (v *viewer) notificationKey(key tern.Key) (bool, bool) {
	if v.focus == 8 {
		if key.Is("escape") || key.Is("tab") || key.Is("shift+tab") {
			v.focus = 7
			return true, true
		}
		return false, true
	}
	switch {
	case key.Is("tab"), key.Is("shift+tab"):
		v.focus = 0
		return true, true
	case key.Is("escape"):
		v.notificationView, v.focus = false, 1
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
		return false, false
	}
	return true, true
}

func (v *viewer) notificationContent() el.Div {
	content := el.Div{Common: ui.Common{Key: "notifications"}}
	entries, selected := v.snapshot.Notifications, v.notificationRow
	list := ui.List{CommonWithoutMax: ui.CommonWithoutMax{Key: "list"}, Empty: ui.T("No notifications"), Max: ui.MaxFrac(0.8)}
	start := max(selected, 0) / notificationPageSize * notificationPageSize
	for i := start; i < min(start+notificationPageSize, len(entries)); i++ {
		entry := entries[i]
		list.Children = append(list.Children, ui.Item{Common: ui.Common{Key: logActionKey("item", v.notificationGeneration, i)}, Label: ui.T(entry.Title), Detail: ui.T(entry.Time + " · " + entry.Level)})
	}
	if selected >= 0 && selected < len(entries) {
		list.Selected = "main.notifications.list." + logActionKey("item", v.notificationGeneration, selected)
	}
	content.Children = append(content.Children, list)
	if selected < 0 || selected >= len(entries) {
		if len(entries) > 0 {
			content.Children = append(content.Children, ui.Text{Text: "Select a notification"})
		}
		return content
	}
	entry := entries[selected]
	content.Children = append(content.Children, ui.Text{Text: "Time: " + entry.Time})
	if entry.Level != "" {
		content.Children = append(content.Children, ui.Text{Text: "Level: " + entry.Level})
	}
	content.Children = append(content.Children,
		ui.Text{Text: "Title: " + entry.Title},
		ui.Text{Text: "Description"},
		ui.Editor{Common: ui.Common{Key: "description", Aria: "Notification description", Actions: &ui.Actions{Click: "focus-detail"}}, Field: ui.Field{Text: entry.Description, Readonly: true, Buttons: []ui.FieldButton{{Act: "copy", Text: "Copy", Title: "Copy notification description"}}}, MaxLines: 6},
		ui.Text{Text: fmt.Sprintf("Page %d of %d · PgUp/PgDn: page · Home/End: first/last notification", selected/notificationPageSize+1, (len(entries)-1)/notificationPageSize+1)},
		ui.Button{Common: ui.Common{Key: "prevpage"}, Text: "Previous notification page"},
		ui.Button{Common: ui.Common{Key: "nextpage"}, Text: "Next notification page"})
	return content
}
