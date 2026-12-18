package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/workbench/profile"
	"github.com/l3aro/perk-workbench/internal/workbench/ternview"
	tea "github.com/l3aro/perk-workbench/third_party/bubbletea"
)

func nativeConnectionModel(t *testing.T) Model {
	t.Helper()
	m := nativeChatModel(t, fakeChatClient{})
	m.connection.component.SetProfiles(nil)
	m.connection.component.Path = filepath.Join(t.TempDir(), "profiles.json")
	return m
}

func connectionAction(m Model, ctx context.Context, r ternview.ConnectionRequest) Model {
	updated, _ := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: ctx, request: r})
	return updated.(Model)
}

type nativeConnectionService struct {
	sharedsql.Service
	closed chan struct{}
}

func (s *nativeConnectionService) Close() error {
	close(s.closed)
	return nil
}

func TestNativeConnectionKeepsReadOnlyUntilReplacement(t *testing.T) {
	m := nativeConnectionModel(t)
	m.Database = &nativeConnectionService{closed: make(chan struct{})}
	m.ReadOnly = true
	m.connection.component.Form.SelectPlugin("sqlite")
	req := ternview.ConnectionRequest{RequestID: 1, Action: "connect", Values: map[string]string{"target": ":memory:", "read_only": "No"}}
	m = connectionAction(m, context.Background(), req)
	req.RequestID, req.Confirmed = 2, true
	updated, cmd := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: req})
	m = updated.(Model)
	if cmd == nil || !m.ReadOnly {
		t.Fatal("pending switch weakened the active connection's read-only policy")
	}
	m.ternActive.connectionCancel()
}

func TestNativeConnectionSessionEndRestoresReadOnly(t *testing.T) {
	m := nativeConnectionModel(t)
	m.Database = &nativeConnectionService{closed: make(chan struct{})}
	m.ReadOnly = false
	m.reconnectPending = true
	m.connectionPlugin = "mysql"
	m.ternActive.connectionBusy = true
	m.ternActive.connectionPreviousReadOnly = true
	m.ternActive.connectionPreviousPlugin = "postgres"
	m.ternActive.connectionCancel = func() {}
	updated, _ := m.updateCore(ternSessionFinishedMsg{session: 7})
	got := updated.(Model)
	if !got.ReadOnly || got.reconnectPending || got.connectionPlugin != "postgres" {
		t.Fatal("ending a pending reconnect did not restore the active connection safeguards")
	}
}

func TestNativeConnectionRejectsConflictingProfile(t *testing.T) {
	for _, action := range []string{"save", "test", "connect"} {
		t.Run(action, func(t *testing.T) {
			m := nativeConnectionModel(t)
			first, err := profile.NewID()
			if err != nil {
				t.Fatal(err)
			}
			second, err := profile.NewID()
			if err != nil {
				t.Fatal(err)
			}
			m.connection.component.SetProfiles([]profile.Profile{
				{ID: first, Plugin: "postgres", Driver: profile.DriverPostgreSQL, Name: "first"},
				{ID: second, Plugin: "postgres", Driver: profile.DriverPostgreSQL, Name: "second"},
			})
			m.connection.component.LoadValues(m.connection.component.Profiles[0])
			updated, cmd := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: ternview.ConnectionRequest{
				RequestID: 1, Action: action, Values: map[string]string{"name": "second", "username": "user"},
			}})
			m = updated.(Model)
			if cmd != nil || m.ternActive.connectionAccepted || len(m.connection.component.Profiles) != 2 {
				t.Fatal("conflicting profile operation was not rejected")
			}
		})
	}
}

func TestNativeConnectionWarnsBeforeInsecureRemote(t *testing.T) {
	for _, plugin := range []string{"mysql", "postgres"} {
		for _, action := range []string{"test", "connect"} {
			t.Run(plugin+"/"+action, func(t *testing.T) {
				m := nativeConnectionModel(t)
				m.connection.component.Form.SelectPlugin(plugin)
				req := ternview.ConnectionRequest{RequestID: 1, Action: action, Values: map[string]string{
					"host": "db.example", "username": "user", "password": "private-secret", "tls": "Don't encrypt",
				}}
				updated, cmd := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: req})
				m = updated.(Model)
				if cmd != nil || !strings.Contains(m.ternActive.connectionConfirm, "does not use TLS") || strings.Contains(m.ternActive.connectionConfirm, "private-secret") {
					t.Fatal("remote insecure connection was not safely confirmed")
				}
				req.RequestID, req.Confirmed = 2, true
				_, cmd = m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: req})
				if cmd == nil {
					t.Fatal("confirmed request did not proceed")
				}
			})
		}
	}
}

