package storage_test

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/delhombre/cxa/internal/sharing"
	"github.com/delhombre/cxa/internal/storage"
)

func TestDirectoryRepository_SaveAndList(t *testing.T) {
	// Setup temp directories
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	dataDir := filepath.Join(tmpDir, "codex-data")
	stateDir := filepath.Join(tmpDir, ".codex-switch")

	// Create fake ~/.codex
	if err := os.MkdirAll(homeDir, 0755); err != nil {
		t.Fatalf("failed to create home dir: %v", err)
	}

	// Create a test file
	authFile := filepath.Join(homeDir, "auth.json")
	if err := os.WriteFile(authFile, []byte(`{"test": true}`), 0644); err != nil {
		t.Fatalf("failed to write auth file: %v", err)
	}

	// Override paths (would need to inject paths in real implementation)
	os.Setenv("HOME", tmpDir)
	defer os.Unsetenv("HOME")

	// Create repository
	repo := storage.NewDirectoryRepository()

	// Save account
	acc, err := repo.Save("test-account")
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if acc.Name != "test-account" {
		t.Errorf("expected name 'test-account', got '%s'", acc.Name)
	}

	// List accounts
	accounts, err := repo.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}

	if len(accounts) != 1 {
		t.Errorf("expected 1 account, got %d", len(accounts))
	}

	// Verify file was copied
	savedAuth := filepath.Join(dataDir, "accounts", "test-account", "auth.json")
	if _, err := os.Stat(savedAuth); os.IsNotExist(err) {
		t.Error("auth.json was not saved to account directory")
	}

	// Check current
	current, _ := repo.Current()
	if current != "test-account" {
		t.Errorf("expected current 'test-account', got '%s'", current)
	}

	// Clean up
	_ = dataDir
	_ = stateDir
}

func TestDirectoryRepository_Activate(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")

	// Create fake ~/.codex with account1 content
	if err := os.MkdirAll(homeDir, 0755); err != nil {
		t.Fatalf("failed to create home dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, "marker.txt"), []byte("account1"), 0644); err != nil {
		t.Fatalf("failed to write marker: %v", err)
	}
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("account1-id", "account1-live"))

	os.Setenv("HOME", tmpDir)
	defer os.Unsetenv("HOME")

	repo := storage.NewDirectoryRepository()

	// Save as account1
	if _, err := repo.Save("account1"); err != nil {
		t.Fatalf("Save account1 failed: %v", err)
	}

	// Change marker and save as account2
	if err := os.WriteFile(filepath.Join(homeDir, "marker.txt"), []byte("account2"), 0644); err != nil {
		t.Fatalf("failed to update marker: %v", err)
	}
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("account2-id", "account2-live"))
	if _, err := repo.Save("account2"); err != nil {
		t.Fatalf("Save account2 failed: %v", err)
	}

	// Switch back to account1
	if err := repo.Activate("account1"); err != nil {
		t.Fatalf("Activate failed: %v", err)
	}

	// Verify marker is back to account1
	data, err := os.ReadFile(filepath.Join(homeDir, "marker.txt"))
	if err != nil {
		t.Fatalf("failed to read marker: %v", err)
	}

	if string(data) != "account1" {
		t.Errorf("expected marker 'account1', got '%s'", string(data))
	}

	current, _ := repo.Current()
	if current != "account1" {
		t.Errorf("expected current 'account1', got '%s'", current)
	}
}

