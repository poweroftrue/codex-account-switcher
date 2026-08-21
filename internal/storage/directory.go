// Package storage provides account storage implementations.
package storage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/delhombre/cxa/internal/account"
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

	var acc *account.Account
	if manager.IsEnabled() {
		acc, err = r.saveSharedAccount(name, manager)
	} else {
		acc, err = r.saveFullAccount(name)
	}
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

func (r *DirectoryRepository) saveSharedAccount(name string, manager *sharing.Manager) (*account.Account, error) {
	accountPath := r.paths.AccountPath(name)
	if err := os.MkdirAll(accountPath, 0755); err != nil {
		return nil, err
	}

	for _, item := range sharedAccountItems(manager) {
		src := filepath.Join(r.paths.Home, item)
		dst := filepath.Join(accountPath, item)
		if _, err := os.Stat(src); err != nil {
			if item == "auth.json" {
				return nil, errors.New("~/.codex/auth.json not found - please login first with 'codex login'")
			}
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
	accountPath := r.paths.AccountPath(name)
	if _, err := os.Stat(accountPath); os.IsNotExist(err) {
		return fmt.Errorf("account '%s' not found", name)
	}
	return os.RemoveAll(accountPath)
}

// Activate switches to the given account.
func (r *DirectoryRepository) Activate(name string) error {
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
		if current != "" && current != name && r.paths.CodexExists() {
			if _, err := r.saveSharedAccount(current, manager); err != nil {
				return fmt.Errorf("failed to save current account: %w", err)
			}
		}
		if err := r.activateSharedAccount(accountPath, manager); err != nil {
			return err
		}
		return r.saveState(name)
	}

	if err := r.materializeLegacyAccountLinks(accountPath); err != nil {
		return err
	}
	if current != "" && current != name && r.paths.CodexExists() {
		if _, err := r.saveFullAccount(current); err != nil {
			return fmt.Errorf("failed to save current account: %w", err)
		}
	}
	if err := os.RemoveAll(r.paths.Home); err != nil {
		return fmt.Errorf("failed to clear ~/.codex: %w", err)
	}
	if err := copyDir(accountPath, r.paths.Home); err != nil {
		return fmt.Errorf("failed to activate account: %w", err)
	}
	return r.saveState(name)
}

func (r *DirectoryRepository) activateSharedAccount(accountPath string, manager *sharing.Manager) error {
	if _, err := os.Stat(filepath.Join(accountPath, "auth.json")); err != nil {
		return fmt.Errorf("saved account has no auth.json: %w", err)
	}
	for _, item := range sharedAccountItems(manager) {
		src := filepath.Join(accountPath, item)
		dst := filepath.Join(r.paths.Home, item)
		if _, err := os.Stat(src); err != nil {
			if item == "auth.json" {
				return fmt.Errorf("saved account has no auth.json: %w", err)
			}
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

// Current returns the currently active account name.
func (r *DirectoryRepository) Current() (string, error) {
	state, err := r.loadState()
	if err != nil {
		return "", nil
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
