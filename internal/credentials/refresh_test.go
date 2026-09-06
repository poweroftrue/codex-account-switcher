package credentials

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func renewalToken(account, subject string, expiry time.Time) string {
	claims := tokenClaims{Expires: expiry.Unix(), Subject: subject}
	claims.Auth.AccountID = account
	data, _ := json.Marshal(claims)
	return "e30." + base64.RawURLEncoding.EncodeToString(data) + ".signature"
}

func renewalDocument(account, subject, refresh string, expiry time.Time) []byte {
	token := renewalToken(account, subject, expiry)
	data, _ := json.Marshal(map[string]any{
		"auth_mode":         "chatgpt",
		"retained_metadata": map[string]string{"owner": "fixture"},
		"last_refresh":      "2026-01-01T00:00:00Z",
		"tokens": map[string]string{
			"account_id": account, "access_token": token,
			"id_token": token, "refresh_token": refresh, "retained_field": "preserved",
		},
	})
	return data
}

func saveRenewalDocument(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func renewalSetup(t *testing.T, expiry time.Time) (*Manager, string, []byte) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	manager := NewManager()
	personal := renewalDocument("personal-id", "personal-user", "personal-refresh", time.Now().Add(time.Hour))
	saveRenewalDocument(t, manager.paths.AuthFile(), personal)
	if err := manager.EnsureLive("personal"); err != nil {
		t.Fatal(err)
	}
	work := manager.paths.AccountAuthFile("work")
	original := renewalDocument("work-id", "work-user", "work-refresh", expiry)
	saveRenewalDocument(t, work, original)
	return manager, work, original
}

func TestRefreshPersistsRotationWithoutSelectingAccount(t *testing.T) {
	manager, work, _ := renewalSetup(t, time.Now().Add(-time.Hour))
	personalBefore, _ := os.ReadFile(manager.paths.AuthFile())
	fresh := renewalToken("work-id", "work-user", time.Now().Add(time.Hour))
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if err := r.ParseForm(); err != nil || r.Method != http.MethodPost || r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_id") != oauthClientID || r.Form.Get("refresh_token") != "work-refresh" {
			t.Error("renewal did not use the saved account's refresh grant")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": fresh, "refresh_token": "rotated-refresh", "id_token": fresh})
	}))
	defer server.Close()
	if err := manager.refresh(context.Background(), "work", false, server.Client(), server.URL); err != nil {
		t.Fatal(err)
	}
	if err := manager.refresh(context.Background(), "work", false, server.Client(), server.URL); err != nil {
		t.Fatal(err)
	}
	stored, err := readRegularCredential(work)
	if err != nil || stored.accessToken != fresh || stored.refreshToken != "rotated-refresh" || requests.Load() != 1 {
		t.Fatalf("rotated credentials were not retained for later use: %v; requests=%d", err, requests.Load())
	}
	var document map[string]json.RawMessage
	json.Unmarshal(stored.data, &document)
	var tokens map[string]string
	json.Unmarshal(document["tokens"], &tokens)
	if document["retained_metadata"] == nil || tokens["retained_field"] != "preserved" {
		t.Fatal("renewal discarded unrelated credential metadata")
	}
	personalAfter, _ := os.ReadFile(manager.paths.AuthFile())
	if !bytes.Equal(personalBefore, personalAfter) {
		t.Fatal("renewing an inactive account replaced the selected account")
	}
	if info, err := os.Stat(work); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("renewed credential is not private")
	}
}

func TestForcedRefreshExercisesGrantAndPreservesUnrotatedRefreshToken(t *testing.T) {
	manager, work, _ := renewalSetup(t, time.Now().Add(time.Hour))
	fresh := renewalToken("work-id", "work-user", time.Now().Add(2*time.Hour))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"access_token": fresh})
	}))
	defer server.Close()
	if err := manager.refresh(context.Background(), "work", true, server.Client(), server.URL); err != nil {
		t.Fatal(err)
	}
	stored, err := readRegularCredential(work)
	if err != nil || stored.accessToken != fresh || stored.refreshToken != "work-refresh" {
		t.Fatalf("forced renewal did not persist a usable token pair: %v", err)
	}
}

func TestRefreshFailurePreservesCredentialsAndDistinguishesReauthentication(t *testing.T) {
	for _, test := range []struct {
		name          string
		status        int
		loginRequired bool
	}{
		{"invalidated_grant", http.StatusBadRequest, true},
		{"server_failure_is_not_revocation", http.StatusServiceUnavailable, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager, work, original := renewalSetup(t, time.Now().Add(-time.Hour))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				w.Write([]byte(`{"error":{"code":"refresh_token_invalidated","message":"private upstream value"}}`))
			}))
			defer server.Close()
			err := manager.refresh(context.Background(), "work", false, server.Client(), server.URL)
			var loginRequired *LoginRequiredError
			if err == nil || errors.As(err, &loginRequired) != test.loginRequired || strings.Contains(err.Error(), "private upstream value") {
				t.Fatalf("incorrect renewal failure disposition: %v", err)
			}
			stored, _ := os.ReadFile(work)
			if !bytes.Equal(stored, original) {
				t.Fatal("failed renewal changed the saved account")
			}
			if selected, err := manager.ActiveAccount(); err != nil || selected != "personal" {
				t.Fatalf("failed renewal changed the selected account: %q, %v", selected, err)
			}
		})
	}
}

