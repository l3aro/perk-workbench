package connection

import (
	"strings"
	"testing"
)

func TestValidateSSHExtras(t *testing.T) {
	tests := []struct {
		name    string
		extras  map[string]string
		wantErr string
	}{
		{name: "disabled", extras: nil},
		{name: "complete password", extras: map[string]string{FieldSSHHost: "bastion", FieldSSHUser: "jump", FieldSSHPassword: "secret"}},
		{name: "complete key", extras: map[string]string{FieldSSHHost: "bastion", FieldSSHUser: "jump", FieldSSHKey: "~/.ssh/id_ed25519"}},
		{name: "missing host", extras: map[string]string{FieldSSHUser: "jump", FieldSSHKey: "~/.ssh/id"}, wantErr: "SSH host is required"},
		{name: "missing user", extras: map[string]string{FieldSSHHost: "bastion", FieldSSHKey: "~/.ssh/id"}, wantErr: "SSH user is required"},
		{name: "missing credential", extras: map[string]string{FieldSSHHost: "bastion", FieldSSHUser: "jump"}, wantErr: "SSH password or key file"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := validateSSHExtras(test.extras)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("validateSSHExtras() error = %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("validateSSHExtras() error = %v, want %q", err, test.wantErr)
			}
		})
	}
}

func TestConnectionTargetForHostPortReplacesOnlyHostPort(t *testing.T) {
	form := NewForm()
	form.Values.Plugin = "postgres"
	form.Values.Driver = DriverPostgreSQL
	form.Values.Host = "db.internal"
	form.Values.Port = "5432"
	form.Values.User = "alice"
	form.Values.Pass = "secret"
	form.Values.Target = "app"
	form.Values.PostgreSQLTLS = PostgreSQLTLSEncrypt

	target := form.ConnectionTargetForHostPort("127.0.0.1", "41000")
	if !strings.HasPrefix(target, "postgres:postgres://") && !strings.HasPrefix(target, "postgres:") {
		t.Fatalf("target = %q, want postgres prefix", target)
	}
	if !strings.Contains(target, "127.0.0.1:41000") || strings.Contains(target, "db.internal") {
		t.Fatalf("target = %q, want rewritten loopback host", target)
	}
	if !strings.Contains(target, "/app") || !strings.Contains(target, "sslmode=require") || !strings.Contains(target, "alice") {
		t.Fatalf("target = %q, lost connection fields", target)
	}
	builder := form.ConnectionTargetBuilder()
	if got := builder("127.0.0.1", "42000"); !strings.Contains(got, "127.0.0.1:42000") {
		t.Fatalf("builder target = %q", got)
	}
}