func TestDirectoryRepository_Delete(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")

	if err := os.MkdirAll(homeDir, 0755); err != nil {
		t.Fatalf("failed to create home dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(homeDir, "test.txt"), []byte("test"), 0644); err != nil {
		t.Fatalf("failed to write test file: %v", err)
	}

	os.Setenv("HOME", tmpDir)
	defer os.Unsetenv("HOME")

	repo := storage.NewDirectoryRepository()

	// Save account
	if _, err := repo.Save("to-delete"); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	if _, err := repo.Save("active"); err != nil {
		t.Fatalf("Save active failed: %v", err)
	}

	// Delete account
	if err := repo.Delete("to-delete"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	// Verify account is gone
	accounts, _ := repo.List()
	for _, acc := range accounts {
		if acc.Name == "to-delete" {
			t.Error("account 'to-delete' should have been deleted")
		}
	}
}

func TestDirectoryRepository_SharingSwitchesOnlyAccountData(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	if err := os.MkdirAll(filepath.Join(homeDir, "sessions"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)

	repo := storage.NewDirectoryRepository()
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-auth"))
	writeTestFile(t, filepath.Join(homeDir, "config.toml"), "personal-config")
	if _, err := repo.Save("personal"); err != nil {
		t.Fatal(err)
	}

	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("work-id", "work-auth"))
	writeTestFile(t, filepath.Join(homeDir, "config.toml"), "work-config")
	if _, err := repo.Save("work"); err != nil {
		t.Fatal(err)
	}

	manager := sharing.NewManager()
	if err := manager.Enable(false); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(homeDir, "sessions", "rollout-shared.jsonl")
	writeTestFile(t, rollout, "shared-history")
	writeTestFile(t, filepath.Join(homeDir, "state_5.sqlite"), "shared-thread-index")
	writeTestFile(t, filepath.Join(homeDir, "shared-only"), "must-survive")

	if err := repo.Activate("personal"); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-auth"))
	assertTestFile(t, filepath.Join(homeDir, "config.toml"), "personal-config")
	assertTestFile(t, rollout, "shared-history")
	assertTestFile(t, filepath.Join(homeDir, "state_5.sqlite"), "shared-thread-index")
	assertTestFile(t, filepath.Join(homeDir, "shared-only"), "must-survive")
	if info, err := os.Lstat(filepath.Join(homeDir, "sessions")); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("sessions must remain physical: info=%v err=%v", info, err)
	}
	if info, err := os.Lstat(filepath.Join(homeDir, "auth.json")); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("auth.json must select a live account slot: info=%v err=%v", info, err)
	}
}

func TestDirectoryRepository_EnableAndDisableSharingPreserveCredentials(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	t.Setenv("HOME", tmpDir)
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-live"))
	repo := storage.NewDirectoryRepository()
	if _, err := repo.Save("personal"); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnableSharing(true); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(homeDir, "auth.json")
	target := filepath.Join(tmpDir, "codex-data", "accounts", "personal", "auth.json")
	if link, err := os.Readlink(active); err != nil || link != target {
		t.Fatalf("active credential link=%q err=%v", link, err)
	}
	if err := repo.DisableSharing(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(active); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("auth.json was not materialized: info=%v err=%v", info, err)
	}
	assertTestFile(t, active, testAuth("personal-id", "personal-live"))
	assertTestFile(t, target, testAuth("personal-id", "personal-live"))
}

func TestDirectoryRepository_ActivateCurrentMigratesFreshCredentialOverStaleSlot(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	t.Setenv("HOME", tmpDir)
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "fresh-login"))
	writeTestFile(t, filepath.Join(tmpDir, "codex-data", "accounts", "personal", "auth.json"), testAuth("personal-id", "revoked-snapshot"))
	writeTestFile(t, filepath.Join(tmpDir, "codex-data", "accounts", "personal", ".account.json"), "{\"name\":\"personal\"}")
	writeTestFile(t, filepath.Join(tmpDir, ".codex-switch", "state.json"), "{\"current\":\"personal\",\"previous\":\"work\"}")
	writeTestFile(t, filepath.Join(tmpDir, ".codex-switch", "sharing.json"), "{\"mode\":\"global\",\"include_settings\":true}")

	repo := storage.NewDirectoryRepository()
	if err := repo.Activate("personal"); err != nil {
		t.Fatal(err)
	}
	active := filepath.Join(homeDir, "auth.json")
	target := filepath.Join(tmpDir, "codex-data", "accounts", "personal", "auth.json")
	if link, err := os.Readlink(active); err != nil || link != target {
		t.Fatalf("active credential link=%q err=%v", link, err)
	}
	assertTestFile(t, target, testAuth("personal-id", "fresh-login"))
}

