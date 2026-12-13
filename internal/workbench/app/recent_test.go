package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/l3aro/perk-workbench/internal/database"
	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/connection"
	"github.com/l3aro/perk-workbench/internal/workbench/profile"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func TestConnectionProfiles_persistUnnamedSQLiteTargets(t *testing.T) {
	// Given
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Form.Values.Driver, model.connection.component.Form.Values.Name = driverSQLite, ""
	model.connection.component.Form.Values.Plugin = "sqlite"
	model.connection.component.Form.Values.Target = "/tmp/alpha.db"
	model.recordConnection("")
	model.connection.component.Form.Values.Target = "/tmp/beta.db"

	// When
	model.recordConnection("")
	loaded, _, _ := profile.Load(model.connection.component.Path)

	// Then
	if len(loaded) != 2 {
		t.Fatalf("loaded SQLite profiles = %#v, want two distinct targets", loaded)
	}
	if loaded[0].Target != "/tmp/beta.db" || loaded[1].Target != "/tmp/alpha.db" {
		t.Fatalf("loaded SQLite targets = %#v, want beta then alpha", loaded)
	}
}

func TestNew_targetInitializesRecentConnectionPersistence(t *testing.T) {
	// Given
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	// When
	model := New("/tmp/chinook.db", context.Background(), testOpen, false)

	// Then
	if model.connection.component.Path == "" {
		t.Fatal("target startup did not initialize recent connection persistence")
	}
}

func TestConnectionProfiles_persistRemoteFieldsWithoutPassword(t *testing.T) {
	// Given
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	path := filepath.Join(dir, "perk-workbench", "connections.json")
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Form.Values.Driver, model.connection.component.Form.Values.Name = driverPostgreSQL, "Reporting"
	model.connection.component.Form.Values.Plugin = "postgres"
	model.connection.component.Form.Values.Target, model.connection.component.Form.Values.Host = "analytics", "db.example.test"
	model.connection.component.Form.Values.Port, model.connection.component.Form.Values.User, model.connection.component.Form.Values.Pass = "5432", "analyst", "secret"
	model.recordConnection("")

	// When
	if err := profile.Save(path, model.connection.component.Profiles); err != nil {
		t.Fatalf("saving connection profiles: %v", err)
	}
	loaded, _, _ := profile.Load(path)

	// Then — verify password is encrypted (not plaintext) in the JSON file
	var stored []struct{ Pass string }
	contents, _ := os.ReadFile(path)
	json.Unmarshal(contents, &stored)
	if len(stored) != 1 || stored[0].Pass == "secret" {
		t.Fatalf("password stored in plaintext")
	}
	if !strings.HasPrefix(stored[0].Pass, "enc:") {
		t.Fatalf("password not encrypted, prefix=%q", stored[0].Pass[:min(5, len(stored[0].Pass))])
	}
	if !reflect.DeepEqual(loaded, model.connection.component.Profiles) {
		t.Fatalf("loaded profiles = %#v, want %#v", loaded, model.connection.component.Profiles)
	}
}

