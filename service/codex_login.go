package service

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/chromedp/chromedp"
)

const (
	codexLoginAuthorizeURL = "https://auth.openai.com/oauth/authorize"
	codexLoginRedirectURI  = "http://127.0.0.1:1455/auth/callback"
	codexLoginCallbackAddr = "127.0.0.1:1455"
	codexLoginScope        = "openid profile email offline_access api.connectors.read api.connectors.invoke"
	codexLoginTimeout      = 90 * time.Second
	codexLoginPollInterval = 350 * time.Millisecond
	codexLoginStateTimeout = 12 * time.Second
)

var (
	ErrCodexLoginBusy                 = errors.New("another Codex login is already running")
	ErrCodexLoginTOTPRequired         = errors.New("TOTP secret is required for this account")
	ErrCodexLoginInvalidCredentials   = errors.New("invalid email or password")
	ErrCodexLoginInvalidTOTPSecret    = errors.New("invalid TOTP secret")
	ErrCodexLoginInvalidTOTPCode      = errors.New("invalid TOTP verification code")
	ErrCodexLoginTOTPRejected         = errors.New("TOTP code was rejected")
	ErrCodexLoginVerificationRequired = errors.New("additional verification is required")
	ErrCodexLoginAccountBanned        = errors.New("Codex account is banned or deactivated")
	ErrCodexLoginUnavailable          = errors.New("Codex login browser is unavailable")
	ErrCodexLoginFailed               = errors.New("Codex login failed")

	codexLoginMu sync.Mutex
)

type CodexLoginInput struct {
	Email      string
	Password   string
	TOTPSecret string
	TOTPCode   string
}

type codexLoginCallback struct {
	Code  string
	State string
	Err   string
}

type codexLoginPageSnapshot struct {
	URL          string `json:"url"`
	Title        string `json:"title"`
	Text         string `json:"text"`
	Alerts       string `json:"alerts"`
	HasEmail     bool   `json:"hasEmail"`
	HasPassword  bool   `json:"hasPassword"`
	HasCode      bool   `json:"hasCode"`
	HasWorkspace bool   `json:"hasWorkspace"`
}

const codexLoginSnapshotJS = `(() => {
  const text = document.body ? (document.body.innerText || '') : '';
  const visible = el => !!(el && (el.getClientRects().length || el.offsetWidth || el.offsetHeight));
  const inputs = Array.from(document.querySelectorAll('input'));
  const has = pred => inputs.some(i => visible(i) && pred(i));
  const alerts = Array.from(document.querySelectorAll('[role="alert"], [aria-live="assertive"], [aria-live="polite"], [data-testid*="error"], .error, .error-message'))
    .map(el => (el.innerText || '').trim()).filter(Boolean).join(' | ');
  return {
    url: location.href,
    title: document.title,
    text: text.slice(0, 4000),
    alerts: alerts.slice(0, 2000),
    hasEmail: has(i => i.type === 'email' || i.name === 'email' || i.id.endsWith('-email') || (i.placeholder || '').trim().toLowerCase() === 'email address'),
    hasPassword: has(i => i.type === 'password'),
    hasCode: has(i => i.name === 'code' || i.autocomplete === 'one-time-code'),
    hasWorkspace: text.includes('Personal account') || text.includes('Select a workspace')
  };
})()`

const codexLoginSelectWorkspaceJS = `(() => {
  const norm = s => (s || '').replace(/\s+/g, ' ').trim();
  const radios = Array.from(document.querySelectorAll('input[type="radio"]'))
    .filter(r => r.getClientRects().length > 0 || r.offsetWidth > 0 || r.offsetHeight > 0);
  if (radios.length === 0) return 'none';
  const labelOf = r => r.closest('label') || (r.id ? document.querySelector('label[for="' + CSS.escape(r.id) + '"]') : null);
  const nonPersonal = radios.filter(r => {
    const label = norm(labelOf(r)?.innerText || '').toLowerCase();
    return label !== '' && !label.includes('personal account');
  });
  const checked = radios.find(r => r.checked);
  const target = nonPersonal.find(r => r.checked) || nonPersonal[0] || checked || radios[0];
  if (target && !target.checked) {
    target.click();
    return nonPersonal.includes(target) ? 'workspace' : 'first';
  }
  return 'default';
})()`

