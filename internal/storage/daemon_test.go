package storage_test

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delhombre/cxa/internal/storage"
)

func daemonTestHome(t *testing.T, sharing bool) (string, *storage.DirectoryRepository) {
	t.Helper()
	// Keep Unix socket paths below the macOS sockaddr_un limit.
	home, err := os.MkdirTemp("/tmp", "cxa-daemon-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", home)
	writeTestFile(t, filepath.Join(home, ".codex", "auth.json"), testAuth("personal-id", "personal-live"))
	repo := storage.NewDirectoryRepository()
	if _, err := repo.Save("personal"); err != nil {
		t.Fatal(err)
	}
	if sharing {
		if err := repo.EnableSharing(true); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(home, "codex-data", "accounts", "work", "auth.json"), testAuth("work-id", "work-live"))
	bin := filepath.Join(home, "bin")
	writeTestFile(t, filepath.Join(bin, "codex"), "#!/bin/sh\nexit 17\n")
	if err := os.Chmod(filepath.Join(bin, "codex"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return home, repo
}

func daemonTestSocket(t *testing.T, home string) *net.UnixListener {
	t.Helper()
	path := filepath.Join(home, ".codex", "app-server-control", "app-server-control.sock")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return listener
}

func TestDaemonFailureDoesNotUndoCommittedCredentials(t *testing.T) {
	for _, operation := range []string{"switch", "reselect", "login"} {
		t.Run(operation, func(t *testing.T) {
			home, repo := daemonTestHome(t, true)
			daemonTestSocket(t, home)
			name := "work"
			want := testAuth("work-id", "work-live")
			var err error
			switch operation {
			case "switch":
				err = repo.Activate(name)
			case "reselect":
				name = "personal"
				want = testAuth("personal-id", "personal-live")
				err = repo.Activate(name)
			case "login":
				attempt, beginErr := repo.BeginLogin(name)
				if beginErr != nil {
					t.Fatal(beginErr)
				}
				want = testAuth("work-id", "new-login")
				writeTestFile(t, filepath.Join(attempt.CodexHome(), "auth.json"), want)
				_, err = attempt.Complete()
				if recovery, abortErr := attempt.Abort(); recovery != "" || abortErr != nil {
					t.Fatalf("committed login must not be recovered or rolled back: %q, %v", recovery, abortErr)
				}
			}
			if err == nil || !strings.Contains(err.Error(), "saved and selected") {
				t.Fatalf("must report that credentials committed but daemon synchronization failed: %v", err)
			}
			if current, currentErr := repo.Current(); currentErr != nil || current != name {
				t.Fatalf("daemon failure lost selected account: %q, %v", current, currentErr)
			}
			data, readErr := os.ReadFile(filepath.Join(home, ".codex", "auth.json"))
			if readErr != nil || string(data) != want {
				t.Fatalf("daemon failure lost selected credentials: %v", readErr)
			}
		})
	}
}

func TestStoppedDaemonDoesNotPreventSwitch(t *testing.T) {
	for _, staleSocket := range []bool{false, true} {
		t.Run(map[bool]string{false: "absent", true: "stale"}[staleSocket], func(t *testing.T) {
			home, repo := daemonTestHome(t, true)
			if staleSocket {
				listener := daemonTestSocket(t, home)
				listener.SetUnlinkOnClose(false)
				if err := listener.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if err := repo.Activate("work"); err != nil {
				t.Fatal(err)
			}
			if current, err := repo.Current(); err != nil || current != "work" {
				t.Fatalf("stopped daemon prevented account selection: %q, %v", current, err)
			}
		})
	}
}

func TestFullHomeSwitchDoesNotDeleteLiveDaemon(t *testing.T) {
	home, repo := daemonTestHome(t, false)
	daemonTestSocket(t, home)
	if err := repo.Activate("work"); err == nil {
		t.Fatal("full-home replacement must not delete a running daemon's control files")
	}
	if current, err := repo.Current(); err != nil || current != "personal" {
		t.Fatalf("rejected switch changed account selection: %q, %v", current, err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".codex", "auth.json"))
	if err != nil || string(data) != testAuth("personal-id", "personal-live") {
		t.Fatalf("rejected switch changed credentials: %v", err)
	}
}
