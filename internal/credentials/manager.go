// Package credentials manages live per-account Codex credential files.
package credentials

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/delhombre/cxa/pkg/codex"
)

var credentialStorePattern = regexp.MustCompile(`(?m)^\s*cli_auth_credentials_store\s*=\s*["']([^"']+)["']`)

// Manager owns the selected auth.json link and account credential slots.
type Manager struct {
	paths *codex.Paths
}

// NewManager creates a credential manager for the current user home.
func NewManager() *Manager {
	return &Manager{paths: codex.NewPaths()}
}

// EnsureLive migrates a regular auth.json into the current account slot or
// validates an existing live link. The active credential inode is moved, not
// copied, so no token update is lost during migration.
func (m *Manager) EnsureLive(name string) error {
	if err := m.prepare(name); err != nil {
		return err
	}

	active := m.paths.AuthFile()
	info, err := os.Lstat(active)
	if err != nil {
		if os.IsNotExist(err) {
			if restored, restoreErr := m.restoreDetachedLink(); restoreErr != nil {
				return restoreErr
			} else if restored {
				return m.ensureSelectedLink(name)
			}
			return errors.New("~/.codex/auth.json not found - please login first")
		}
		return err
	}

	if info.Mode()&os.ModeSymlink != 0 {
		return m.ensureSelectedLink(name)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("refusing non-file credential path %s", active)
	}
	return m.adoptRegular(name, active)
}

// Switch atomically selects an account credential slot for new Codex
// processes. Existing Codex processes keep their in-memory credential cache.
func (m *Manager) Switch(name string) error {
	if err := m.prepare(name); err != nil {
		return err
	}
	target := m.paths.AccountAuthFile(name)
	if _, err := readRegularCredential(target); err != nil {
		return fmt.Errorf("invalid credentials for account %q: %w", name, err)
	}
	if err := makePrivate(target); err != nil {
		return err
	}

	active := m.paths.AuthFile()
	if info, err := os.Lstat(active); err != nil {
		return err
	} else if info.Mode()&os.ModeSymlink == 0 {
		return errors.New("active credentials are not live; migrate the current account before switching")
	}
	if _, err := m.managedLinkTarget(active); err != nil {
		return err
	}
	return replaceSymlink(active, target)
}

// Materialize replaces the selected auth link with a private regular file.
// This is used before disabling shared-home mode.
func (m *Manager) Materialize() error {
	active := m.paths.AuthFile()
	info, err := os.Lstat(active)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return nil
	}
	target, err := m.managedLinkTarget(active)
	if err != nil {
		return err
	}
	if _, err := readRegularCredential(target); err != nil {
		return err
	}

	tmp, err := privateTempFile(m.paths.Home, ".auth-materialize-")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if err := copyInto(tmp, target); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpPath, active)
}

// BeginLogin creates an empty private Codex home. Login cannot revoke or
// overwrite the selected account, even when another Codex process is running.
func (m *Manager) BeginLogin(current string) (*LoginAttempt, error) {
	if current == "" {
		if _, err := os.Lstat(m.paths.AuthFile()); err == nil {
			return nil, errors.New("save the current account before adding another account")
		} else if !os.IsNotExist(err) {
			return nil, err
		}
	} else if err := m.EnsureLive(current); err != nil {
		return nil, err
	}
	if err := m.paths.EnsureDirs(); err != nil {
		return nil, err
	}
	home, err := os.MkdirTemp(m.paths.StateDir, "login-")
	if err != nil {
		return nil, err
	}
	return &LoginAttempt{manager: m, Home: home}, nil
}

// LoginAttempt keeps a browser login separate until its identity is validated.
type LoginAttempt struct {
	Home    string
	manager *Manager
	done    bool
}

// Complete validates and adopts the auth.json produced by codex login.
func (a *LoginAttempt) Complete(name string) error {
	if a.done {
		return errors.New("login attempt is already complete")
	}
	if err := a.manager.prepare(name); err != nil {
		return err
	}
	source := filepath.Join(a.Home, "auth.json")
	credential, err := readRegularCredential(source)
	if err != nil {
		return fmt.Errorf("codex login did not produce valid credentials: %w", err)
	}
	if err := a.manager.rejectDuplicateIdentity(name, credential.identity); err != nil {
		return err
	}
	if err := a.manager.adoptRegular(name, source); err != nil {
		return err
	}
	a.done = true
	_ = os.RemoveAll(a.Home)
	return nil
}