func TestNativeConnectionLocalInsecureTestNeedsNoWarning(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connection.component.Form.SelectPlugin("postgres")
	updated, cmd := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: ternview.ConnectionRequest{
		RequestID: 1, Action: "test", Values: map[string]string{"host": "127.0.0.1", "username": "user", "tls": "Don't encrypt"},
	}})
	if cmd == nil || updated.(Model).ternActive.connectionConfirm != "" {
		t.Fatal("local test unexpectedly required confirmation")
	}
}

func TestNativeConnectionInitialSessionBelongsToUpdatedModel(t *testing.T) {
	m := New("", context.Background(), nil, false)
	m.SetAutoTernViewer(true)
	runtime := NewTernRuntime()
	runtime.Attach(tea.NewProgram(m))
	m.SetTernRuntime(runtime)
	init := m.Init()
	if init == nil {
		t.Fatal("missing native startup command")
	}
	updated, cmd := m.updateCore(init())
	m = updated.(Model)
	if cmd == nil || m.ternActive == nil || runtime.active != m.ternActive {
		t.Fatal("startup did not attach the native session to the running model")
	}
	m.ternActive.cancel()
}

func TestNativeConnectionQuickConnectProfileConfirmationAndFailure(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connection.component.SetProfiles([]profile.Profile{{
		ID: "remote", Plugin: "postgres", Driver: profile.DriverPostgreSQL, Name: "Remote",
		Host: "db.example", Port: "5432", User: "user", Pass: "private-secret",
	}})
	req := ternview.ConnectionRequest{RequestID: 1, Action: "connect-profile", ProfileID: "remote"}
	updated, cmd := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: req})
	m = updated.(Model)
	if cmd != nil || !strings.Contains(m.ternActive.connectionConfirm, "does not use TLS") || strings.Contains(m.ternActive.connectionConfirm, "private-secret") {
		t.Fatal("quick connect did not safely confirm the saved remote profile")
	}
	if m.connection.component.Form.Values.ID != "remote" || m.connection.component.Form.Values.Host != "db.example" {
		t.Fatal("quick connect did not load the selected saved profile")
	}
	// Confirmation is tied to the saved profile identity, not stale form
	// values left in the connection screen.
	req.RequestID, req.Confirmed = 2, true
	req.Values = map[string]string{"host": "attacker.example"}
	_, cmd = m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: req})
	if cmd == nil || m.connection.component.Form.Values.Host != "db.example" {
		t.Fatal("confirmed quick connect did not proceed with the saved profile")
	}

	missing := nativeConnectionModel(t)
	updated, cmd = missing.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: ternview.ConnectionRequest{
		RequestID: 1, Action: "connect-profile", ProfileID: "deleted",
	}})
	if cmd != nil || !strings.Contains(updated.(Model).ternActive.connectionMessage, "not found") {
		t.Fatal("quick connect accepted a missing profile")
	}
}

func TestNativeConnectionSelectKeepsActivePlugin(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connectionPlugin = "postgres"
	m.connection.component.SetProfiles([]profile.Profile{{ID: "saved", Plugin: "mysql", Driver: profile.DriverMySQL, Name: "other", Target: "db"}})
	m = connectionAction(m, context.Background(), ternview.ConnectionRequest{RequestID: 1, Action: "select", ProfileID: "saved"})
	if m.connectionPlugin != "postgres" || m.connection.component.Form.Values.Plugin != "mysql" {
		t.Fatal("selecting a profile changed the active service plugin")
	}
}

