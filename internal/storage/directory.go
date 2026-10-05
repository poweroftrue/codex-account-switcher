// Package storage provides account storage implementations.
package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/delhombre/cxa/internal/account"
	"github.com/delhombre/cxa/internal/credentials"
	"github.com/delhombre/cxa/internal/sharing"
	"github.com/delhombre/cxa/pkg/codex"
)

// DirectoryRepository implements account.Repository using directories.
type DirectoryRepository struct {
	paths *codex.Paths
}

// NewDirectoryRepository creates a new directory-based repository.
func NewDirectoryRepository() *DirectoryRepository {
	return &DirectoryRepository{paths: codex.NewPaths()}
}

// List returns all saved accounts.
func (r *DirectoryRepository) List() ([]*account.Account, error) {
	accountsDir := r.paths.AccountsDir()
	if err := r.paths.EnsureDirs(); err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(accountsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []*account.Account{}, nil
		}
		return nil, err
	}

	var accounts []*account.Account
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		acc, err := r.Get(entry.Name())
		if err == nil {
			accounts = append(accounts, acc)
		}
	}
	return accounts, nil
}

// Get retrieves an account by name.
func (r *DirectoryRepository) Get(name string) (*account.Account, error) {
	if err := codex.ValidateAccountName(name); err != nil {
		return nil, err
	}
	accountPath := r.paths.AccountPath(name)
	metaPath := filepath.Join(accountPath, ".account.json")

	data, err := os.ReadFile(metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			info, statErr := os.Stat(accountPath)
			if statErr != nil {
				return nil, fmt.Errorf("account '%s' not found", name)
			}
			return &account.Account{
				Name:      name,
				CreatedAt: info.ModTime(),
				UpdatedAt: info.ModTime(),
			}, nil
		}
		return nil, err
	}

	var acc account.Account
	if err := json.Unmarshal(data, &acc); err != nil {
		return nil, err
	}
	return &acc, nil
}

// Save stores the active account. With sharing enabled it saves only account
// credentials and optional per-account settings, leaving the Codex home intact.
func (r *DirectoryRepository) Save(name string) (*account.Account, error) {
	if err := codex.ValidateAccountName(name); err != nil {
		return nil, err
	}
	unlock, err := r.lockOperation(context.Background())
	if err != nil {
		return nil, err
	}
	defer unlock()
	if !r.paths.CodexExists() {
		return nil, errors.New("~/.codex not found - please login first with 'codex login'")
	}
	if err := r.paths.EnsureDirs(); err != nil {
		return nil, err
	}

	manager, err := loadSharingManager()
	if err != nil {
		return nil, err
	}
	if err := manager.MigrateLegacyLayout(); err != nil {
		return nil, err
	}

	if manager.IsEnabled() {
		current, _ := r.Current()
		if current != "" && current != name {
			return nil, fmt.Errorf("cannot duplicate live credentials from %q to %q; use cxa login %s", current, name, name)
		}
		if err := credentials.NewManager().EnsureLive(name); err != nil {
			return nil, err
		}
		acc, err := r.saveSharedAccountData(name, manager)
		if err != nil {
			return nil, err
		}
		if err := r.saveState(name); err != nil {
			return nil, err
		}
		return acc, nil
	}

	acc, err := r.saveFullAccount(name)
	if err != nil {
		return nil, err
	}
	if err := r.saveState(name); err != nil {
		return nil, err
	}
	return acc, nil
}

func (r *DirectoryRepository) saveFullAccount(name string) (*account.Account, error) {
	accountPath := r.paths.AccountPath(name)
	if err := os.RemoveAll(accountPath); err != nil {
		return nil, err
	}
	if err := copyDir(r.paths.Home, accountPath); err != nil {
		return nil, fmt.Errorf("failed to save account: %w", err)
	}
	return r.writeAccountMetadata(name)
}

