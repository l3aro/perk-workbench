package ternview

import (
	"context"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
)

func TestNativeNotificationsPreserveDraftAndSelection(t *testing.T) {
	first := NotificationEntry{Time: "one", Title: "First", Description: "full\ndescription", Level: "Info"}
	v := newViewer(Snapshot{Revision: 1, Statement: "draft", Notifications: []NotificationEntry{first}, NotificationPopup: &first})
	v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-0"})
	if !v.notificationsOpen || v.notificationRow != 0 {
		t.Fatalf("popup did not open the sheet on its entry: open=%t row=%d", v.notificationsOpen, v.notificationRow)
	}
	newEntry := NotificationEntry{Time: "two", Title: "Second"}
	persisted := first
	persisted.ID = 42
	v.updateSnapshot(Snapshot{Revision: 2, Statement: "other", Notifications: []NotificationEntry{newEntry, persisted}, NotificationPopup: &newEntry})
	if v.notificationRow != 1 || !v.notificationsOpen || string(v.draft) != "draft" {
		t.Fatalf("selection %d open %t draft %q", v.notificationRow, v.notificationsOpen, string(v.draft))
	}
	v.updateSnapshot(Snapshot{Revision: 3, Notifications: []NotificationEntry{newEntry}, NotificationPopup: &newEntry})
	if v.notificationRow != -1 || !v.notificationsOpen {
		t.Fatalf("removed entry selected %d open %t", v.notificationRow, v.notificationsOpen)
	}
	v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-0"})
	if v.notificationRow != 0 || !v.notificationsOpen {
		t.Fatal("popup did not select the current notification")
	}
}

func TestNativeNotificationKeepsSheetOpenOnQueryCompletion(t *testing.T) {
	entry := NotificationEntry{Title: "Alert", Description: "detail"}
	v := newViewer(Snapshot{Revision: 1, Statement: "draft", Notifications: []NotificationEntry{entry}})
	v.openNotifications(false)
	_, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	v.finish(queryResult{snapshot: Snapshot{Revision: 2, Notifications: []NotificationEntry{entry}, Columns: []string{"result"}, Rows: [][]string{{"42"}}}})
	if !v.notificationsOpen || v.notificationRow != 0 || string(v.draft) != "draft" || v.snapshot.Rows[0][0] != "42" {
		t.Fatal("query completion closed the sheet or lost results")
	}
}

func TestNativeNotificationRejectsExpiredOrReplacedPopupAction(t *testing.T) {
	first := NotificationEntry{Title: "First"}
	second := NotificationEntry{Title: "Second"}
	v := newViewer(Snapshot{Revision: 1, Notifications: []NotificationEntry{first}, NotificationPopup: &first, NotificationPopupGeneration: 1})
	v.updateSnapshot(Snapshot{Revision: 2, Notifications: []NotificationEntry{second, first}, NotificationPopup: &second, NotificationPopupGeneration: 2})
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-1"}); changed || v.notificationsOpen {
		t.Fatal("replaced popup action selected a different notification")
	}
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-2"}); !changed || v.notificationRow != 0 {
		t.Fatal("current popup action was not accepted")
	}
	v.notificationsOpen = false
	v.updateSnapshot(Snapshot{Revision: 3, Notifications: []NotificationEntry{second, first}, NotificationPopupGeneration: 2})
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-2"}); changed || v.notificationsOpen {
		t.Fatal("expired popup action was accepted")
	}
}

func TestNativeNotificationPagingAndStaleActions(t *testing.T) {
	entries := make([]NotificationEntry, 12)
	for i := range entries {
		entries[i].Title = strings.Repeat("x", i+1)
	}
	v := newViewer(Snapshot{Revision: 1, Notifications: entries})
	v.input(context.Background(), nil, &tern.Action{ID: "dock.notifications"})
	if !v.notificationsOpen {
		t.Fatal("header bell did not open the sheet")
	}
	v.input(context.Background(), nil, tern.Key{Name: "page_down"})
	if v.notificationRow != 10 {
		t.Fatalf("page selection %d", v.notificationRow)
	}
	oldItem := "layer.notifications.list.item-0-0"
	v.updateSnapshot(Snapshot{Revision: 2, Notifications: entries})
	if changed, _ := v.input(context.Background(), nil, &tern.Select{ID: "layer.notifications.list", Item: oldItem}); changed || v.notificationRow != 10 {
		t.Fatal("stale list selection accepted")
	}
	v.input(context.Background(), nil, tern.Key{Name: "escape"})
	if v.notificationsOpen {
		t.Fatal("escape did not close the sheet")
	}
	v.input(context.Background(), nil, tern.Key{Name: "a", Text: "a"})
	if string(v.draft) != "a" {
		t.Fatalf("editor lost input: %q", v.draft)
	}
}

// The workspace tab strip no longer carries notifications: H/L and the tab
// row only ever show the workspace tabs.
func TestNativeNotificationsAreNotAWorkspaceTab(t *testing.T) {
	entry := NotificationEntry{Title: "Alert"}
	v := newViewer(Snapshot{Revision: 1, Statement: "draft", Notifications: []NotificationEntry{entry}})
	if tabs := v.viewTabs(); tabs.Active == "notifications" {
		t.Fatal("notifications is still the active tab")
	}
	for _, tab := range v.viewTabs().Items {
		if tab.ID == "notifications" {
			t.Fatal("notifications is still in the tab strip")
		}
	}
	v.openNotifications(false)
	if tabs := v.viewTabs(); tabs.Active != "query" {
		t.Fatalf("sheet changed the active tab to %q", tabs.Active)
	}
	if changed, _ := v.input(context.Background(), nil, tern.Key{Name: "shift+l"}); changed {
		t.Fatal("H/L moved while the sheet owns the keyboard")
	}
}
