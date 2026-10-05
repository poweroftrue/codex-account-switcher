package storage

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// daemonRunning skips older Codex installations and does not start a server.
func (r *DirectoryRepository) daemonRunning(ctx context.Context) (bool, error) {
	socket := filepath.Join(r.paths.Home, "app-server-control", "app-server-control.sock")
	if _, err := os.Stat(socket); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			return false, nil
		}
		return false, fmt.Errorf("cannot check Codex background server: %w", err)
	}
	_ = conn.Close()
	return true, nil
}

func (r *DirectoryRepository) daemonCommand(ctx context.Context, action string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "codex", "app-server", "daemon", action)
	// CXA manages ~/.codex, even when invoked from an isolated login home.
	cmd.Env = append(os.Environ(), "CODEX_HOME="+r.paths.Home)
	cmd.Dir = r.paths.Home
	return cmd
}

// Run under accounts.lock after credentials and account selection are committed.
// A failed restart must not roll back a successful login or token rotation.
func (r *DirectoryRepository) restartDaemon(ctx context.Context, name string) error {
	running, err := r.daemonRunning(ctx)
	if err == nil && running {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		err = r.daemonCommand(ctx, "restart").Run()
	}
	if err != nil {
		return fmt.Errorf("credentials for %q are saved and selected, but the Codex background server was not synchronized: %w; run codex app-server daemon restart", name, err)
	}
	return nil
}