func TestNativeConnectionTestRejectsLateSuccess(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connection.component.Form.SelectPlugin("sqlite")
	service := &nativeConnectionService{closed: make(chan struct{})}
	m.openDatabase = func(context.Context, string, string) (sharedsql.Opened, error) {
		return sharedsql.Opened{Service: service}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	updated, cmd := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: ctx, request: ternview.ConnectionRequest{RequestID: 1, Action: "test", Values: map[string]string{"target": ":memory:"}}})
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("missing test command")
	}
	cancel()
	result := cmd().(ternConnectionTestResult)
	if !errors.Is(result.err, context.Canceled) {
		t.Fatalf("late success reported as %v", result.err)
	}
	select {
	case <-service.closed:
	default:
		t.Fatal("late service was not closed")
	}
	updated, _ = m.ternConnectionTestFinished(result)
	if updated.(Model).ternActive.connectionAccepted {
		t.Fatal("canceled test was accepted")
	}
}

func TestNativeConnectionShutdownOwnsUndeliveredOpen(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connection.component.Form.SelectPlugin("sqlite")
	service := &nativeConnectionService{closed: make(chan struct{})}
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	m.openDatabase = func(ctx context.Context, _ string, _ string) (sharedsql.Opened, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return sharedsql.Opened{Service: service}, nil
	}
	req := ternview.ConnectionRequest{RequestID: 1, Action: "connect", Values: map[string]string{"target": ":memory:"}}
	m = connectionAction(m, context.Background(), req)
	req.RequestID, req.Confirmed = 2, true
	updated, cmd := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: req})
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("missing open command")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	<-entered
	waited := make(chan struct{})
	go func() { m.ternRuntime.Wait(); close(waited) }()
	<-canceled
	close(release)
	<-done
	<-waited
	select {
	case <-service.closed:
	default:
		t.Fatal("shutdown leaked late service")
	}
}

func TestNativeConnectionShutdownClosesCompletedUndeliveredOpen(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connection.component.Form.SelectPlugin("sqlite")
	service := &nativeConnectionService{closed: make(chan struct{})}
	m.openDatabase = func(context.Context, string, string) (sharedsql.Opened, error) {
		return sharedsql.Opened{Service: service}, nil
	}
	req := ternview.ConnectionRequest{RequestID: 1, Action: "connect", Values: map[string]string{"target": ":memory:"}}
	m = connectionAction(m, context.Background(), req)
	req.RequestID, req.Confirmed = 2, true
	updated, cmd := m.ternConnectionRequest(ternConnectionRequestMsg{session: 7, ctx: context.Background(), request: req})
	m = updated.(Model)
	if cmd == nil {
		t.Fatal("missing open command")
	}
	result := cmd().(databaseOpenedMsg)
	if result.err != nil {
		t.Fatalf("open: %v", result.err)
	}
	m.ternRuntime.Wait()
	select {
	case <-service.closed:
	default:
		t.Fatal("shutdown leaked undelivered service")
	}
}

func TestNativeConnectionPluginChangePreservesPortSemantics(t *testing.T) {
	for _, tc := range []struct{ name, port, want string }{
		{"default", "5432", "3306"},
		{"custom", "15432", "15432"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := nativeConnectionModel(t)
			m.connection.component.Form.SelectPlugin("postgres")
			m.connection.component.Form.Values.Port = "old draft"
			m = connectionAction(m, context.Background(), ternview.ConnectionRequest{
				RequestID: 1, Action: "change",
				Values: map[string]string{"plugin": "mysql", "port": tc.port},
			})
			if got := m.connection.component.Form.Values.Port; got != tc.want {
				t.Fatalf("port after plugin change = %q, want %q", got, tc.want)
			}
			if got := m.connection.component.Form.Values.Plugin; got != "mysql" {
				t.Fatalf("plugin after change = %q", got)
			}
		})
	}
}

func TestNativeConnectionDeletionRequiresMatchingConfirmation(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connection.component.Path = filepath.Join(t.TempDir(), "profiles.json")
	id, err := profile.NewID()
	if err != nil {
		t.Fatal(err)
	}
	m.connection.component.SetProfiles([]profile.Profile{{ID: id, Driver: profile.DriverSQLite, Name: "example", Target: "example.db"}})
	m = connectionAction(m, context.Background(), ternview.ConnectionRequest{RequestID: 1, Action: "delete", ProfileID: id})
	if len(m.connection.component.Profiles) != 1 || m.ternActive.connectionConfirm == "" {
		t.Fatal("delete was not confirmed")
	}
	m = connectionAction(m, context.Background(), ternview.ConnectionRequest{RequestID: 2, Action: "delete", ProfileID: "different", Confirmed: true})
	if len(m.connection.component.Profiles) != 1 {
		t.Fatal("confirmation authorized a different profile")
	}
	m = connectionAction(m, context.Background(), ternview.ConnectionRequest{RequestID: 3, Action: "delete", ProfileID: id})
	m = connectionAction(m, context.Background(), ternview.ConnectionRequest{RequestID: 4, Action: "delete", ProfileID: id, Confirmed: true})
	if len(m.connection.component.Profiles) != 0 {
		t.Fatal("confirmed profile was not deleted")
	}
}

