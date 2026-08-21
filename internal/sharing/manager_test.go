package sharing_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delhombre/cxa/internal/sharing"
)

func TestManagerEnableDisable(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	if err := os.MkdirAll(filepath.Join(homeDir, "sessions"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)

	manager := sharing.NewManager()
	if manager.IsEnabled() {
		t.Fatal("sharing should be disabled initially")
	}
	if err := manager.Enable(false); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}

	reloaded := sharing.NewManager()
	if err := reloaded.LoadConfig(); err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if !reloaded.IsEnabled() || reloaded.GetMode() != sharing.ModeGlobal {
		t.Fatalf("expected global sharing, got %s", reloaded.GetMode())
	}
	if err := reloaded.Disable(); err != nil {
		t.Fatalf("Disable failed: %v", err)
	}
	if reloaded.IsEnabled() {
		t.Fatal("sharing should be disabled")
	}
}

func TestManagerEnableKeepsRolloutsInsideCodexHome(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	rollout := filepath.Join(homeDir, "sessions", "2026", "08", "22", "rollout-test.jsonl")
	if err := os.MkdirAll(filepath.Dir(rollout), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rollout, []byte("test"), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)

	manager := sharing.NewManager()
	if err := manager.Enable(false); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}

	info, err := os.Lstat(filepath.Join(homeDir, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		t.Fatal("sessions must be physical inside the Codex home")
	}
	canonicalHome, err := filepath.EvalSymlinks(homeDir)
	if err != nil {
		t.Fatal(err)
	}
	canonicalRollout, err := filepath.EvalSymlinks(rollout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(canonicalRollout, canonicalHome+string(filepath.Separator)) {
		t.Fatalf("rollout %s escapes Codex home %s", canonicalRollout, canonicalHome)
	}
}

func TestManagerMigratesLegacyExternalSymlink(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	sharedSessions := filepath.Join(tmpDir, "codex-data", "shared", "sessions")
	rollout := filepath.Join(sharedSessions, "2026", "08", "22", "rollout-test.jsonl")
	if err := os.MkdirAll(filepath.Dir(rollout), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(homeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rollout, []byte("before"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sharedSessions, filepath.Join(homeDir, "sessions")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)

	openRollout, err := os.OpenFile(rollout, os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		t.Fatal(err)
	}
	defer openRollout.Close()

	manager := sharing.NewManager()
	if err := manager.Enable(false); err != nil {
		t.Fatalf("Enable failed: %v", err)
	}
	if _, err := openRollout.WriteString("-after"); err != nil {
		t.Fatalf("open rollout did not survive migration: %v", err)
	}

	migrated := filepath.Join(homeDir, "sessions", "2026", "08", "22", "rollout-test.jsonl")
	data, err := os.ReadFile(migrated)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "before-after" {
		t.Fatalf("unexpected migrated rollout: %q", data)
	}
	if _, err := os.Lstat(sharedSessions); !os.IsNotExist(err) {
		t.Fatalf("legacy target should move into Codex home, got %v", err)
	}
}

func TestManagerRefusesUnmanagedSymlink(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	unmanaged := filepath.Join(tmpDir, "other", "sessions")
	if err := os.MkdirAll(unmanaged, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(homeDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unmanaged, filepath.Join(homeDir, "sessions")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)

	manager := sharing.NewManager()
	err := manager.Enable(false)
	if err == nil || !strings.Contains(err.Error(), "unmanaged symlink") {
		t.Fatalf("expected unmanaged symlink error, got %v", err)
	}
	if target, err := os.Readlink(filepath.Join(homeDir, "sessions")); err != nil || target != unmanaged {
		t.Fatalf("unmanaged symlink changed: target=%q err=%v", target, err)
	}
}

func TestManagerPreflightLeavesAllLegacyLinksUntouchedOnError(t *testing.T) {
	tmpDir := t.TempDir()
	homeDir := filepath.Join(tmpDir, ".codex")
	sharedSessions := filepath.Join(tmpDir, "codex-data", "shared", "sessions")
	unmanagedSQLite := filepath.Join(tmpDir, "other", "sqlite")
	for _, path := range []string{homeDir, sharedSessions, unmanagedSQLite} {
		if err := os.MkdirAll(path, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(sharedSessions, filepath.Join(homeDir, "sessions")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(unmanagedSQLite, filepath.Join(homeDir, "sqlite")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", tmpDir)

	manager := sharing.NewManager()
	if err := manager.Enable(false); err == nil {
		t.Fatal("expected preflight error")
	}
	if target, err := os.Readlink(filepath.Join(homeDir, "sessions")); err != nil || target != sharedSessions {
		t.Fatalf("sessions moved before preflight completed: target=%q err=%v", target, err)
	}
	if _, err := os.Stat(sharedSessions); err != nil {
		t.Fatalf("shared sessions target changed: %v", err)
	}
}
