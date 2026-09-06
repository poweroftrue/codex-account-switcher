package credentials

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

const (
	oauthTokenURL  = "https://auth.openai.com/oauth/token"
	oauthClientID  = "app_EMoamEEZ73f0CkXaXp7hrann"
	refreshTimeout = 30 * time.Second
	refreshWindow  = time.Minute
)

var refreshHTTPClient = &http.Client{
	Timeout: refreshTimeout,
	CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// LoginRequiredError means that retrying the saved refresh token cannot repair it.
// It never contains an upstream response body or credential value.
type LoginRequiredError struct {
	Account string
}

func (e *LoginRequiredError) Error() string {
	return fmt.Sprintf("account %q needs a new sign-in; run cxa login %s", e.Account, e.Account)
}

type tokenClaims struct {
	Expires int64  `json:"exp"`
	Subject string `json:"sub"`
	Auth    struct {
		AccountID string `json:"chatgpt_account_id"`
	} `json:"https://api.openai.com/auth"`
}

func decodeTokenClaims(token string) (tokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return tokenClaims{}, errors.New("invalid access token")
	}
	data, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return tokenClaims{}, errors.New("invalid token claims")
	}
	var claims tokenClaims
	if err := json.Unmarshal(data, &claims); err != nil {
		return tokenClaims{}, errors.New("invalid token claims")
	}
	return claims, nil
}

func (c credential) needsRefresh(now time.Time) bool {
	claims, err := decodeTokenClaims(c.accessToken)
	return err != nil || !time.Unix(claims.Expires, 0).After(now.Add(refreshWindow))
}

// Refresh renews an expiring account in its own live slot, without selecting it.
// Force exercises the refresh grant even when the access token has not expired.
// A cached Codex account/read response is not evidence that renewal succeeded.
func (m *Manager) Refresh(ctx context.Context, name string, force bool) error {
	return m.refresh(ctx, name, force, refreshHTTPClient, oauthTokenURL)
}

func (m *Manager) refresh(ctx context.Context, name string, force bool, client *http.Client, endpoint string) error {
	if err := m.prepare(name); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	path := m.paths.AccountAuthFile(name)
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	unlock, err := lockCredential(ctx, path)
	if err != nil {
		return err
	}
	defer unlock()
	before, err := readRegularCredential(path)
	if err != nil {
		return err
	}
	if before.mode != "chatgpt" {
		if force {
			return fmt.Errorf("account %q does not use refreshable ChatGPT credentials", name)
		}
		return nil
	}
	if !force && !before.needsRefresh(time.Now()) {
		return nil
	}
	if before.refreshToken == "" {
		return &LoginRequiredError{Account: name}
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {oauthClientID},
		"refresh_token": {before.refreshToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("could not construct the token renewal request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	response, requestErr := client.Do(req)
	var body []byte
	if requestErr == nil {
		body, err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
		response.Body.Close()
		if err != nil {
			requestErr = err
		}
	}

	// Codex does not take CXA's lock. Never replace a newer credential written
	// by an independent client, or disable it because our older grant failed.
	current, err := readRegularCredential(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(current.data, before.data) {
		if current.identity == before.identity && !current.needsRefresh(time.Now()) && current.accessToken != before.accessToken {
			return nil
		}
		return errors.New("account credentials changed during renewal; retry with a new Codex process")
	}
	if requestErr != nil {
		return fmt.Errorf("token renewal for %q could not reach OpenAI; credentials were not replaced", name)
	}
	if response.StatusCode != http.StatusOK {
		if permanentRefreshFailure(response.StatusCode, body) {
			return &LoginRequiredError{Account: name}
		}
		return fmt.Errorf("token renewal for %q failed (HTTP %d); credentials were not replaced", name, response.StatusCode)
	}
	var renewed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
	}
	if json.Unmarshal(body, &renewed) != nil || renewed.AccessToken == "" {
		return errors.New("OpenAI returned an incomplete token renewal; credentials were not replaced")
	}
	claims, err := decodeTokenClaims(renewed.AccessToken)
	if err != nil || !time.Unix(claims.Expires, 0).After(time.Now().Add(refreshWindow)) {
		return errors.New("OpenAI did not return a usable access token; credentials were not replaced")
	}
	if claims.Auth.AccountID != before.accountID || !sameTokenSubject(before.accessToken, renewed.AccessToken) {
		return errors.New("token renewal returned a different account; credentials were not replaced")
	}
	if renewed.IDToken != "" {
		idClaims, err := decodeTokenClaims(renewed.IDToken)
		if err != nil || (idClaims.Auth.AccountID != "" && idClaims.Auth.AccountID != before.accountID) || !sameTokenSubject(before.idToken, renewed.IDToken) {
			return errors.New("token renewal returned a different identity; credentials were not replaced")
		}
	}
	var auth, tokens map[string]json.RawMessage
	if json.Unmarshal(before.data, &auth) != nil || json.Unmarshal(auth["tokens"], &tokens) != nil {
		return errors.New("could not preserve the saved credential document")
	}
	tokens["access_token"], _ = json.Marshal(renewed.AccessToken)
	if renewed.RefreshToken != "" {
		tokens["refresh_token"], _ = json.Marshal(renewed.RefreshToken)
	}
	if renewed.IDToken != "" {
		tokens["id_token"], _ = json.Marshal(renewed.IDToken)
	}
	auth["tokens"], _ = json.Marshal(tokens)
	auth["last_refresh"], _ = json.Marshal(time.Now().UTC().Format(time.RFC3339Nano))
	data, err := json.MarshalIndent(auth, "", "  ")
	if err != nil {
		return err
	}
	return writeRenewedCredential(path, data)
}

func sameTokenSubject(oldToken, newToken string) bool {
	oldClaims, err := decodeTokenClaims(oldToken)
	if err != nil || oldClaims.Subject == "" {
		return true
	}
	newClaims, err := decodeTokenClaims(newToken)
	return err == nil && newClaims.Subject == oldClaims.Subject
}

func permanentRefreshFailure(status int, body []byte) bool {
	if status != http.StatusBadRequest && status != http.StatusUnauthorized && status != http.StatusForbidden {
		return false
	}
	var response struct {
		Error       json.RawMessage `json:"error"`
		Code        string          `json:"code"`
		Description string          `json:"error_description"`
	}
	_ = json.Unmarshal(body, &response)
	code := response.Code
	var value string
	if json.Unmarshal(response.Error, &value) == nil {
		code = value
	} else {
		var detail struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(response.Error, &detail) == nil {
			code = detail.Code
			response.Description = detail.Message
		}
	}
	switch strings.ToLower(code) {
	case "invalid_grant", "invalid_token", "unauthorized_client", "refresh_token_invalidated", "refresh_token_reused", "refresh_token_expired":
		return true
	}
	return status == http.StatusUnauthorized || strings.Contains(strings.ToLower(response.Description), "revoked")
}

func lockCredential(ctx context.Context, path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	lock := flock.New(path+".lock", flock.SetPermissions(0600))
	ok, err := lock.TryLockContext(ctx, 50*time.Millisecond)
	if err != nil || !ok {
		_ = lock.Close()
		return nil, errors.New("account credentials are busy; retry after the other operation finishes")
	}
	return func() { _ = lock.Close() }, nil
}

func writeRenewedCredential(path string, data []byte) error {
	file, err := privateTempFile(filepath.Dir(path), ".auth-renewal-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