func (r *DirectoryRepository) saveSharedAccountData(name string, manager *sharing.Manager) (*account.Account, error) {
	accountPath := r.paths.AccountPath(name)
	if err := os.MkdirAll(accountPath, 0755); err != nil {
		return nil, err
	}

	for _, item := range sharedAccountItems(manager) {
		src := filepath.Join(r.paths.Home, item)
		dst := filepath.Join(accountPath, item)
		if _, err := os.Stat(src); err != nil {
			if os.IsNotExist(err) {
				if err := os.RemoveAll(dst); err != nil {
					return nil, err
				}
				continue
			}
			return nil, err
		}
		if err := replacePath(src, dst); err != nil {
			return nil, fmt.Errorf("failed to save %s: %w", item, err)
		}
	}
	return r.writeAccountMetadata(name)
}

func (r *DirectoryRepository) writeAccountMetadata(name string) (*account.Account, error) {
	now := time.Now()
	createdAt := now
	if existing, err := r.Get(name); err == nil && !existing.CreatedAt.IsZero() {
		createdAt = existing.CreatedAt
	}
	acc := &account.Account{Name: name, CreatedAt: createdAt, UpdatedAt: now}
	data, err := json.MarshalIndent(acc, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(r.paths.AccountPath(name), ".account.json"), data, 0644); err != nil {
		return nil, err
	}
	return acc, nil
}

// Delete removes an account.
func (r *DirectoryRepository) Delete(name string) error {
	if err := codex.ValidateAccountName(name); err != nil {
		return err
	}
	if current, _ := r.Current(); current == name {
		return fmt.Errorf("cannot delete active account %q", name)
	}
	accountPath := r.paths.AccountPath(name)
	if _, err := os.Stat(accountPath); os.IsNotExist(err) {
		return fmt.Errorf("account '%s' not found", name)
	}
	return os.RemoveAll(accountPath)
}