// Abort preserves incomplete login credentials without touching any account
// that was selected or refreshed while the browser login was pending.
func (a *LoginAttempt) Abort() (string, error) {
	if a.done {
		return "", nil
	}
	active := filepath.Join(a.Home, "auth.json")
	recovery := ""
	if info, err := os.Lstat(active); err == nil {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("refusing unexpected login output at %s", active)
		}
		path, pathErr := uniquePath(a.manager.paths.StateDir, "auth-recovery-", ".json")
		if pathErr != nil {
			return "", pathErr
		}
		if err := os.Rename(active, path); err != nil {
			return "", err
		}
		_ = makePrivate(path)
		recovery = path
	} else if !os.IsNotExist(err) {
		return "", err
	}
	if err := os.RemoveAll(a.Home); err != nil {
		return recovery, err
	}
	a.done = true
	return recovery, nil
}

// ActiveAccount returns the account selected by the auth.json link.
func (m *Manager) ActiveAccount() (string, error) {
	target, err := m.managedLinkTarget(m.paths.AuthFile())
	if err != nil {
		return "", err
	}
	return filepath.Base(filepath.Dir(target)), nil
}

func (m *Manager) prepare(name string) error {
	if err := codex.ValidateAccountName(name); err != nil {
		return err
	}
	if err := m.requireFileStorage(); err != nil {
		return err
	}
	return m.paths.EnsureDirs()
}

func (m *Manager) requireFileStorage() error {
	configPath := filepath.Join(m.paths.Home, "config.toml")
	data, err := os.ReadFile(configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	match := credentialStorePattern.FindSubmatch(data)
	if len(match) == 0 || string(match[1]) == "file" {
		return nil
	}
	return fmt.Errorf("CXA live accounts require cli_auth_credentials_store = \"file\", found %q", match[1])
}

func (m *Manager) ensureSelectedLink(name string) error {
	target, err := m.managedLinkTarget(m.paths.AuthFile())
	if err != nil {
		return err
	}
	expected := filepath.Clean(m.paths.AccountAuthFile(name))
	if target != expected {
		return fmt.Errorf("active credential link selects %q, not %q", filepath.Base(filepath.Dir(target)), name)
	}
	if _, err := readRegularCredential(target); err != nil {
		return err
	}
	return makePrivate(target)
}

func (m *Manager) adoptRegular(name, active string) error {
	target := m.paths.AccountAuthFile(name)
	unlock, err := lockCredential(context.Background(), target)
	if err != nil {
		return err
	}
	defer unlock()
	activeCredential, err := readRegularCredential(active)
	if err != nil {
		return err
	}
	if existing, existingErr := readRegularCredential(target); existingErr == nil {
		if existing.identity != activeCredential.identity {
			return fmt.Errorf("active credentials do not belong to saved account %q", name)
		}
	} else if !os.IsNotExist(existingErr) {
		return existingErr
	}
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	if err := os.Chmod(filepath.Dir(target), 0700); err != nil {
		return err
	}
	if err := makePrivate(active); err != nil {
		return err
	}

	backup := ""
	if _, err := os.Lstat(target); err == nil {
		backup, err = uniquePath(filepath.Dir(target), ".auth-backup-", "")
		if err != nil {
			return err
		}
		if err := os.Rename(target, backup); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	rollback := func() {
		if _, err := os.Lstat(active); os.IsNotExist(err) {
			_ = os.Rename(target, active)
		}
		if backup != "" {
			_ = os.Rename(backup, target)
		}
	}
	if err := os.Rename(active, target); err != nil {
		if backup != "" {
			_ = os.Rename(backup, target)
		}
		return err
	}
	if err := replaceSymlink(m.paths.AuthFile(), target); err != nil {
		rollback()
		return err
	}
	if backup != "" {
		_ = os.Remove(backup)
	}
	return nil
}

func (m *Manager) rejectDuplicateIdentity(name, identity string) error {
	entries, err := os.ReadDir(m.paths.AccountsDir())
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == name {
			continue
		}
		other, err := readRegularCredential(m.paths.AccountAuthFile(entry.Name()))
		if err == nil && other.identity == identity {
			return fmt.Errorf("these credentials are already saved as account %q", entry.Name())
		}
	}
	return nil
}

func (m *Manager) managedLinkTarget(path string) (string, error) {
	link, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(link) {
		link = filepath.Join(filepath.Dir(path), link)
	}
	target := filepath.Clean(link)
	rel, err := filepath.Rel(m.paths.AccountsDir(), target)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("refusing unmanaged credential link %s -> %s", path, link)
	}
	parts := strings.Split(rel, string(filepath.Separator))
	if len(parts) != 2 || parts[1] != "auth.json" || codex.ValidateAccountName(parts[0]) != nil {
		return "", fmt.Errorf("refusing unmanaged credential link %s -> %s", path, link)
	}
	return target, nil
}

