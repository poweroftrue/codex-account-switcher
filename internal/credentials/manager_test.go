package credentials_test

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/delhombre/cxa/internal/credentials"
)

func TestEnsureLiveMigratesCurrentCredentialWithoutCopyingIt(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	writeAuth(t, active, "personal-id", "fresh")
	writeAuth(t, personal, "personal-id", "stale")
	before := inode(t, active)

	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}
	if name, err := manager.ActiveAccount(); err != nil || name != "personal" {
		t.Fatalf("active account=%q err=%v", name, err)
	}
	assertLink(t, active, personal)
	if got := inode(t, personal); got != before {
		t.Fatalf("active credential inode changed: before=%d after=%d", before, got)
	}
	assertAuth(t, personal, "personal-id", "fresh")
	info, err := os.Stat(personal)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("credential permissions=%v", info.Mode().Perm())
	}
	if matches, _ := filepath.Glob(filepath.Join(filepath.Dir(personal), ".auth-backup-*")); len(matches) != 0 {
		t.Fatalf("temporary credential backups remain: %v", matches)
	}
}

func TestSwitchKeepsRefreshedTokensInTheirAccountSlots(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	work := filepath.Join(home, "codex-data", "accounts", "work", "auth.json")
	writeAuth(t, active, "personal-id", "personal-old")
	writeAuth(t, personal, "personal-id", "personal-stale")
	writeAuth(t, work, "work-id", "work-old")
	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}

	// Simulate Codex rotating and persisting the refresh token through auth.json.
	writeAuth(t, active, "personal-id", "personal-rotated")
	if err := manager.Switch("work"); err != nil {
		t.Fatal(err)
	}
	assertLink(t, active, work)
	assertAuth(t, personal, "personal-id", "personal-rotated")

	writeAuth(t, active, "work-id", "work-rotated")
	if err := manager.Switch("personal"); err != nil {
		t.Fatal(err)
	}
	assertLink(t, active, personal)
	assertAuth(t, work, "work-id", "work-rotated")
	assertAuth(t, active, "personal-id", "personal-rotated")
}

func TestOpenRefreshWriterStaysBoundToOriginalAccountDuringSwitch(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	work := filepath.Join(home, "codex-data", "accounts", "work", "auth.json")
	writeAuth(t, active, "personal-id", "personal-old")
	writeAuth(t, personal, "personal-id", "personal-stale")
	writeAuth(t, work, "work-id", "work-old")
	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}

	// Codex opens auth.json before CXA swaps the selected symlink.
	writer, err := os.OpenFile(active, os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Switch("work"); err != nil {
		writer.Close()
		t.Fatal(err)
	}
	rotated := fmt.Sprintf("{\"auth_mode\":\"chatgpt\",\"tokens\":{\"account_id\":%q,\"id_token\":\"id\",\"access_token\":\"access\",\"refresh_token\":%q}}", "personal-id", "personal-concurrent-refresh")
	if _, err := writer.WriteString(rotated); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	assertLink(t, active, work)
	assertAuth(t, personal, "personal-id", "personal-concurrent-refresh")
	assertAuth(t, work, "work-id", "work-old")
}

func TestFailedSwitchLeavesCurrentSelectionUntouched(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	writeAuth(t, active, "personal-id", "personal-live")
	writeAuth(t, personal, "personal-id", "personal-old")
	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Switch("missing"); err == nil {
		t.Fatal("expected missing target error")
	}
	assertLink(t, active, personal)
	assertAuth(t, active, "personal-id", "personal-live")
}

func TestEnsureLiveRejectsWrongCurrentIdentity(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	writeAuth(t, active, "work-id", "work")
	writeAuth(t, personal, "personal-id", "personal")

	if err := credentials.NewManager().EnsureLive("personal"); err == nil {
		t.Fatal("expected identity mismatch")
	}
	if info, err := os.Lstat(active); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("active credential changed after rejection: info=%v err=%v", info, err)
	}
	assertAuth(t, active, "work-id", "work")
	assertAuth(t, personal, "personal-id", "personal")
}

func TestLoginIsolatesCredentialsAndAdoptsNewAccount(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	work := filepath.Join(home, "codex-data", "accounts", "work", "auth.json")
	writeAuth(t, active, "personal-id", "personal-live")
	writeAuth(t, personal, "personal-id", "personal-old")
	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}

	attempt, err := manager.BeginLogin("personal")
	if err != nil {
		t.Fatal(err)
	}
	assertLink(t, active, personal)
	if _, err := os.Lstat(filepath.Join(attempt.Home, "auth.json")); !os.IsNotExist(err) {
		t.Fatalf("isolated login must not inherit a credential, got %v", err)
	}
	assertAuth(t, personal, "personal-id", "personal-live")

	writeAuth(t, filepath.Join(attempt.Home, "auth.json"), "work-id", "work-new")
	if err := attempt.Complete("work"); err != nil {
		t.Fatal(err)
	}
	assertLink(t, active, work)
	assertAuth(t, personal, "personal-id", "personal-live")
	assertAuth(t, work, "work-id", "work-new")
}