// Activate switches to the given account.
func (r *DirectoryRepository) Activate(name string) error {
	if err := codex.ValidateAccountName(name); err != nil {
		return err
	}
	unlock, err := r.lockOperation(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	accountPath := r.paths.AccountPath(name)
	if _, err := os.Stat(accountPath); os.IsNotExist(err) {
		return fmt.Errorf("account '%s' not found", name)
	}

	manager, err := loadSharingManager()
	if err != nil {
		return err
	}
	if err := manager.MigrateLegacyLayout(); err != nil {
		return err
	}

	current, _ := r.Current()
	if manager.IsEnabled() {
		credentialManager := credentials.NewManager()
		if current == "" {
			return errors.New("no active account is tracked; save the current account first")
		}
		if err := credentialManager.EnsureLive(current); err != nil {
			return fmt.Errorf("failed to preserve current credentials: %w", err)
		}
		if current != name {
			if _, err := r.saveSharedAccountData(current, manager); err != nil {
				return fmt.Errorf("failed to save current account data: %w", err)
			}
		}
		if err := credentialManager.Refresh(context.Background(), name, false); err != nil {
			return err
		}
		if err := credentialManager.Switch(name); err != nil {
			return err
		}
		if err := r.activateSharedAccountData(accountPath, manager); err != nil {
			_ = credentialManager.Switch(current)
			return err
		}
		if err := r.saveState(name); err != nil {
			_ = credentialManager.Switch(current)
			return err
		}
		return r.restartDaemon(context.Background(), name)
	}

	// Full-home replacement would remove a live server's socket and PID record.
	if running, err := r.daemonRunning(context.Background()); err != nil {
		return err
	} else if running {
		return errors.New("a Codex background server is running; run cxa share enable before switching accounts")
	}

	if err := r.materializeLegacyAccountLinks(accountPath); err != nil {
		return err
	}
	if current != "" && r.paths.CodexExists() {
		if _, err := r.saveFullAccount(current); err != nil {
			return fmt.Errorf("failed to save current account: %w", err)
		}
	}
	if err := credentials.NewManager().Refresh(context.Background(), name, false); err != nil {
		return err
	}
	if err := os.RemoveAll(r.paths.Home); err != nil {
		return fmt.Errorf("failed to clear ~/.codex: %w", err)
	}
	if err := copyDir(accountPath, r.paths.Home); err != nil {
		return fmt.Errorf("failed to activate account: %w", err)
	}
	return r.saveState(name)
}

func (r *DirectoryRepository) activateSharedAccountData(accountPath string, manager *sharing.Manager) error {
	for _, item := range sharedAccountItems(manager) {
		src := filepath.Join(accountPath, item)
		dst := filepath.Join(r.paths.Home, item)
		if _, err := os.Stat(src); err != nil {
			if os.IsNotExist(err) {
				if err := os.RemoveAll(dst); err != nil {
					return err
				}
				continue
			}
			return err
		}
		if err := replacePath(src, dst); err != nil {
			return fmt.Errorf("failed to activate %s: %w", item, err)
		}
	}
	return nil
}

func (r *DirectoryRepository) materializeLegacyAccountLinks(accountPath string) error {
	items := append([]string{}, codex.ShareableItems...)
	items = append(items, codex.OptionalShareableItems...)
	for _, item := range items {
		dst := filepath.Join(accountPath, item)
		link, err := os.Readlink(dst)
		if err != nil {
			continue
		}
		src := link
		if !filepath.IsAbs(src) {
			src = filepath.Join(filepath.Dir(dst), src)
		}
		if _, err := os.Stat(src); err != nil {
			src = filepath.Join(r.paths.Home, item)
		}
		if _, err := os.Stat(src); err != nil {
			return fmt.Errorf("cannot materialize legacy %s link: %w", item, err)
		}
		if err := replacePath(src, dst); err != nil {
			return err
		}
	}
	return nil
}

func sharedAccountItems(manager *sharing.Manager) []string {
	items := append([]string{}, codex.AccountSpecificItems...)
	if !manager.IncludesSettings() {
		items = append(items, codex.OptionalShareableItems...)
	}
	return items
}

func loadSharingManager() (*sharing.Manager, error) {
	manager := sharing.NewManager()
	if err := manager.LoadConfig(); err != nil {
		return nil, err
	}
	return manager, nil
}

// EnableSharing keeps one physical Codex home and converts the active
// credential into a live per-account slot.
func (r *DirectoryRepository) EnableSharing(includeSettings bool) error {
	unlock, err := r.lockOperation(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	manager := sharing.NewManager()
	if err := manager.LoadConfig(); err != nil {
		return err
	}
	if !manager.IsEnabled() {
		if err := manager.Enable(includeSettings); err != nil {
			return err
		}
	} else if err := manager.MigrateLegacyLayout(); err != nil {
		return err
	}
	current, _ := r.Current()
	if current == "" {
		return errors.New("no active account is tracked; save the current account first")
	}
	return credentials.NewManager().EnsureLive(current)
}

// DisableSharing materializes auth.json before returning to full-home copies.
func (r *DirectoryRepository) DisableSharing() error {
	unlock, err := r.lockOperation(context.Background())
	if err != nil {
		return err
	}
	defer unlock()
	if err := credentials.NewManager().Materialize(); err != nil {
		return err
	}
	manager := sharing.NewManager()
	if err := manager.LoadConfig(); err != nil {
		return err
	}
	return manager.Disable()
}

// LoginAttempt runs Codex in an isolated home until the new identity is verified.
type LoginAttempt struct {
	repo    *DirectoryRepository
	name    string
	manager *sharing.Manager
	auth    *credentials.LoginAttempt
}

// BeginLogin isolates browser authentication from the selected account.
func (r *DirectoryRepository) BeginLogin(name string) (*LoginAttempt, error) {
	if err := codex.ValidateAccountName(name); err != nil {
		return nil, err
	}
	unlock, err := r.lockOperation(context.Background())
	if err != nil {
		return nil, err
	}
	defer unlock()
	manager, err := loadSharingManager()
	if err != nil {
		return nil, err
	}
	if !manager.IsEnabled() {
		return nil, errors.New("cxa login requires session sharing; run cxa share enable first")
	}
	current, _ := r.Current()
	authAttempt, err := credentials.NewManager().BeginLogin(current)
	if err != nil {
		return nil, err
	}
	return &LoginAttempt{repo: r, name: name, manager: manager, auth: authAttempt}, nil
}

// CodexHome is empty of saved credentials, so login cannot revoke an account.
func (a *LoginAttempt) CodexHome() string {
	return a.auth.Home
}

// Complete adopts credentials written by Codex and selects the account.
func (a *LoginAttempt) Complete() (*account.Account, error) {
	unlock, err := a.repo.lockOperation(context.Background())
	if err != nil {
		return nil, err
	}
	defer unlock()
	previous, _ := a.repo.Current()
	if err := a.auth.Complete(a.name); err != nil {
		return nil, err
	}
	acc, err := a.repo.saveSharedAccountData(a.name, a.manager)
	if err != nil {
		if previous != "" {
			_ = credentials.NewManager().Switch(previous)
		}
		return nil, err
	}
	if err := a.repo.saveState(a.name); err != nil {
		if previous != "" {
			_ = credentials.NewManager().Switch(previous)
		}
		return nil, err
	}
	return acc, a.repo.restartDaemon(context.Background(), a.name)
}

// Abort preserves incomplete login data without changing the selected account.
func (a *LoginAttempt) Abort() (string, error) {
	return a.auth.Abort()
}

// ActiveCredentialAccount reports the account selected by auth.json.
func (r *DirectoryRepository) ActiveCredentialAccount() (string, error) {
	return credentials.NewManager().ActiveAccount()
}

// Current returns the currently active account name.
func (r *DirectoryRepository) Current() (string, error) {
	state, err := r.loadState()
	if err != nil {
		return "", nil
	}
	if state.Current != "" {
		if err := codex.ValidateAccountName(state.Current); err != nil {
			return "", err
		}
	}
	return state.Current, nil
}

// State tracks the current and previous accounts.
type State struct {
	Current  string `json:"current"`
	Previous string `json:"previous"`
}

func (r *DirectoryRepository) loadState() (*State, error) {
	data, err := os.ReadFile(r.paths.StateFile())
	if err != nil {
		return &State{}, nil
	}
	var state State
	if err := json.Unmarshal(data, &state); err != nil {
		return &State{}, nil
	}
	return &state, nil
}

func (r *DirectoryRepository) saveState(current string) error {
	state, _ := r.loadState()
	state.Previous = state.Current
	state.Current = current

	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	if err := r.paths.EnsureDirs(); err != nil {
		return err
	}
	return os.WriteFile(r.paths.StateFile(), data, 0644)
}

func replacePath(src, dst string) error {
	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".cxa-copy-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)

	newPath := filepath.Join(stage, "new")
	if err := copyPath(src, newPath); err != nil {
		return err
	}
	oldPath := filepath.Join(stage, "old")
	hadOld := false
	if _, err := os.Lstat(dst); err == nil {
		if err := os.Rename(dst, oldPath); err != nil {
			return err
		}
		hadOld = true
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(newPath, dst); err != nil {
		if hadOld {
			_ = os.Rename(oldPath, dst)
		}
		return err
	}
	return nil
}

func copyPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return copyDir(src, dst)
	}
	return copyFile(src, dst)
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		relPath, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		dstPath := filepath.Join(dst, relPath)
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, dstPath)
		}
		if info.IsDir() {
			return os.MkdirAll(dstPath, info.Mode())
		}
		return copyFile(path, dstPath)
	})
}

func copyFile(src, dst string) error {
	srcFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer srcFile.Close()

	srcInfo, err := srcFile.Stat()
	if err != nil {
		return err
	}
	dstFile, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, srcInfo.Mode())
	if err != nil {
		return err
	}
	defer dstFile.Close()

	_, err = io.Copy(dstFile, srcFile)
	return err
}