const codexLoginClickContinueJS = `(() => {
  const norm = s => (s || '').replace(/\s+/g, ' ').trim();
  const button = Array.from(document.querySelectorAll('button'))
    .find(b => norm(b.innerText) === 'Continue' && !b.disabled);
  if (!button) return false;
  button.click();
  return true;
})()`

func normalizeCodexTOTPSecret(secret string) ([]byte, error) {
	clean := strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "\t", "", "\r", "", "\n", "").Replace(strings.TrimSpace(secret)))
	clean = strings.TrimRight(clean, "=")
	if len(clean) < 16 || len(clean) > 256 || len(clean)%2 != 0 {
		return nil, ErrCodexLoginInvalidTOTPSecret
	}
	for _, ch := range clean {
		if (ch < 'A' || ch > 'Z') && (ch < '2' || ch > '7') {
			return nil, ErrCodexLoginInvalidTOTPSecret
		}
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(clean)
	if err != nil || len(key) < 10 {
		return nil, ErrCodexLoginInvalidTOTPSecret
	}
	return key, nil
}

func generateCodexTOTP(key []byte, at time.Time) string {
	payload := make([]byte, 8)
	binary.BigEndian.PutUint64(payload, uint64(at.Unix()/30))
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(payload)
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	value := (int(sum[offset]&0x7f) << 24) | (int(sum[offset+1]) << 16) | (int(sum[offset+2]) << 8) | int(sum[offset+3])
	return fmt.Sprintf("%06d", value%1_000_000)
}

func codexTOTPBoundaryWait(now time.Time) time.Duration {
	remaining := 30 - int(now.Unix()%30)
	if remaining <= 2 {
		return time.Duration(remaining)*time.Second + 200*time.Millisecond
	}
	return 0
}