func TestFailedLoginPreservesSelectedAccount(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	writeAuth(t, active, "personal-id", "personal-live")
	writeAuth(t, personal, "personal-id", "personal-old")
	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}
	attempt, err := manager.BeginLogin("personal")
	if err != nil {
		t.Fatal(err)
	}
	writeAuth(t, filepath.Join(attempt.Home, "auth.json"), "partial-id", "partial")
	recovery, err := attempt.Abort()
	if err != nil {
		t.Fatal(err)
	}
	if recovery == "" {
		t.Fatal("expected incomplete credentials to be preserved")
	}
	assertLink(t, active, personal)
	assertAuth(t, recovery, "partial-id", "partial")
}

func TestInterruptedLegacyLoginLinkIsRecovered(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	writeAuth(t, active, "personal-id", "personal-live")
	writeAuth(t, personal, "personal-id", "personal-old")
	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(active, filepath.Join(home, ".codex-switch", "auth.json.login-link")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(active); !os.IsNotExist(err) {
		t.Fatalf("expected detached auth link, got %v", err)
	}

	// A later CXA command restores the detached selection after a crash.
	if err := credentials.NewManager().EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}
	assertLink(t, active, personal)
}

func TestLoginRejectsDuplicateAccountAndCanRollback(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	writeAuth(t, active, "personal-id", "personal-live")
	writeAuth(t, personal, "personal-id", "personal-old")
	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}
	attempt, err := manager.BeginLogin("personal")
	if err != nil {
		t.Fatal(err)
	}
	writeAuth(t, filepath.Join(attempt.Home, "auth.json"), "personal-id", "duplicate")
	if err := attempt.Complete("duplicate"); err == nil {
		t.Fatal("expected duplicate account rejection")
	}
	if _, err := attempt.Abort(); err != nil {
		t.Fatal(err)
	}
	assertLink(t, active, personal)
}

func TestMaterializeLeavesARegularPrivateCredential(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	writeAuth(t, active, "personal-id", "personal-live")
	writeAuth(t, personal, "personal-id", "personal-old")
	manager := credentials.NewManager()
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}
	if err := manager.Materialize(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(active)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("expected regular auth.json: info=%v err=%v", info, err)
	}
	assertAuth(t, active, "personal-id", "personal-live")
	assertAuth(t, personal, "personal-id", "personal-live")
}

func TestKeyringStorageIsRejected(t *testing.T) {
	home := setupHome(t)
	writeFile(t, filepath.Join(home, ".codex", "config.toml"), []byte(`cli_auth_credentials_store = "keyring"`), 0600)
	writeAuth(t, filepath.Join(home, ".codex", "auth.json"), "personal-id", "personal")
	if err := credentials.NewManager().EnsureLive("personal"); err == nil {
		t.Fatal("expected keyring storage rejection")
	}
}

func TestUnmanagedAuthSymlinkIsRejected(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	unmanaged := filepath.Join(home, "other", "auth.json")
	writeAuth(t, unmanaged, "personal-id", "personal")
	if err := os.Symlink(unmanaged, active); err != nil {
		t.Fatal(err)
	}
	if err := credentials.NewManager().EnsureLive("personal"); err == nil {
		t.Fatal("expected unmanaged link rejection")
	}
	assertLink(t, active, unmanaged)
}

func TestSymlinkedAccountSlotIsRejected(t *testing.T) {
	home := setupHome(t)
	active := filepath.Join(home, ".codex", "auth.json")
	personal := filepath.Join(home, "codex-data", "accounts", "personal", "auth.json")
	unmanaged := filepath.Join(home, "other", "auth.json")
	writeAuth(t, active, "personal-id", "active")
	writeAuth(t, unmanaged, "personal-id", "outside")
	if err := os.MkdirAll(filepath.Dir(personal), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unmanaged, personal); err != nil {
		t.Fatal(err)
	}
	if err := credentials.NewManager().EnsureLive("personal"); err == nil {
		t.Fatal("expected symlinked account slot rejection")
	}
	assertAuth(t, active, "personal-id", "active")
	assertLink(t, personal, unmanaged)
}

func setupHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, dir := range []string{filepath.Join(home, ".codex"), filepath.Join(home, ".codex-switch"), filepath.Join(home, "codex-data", "accounts")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

func writeAuth(t *testing.T, path, accountID, refresh string) {
	t.Helper()
	data := []byte(fmt.Sprintf("{\"auth_mode\":\"chatgpt\",\"tokens\":{\"account_id\":%q,\"id_token\":\"id\",\"access_token\":\"access\",\"refresh_token\":%q}}", accountID, refresh))
	writeFile(t, path, data, 0600)
}

func writeFile(t *testing.T, path string, data []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, mode); err != nil {
		t.Fatal(err)
	}
}

func assertLink(t *testing.T, path, expected string) {
	t.Helper()
	target, err := os.Readlink(path)
	if err != nil {
		t.Fatal(err)
	}
	if target != expected {
		t.Fatalf("%s points to %s, expected %s", path, target, expected)
	}
}

func assertAuth(t *testing.T, path, accountID, refresh string) {
	t.Helper()
	expected := fmt.Sprintf("{\"auth_mode\":\"chatgpt\",\"tokens\":{\"account_id\":%q,\"id_token\":\"id\",\"access_token\":\"access\",\"refresh_token\":%q}}", accountID, refresh)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != expected {
		t.Fatalf("unexpected credential contents at %s", path)
	}
}

func inode(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatal("missing syscall stat")
	}
	return stat.Ino
}
