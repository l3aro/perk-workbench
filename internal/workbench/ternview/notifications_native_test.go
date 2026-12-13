package ternview

import (
	"context"
	"strings"
	"testing"

	"github.com/stencil-hq/tern-sdk/go/tern"
)

func TestNativeNotificationsPreserveDraftSelectionAndFocus(t *testing.T) {
	first := NotificationEntry{Time: "one", Title: "First", Description: "full\ndescription", Level: "Info"}
	v := newViewer(Snapshot{Revision: 1, Statement: "draft", Notifications: []NotificationEntry{first}, NotificationPopup: &first})
	v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-0"})
	v.input(context.Background(), nil, &tern.Focus{ID: "main.notifications.description"})
	newEntry := NotificationEntry{Time: "two", Title: "Second"}
	persisted := first
	persisted.ID = 42
	v.updateSnapshot(Snapshot{Revision: 2, Statement: "other", Notifications: []NotificationEntry{newEntry, persisted}, NotificationPopup: &newEntry})
	if v.notificationRow != 1 || v.focus != 8 || string(v.draft) != "draft" {
		t.Fatalf("selection %d focus %d draft %q", v.notificationRow, v.focus, string(v.draft))
	}
	v.input(context.Background(), nil, tern.Key{Name: "down"})
	if v.notificationRow != 1 {
		t.Fatal("detail navigation changed selection")
	}
	v.updateSnapshot(Snapshot{Revision: 3, Notifications: []NotificationEntry{newEntry}, NotificationPopup: &newEntry})
	if v.notificationRow != -1 || v.focus != 7 {
		t.Fatalf("removed entry selected %d focus %d", v.notificationRow, v.focus)
	}
	v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-0"})
	if v.notificationRow != 0 || !v.notificationView {
		t.Fatal("popup did not select the current notification")
	}
}

func TestNativeNotificationPreservesDetailOnQueryCompletion(t *testing.T) {
	entry := NotificationEntry{Title: "Alert", Description: "detail"}
	v := newViewer(Snapshot{Revision: 1, Statement: "draft", Notifications: []NotificationEntry{entry}})
	v.openNotifications(false)
	v.focus = 8
	_, cancel := context.WithCancel(context.Background())
	v.cancel = cancel
	v.finish(queryResult{snapshot: Snapshot{Revision: 2, Notifications: []NotificationEntry{entry}, Columns: []string{"result"}, Rows: [][]string{{"42"}}}})
	if !v.notificationView || v.focus != 8 || v.notificationRow != 0 || string(v.draft) != "draft" || v.snapshot.Rows[0][0] != "42" {
		t.Fatal("query completion interrupted notification detail or lost results")
	}
}

func TestNativeNotificationRejectsExpiredOrReplacedPopupAction(t *testing.T) {
	first := NotificationEntry{Title: "First"}
	second := NotificationEntry{Title: "Second"}
	v := newViewer(Snapshot{Revision: 1, Notifications: []NotificationEntry{first}, NotificationPopup: &first, NotificationPopupGeneration: 1})
	v.updateSnapshot(Snapshot{Revision: 2, Notifications: []NotificationEntry{second, first}, NotificationPopup: &second, NotificationPopupGeneration: 2})
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-1"}); changed || v.notificationView {
		t.Fatal("replaced popup action selected a different notification")
	}
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-2"}); !changed || v.notificationRow != 0 {
		t.Fatal("current popup action was not accepted")
	}
	v.notificationView = false
	v.updateSnapshot(Snapshot{Revision: 3, Notifications: []NotificationEntry{second, first}, NotificationPopupGeneration: 2})
	if changed, _ := v.input(context.Background(), nil, &tern.Action{ID: "dock.notification-2"}); changed || v.notificationView {
		t.Fatal("expired popup action was accepted")
	}
}

func TestNativeNotificationPagingAndStaleActions(t *testing.T) {
	entries := make([]NotificationEntry, 12)
	for i := range entries {
		entries[i].Title = strings.Repeat("x", i+1)
	}
	v := newViewer(Snapshot{Revision: 1, Notifications: entries})
	v.input(context.Background(), nil, &tern.Select{ID: "main.tabs", Item: "notifications"})
	v.input(context.Background(), nil, tern.Key{Name: "page_down"})
	if v.notificationRow != 10 {
		t.Fatalf("page selection %d", v.notificationRow)
	}
	oldItem := "main.notifications.list.item-0-0"
	v.updateSnapshot(Snapshot{Revision: 2, Notifications: entries})
	if changed, _ := v.input(context.Background(), nil, &tern.Select{ID: "main.notifications.list", Item: oldItem}); changed || v.notificationRow != 10 {
		t.Fatal("stale list selection accepted")
	}
	v.input(context.Background(), nil, tern.Key{Name: "tab"})
	v.input(context.Background(), nil, tern.Key{Name: "a", Text: "a"})
	if string(v.draft) != "a" {
		t.Fatalf("editor lost input: %q", v.draft)
	}
}