func TestRefreshRejectsAccountAndUserSubstitution(t *testing.T) {
	for _, test := range []struct{ name, account, subject string }{
		{"other_workspace", "other-id", "work-user"},
		{"other_user_in_same_workspace", "work-id", "other-user"},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager, work, original := renewalSetup(t, time.Now().Add(-time.Hour))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				json.NewEncoder(w).Encode(map[string]string{"access_token": renewalToken(test.account, test.subject, time.Now().Add(time.Hour)), "refresh_token": "foreign-refresh"})
			}))
			defer server.Close()
			if err := manager.refresh(context.Background(), "work", false, server.Client(), server.URL); err == nil {
				t.Fatal("accepted credentials belonging to another identity")
			}
			stored, _ := os.ReadFile(work)
			if !bytes.Equal(stored, original) {
				t.Fatal("identity mismatch replaced the saved credentials")
			}
		})
	}
}

func TestConcurrentRefreshDoesNotReuseRotatedGrant(t *testing.T) {
	manager, work, _ := renewalSetup(t, time.Now().Add(-time.Hour))
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		json.NewEncoder(w).Encode(map[string]string{"access_token": renewalToken("work-id", "work-user", time.Now().Add(time.Hour)), "refresh_token": "rotated-refresh"})
	}))
	defer server.Close()
	start := make(chan struct{})
	var group sync.WaitGroup
	for range 8 {
		group.Add(1)
		go func() {
			defer group.Done()
			<-start
			if err := manager.refresh(context.Background(), "work", false, server.Client(), server.URL); err != nil {
				t.Error(err)
			}
		}()
	}
	close(start)
	group.Wait()
	stored, err := readRegularCredential(work)
	if err != nil || stored.refreshToken != "rotated-refresh" || requests.Load() != 1 {
		t.Fatalf("concurrent callers reused the old grant: requests=%d, err=%v", requests.Load(), err)
	}
}

func TestRefreshAdoptsPeerRotationAfterOldGrantFails(t *testing.T) {
	manager, work, _ := renewalSetup(t, time.Now().Add(-time.Hour))
	peer := renewalDocument("work-id", "work-user", "peer-refresh", time.Now().Add(time.Hour))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if err := os.WriteFile(work, peer, 0600); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":{"code":"refresh_token_reused"}}`))
	}))
	defer server.Close()
	if err := manager.refresh(context.Background(), "work", false, server.Client(), server.URL); err != nil {
		t.Fatal(err)
	}
	stored, _ := os.ReadFile(work)
	if !bytes.Equal(stored, peer) {
		t.Fatal("the older request overwrote or discarded a peer's renewed credentials")
	}
}

func TestCancelledLoginPreservesAnAccountSelectedWhileLoginWasPending(t *testing.T) {
	manager, _, _ := renewalSetup(t, time.Now().Add(time.Hour))
	attempt, err := manager.BeginLogin("personal")
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Switch("work"); err != nil {
		t.Fatal(err)
	}
	if _, err := attempt.Abort(); err != nil {
		t.Fatal(err)
	}
	if selected, err := manager.ActiveAccount(); err != nil || selected != "work" {
		t.Fatalf("cancelling a login reverted a later account selection: %q, %v", selected, err)
	}
}

func TestLoginRejectsAnotherUserInTheSavedWorkspace(t *testing.T) {
	manager, work, original := renewalSetup(t, time.Now().Add(time.Hour))
	attempt, err := manager.BeginLogin("personal")
	if err != nil {
		t.Fatal(err)
	}
	defer attempt.Abort()
	saveRenewalDocument(t, filepath.Join(attempt.Home, "auth.json"), renewalDocument("work-id", "other-user", "foreign-refresh", time.Now().Add(time.Hour)))
	if err := attempt.Complete("work"); err == nil {
		t.Fatal("login replaced an existing label with a different user in the same workspace")
	}
	stored, _ := os.ReadFile(work)
	if !bytes.Equal(stored, original) {
		t.Fatal("rejected login changed the existing account")
	}
}

func TestRefreshUnknownAccountDoesNotCreateASlot(t *testing.T) {
	manager, _, _ := renewalSetup(t, time.Now().Add(time.Hour))
	if err := manager.Refresh(context.Background(), "missing", true); err == nil {
		t.Fatal("renewed a nonexistent account")
	}
	if _, err := os.Stat(manager.paths.AccountPath("missing")); !os.IsNotExist(err) {
		t.Fatal("failed renewal created an empty saved account")
	}
}
