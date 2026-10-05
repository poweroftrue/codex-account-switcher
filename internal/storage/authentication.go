package storage

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/delhombre/cxa/internal/credentials"
	"github.com/delhombre/cxa/pkg/codex"
	"github.com/gofrs/flock"
)

// Refresh forces a real token renewal without changing the selected account.
func (r *DirectoryRepository) Refresh(ctx context.Context, name string) error {
	if err := codex.ValidateAccountName(name); err != nil {
		return err
	}
	unlock, err := r.lockOperation(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	manager, err := loadSharingManager()
	if err != nil {
		return err
	}
	current, _ := r.Current()
	auth := credentials.NewManager()
	if manager.IsEnabled() {
		if err := auth.EnsureLive(current); err != nil {
			return err
		}
	} else if current == name {
		if _, err := r.saveFullAccount(name); err != nil {
			return err
		}
	}
	if err := auth.Refresh(ctx, name, true); err != nil {
		return err
	}
	if !manager.IsEnabled() && current == name {
		if err := replacePath(r.paths.AccountAuthFile(name), r.paths.AuthFile()); err != nil {
			return err
		}
	}
	if current == name {
		return r.restartDaemon(ctx, name)
	}
	return nil
}

// Selection and its state record must be updated by the same CXA operation.
// Browser login does not hold this lock; only adoption of its result does.
func (r *DirectoryRepository) lockOperation(ctx context.Context) (func(), error) {
	if err := r.paths.EnsureDirs(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	lock := flock.New(filepath.Join(r.paths.StateDir, "accounts.lock"), flock.SetPermissions(0600))
	ok, err := lock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil || !ok {
		_ = lock.Close()
		return nil, errors.New("another CXA account operation is still running")
	}
	return func() { _ = lock.Close() }, nil
}