func TestConnectionForm_recentConnectionActions(t *testing.T) {
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Path = filepath.Join(t.TempDir(), "connections.json")
	model.setRecentConnections([]profile.Profile{
		{Driver: driverSQLite, Name: "Alpha", Target: "/tmp/alpha.db"},
		{Driver: driverSQLite, Name: "Beta", Target: "/tmp/beta.db"},
	})
	model.connection.component.Form.SetFocus(connectionFocusRecent)

	updated, _ := model.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	model = updated.(Model)
	if !model.connection.component.RecentFilter.Focused() {
		t.Fatal("recent filter input should be focused")
	}

	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	model = updated.(Model)
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	model = updated.(Model)
	if model.connection.component.Form.Focus != connectionFocusForm {
		t.Fatalf("connection focus = %d, want form", model.connection.component.Form.Focus)
	}
	if model.connection.component.Form.Values.Name != "Alpha" || model.connection.component.Form.Values.Target != "/tmp/alpha.db" {
		t.Fatalf("connection form = %q %q, want Alpha /tmp/alpha.db", model.connection.component.Form.Values.Name, model.connection.component.Form.Values.Target)
	}

	model.connection.component.Form.SetFocus(connectionFocusRecent)
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	model = updated.(Model)
	if model.overlay.deleteConfirm == nil {
		t.Fatal("d did not open the delete confirmation")
	}
	if len(model.connection.component.Profiles) != 2 {
		t.Fatalf("d deleted before confirmation: %#v", model.connection.component.Profiles)
	}

	// Decline: nothing is deleted.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'n', Text: "n"})
	model = updated.(Model)
	if model.overlay.deleteConfirm != nil || len(model.connection.component.Profiles) != 2 {
		t.Fatalf("decline changed connections: %#v", model.connection.component.Profiles)
	}

	// Confirm: Alpha is removed, Beta stays.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	model = updated.(Model)
	if model.overlay.deleteConfirm == nil {
		t.Fatal("d did not reopen the delete confirmation")
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	model = updated.(Model)
	if len(model.connection.component.Profiles) != 1 || model.connection.component.Profiles[0].Name != "Beta" {
		t.Fatalf("recent connections = %#v, want only Beta", model.connection.component.Profiles)
	}

	updated, _ = model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	model = updated.(Model)
	if model.connection.component.Form.Focus != connectionFocusForm || model.connection.component.Form.Values.Name != "" || model.connection.component.Form.Values.Target != "" {
		t.Fatalf("new connection form = focus %d, name %q, target %q", model.connection.component.Form.Focus, model.connection.component.Form.Values.Name, model.connection.component.Form.Values.Target)
	}
}

// TestConnectionForm_recentFilterInput guards the visible filter input that
// replaces the list's built-in filter: typing narrows the list live, and
// enter/escape exit editing while keeping the applied filter.
func TestConnectionForm_recentFilterInput(t *testing.T) {
	model := recentClickModel(t)
	model.connection.component.Form.SetFocus(connectionFocusRecent)

	// The filter row renders at the top of the profiles pane.
	if !strings.Contains(ansi.Strip(model.View().Content), "filter") {
		t.Fatal("profiles pane does not render the filter input row")
	}

	// Enter filter editing, then type: only beta matches.
	updated, _ := model.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	model = updated.(Model)
	if !model.connection.component.RecentFilter.Focused() {
		t.Fatal("/ did not focus the recent filter input")
	}

	// Clipboard paste while editing lands in the input, not the list.
	updated, _ = model.Update(tea.PasteMsg{Content: "be"})
	model = updated.(Model)
	if got := model.connection.component.RecentFilter.Value(); got != "be" {
		t.Fatalf("filter value after paste = %q, want be", got)
	}
	if !model.connection.component.Recent.IsFiltered() {
		t.Fatal("paste did not filter the recent list")
	}
	visible := model.connection.component.Recent.VisibleItems()
	if len(visible) != 1 || visible[0].(connection.RecentProfile).Profile.Name != "beta" {
		t.Fatalf("visible profiles = %#v, want only beta", visible)
	}

	// Typing extends the live filter.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	model = updated.(Model)
	if got := model.connection.component.RecentFilter.Value(); got != "bet" {
		t.Fatalf("filter value after typing = %q, want bet", got)
	}
	if len(model.connection.component.Recent.VisibleItems()) != 1 {
		t.Fatal("typing dropped the applied filter")
	}

	// Enter exits editing, keeping the filter and the typed query.
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model = updated.(Model)
	if model.connection.component.RecentFilter.Focused() || model.connection.component.RecentFilter.Value() != "bet" {
		t.Fatalf("after enter: focused=%t value=%q, want inactive/bet", model.connection.component.RecentFilter.Focused(), model.connection.component.RecentFilter.Value())
	}
	if !model.connection.component.Recent.IsFiltered() || len(model.connection.component.Recent.VisibleItems()) != 1 {
		t.Fatal("enter dropped the applied filter")
	}

	// Escape exits editing too; editing keys work again after that.
	updated, _ = model.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	model = updated.(Model)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	model = updated.(Model)
	if model.connection.component.RecentFilter.Focused() {
		t.Fatal("escape left the recent filter input focused")
	}
	if got := model.connection.component.RecentFilter.Value(); got != "bet" {
		t.Fatalf("filter value = %q, want preserved bet", got)
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	model = updated.(Model)
	if model.connection.component.Form.Focus != connectionFocusForm {
		t.Fatalf("connection focus = %d, want form after filter exit", model.connection.component.Form.Focus)
	}

	// Clearing the input restores every profile.
	model.connection.component.Form.SetFocus(connectionFocusRecent)
	updated, _ = model.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	model = updated.(Model)
	for range "bet" {
		updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
		model = updated.(Model)
	}
	if model.connection.component.Recent.IsFiltered() || len(model.connection.component.Recent.VisibleItems()) != 2 {
		t.Fatalf("after clearing: filtered=%t visible=%d, want all 2 profiles", model.connection.component.Recent.IsFiltered(), len(model.connection.component.Recent.VisibleItems()))
	}
}

// TestRecentClick_filterRowFocusesInput guards the click handling of the
// visible filter row: a click on the box focuses the input, a click on a
// profile leaves filter editing and selects the profile.
func TestRecentClick_filterRowFocusesInput(t *testing.T) {
	model := recentClickModel(t)

	// The filter box occupies screen rows 2-4 (pane top border at y=1).
	updated, _ := model.Update(tea.MouseClickMsg{X: 2, Y: 3, Button: tea.MouseLeft})
	model = updated.(Model)
	if !model.connection.component.RecentFilter.Focused() {
		t.Fatal("click on the filter row did not focus the input")
	}

	itemY := renderedItemY(t, model, "beta")
	if itemY < 0 {
		t.Fatal("rendered profiles do not contain beta")
	}
	updated, _ = model.Update(tea.MouseClickMsg{X: 2, Y: itemY, Button: tea.MouseLeft})
	model = updated.(Model)
	if model.connection.component.RecentFilter.Focused() {
		t.Fatal("click on a profile left the filter input focused")
	}
	selected, ok := model.selectedRecentConnection()
	if !ok || selected.Name != "beta" {
		t.Fatalf("selected profile = %#v, want beta", selected)
	}
}

func TestConnectionForm_editWithEmptyPassword(t *testing.T) {
	// Given
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Profiles = []profile.Profile{{
		Driver: driverMySQL,
		Name:   "Production",
		Target: "app",
		Host:   "db.example.test",
		Port:   "3307",
		User:   "alice",
	}}
	_ = model.connection.component.Recent.SetItems(connection.RecentListItems(model.connection.component.Profiles))
	model.connection.component.Form.Values.Pass = "previous-password"
	model.connection.component.Form.SetFocus(connectionFocusRecent)

	// When
	command := model.editSelectedRecentConnection()
	model = resolveConnectionCommand(model, command)

	// Then
	values := model.connection.component.Form.Values
	if values.Driver != driverMySQL || values.Name != "Production" || values.Host != "db.example.test" || values.Port != "3307" || values.User != "alice" || values.Target != "app" {
		t.Fatalf("connection form = %#v, want selected profile fields", values)
	}
	if values.Pass != "" {
		t.Fatalf("selected profile password = %q, want empty (no Pass in profile)", values.Pass)
	}
}

func TestConnectionForm_editWithEmptyPassword_merged_2(t *testing.T) {
	// Given
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Profiles = []profile.Profile{{
		Driver: driverMySQL,
		Name:   "Production",
		Target: "app",
		Host:   "db.example.test",
		Port:   "3307",
		User:   "alice",
	}}
	_ = model.connection.component.Recent.SetItems(connection.RecentListItems(model.connection.component.Profiles))
	model.connection.component.Form.Values.Pass = "previous-password"
	model.connection.component.Form.SetFocus(connectionFocusRecent)

	// When
	command := model.editSelectedRecentConnection()
	model = resolveConnectionCommand(model, command)

	// Then
	values := model.connection.component.Form.Values
	if values.Driver != driverMySQL || values.Name != "Production" || values.Host != "db.example.test" || values.Port != "3307" || values.User != "alice" || values.Target != "app" {
		t.Fatalf("connection form = %#v, want selected profile fields", values)
	}
	if values.Pass != "" {
		t.Fatalf("selected profile password = %q, want empty (no Pass in profile)", values.Pass)
	}
}

func TestConnectionForm_editWithEmptyPassword_merged_3(t *testing.T) {
	// Given
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Profiles = []profile.Profile{{
		Driver: driverMySQL,
		Name:   "Production",
		Target: "app",
		Host:   "db.example.test",
		Port:   "3307",
		User:   "alice",
	}}
	_ = model.connection.component.Recent.SetItems(connection.RecentListItems(model.connection.component.Profiles))
	model.connection.component.Form.Values.Pass = "previous-password"
	model.connection.component.Form.SetFocus(connectionFocusRecent)

	// When
	command := model.editSelectedRecentConnection()
	model = resolveConnectionCommand(model, command)

	// Then
	values := model.connection.component.Form.Values
	if values.Driver != driverMySQL || values.Name != "Production" || values.Host != "db.example.test" || values.Port != "3307" || values.User != "alice" || values.Target != "app" {
		t.Fatalf("connection form = %#v, want selected profile fields", values)
	}
	if values.Pass != "" {
		t.Fatalf("selected profile password = %q, want empty (no Pass in profile)", values.Pass)
	}
}

func TestConnectionForm_editPopulatesStoredPassword(t *testing.T) {
	// Given
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Profiles = []profile.Profile{{
		Driver: driverMySQL,
		Name:   "Production",
		Target: "app",
		Host:   "db.example.test",
		Port:   "3307",
		User:   "alice",
		Pass:   "stored-pass",
	}}
	_ = model.connection.component.Recent.SetItems(connection.RecentListItems(model.connection.component.Profiles))
	model.connection.component.Form.Values.Pass = "previous-password"
	model.connection.component.Form.SetFocus(connectionFocusRecent)

	// When
	command := model.editSelectedRecentConnection()
	model = resolveConnectionCommand(model, command)

	// Then
	values := model.connection.component.Form.Values
	if values.Driver != driverMySQL || values.Name != "Production" || values.Host != "db.example.test" || values.Port != "3307" || values.User != "alice" || values.Target != "app" {
		t.Fatalf("connection form = %#v, want selected profile fields", values)
	}
	if values.Pass != "stored-pass" {
		t.Fatalf("selected profile password = %q, want stored-pass", values.Pass)
	}
}

func TestConnectionForm_editPopulatesStoredPassword_merged_2(t *testing.T) {
	// Given
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Profiles = []profile.Profile{{
		Driver: driverMySQL,
		Name:   "Production",
		Target: "app",
		Host:   "db.example.test",
		Port:   "3307",
		User:   "alice",
		Pass:   "stored-pass",
	}}
	_ = model.connection.component.Recent.SetItems(connection.RecentListItems(model.connection.component.Profiles))
	model.connection.component.Form.Values.Pass = "previous-password"
	model.connection.component.Form.SetFocus(connectionFocusRecent)

	// When
	command := model.editSelectedRecentConnection()
	model = resolveConnectionCommand(model, command)

	// Then
	values := model.connection.component.Form.Values
	if values.Driver != driverMySQL || values.Name != "Production" || values.Host != "db.example.test" || values.Port != "3307" || values.User != "alice" || values.Target != "app" {
		t.Fatalf("connection form = %#v, want selected profile fields", values)
	}
	if values.Pass != "stored-pass" {
		t.Fatalf("selected profile password = %q, want stored-pass", values.Pass)
	}
}

func TestConnectionForm_editPopulatesStoredPassword_merged_3(t *testing.T) {
	// Given
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Profiles = []profile.Profile{{
		Driver: driverMySQL,
		Name:   "Production",
		Target: "app",
		Host:   "db.example.test",
		Port:   "3307",
		User:   "alice",
		Pass:   "stored-pass",
	}}
	_ = model.connection.component.Recent.SetItems(connection.RecentListItems(model.connection.component.Profiles))
	model.connection.component.Form.Values.Pass = "previous-password"
	model.connection.component.Form.SetFocus(connectionFocusRecent)

	// When
	command := model.editSelectedRecentConnection()
	model = resolveConnectionCommand(model, command)

	// Then
	values := model.connection.component.Form.Values
	if values.Driver != driverMySQL || values.Name != "Production" || values.Host != "db.example.test" || values.Port != "3307" || values.User != "alice" || values.Target != "app" {
		t.Fatalf("connection form = %#v, want selected profile fields", values)
	}
	if values.Pass != "stored-pass" {
		t.Fatalf("selected profile password = %q, want stored-pass", values.Pass)
	}
}

func TestConnectionForm_paneKeysKeepTabInTheForm(t *testing.T) {
	model := New("", context.Background(), testOpen, false)

	updated, _ := model.Update(tea.KeyPressMsg{Code: '1', Text: "1"})
	model = updated.(Model)
	if model.connection.component.Form.Focus != connectionFocusRecent {
		t.Fatalf("connection focus = %d, want recent", model.connection.component.Form.Focus)
	}

	updated, _ = model.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	model = updated.(Model)
	if model.connection.component.Form.Focus != connectionFocusForm {
		t.Fatalf("connection focus = %d, want form", model.connection.component.Form.Focus)
	}
}

func TestConnectionForm_recentAddAndEditInitializeUsableHuhForms(t *testing.T) {
	for _, test := range []struct {
		name string
		key  tea.KeyPressMsg
	}{
		{name: "add", key: tea.KeyPressMsg{Code: 'a', Text: "a"}},
		{name: "edit", key: tea.KeyPressMsg{Code: 'e', Text: "e"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Given
			model := New("", context.Background(), testOpen, false)
			model.connection.component.Profiles = []profile.Profile{{Driver: driverSQLite, Name: "Alpha", Target: ":memory:"}}
			_ = model.connection.component.Recent.SetItems(connection.RecentListItems(model.connection.component.Profiles))
			model.connection.component.Form.SetFocus(connectionFocusRecent)

			// When
			updated, command := model.Update(test.key)
			model = updated.(Model)
			if command == nil {
				t.Fatal("recent route returned no Huh initialization command")
			}
			message := command()
			// The open-form action also shows a notification popup, so the
			// returned command may batch the form init with the popup tick;
			// resolveConnectionMessage flattens batches recursively.
			model = resolveConnectionMessage(model, message, 16)
			updated, _ = model.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
			model = updated.(Model)
			updated, command = model.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
			model = updated.(Model)
			model = resolveConnectionCommand(model, command)
			updated, _ = model.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
			model = updated.(Model)

			// Then
			if !strings.Contains(model.connection.component.Form.View(), "Target*") {
				t.Fatalf("connection form after %s = %q, want rendered Target* control", test.name, model.connection.component.Form.View())
			}
			if !strings.Contains(model.connection.component.Form.Values.Name, "x") {
				t.Fatalf("connection name after %s = %q, want Huh input to accept text", test.name, model.connection.component.Form.Values.Name)
			}
		})
	}
}

func resolveConnectionCommand(model Model, command tea.Cmd) Model {
	if command == nil {
		return model
	}
	return resolveConnectionMessage(model, command(), 16)
}

func resolveConnectionMessage(model Model, message tea.Msg, remaining int) Model {
	if remaining == 0 {
		return model
	}
	if batch, ok := message.(tea.BatchMsg); ok {
		for _, next := range batch {
			model = resolveConnectionCommand(model, next)
		}
		return model
	}
	value := reflect.ValueOf(message)
	commandType := reflect.TypeFor[tea.Cmd]()
	if value.Kind() == reflect.Slice && value.Type().Elem() == commandType {
		for index := range value.Len() {
			model = resolveConnectionCommand(model, value.Index(index).Interface().(tea.Cmd))
		}
		return model
	}
	updated, command := model.Update(message)
	if command == nil {
		return updated.(Model)
	}
	return resolveConnectionMessage(updated.(Model), command(), remaining-1)
}

func TestConnectionProfiles_generatesAndPreservesUUIDv7ID(t *testing.T) {
	// Given
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Form.Values.Name, model.connection.component.Form.Values.Target = "Scratch", ":memory:"

	// When — a new profile is recorded
	model.recordConnection("")

	// Then — it carries a fresh UUIDv7 scope
	prof := model.connection.component.Profiles[0]
	if !profile.ValidID(prof.ID) {
		t.Fatalf("new profile ID = %q, want a UUIDv7", prof.ID)
	}

	// Save/load preserves the ID.
	if err := profile.Save(model.connection.component.Path, model.connection.component.Profiles); err != nil {
		t.Fatalf("saving profiles: %v", err)
	}
	loaded, _, _ := profile.Load(model.connection.component.Path)
	if len(loaded) != 1 || loaded[0].ID != prof.ID {
		t.Fatalf("loaded profiles = %#v, want the saved ID preserved", loaded)
	}

	// Editing an existing profile carries its ID into the form and re-record
	// preserves it (simulating an edited-and-saved profile).
	model2 := New("", context.Background(), testOpen, false)
	model2.connection.component.Profiles, _, _ = profile.Load(model2.connection.component.Path)
	_ = model2.connection.component.Recent.SetItems(connection.RecentListItems(model2.connection.component.Profiles))
	command := model2.editSelectedRecentConnection()
	model2 = resolveConnectionCommand(model2, command)
	if model2.connection.component.Form.Values.ID != prof.ID {
		t.Fatalf("form ID = %q, want selected profile ID %q", model2.connection.component.Form.Values.ID, prof.ID)
	}
	model2.connection.component.Form.Values.Name = "Renamed"
	model2.recordConnection("")
	if model2.connection.component.Profiles[0].ID != prof.ID {
		t.Fatalf("edited profile ID = %q, want preserved %q", model2.connection.component.Profiles[0].ID, prof.ID)
	}

	// A brand-new profile must mint a distinct ID, and the saved file keeps it.
	model2.connection.component.Form.Values.ID = ""
	model2.connection.component.Form.Values.Name, model2.connection.component.Form.Values.Target = "Other", "/tmp/other.db"
	model2.recordConnection("")
	if model2.connection.component.Profiles[0].ID == prof.ID {
		t.Fatal("new profile reused the previous profile's ID")
	}
	if err := profile.Save(model2.connection.component.Path, model2.connection.component.Profiles); err != nil {
		t.Fatalf("saving profiles: %v", err)
	}
	persisted, _, _ := profile.Load(model2.connection.component.Path)
	if len(persisted) != 2 || persisted[0].ID != model2.connection.component.Profiles[0].ID {
		t.Fatalf("persisted profiles = %#v, want two with the new ID first", persisted)
	}
}

func TestConnectionProfiles_legacyJSONProfileReceivesPersistedID(t *testing.T) {
	// Given — a pre-scope connections.json without any id field
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, err := profile.Path()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`[{"driver":"sqlite","name":"Legacy","target":"/tmp/legacy.db"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	// When — loaded and rebuilt through New
	loaded, migrated, _ := profile.Load(path)
	if !migrated {
		t.Fatal("legacy profile load reported no migration")
	}
	if len(loaded) != 1 || !profile.ValidID(loaded[0].ID) {
		t.Fatalf("migrated profiles = %#v, want one UUIDv7-scoped profile", loaded)
	}
	model := New("", context.Background(), testOpen, false)

	// Then — New persisted the assigned ID immediately
	persisted, _, _ := profile.Load(model.connection.component.Path)
	if len(persisted) != 1 || persisted[0].ID != model.connection.component.Profiles[0].ID {
		t.Fatalf("persisted profiles = %#v, want the migrated ID %q on disk", persisted, model.connection.component.Profiles[0].ID)
	}
}

// TestConnectionScreen_profilesPaneStaysListAfterEdit guards the wide
// layout's Profiles pane: it always renders the profile list. Editing a
// profile (Enter) moves focus to the form; the pane must not mirror the
// connection form content into the Profiles sidebar.
func TestConnectionScreen_profilesPaneStaysListAfterEdit(t *testing.T) {
	// Given — a connection screen with one profile, focused on the list.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	model := New("", context.Background(), testOpen, false)
	model.connection.component.Profiles = []profile.Profile{{
		Driver: driverSQLite,
		Name:   "Scratch",
		Target: "/tmp/scratch.db",
	}}
	if err := model.connection.component.Recent.SetItems(connection.RecentListItems(model.connection.component.Profiles)); err != nil {
		t.Fatal(err)
	}
	model.connection.component.Form.SetFocus(connectionFocusRecent)
	model = resizeModel(model, 100, 24)

	// When — Enter edits the selected profile: focus moves to the form.
	updated, command := model.Update(tea.KeyPressMsg{Code: tea.KeyEnter, Text: "\r"})
	model = resolveConnectionCommand(updated.(Model), command)
	if model.connection.component.Form.Focus != connectionFocusForm {
		t.Fatalf("focus = %d, want the connection form", model.connection.component.Form.Focus)
	}

	// Then — the Profiles pane still renders the profile list, and the
	// form content appears exactly once, in its own pane.
	if pane := ansi.Strip(model.recentPaneView()); !strings.Contains(pane, "Scratch") || strings.Contains(pane, "Target*") {
		t.Fatalf("profiles pane = %q, want the profile list, not the form", pane)
	}
	view := ansi.Strip(model.View().Content)
	if got := strings.Count(view, "Target*"); got != 1 {
		t.Fatalf("form content occurrences = %d, want 1 (mirrored into the Profiles pane): %q", got, view)
	}
}
func TestLegacyProfilePluginMigrationUniqueAndAmbiguous(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, err := profile.Path()
	if err != nil {
		t.Fatal(err)
	}
	id, err := profile.NewID()
	if err != nil {
		t.Fatal(err)
	}
	legacy := profile.Profile{
		ID: id, Driver: profile.DriverPostgreSQL, Name: "Unique",
		Target: "app", Host: "localhost", Port: "5432", User: "alice",
	}
	if err := profile.Save(path, []profile.Profile{legacy}); err != nil {
		t.Fatal(err)
	}
	_ = New("", context.Background(), testOpen, false)
	migrated, _, _ := profile.Load(path)
	if len(migrated) != 1 || migrated[0].Plugin != "postgres" {
		t.Fatalf("unique migration = %#v, want postgres plugin persisted", migrated)
	}

	legacy.ID, legacy.Driver, legacy.Name = mustTestProfileID(t), profile.DriverMySQL, "Ambiguous"
	legacy.Host, legacy.Port, legacy.User = "localhost", "3306", "alice"
	if err := profile.Save(path, []profile.Profile{legacy}); err != nil {
		t.Fatal(err)
	}
	if err := database.RegisterShim(appRegistryShim{
		caps: database.Capabilities{
			Name: "mysql-cloud-legacy", Driver: "mysql", Display: "MySQL Cloud",
			Targets: []database.TargetPattern{{Prefix: "mysql:"}},
			Form: &database.FormSpec{Prefix: "mysql:", Fields: []database.FormField{
				{Key: "host", Title: "Host", Kind: database.FormInput},
			}},
		},
		build: func(values database.FormValues) (string, bool) { return values.Host, true },
	}); err != nil {
		t.Fatal(err)
	}
	ambiguous, _, _ := profile.Load(path)
	if len(ambiguous) != 1 || ambiguous[0].Plugin != "" {
		t.Fatalf("ambiguous migration = %#v, want blank plugin preserved", ambiguous)
	}
	rawBefore, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	openCalls := 0
	opener := func(ctx context.Context, pluginID, target string) (sharedsql.Opened, error) {
		openCalls++
		return testOpen(ctx, pluginID, target)
	}
	model := New("", context.Background(), opener, false)
	model.loadRecentConnectionValues(ambiguous[0])
	msg := model.testConnection()().(connectionTestMsg)
	if msg.err == nil || !strings.Contains(msg.err.Error(), "select a plugin") || openCalls != 0 {
		t.Fatalf("ambiguous legacy test = err %v, opens %d, want selection error and zero opens", msg.err, openCalls)
	}
	rawAfter, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(rawBefore) != string(rawAfter) {
		t.Fatal("ambiguous legacy profile was rewritten")
	}
}

func mustTestProfileID(t *testing.T) string {
	t.Helper()
	id, err := profile.NewID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}
