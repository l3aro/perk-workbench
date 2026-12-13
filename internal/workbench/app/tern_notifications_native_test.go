package app

import (
	"testing"
	"time"

	"github.com/l3aro/perk-workbench/internal/log"
	"github.com/l3aro/perk-workbench/internal/workbench/notification"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
)

func TestTernPublishesDrainedNotificationImmediately(t *testing.T) {
	m := readyModel(t)
	m.ternActive = &ternSessionState{updates: make(chan ternview.Snapshot, 1)}
	notification.EnqueueLogEntry(log.Entry{Level: log.LevelError, Message: "native live notification"})
	updated, _ := m.Update(notification.LogWakeupMsg{})
	m = updated.(Model)
	snapshot := <-m.ternActive.updates
	if snapshot.NotificationPopup == nil || snapshot.NotificationPopup.Description != "native live notification" || len(snapshot.Notifications) == 0 {
		t.Fatalf("missing live notification: %#v", snapshot.NotificationPopup)
	}
}

func TestTernNotificationSnapshotIsIndependent(t *testing.T) {
	m := readyModel(t)
	entry := notification.Entry{ID: 9, CreatedAt: time.Date(2025, 2, 3, 4, 5, 6, 0, time.UTC), Title: "title", Description: "long\ndetail", Level: notification.StoredLogLevel(log.LevelError)}
	m.notifications.component.Entries = []notification.Entry{entry}
	m.notifications.component.Popup = &entry
	snapshot := m.ternViewerSnapshot()
	m.notifications.component.Entries[0].Description = "changed"
	m.notifications.component.Popup.Description = "changed"
	if len(snapshot.Notifications) != 1 || snapshot.Notifications[0].Description != "long\ndetail" || snapshot.Notifications[0].Level != log.LevelError.Title() || snapshot.NotificationPopup == nil || snapshot.NotificationPopup.Description != "long\ndetail" {
		t.Fatalf("snapshot %#v popup %#v", snapshot.Notifications, snapshot.NotificationPopup)
	}
}
