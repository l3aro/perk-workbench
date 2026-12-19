package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	sharedsql "github.com/l3aro/perk-workbench/internal/sql"
	"github.com/l3aro/perk-workbench/internal/sshunnel"
	"github.com/l3aro/perk-workbench/internal/workbench/connection"
	"github.com/l3aro/perk-workbench/internal/workbench/profile"
)

// tunnelPlan captures one SSH tunnel configuration and the pure target
// builder that points the driver at the tunnel's loopback listener.
type tunnelPlan struct {
	config      sshunnel.Config
	remoteHost  string
	remotePort  string
	buildTarget func(host, port string) string
	label       string
}

// sshTunnelHandle owns one live tunnel's lifecycle for the active
// connection. Close is idempotent so disconnect, failed opens, and program
// teardown may all race safely.
type sshTunnelHandle struct {
	addr      string
	closeOnce sync.Once
	closer    func() error
	err       error
}

func (t *sshTunnelHandle) Addr() string {
	if t == nil {
		return ""
	}
	return t.addr
}

func (t *sshTunnelHandle) Close() {
	if t == nil {
		return
	}
	t.closeOnce.Do(func() {
		if t.closer != nil {
			t.err = t.closer()
		}
	})
}

// tunnelPlanForForm builds the SSH tunnel plan for the current connection
// form. It returns nil when no SSH host is configured (the normal direct
// connection path). Secret references are resolved for the tunnel
// credentials; the form validation already enforced completeness.
func (m Model) tunnelPlanForForm() (*tunnelPlan, error) {
	return tunnelPlanForConnectionForm(m.connection.component.Form)
}

func tunnelPlanForConnectionForm(form connection.Form) (*tunnelPlan, error) {
	extras := form.Values.Extras
	if extras == nil {
		return nil, nil
	}
	resolve := func(key string) string {
		return strings.TrimSpace(profile.ResolveSecretRef(extras[key]))
	}
	sshHost := resolve(connection.FieldSSHHost)
	sshPort := resolve(connection.FieldSSHPort)
	sshUser := resolve(connection.FieldSSHUser)
	sshPassword := resolve(connection.FieldSSHPassword)
	sshKey := resolve(connection.FieldSSHKey)
	if sshHost == "" {
		if sshPort != "" || sshUser != "" || sshPassword != "" || sshKey != "" {
			return nil, fmt.Errorf("SSH host is required when SSH settings are provided")
		}
		return nil, nil
	}
	if sshUser == "" {
		return nil, fmt.Errorf("SSH user is required")
	}
	if sshPassword == "" && sshKey == "" {
		return nil, fmt.Errorf("SSH password or key file is required")
	}
	remoteHost := strings.TrimSpace(form.HostValue())
	remotePort := strings.TrimSpace(form.PortValue())
	if remoteHost == "" {
		return nil, fmt.Errorf("SSH tunnel requires a database host")
	}
	if remotePort == "" {
		return nil, fmt.Errorf("SSH tunnel requires a database port")
	}
	return &tunnelPlan{
		config: sshunnel.Config{
			Host:     sshHost,
			Port:     sshPort,
			User:     sshUser,
			Password: sshPassword,
			KeyPath:  sshKey,
		},
		remoteHost:  remoteHost,
		remotePort:  remotePort,
		buildTarget: form.ConnectionTargetBuilder(),
		label:       sshHost,
	}, nil
}

// openWithTunnelPlan opens the database through an SSH tunnel when plan is
// non-nil. The returned tunnel handle belongs to the opened connection; on
// any failure the tunnel is closed before returning.
func openWithTunnelPlan(ctx context.Context, open OpenDatabase, pluginID, target string, plan *tunnelPlan) (sharedsql.Opened, *sshTunnelHandle, error) {
	if plan == nil {
		opened, err := open(ctx, pluginID, target)
		return opened, nil, err
	}
	tunnel, err := sshunnel.Start(ctx, plan.config, plan.remoteHost, plan.remotePort)
	if err != nil {
		return sharedsql.Opened{}, nil, fmt.Errorf("SSH tunnel: %w", err)
	}
	rewritten := plan.buildTarget("127.0.0.1", tunnel.Port())
	opened, err := open(ctx, pluginID, rewritten)
	if err != nil {
		_ = tunnel.Close()
		return sharedsql.Opened{}, nil, err
	}
	return opened, &sshTunnelHandle{
		addr:   tunnel.Addr(),
		closer: tunnel.Close,
	}, nil
}

// closeTunnel releases the active connection's tunnel, if any.
func (m *Model) closeTunnel() {
	if m.tunnel != nil {
		m.tunnel.Close()
		m.tunnel = nil
	}
}

// openWithTunnelBudget wraps openWithTunnelPlan with a timeout for
// test-connection probes.
func openWithTunnelBudget(ctx context.Context, open OpenDatabase, pluginID, target string, plan *tunnelPlan, timeout time.Duration) (sharedsql.Opened, *sshTunnelHandle, error) {
	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return openWithTunnelPlan(probeCtx, open, pluginID, target, plan)
}
