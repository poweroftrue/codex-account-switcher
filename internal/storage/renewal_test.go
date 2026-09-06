package storage_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/delhombre/cxa/internal/storage"
)

func TestActivateDoesNotSelectUnrenewableAccount(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	active := filepath.Join(home, ".codex", "auth.json")
	writeTestFile(t, active, testAuth("personal-id", "personal-live"))
	repo := storage.NewDirectoryRepository()
	if _, err := repo.Save("personal"); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnableSharing(true); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(home, "codex-data", "accounts", "work", "auth.json")
	writeTestFile(t, work, `{"auth_mode":"chatgpt","tokens":{"account_id":"work-id","access_token":"e30.eyJleHAiOjF9.signature"}}`)

	if err := repo.Activate("work"); err == nil {
		t.Fatal("selected an expired account with no usable refresh token")
	}
	if current, err := repo.Current(); err != nil || current != "personal" {
		t.Fatalf("failed activation changed current account: %q, %v", current, err)
	}
	if target, err := os.Readlink(active); err != nil || target != filepath.Join(home, "codex-data", "accounts", "personal", "auth.json") {
		t.Fatalf("failed activation replaced selected credentials: %q, %v", target, err)
	}
}

func TestLoginKeepsSelectedAccountAvailable(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	active := filepath.Join(home, ".codex", "auth.json")
	original := testAuth("personal-id", "personal-live")
	writeTestFile(t, active, original)
	repo := storage.NewDirectoryRepository()
	if _, err := repo.Save("personal"); err != nil {
		t.Fatal(err)
	}
	if err := repo.EnableSharing(true); err != nil {
		t.Fatal(err)
	}
	attempt, err := repo.BeginLogin("work")
	if err != nil {
		t.Fatal(err)
	}
	defer attempt.Abort()
	data, err := os.ReadFile(active)
	if err != nil || string(data) != original {
		t.Fatalf("starting another account login interrupted the selected account: %v", err)
	}
}