func TestDirectoryRepository_SaveCannotCloneLiveCredential(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	t.Setenv("HOME", tmpDir)
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal"))
	writeTestFile(t, filepath.Join(tmpDir, "codex-data", "accounts", "personal", "auth.json"), testAuth("personal-id", "personal-old"))
	writeTestFile(t, filepath.Join(tmpDir, "codex-data", "accounts", "personal", ".account.json"), "{\"name\":\"personal\"}")
	writeTestFile(t, filepath.Join(tmpDir, ".codex-switch", "state.json"), "{\"current\":\"personal\"}")
	writeTestFile(t, filepath.Join(tmpDir, ".codex-switch", "sharing.json"), "{\"mode\":\"global\",\"include_settings\":true}")

	repo := storage.NewDirectoryRepository()
	if _, err := repo.Save("duplicate"); err == nil {
		t.Fatal("expected live credential clone rejection")
	}
	if _, err := os.Stat(filepath.Join(tmpDir, "codex-data", "accounts", "duplicate", "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("duplicate credential slot was created: %v", err)
	}
}

func TestDirectoryRepository_LoginAttemptSelectsNewAccount(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	t.Setenv("HOME", tmpDir)
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-live"))
	writeTestFile(t, filepath.Join(tmpDir, "codex-data", "accounts", "personal", "auth.json"), testAuth("personal-id", "personal-old"))
	writeTestFile(t, filepath.Join(tmpDir, "codex-data", "accounts", "personal", ".account.json"), "{\"name\":\"personal\"}")
	writeTestFile(t, filepath.Join(tmpDir, ".codex-switch", "state.json"), "{\"current\":\"personal\"}")
	writeTestFile(t, filepath.Join(tmpDir, ".codex-switch", "sharing.json"), "{\"mode\":\"global\",\"include_settings\":true}")

	repo := storage.NewDirectoryRepository()
	attempt, err := repo.BeginLogin("work")
	if err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-live"))
	writeTestFile(t, filepath.Join(attempt.CodexHome(), "auth.json"), testAuth("work-id", "work-live"))
	if _, err := attempt.Complete(); err != nil {
		t.Fatal(err)
	}
	if current, err := repo.Current(); err != nil || current != "work" {
		t.Fatalf("current=%q err=%v", current, err)
	}
	work := filepath.Join(tmpDir, "codex-data", "accounts", "work", "auth.json")
	if link, err := os.Readlink(filepath.Join(homeDir, "auth.json")); err != nil || link != work {
		t.Fatalf("active credential link=%q err=%v", link, err)
	}
	assertTestFile(t, work, testAuth("work-id", "work-live"))
}

func TestDirectoryRepository_SharedSettingsRemainActive(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	if err := os.MkdirAll(homeDir, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)

	repo := storage.NewDirectoryRepository()
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-auth"))
	writeTestFile(t, filepath.Join(homeDir, "config.toml"), "personal-config")
	if _, err := repo.Save("personal"); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("work-id", "work-auth"))
	writeTestFile(t, filepath.Join(homeDir, "config.toml"), "shared-config")
	if _, err := repo.Save("work"); err != nil {
		t.Fatal(err)
	}

	manager := sharing.NewManager()
	if err := manager.Enable(true); err != nil {
		t.Fatal(err)
	}
	if err := repo.Activate("personal"); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-auth"))
	assertTestFile(t, filepath.Join(homeDir, "config.toml"), "shared-config")
}

func TestDirectoryRepository_ActivateMigratesEnabledLegacyLayout(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	sharedSessions := filepath.Join(tmpDir, "codex-data", "shared", "sessions")
	if err := os.MkdirAll(homeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sharedSessions, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)

	repo := storage.NewDirectoryRepository()
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-auth"))
	if _, err := repo.Save("personal"); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("work-id", "work-auth"))
	if _, err := repo.Save("work"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(homeDir, "sessions")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(sharedSessions, "rollout.jsonl"), "legacy-shared")
	if err := os.Symlink(sharedSessions, filepath.Join(homeDir, "sessions")); err != nil {
		t.Fatal(err)
	}
	stateDir := filepath.Join(tmpDir, ".codex-switch")
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(stateDir, "sharing.json"), `{"mode":"global","include_settings":false}`)

	if err := repo.Activate("personal"); err != nil {
		t.Fatal(err)
	}
	assertTestFile(t, filepath.Join(homeDir, "sessions", "rollout.jsonl"), "legacy-shared")
	assertTestFile(t, filepath.Join(homeDir, "auth.json"), testAuth("personal-id", "personal-auth"))
	if info, err := os.Lstat(filepath.Join(homeDir, "sessions")); err != nil || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("legacy sessions link was not migrated: info=%v err=%v", info, err)
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func assertTestFile(t *testing.T, path, expected string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != expected {
		t.Fatalf("%s: expected %q, got %q", path, expected, data)
	}
}

func testAuth(accountID, refresh string) string {
	claims := fmt.Sprintf(`{"exp":4102444800,"sub":%q,"https://api.openai.com/auth":{"chatgpt_account_id":%q}}`, accountID, accountID)
	access := "e30." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".signature"
	return fmt.Sprintf("{\"auth_mode\":\"chatgpt\",\"tokens\":{\"account_id\":%q,\"id_token\":\"id\",\"access_token\":%q,\"refresh_token\":%q}}", accountID, access, refresh)
}