func (m *Manager) restoreDetachedLink() (bool, error) {
	marker := m.paths.LoginAuthLinkFile()
	if _, err := os.Lstat(marker); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if _, err := m.managedLinkTarget(marker); err != nil {
		return false, err
	}
	if err := os.Rename(marker, m.paths.AuthFile()); err != nil {
		return false, err
	}
	return true, nil
}

type credential struct {
	identity     string
	mode         string
	data         []byte
	accountID    string
	accessToken  string
	refreshToken string
	idToken      string
}

func readRegularCredential(path string) (credential, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return credential{}, err
	}
	if !info.Mode().IsRegular() {
		return credential{}, fmt.Errorf("credential path is not a regular file: %s", path)
	}
	return readCredential(path)
}

func readCredential(path string) (credential, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return credential{}, err
	}
	var auth struct {
		AuthMode            string          `json:"auth_mode"`
		OpenAIAPIKey        string          `json:"OPENAI_API_KEY"`
		PersonalAccessToken string          `json:"personal_access_token"`
		AgentIdentity       json.RawMessage `json:"agent_identity"`
		BedrockAPIKey       json.RawMessage `json:"bedrock_api_key"`
		Tokens              *struct {
			AccountID    string `json:"account_id"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			IDToken      string `json:"id_token"`
		} `json:"tokens"`
	}
	if err := json.Unmarshal(data, &auth); err != nil {
		return credential{}, fmt.Errorf("invalid auth.json: %w", err)
	}
	mode := auth.AuthMode
	if mode == "" {
		if auth.OpenAIAPIKey != "" {
			mode = "apikey"
		} else {
			mode = "chatgpt"
		}
	}
	var material string
	switch mode {
	case "chatgpt", "chatgptAuthTokens":
		if auth.Tokens == nil || auth.Tokens.AccountID == "" {
			return credential{}, errors.New("ChatGPT credentials have no account id")
		}
		material = auth.Tokens.AccountID
		if claims, err := decodeTokenClaims(auth.Tokens.IDToken); err == nil && claims.Subject != "" {
			material += "\x00" + claims.Subject
		}
	case "apikey":
		material = auth.OpenAIAPIKey
	case "personalAccessToken":
		material = auth.PersonalAccessToken
	case "agentIdentity":
		material = string(auth.AgentIdentity)
	case "bedrockApiKey":
		material = string(auth.BedrockAPIKey)
	default:
		return credential{}, fmt.Errorf("unsupported auth mode %q", mode)
	}
	if material == "" {
		return credential{}, fmt.Errorf("credentials for mode %q are empty", mode)
	}
	digest := sha256.Sum256([]byte(mode + "\x00" + material))
	result := credential{identity: fmt.Sprintf("%x", digest[:]), mode: mode, data: data}
	if auth.Tokens != nil {
		result.accountID = auth.Tokens.AccountID
		result.accessToken = auth.Tokens.AccessToken
		result.refreshToken = auth.Tokens.RefreshToken
		result.idToken = auth.Tokens.IDToken
	}
	return result, nil
}

func replaceSymlink(linkPath, target string) error {
	tmp, err := uniquePath(filepath.Dir(linkPath), ".auth-link-", "")
	if err != nil {
		return err
	}
	if err := os.Symlink(filepath.Clean(target), tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, linkPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func makePrivate(path string) error {
	return os.Chmod(path, 0600)
}

func privateTempFile(dir, pattern string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0600); err != nil {
		file.Close()
		os.Remove(file.Name())
		return nil, err
	}
	return file, nil
}

func copyInto(dst *os.File, srcPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	return dst.Sync()
}

func uniquePath(dir, prefix, suffix string) (string, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	file, err := os.CreateTemp(dir, prefix+"*"+suffix)
	if err != nil {
		return "", err
	}
	path := file.Name()
	if err := file.Close(); err != nil {
		return "", err
	}
	if err := os.Remove(path); err != nil {
		return "", err
	}
	return path, nil
}