func TestNativeConnectionIgnoresStaleAndCanceledRequests(t *testing.T) {
	m := nativeConnectionModel(t)
	m = connectionAction(m, context.Background(), ternview.ConnectionRequest{RequestID: 5, Action: "open"})
	m = connectionAction(m, context.Background(), ternview.ConnectionRequest{RequestID: 4, Action: "new"})
	if m.ternActive.connectionRequestID != 5 {
		t.Fatal("stale request applied")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m = connectionAction(m, ctx, ternview.ConnectionRequest{RequestID: 6, Action: "close"})
	if !m.ternActive.connectionOpen || m.ternActive.connectionRequestID != 5 {
		t.Fatal("canceled request applied")
	}
	m.ternActive.connectionBusy = true
	m.ternActive.connectionRequestID = 7
	updated, _ := m.ternConnectionTestFinished(ternConnectionTestResult{session: 7, requestID: 6, err: errors.New("stale")})
	if !updated.(Model).ternActive.connectionBusy {
		t.Fatal("stale test cleared the active request")
	}
}

func TestNativeConnectionCancelStopsPendingOperation(t *testing.T) {
	m := nativeConnectionModel(t)
	ctx, cancel := context.WithCancel(context.Background())
	m.ternActive.connectionCancel = cancel
	m.ternActive.connectionBusy = true
	m.ternActive.connectionRequestID = 1
	m = connectionAction(m, context.Background(), ternview.ConnectionRequest{RequestID: 2, Action: "cancel"})
	if ctx.Err() == nil || m.ternActive.connectionBusy || m.ternActive.connectionRequestID != 2 {
		t.Fatal("cancel did not stop and acknowledge the pending operation")
	}
	updated, _ := m.ternConnectionTestFinished(ternConnectionTestResult{session: 7, requestID: 1, err: errors.New("late")})
	if updated.(Model).ternActive.connectionMessage != "" {
		t.Fatal("canceled completion changed the screen")
	}
}

func TestNativeConnectionTestRedactsCredentials(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connection.component.Form.Values.Pass = "s3cret-value"
	m.ternActive.connectionBusy = true
	m.ternActive.connectionRequestID = 2
	updated, _ := m.ternConnectionTestFinished(ternConnectionTestResult{session: 7, requestID: 2, err: errors.New("bad password s3cret-value")})
	message := updated.(Model).ternActive.connectionMessage
	if strings.Contains(message, "s3cret-value") || message == "" {
		t.Fatalf("unsafe error: %q", message)
	}
}

func TestNativeConnectionRedactsPasswordQuery(t *testing.T) {
	m := nativeConnectionModel(t)
	target := "postgres://host/db?password=querysecret"
	m.ternActive.connectionBusy = true
	m.ternActive.connectionRequestID = 1
	updated, _ := m.ternConnectionTestFinished(ternConnectionTestResult{session: 7, requestID: 1, target: target, err: errors.New("opening " + target)})
	if strings.Contains(updated.(Model).ternActive.connectionMessage, "querysecret") {
		t.Fatal("password query leaked")
	}
}

func TestNativeConnectionProfileListRedactsCredentials(t *testing.T) {
	m := nativeConnectionModel(t)
	m.connection.component.SetProfiles([]profile.Profile{{Name: "password=s3cret-value", Pass: "s3cret-value"}})
	snapshot := m.ternConnectionSnapshot()
	if len(snapshot.Profiles) != 1 || strings.Contains(snapshot.Profiles[0].Name, "s3cret-value") {
		t.Fatalf("unsafe profile: %+v", snapshot.Profiles)
	}
}