func newCodexLoginPKCE() (verifier string, challenge string, state string, err error) {
	verifierBytes := make([]byte, 48)
	if _, err = rand.Read(verifierBytes); err != nil {
		return "", "", "", err
	}
	stateBytes := make([]byte, 24)
	if _, err = rand.Read(stateBytes); err != nil {
		return "", "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(verifierBytes)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	state = base64.RawURLEncoding.EncodeToString(stateBytes)
	return verifier, challenge, state, nil
}

func buildCodexLoginAuthorizeURL(challenge string, state string) string {
	params := url.Values{}
	params.Set("response_type", "code")
	params.Set("client_id", codexOAuthClientID)
	params.Set("redirect_uri", codexLoginRedirectURI)
	params.Set("code_challenge", challenge)
	params.Set("code_challenge_method", "S256")
	params.Set("state", state)
	params.Set("scope", codexLoginScope)
	params.Set("id_token_add_organizations", "true")
	params.Set("codex_cli_simplified_flow", "true")
	params.Set("originator", "codex_cli_rs")
	return codexLoginAuthorizeURL + "?" + params.Encode()
}

func startCodexLoginCallbackServer() (*http.Server, <-chan codexLoginCallback, error) {
	listener, err := net.Listen("tcp", codexLoginCallbackAddr)
	if err != nil {
		return nil, nil, err
	}
	callbacks := make(chan codexLoginCallback, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		query := r.URL.Query()
		select {
		case callbacks <- codexLoginCallback{
			Code:  query.Get("code"),
			State: query.Get("state"),
			Err:   query.Get("error"),
		}:
		default:
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte("<!doctype html><html><body><p>Login complete. You can close this page.</p></body></html>"))
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		_ = server.Serve(listener)
	}()
	return server, callbacks, nil
}

func startCodexLoginDisplay() (string, func(), error) {
	xvfbPath, err := exec.LookPath("Xvfb")
	if err != nil {
		return "", nil, fmt.Errorf("%w: Xvfb is not installed", ErrCodexLoginUnavailable)
	}
	for n := range 21 {
		displayNumber := 99 + n
		socket := fmt.Sprintf("/tmp/.X11-unix/X%d", displayNumber)
		if _, err := os.Stat(socket); err == nil {
			continue
		}
		display := fmt.Sprintf(":%d", displayNumber)
		ctx, cancel := context.WithCancel(context.Background())
		cmd := exec.CommandContext(ctx, xvfbPath, display, "-screen", "0", "1280x1024x24", "-nolisten", "tcp", "-ac")
		if err := cmd.Start(); err != nil {
			cancel()
			continue
		}
		deadline := time.Now().Add(5 * time.Second)
		started := false
		for time.Now().Before(deadline) {
			if _, err := os.Stat(socket); err == nil {
				started = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !started {
			cancel()
			_ = cmd.Wait()
			continue
		}
		cleanup := func() {
			cancel()
			_ = cmd.Wait()
		}
		return display, cleanup, nil
	}
	return "", nil, fmt.Errorf("%w: no free X display", ErrCodexLoginUnavailable)
}

func findCodexLoginBrowser() (string, error) {
	candidates := make([]string, 0, 5)
	if configured := strings.TrimSpace(os.Getenv("CODEX_LOGIN_CHROME_PATH")); configured != "" {
		candidates = append(candidates, configured)
	}
	candidates = append(candidates, "chromium", "chromium-browser", "google-chrome", "google-chrome-stable")
	for _, candidate := range candidates {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("%w: Chromium is not installed", ErrCodexLoginUnavailable)
}

func codexLoginErrorFromPage(alerts string, text string, mfaSubmitted bool) error {
	alerts = strings.ToLower(alerts)
	text = strings.ToLower(text)
	combined := alerts + " " + text
	if strings.Contains(combined, "too many attempts") || strings.Contains(combined, "temporarily locked") || strings.Contains(combined, "try again later") {
		return fmt.Errorf("%w: rate limited", ErrCodexLoginFailed)
	}
	for _, phrase := range []string{
		"account has been banned",
		"account has been deactivated",
		"account has been suspended",
		"account has been disabled",
		"account has been permanently closed",
		"account has been terminated",
		"account was deactivated",
		"account was suspended",
		"account was disabled",
		"account was banned",
		"your account is banned",
		"your account is deactivated",
		"your account is suspended",
		"your account is disabled",
		"account is banned",
		"account is deactivated",
		"account is suspended",
		"account is disabled",
		"account is terminated",
		"permanently banned",
		"permanently suspended",
		"permanently deactivated",
		"access to your account has been restricted",
		"account access has been restricted",
		"账户已被封禁",
		"账号已被封禁",
		"账户已被停用",
		"账号已被停用",
		"账户已被禁用",
		"账号已被禁用",
	} {
		if strings.Contains(combined, phrase) {
			return ErrCodexLoginAccountBanned
		}
	}
	if mfaSubmitted && (strings.Contains(alerts, "incorrect") || strings.Contains(alerts, "invalid") || strings.Contains(alerts, "expired") ||
		strings.Contains(text, "incorrect code") || strings.Contains(text, "invalid code") || strings.Contains(text, "code you entered is incorrect") || strings.Contains(text, "code has expired")) {
		return ErrCodexLoginTOTPRejected
	}
	if strings.Contains(combined, "incorrect email address or password") || strings.Contains(combined, "incorrect password") ||
		strings.Contains(combined, "invalid email or password") || strings.Contains(combined, "we couldn't find your account") ||
		strings.Contains(combined, "account does not exist") || strings.Contains(combined, "wrong password") {
		return ErrCodexLoginInvalidCredentials
	}
	if strings.Contains(alerts, "incorrect") || strings.Contains(alerts, "invalid") || strings.Contains(alerts, "wrong") {
		if mfaSubmitted {
			return ErrCodexLoginTOTPRejected
		}
		return ErrCodexLoginInvalidCredentials
	}
	return nil
}

func isCodexLoginVerificationPage(pageURL string, lowerText string) bool {
	if strings.Contains(pageURL, "/email-verification") || strings.Contains(pageURL, "/verify-email") {
		return true
	}
	for _, phrase := range []string{
		"check your inbox",
		"check your email",
		"verify your email",
		"we sent a verification code",
		"enter the code sent to",
		"we sent an email",
		"verification code to",
	} {
		if strings.Contains(lowerText, phrase) {
			return true
		}
	}
	return false
}

func exchangeCodexLoginCode(ctx context.Context, proxyURL string, code string, verifier string) (*CodexOAuthKey, error) {
	client, err := getCodexOAuthHTTPClient(proxyURL)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", codexLoginRedirectURI)
	form.Set("client_id", codexOAuthClientID)
	form.Set("code_verifier", verifier)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, codexOAuthTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%w: token exchange returned status %d", ErrCodexLoginFailed, resp.StatusCode)
	}
	var payload struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := common.DecodeJson(resp.Body, &payload); err != nil {
		return nil, fmt.Errorf("%w: invalid token response", ErrCodexLoginFailed)
	}
	payload.AccessToken = strings.TrimSpace(payload.AccessToken)
	payload.RefreshToken = strings.TrimSpace(payload.RefreshToken)
	payload.IDToken = strings.TrimSpace(payload.IDToken)
	if payload.AccessToken == "" || payload.RefreshToken == "" {
		return nil, fmt.Errorf("%w: token response is missing credentials", ErrCodexLoginFailed)
	}
	accountID, ok := ExtractCodexAccountIDFromJWT(payload.IDToken)
	if !ok || accountID == "" {
		accountID, ok = ExtractCodexAccountIDFromJWT(payload.AccessToken)
	}
	if !ok || accountID == "" {
		return nil, fmt.Errorf("%w: account ID is missing", ErrCodexLoginFailed)
	}
	email := ""
	if value, ok := ExtractEmailFromJWT(payload.IDToken); ok {
		email = value
	}
	if email == "" {
		if value, ok := ExtractEmailFromJWT(payload.AccessToken); ok {
			email = value
		}
	}
	expired := ""
	if expiry, ok := extractCodexJWTExpiry(payload.AccessToken); ok {
		expired = expiry.UTC().Format(time.RFC3339)
	} else if payload.ExpiresIn > 0 {
		expired = time.Now().Add(time.Duration(payload.ExpiresIn) * time.Second).UTC().Format(time.RFC3339)
	}
	return &CodexOAuthKey{
		IDToken:      payload.IDToken,
		AccessToken:  payload.AccessToken,
		RefreshToken: payload.RefreshToken,
		AccountID:    accountID,
		LastRefresh:  time.Now().UTC().Format(time.RFC3339),
		Email:        email,
		Type:         "codex",
		Expired:      expired,
	}, nil
}

func extractCodexJWTExpiry(token string) (time.Time, bool) {
	claims, ok := decodeJWTClaims(token)
	if !ok {
		return time.Time{}, false
	}
	raw, ok := claims["exp"]
	if !ok {
		return time.Time{}, false
	}
	switch value := raw.(type) {
	case float64:
		return time.Unix(int64(value), 0), true
	case int64:
		return time.Unix(value, 0), true
	case int:
		return time.Unix(int64(value), 0), true
	default:
		return time.Time{}, false
	}
}

func LoginCodexAccount(ctx context.Context, input CodexLoginInput, proxyURL string) (*CodexOAuthKey, error) {
	return loginCodexAccount(ctx, input, proxyURL, false)
}

func loginCodexAccount(ctx context.Context, input CodexLoginInput, proxyURL string, waitForSlot bool) (*CodexOAuthKey, error) {
	email := strings.TrimSpace(input.Email)
	password := input.Password
	if email == "" || len(email) > 254 || strings.ContainsAny(email, "\r\n") || !strings.Contains(email, "@") || password == "" || len(password) > 1024 {
		return nil, ErrCodexLoginInvalidCredentials
	}
	var totpKey []byte
	if strings.TrimSpace(input.TOTPSecret) != "" {
		key, err := normalizeCodexTOTPSecret(input.TOTPSecret)
		if err != nil {
			return nil, err
		}
		totpKey = key
	}
	providedTOTPCode := strings.TrimSpace(input.TOTPCode)
	if providedTOTPCode != "" {
		if len(providedTOTPCode) != 6 {
			return nil, ErrCodexLoginInvalidTOTPCode
		}
		for _, digit := range providedTOTPCode {
			if digit < '0' || digit > '9' {
				return nil, ErrCodexLoginInvalidTOTPCode
			}
		}
	}
	proxy := strings.TrimSpace(proxyURL)
	if proxy != "" {
		if _, err := NormalizeProxyURL(proxy); err != nil {
			return nil, fmt.Errorf("%w: invalid proxy", ErrCodexLoginFailed)
		}
	}
	if waitForSlot {
		for !codexLoginMu.TryLock() {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, ctx.Err())
			case <-timer.C:
			}
		}
	} else if !codexLoginMu.TryLock() {
		return nil, ErrCodexLoginBusy
	}
	defer codexLoginMu.Unlock()

	loginCtx, cancel := context.WithTimeout(ctx, codexLoginTimeout)
	defer cancel()

	server, callbacks, err := startCodexLoginCallbackServer()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	defer func() {
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancelShutdown()
		_ = server.Shutdown(shutdownCtx)
	}()

	verifier, challenge, state, err := newCodexLoginPKCE()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}

	display, cleanupDisplay, err := startCodexLoginDisplay()
	if err != nil {
		return nil, err
	}
	defer cleanupDisplay()

	browserPath, err := findCodexLoginBrowser()
	if err != nil {
		return nil, err
	}

	userDataDir, err := os.MkdirTemp("", "new-api-codex-login-*")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	defer os.RemoveAll(userDataDir)

	oldDisplay, hadDisplay := os.LookupEnv("DISPLAY")
	oldWayland, hadWayland := os.LookupEnv("WAYLAND_DISPLAY")
	_ = os.Setenv("DISPLAY", display)
	_ = os.Unsetenv("WAYLAND_DISPLAY")
	defer func() {
		if hadDisplay {
			_ = os.Setenv("DISPLAY", oldDisplay)
		} else {
			_ = os.Unsetenv("DISPLAY")
		}
		if hadWayland {
			_ = os.Setenv("WAYLAND_DISPLAY", oldWayland)
		}
	}()

	options := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	options = append(options,
		chromedp.ExecPath(browserPath),
		chromedp.UserDataDir(userDataDir),
		chromedp.VisibleWindow,
		chromedp.WindowSize(1280, 1024),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("lang", "en-US"),
		chromedp.Flag("accept-lang", "en-US"),
	)
	if proxy != "" {
		options = append(options,
			chromedp.ProxyServer(proxy),
			chromedp.Flag("proxy-bypass-list", "127.0.0.1;localhost"),
		)
	}
	allocCtx, allocCancel := chromedp.NewExecAllocator(loginCtx, options...)
	defer allocCancel()
	browserCtx, browserCancel := chromedp.NewContext(allocCtx)
	defer browserCancel()

	if err := chromedp.Do(browserCtx, chromedp.Navigate(buildCodexLoginAuthorizeURL(challenge, state))); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}

	emailSubmitted, passwordSubmitted, mfaSubmitted, consentSubmitted := false, false, false, false
	var emailAt, passwordAt, mfaAt, consentAt time.Time
	start := time.Now()

	for {
		select {
		case callback := <-callbacks:
			if callback.Err != "" {
				return nil, fmt.Errorf("%w: upstream returned an error", ErrCodexLoginFailed)
			}
			if callback.Code == "" || callback.State != state {
				return nil, fmt.Errorf("%w: invalid callback state", ErrCodexLoginFailed)
			}
			return exchangeCodexLoginCode(loginCtx, proxy, callback.Code, verifier)
		case <-loginCtx.Done():
			return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, loginCtx.Err())
		default:
		}

		snapshot, err := chromedp.Run[codexLoginPageSnapshot](browserCtx, chromedp.Evaluate[codexLoginPageSnapshot](codexLoginSnapshotJS))
		if err != nil {
			if loginCtx.Err() != nil {
				return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, loginCtx.Err())
			}
			time.Sleep(codexLoginPollInterval)
			continue
		}
		lowerText := strings.ToLower(snapshot.Text)
		lowerAlerts := strings.ToLower(snapshot.Alerts)

		if strings.Contains(strings.ToLower(snapshot.Title), "just a moment") ||
			strings.Contains(lowerText, "performing security verification") ||
			strings.Contains(lowerText, "verify you are human") {
			if time.Since(start) > 45*time.Second {
				return nil, fmt.Errorf("%w: security verification timed out", ErrCodexLoginFailed)
			}
			time.Sleep(codexLoginPollInterval)
			continue
		}

		if isCodexLoginVerificationPage(snapshot.URL, lowerText) {
			return nil, ErrCodexLoginVerificationRequired
		}

		if err := codexLoginErrorFromPage(lowerAlerts, lowerText, mfaSubmitted); err != nil {
			return nil, err
		}

		if snapshot.HasPassword {
			if !passwordSubmitted {
				stepCtx, stepCancel := context.WithTimeout(browserCtx, 10*time.Second)
				err = chromedp.Do(stepCtx,
					chromedp.SendKeys(chromedp.CSS(`input[type="password"]`), password),
					chromedp.Click(chromedp.CSS(`button[type="submit"]`)),
				)
				stepCancel()
				if err != nil {
					if loginCtx.Err() != nil {
						return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, loginCtx.Err())
					}
				} else {
					passwordSubmitted = true
					passwordAt = time.Now()
				}
			} else if time.Since(passwordAt) > codexLoginStateTimeout {
				return nil, ErrCodexLoginInvalidCredentials
			}
			time.Sleep(codexLoginPollInterval)
			continue
		}

		if snapshot.HasCode || strings.Contains(snapshot.URL, "/mfa-challenge") {
			if len(totpKey) == 0 && providedTOTPCode == "" {
				return nil, ErrCodexLoginTOTPRequired
			}
			if !mfaSubmitted {
				code := providedTOTPCode
				if code == "" {
					if wait := codexTOTPBoundaryWait(time.Now()); wait > 0 {
						timer := time.NewTimer(wait)
						select {
						case <-timer.C:
						case <-loginCtx.Done():
							timer.Stop()
							return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, loginCtx.Err())
						}
					}
					code = generateCodexTOTP(totpKey, time.Now())
				}
				stepCtx, stepCancel := context.WithTimeout(browserCtx, 10*time.Second)
				err = chromedp.Do(stepCtx,
					chromedp.SendKeys(chromedp.CSS(`input[name="code"]`), code),
					chromedp.WaitEnabled(chromedp.CSS(`button[type="submit"]`)),
					chromedp.Click(chromedp.CSS(`button[type="submit"]`)),
				)
				stepCancel()
				if err != nil {
					if loginCtx.Err() != nil {
						return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, loginCtx.Err())
					}
				} else {
					mfaSubmitted = true
					mfaAt = time.Now()
				}
			} else if time.Since(mfaAt) > 10*time.Second {
				return nil, ErrCodexLoginTOTPRejected
			}
			time.Sleep(codexLoginPollInterval)
			continue
		}

		if snapshot.HasEmail {
			if !emailSubmitted {
				stepCtx, stepCancel := context.WithTimeout(browserCtx, 10*time.Second)
				err = chromedp.Do(stepCtx,
					chromedp.SendKeys(chromedp.CSS(`input[type="email"], input[name="email"]`), email),
					chromedp.Click(chromedp.CSS(`button[type="submit"]`)),
				)
				stepCancel()
				if err != nil {
					if loginCtx.Err() != nil {
						return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, loginCtx.Err())
					}
				} else {
					emailSubmitted = true
					emailAt = time.Now()
				}
			} else if time.Since(emailAt) > codexLoginStateTimeout {
				return nil, ErrCodexLoginInvalidCredentials
			}
			time.Sleep(codexLoginPollInterval)
			continue
		}

		if snapshot.HasWorkspace || strings.Contains(snapshot.URL, "/codex/consent") {
			if !consentSubmitted {
				selectCtx, selectCancel := context.WithTimeout(browserCtx, 10*time.Second)
				_, _ = chromedp.Run[string](selectCtx, chromedp.Evaluate[string](codexLoginSelectWorkspaceJS))
				selectCancel()
				time.Sleep(300 * time.Millisecond)
				stepCtx, stepCancel := context.WithTimeout(browserCtx, 10*time.Second)
				_, err = chromedp.Run[bool](stepCtx, chromedp.Evaluate[bool](codexLoginClickContinueJS))
				stepCancel()
				if err != nil {
					if loginCtx.Err() != nil {
						return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, loginCtx.Err())
					}
				} else {
					consentSubmitted = true
					consentAt = time.Now()
				}
			} else if time.Since(consentAt) > codexLoginStateTimeout {
				return nil, fmt.Errorf("%w: workspace selection did not complete", ErrCodexLoginFailed)
			}
			time.Sleep(codexLoginPollInterval)
			continue
		}

		select {
		case <-loginCtx.Done():
			return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, loginCtx.Err())
		default:
		}
		time.Sleep(codexLoginPollInterval)
	}
}
