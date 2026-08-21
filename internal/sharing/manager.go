// Package sharing manages session sharing between accounts.
package sharing

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/delhombre/cxa/pkg/codex"
)

// Mode represents the sharing mode.
type Mode string

const (
	ModeDisabled Mode = "disabled"
	ModeGlobal   Mode = "global"
	ModeGroup    Mode = "group"
)

// Config holds the sharing configuration.
type Config struct {
	Mode            Mode              `json:"mode"`
	IncludeSettings bool              `json:"include_settings"`
	Groups          map[string]string `json:"groups"` // account -> group mapping
}

// Manager handles session sharing between accounts.
type Manager struct {
	paths  *codex.Paths
	config *Config
}

// NewManager creates a new sharing manager.
func NewManager() *Manager {
	return &Manager{
		paths:  codex.NewPaths(),
		config: &Config{Mode: ModeDisabled},
	}
}

// LoadConfig loads the sharing configuration from disk.
func (m *Manager) LoadConfig() error {
	data, err := os.ReadFile(m.paths.SharingConfigFile())
	if err != nil {
		if os.IsNotExist(err) {
			m.config = &Config{Mode: ModeDisabled}
			return nil
		}
		return err
	}

	var config Config
	if err := json.Unmarshal(data, &config); err != nil {
		return err
	}

	m.config = &config
	return nil
}

// SaveConfig writes the sharing configuration to disk.
func (m *Manager) SaveConfig() error {
	if err := m.paths.EnsureDirs(); err != nil {
		return err
	}

	data, err := json.MarshalIndent(m.config, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(m.paths.SharingConfigFile(), data, 0644)
}

// IsEnabled returns true if sharing is enabled.
func (m *Manager) IsEnabled() bool {
	return m.config.Mode == ModeGlobal || m.config.Mode == ModeGroup
}

// GetMode returns the current sharing mode.
func (m *Manager) GetMode() Mode {
	return m.config.Mode
}

// IncludesSettings returns whether settings are shared.
func (m *Manager) IncludesSettings() bool {
	return m.config.IncludeSettings
}

// Enable enables global sharing.
func (m *Manager) Enable(includeSettings bool) error {
	previous := *m.config
	m.config.Mode = ModeGlobal
	m.config.IncludeSettings = includeSettings

	if err := m.MigrateLegacyLayout(); err != nil {
		*m.config = previous
		return err
	}

	return m.SaveConfig()
}

// Disable disables sharing after repairing any legacy external links.
func (m *Manager) Disable() error {
	if err := m.MigrateLegacyLayout(); err != nil {
		return err
	}

	m.config.Mode = ModeDisabled
	m.config.IncludeSettings = false
	return m.SaveConfig()
}

// SetupSymlinks migrates links created by CXA 0.1.x. It remains for callers
// compiled against the old API, but current sharing never creates symlinks.
func (m *Manager) SetupSymlinks() error {
	return m.MigrateLegacyLayout()
}

// MigrateLegacyLayout moves data behind CXA 0.1.x symlinks back under
// ~/.codex. Keeping the Codex home stable shares all thread state while
// satisfying Codex's canonical rollout-path check.
func (m *Manager) MigrateLegacyLayout() error {
	items := append([]string{}, codex.ShareableItems...)
	items = append(items, codex.OptionalShareableItems...)
	moves := make([]legacyMove, 0, len(items))
	for _, item := range items {
		move, err := m.planLegacyMove(item)
		if err != nil {
			return fmt.Errorf("failed to migrate shared %s: %w", item, err)
		}
		if move != nil {
			moves = append(moves, *move)
		}
	}

	for i, move := range moves {
		if err := executeLegacyMove(move); err != nil {
			for rollbackIndex := i - 1; rollbackIndex >= 0; rollbackIndex-- {
				if rollbackErr := rollbackLegacyMove(moves[rollbackIndex]); rollbackErr != nil {
					return fmt.Errorf("failed to migrate shared %s: %w; rollback failed: %v", move.item, err, rollbackErr)
				}
			}
			return fmt.Errorf("failed to migrate shared %s: %w", move.item, err)
		}
	}
	return nil
}

type legacyMove struct {
	item   string
	src    string
	link   string
	target string
}

func (m *Manager) planLegacyMove(item string) (*legacyMove, error) {
	src := filepath.Join(m.paths.Home, item)
	info, err := os.Lstat(src)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return nil, nil
	}
	link, err := os.Readlink(src)
	if err != nil {
		return nil, err
	}

	target := link
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(src), target)
	}
	target = filepath.Clean(target)
	if !m.isLegacyShareTarget(item, target) {
		return nil, fmt.Errorf("refusing to move unmanaged symlink %s -> %s", src, link)
	}
	if _, err := os.Stat(target); err != nil {
		return nil, fmt.Errorf("legacy target %s is unavailable: %w", target, err)
	}
	return &legacyMove{item: item, src: src, link: link, target: target}, nil
}

func executeLegacyMove(move legacyMove) error {
	if err := os.Remove(move.src); err != nil {
		return err
	}
	if err := os.Rename(move.target, move.src); err != nil {
		_ = os.Symlink(move.link, move.src)
		if errors.Is(err, syscall.EXDEV) {
			return fmt.Errorf("legacy data is on another filesystem; close Codex and move %s to %s", move.target, move.src)
		}
		return err
	}
	return nil
}

func rollbackLegacyMove(move legacyMove) error {
	if err := os.Rename(move.src, move.target); err != nil {
		return err
	}
	return os.Symlink(move.link, move.src)
}

func (m *Manager) isLegacyShareTarget(item, target string) bool {
	if target == filepath.Join(m.paths.SharedDir, item) {
		return true
	}
	rel, err := filepath.Rel(m.paths.GroupsDir, target)
	return err == nil && rel != "." && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		filepath.Base(target) == item
}

// RemoveSymlinks keeps the old API behavior without disabling sharing.
func (m *Manager) RemoveSymlinks() error {
	return m.MigrateLegacyLayout()
}

// Status returns the current sharing status.
func (m *Manager) Status() (mode Mode, sharedDir string, items map[string]string) {
	mode = m.config.Mode
	items = make(map[string]string)

	if m.IsEnabled() {
		sharedDir = m.paths.Home
	}

	allItems := append([]string{}, codex.ShareableItems...)
	allItems = append(allItems, codex.OptionalShareableItems...)
	for _, item := range allItems {
		src := filepath.Join(m.paths.Home, item)
		if link, err := os.Readlink(src); err == nil {
			items[item] = link
		} else if _, err := os.Stat(src); err == nil {
			items[item] = "(local)"
		} else {
			items[item] = "(missing)"
		}
	}

	return mode, sharedDir, items
}
