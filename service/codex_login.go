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
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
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
	codexLoginSlotCount    = 4
)

var (
	ErrCodexLoginBusy                 = errors.New("another Codex login is already running")
	ErrCodexLoginTOTPRequired         = errors.New("TOTP secret is required for this account")
	ErrCodexLoginInvalidCredentials   = errors.New("invalid email or password")
	ErrCodexLoginInvalidTOTPSecret    = errors.New("invalid TOTP secret")
	ErrCodexLoginInvalidTOTPCode      = errors.New("invalid TOTP verification code")
	ErrCodexLoginTOTPRejected         = errors.New("TOTP code was rejected")
	ErrCodexLoginEmailCodeRejected    = errors.New("email verification code was rejected")
	ErrCodexLoginVerificationRequired = errors.New("additional verification is required")
	ErrCodexLoginAccountBanned        = errors.New("Codex account is banned or deactivated")
	ErrCodexLoginUnavailable          = errors.New("Codex login browser is unavailable")
	ErrCodexLoginFailed               = errors.New("Codex login failed")

	codexLoginSlots        = make(chan struct{}, codexLoginSlotCount)
	codexLoginDisplayMu    sync.Mutex
	codexCallbackMu        sync.Mutex
	codexCallbackServer    *http.Server
	codexCallbackListeners = map[string]chan codexLoginCallback{}
)

type CodexLoginInput struct {
	Email      string
	Password   string
	TOTPSecret string
	TOTPCode   string

	verification *codexVerifySession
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

func registerCodexLoginCallback(state string) (<-chan codexLoginCallback, func(), error) {
	codexCallbackMu.Lock()
	defer codexCallbackMu.Unlock()
	if codexCallbackServer == nil {
		listener, err := net.Listen("tcp", codexLoginCallbackAddr)
		if err != nil {
			return nil, nil, err
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/auth/callback", func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			query := r.URL.Query()
			callback := codexLoginCallback{
				Code:  query.Get("code"),
				State: query.Get("state"),
				Err:   query.Get("error"),
			}
			codexCallbackMu.Lock()
			callbacks := codexCallbackListeners[callback.State]
			codexCallbackMu.Unlock()
			if callbacks == nil {
				http.Error(w, "invalid login state", http.StatusBadRequest)
				return
			}
			select {
			case callbacks <- callback:
			default:
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write([]byte("<!doctype html><html><body><p>Login complete. You can close this page.</p></body></html>"))
		})
		server := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
		codexCallbackServer = server
		go func() {
			if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
				codexCallbackMu.Lock()
				if codexCallbackServer == server {
					codexCallbackServer = nil
				}
				codexCallbackMu.Unlock()
			}
		}()
	}
	callbacks := make(chan codexLoginCallback, 1)
	codexCallbackListeners[state] = callbacks
	cleanup := func() {
		codexCallbackMu.Lock()
		delete(codexCallbackListeners, state)
		codexCallbackMu.Unlock()
	}
	return callbacks, cleanup, nil
}

func startCodexLoginDisplay() (string, func(), error) {
	codexLoginDisplayMu.Lock()
	defer codexLoginDisplayMu.Unlock()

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
		cmd := exec.CommandContext(ctx, xvfbPath, display, "-screen", "0", "2560x1600x24", "-nolisten", "tcp", "-ac")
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

type codexBrowserFingerprint struct {
	UserAgent           string
	Platform            string
	UAPlatform          string
	UAPlatformVersion   string
	UAArchitecture      string
	MajorVersion        string
	Locale              string
	AcceptLanguage      string
	WindowWidth         int
	WindowHeight        int
	DeviceScaleFactor   float64
	HardwareConcurrency int
	DeviceMemory        int
	WebGLVendor         string
	WebGLRenderer       string
	ProfileKey          string
}

var codexBrowserVersionCache sync.Map

func codexBrowserMajorVersion(browserPath string) string {
	if cached, ok := codexBrowserVersionCache.Load(browserPath); ok {
		return cached.(string)
	}
	major := "156"
	if out, err := exec.Command(browserPath, "--version").Output(); err == nil {
		for _, field := range strings.Fields(string(out)) {
			if field == "" || field[0] < '0' || field[0] > '9' || !strings.Contains(field, ".") {
				continue
			}
			if value, _, ok := strings.Cut(field, "."); ok && value != "" {
				if _, err := strconv.Atoi(value); err == nil {
					major = value
					break
				}
			}
		}
	}
	codexBrowserVersionCache.Store(browserPath, major)
	return major
}

func codexAccountProfileKey(email string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	return hex.EncodeToString(sum[:8])
}

func codexLoginProfileDir(email string) (string, error) {
	key := "account-" + codexAccountProfileKey(email)
	if configured := strings.TrimSpace(os.Getenv("CODEX_LOGIN_PROFILE_DIR")); configured != "" {
		dir := filepath.Join(configured, key)
		return dir, os.MkdirAll(dir, 0o700)
	}
	candidates := make([]string, 0, 2)
	if info, err := os.Stat("/data"); err == nil && info.IsDir() {
		candidates = append(candidates, "/data/codex-browser-profiles")
	}
	candidates = append(candidates, filepath.Join(os.TempDir(), "new-api-codex-browser-profiles"))
	var lastErr error
	for _, base := range candidates {
		dir := filepath.Join(base, key)
		if err := os.MkdirAll(dir, 0o700); err == nil {
			return dir, nil
		} else {
			lastErr = err
		}
	}
	return "", lastErr
}

func codexBrowserFingerprintForEmail(email string, browserPath string) codexBrowserFingerprint {
	type identity struct {
		userAgentFormat string
		platform        string
		uaPlatform      string
		platformVersion string
		architecture    string
		gpus            [][2]string
	}
	major := codexBrowserMajorVersion(browserPath)
	identities := []identity{
		{
			userAgentFormat: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/{major}.0.0.0 Safari/537.36",
			platform:        "Win32",
			uaPlatform:      "Windows",
			platformVersion: "15.0.0",
			architecture:    "x86",
			gpus: [][2]string{
				{"Google Inc. (Intel)", "ANGLE (Intel, Intel(R) UHD Graphics 630 Direct3D11 vs_5_0 ps_5_0, D3D11)"},
				{"Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1660 SUPER Direct3D11 vs_5_0 ps_5_0, D3D11)"},
				{"Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 580 Direct3D11 vs_5_0 ps_5_0, D3D11)"},
			},
		},
		{
			userAgentFormat: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/{major}.0.0.0 Safari/537.36",
			platform:        "MacIntel",
			uaPlatform:      "macOS",
			platformVersion: "15.1.0",
			architecture:    "x86",
			gpus: [][2]string{
				{"Google Inc. (Apple)", "ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)"},
				{"Google Inc. (Apple)", "ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version)"},
				{"Google Inc. (Intel Inc.)", "ANGLE (Intel Inc., Intel(R) Iris(TM) Plus Graphics 640, OpenGL 4.1)"},
			},
		},
		{
			userAgentFormat: "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/{major}.0.0.0 Safari/537.36",
			platform:        "Linux x86_64",
			uaPlatform:      "Linux",
			platformVersion: "6.8.0",
			architecture:    "x86",
			gpus: [][2]string{
				{"Google Inc. (Intel)", "ANGLE (Intel, Mesa Intel(R) UHD Graphics 620 (KBL GT2), OpenGL 4.6)"},
				{"Google Inc. (NVIDIA)", "ANGLE (NVIDIA, NVIDIA GeForce GTX 1060/PCIe/SSE2, OpenGL 4.5.0)"},
				{"Google Inc. (AMD)", "ANGLE (AMD, AMD Radeon RX 580 Series (polaris10, LLVM 15.0.7, DRM 3.47, 6.8.0), OpenGL 4.6)"},
			},
		},
	}
	locales := []string{"en-US", "en-GB", "en-CA", "en-AU"}
	windows := [][2]int{{1280, 800}, {1366, 768}, {1440, 900}, {1536, 864}, {1600, 900}, {1920, 1080}}
	concurrencies := []int{4, 8, 12, 16}
	memories := []int{4, 8}
	scales := []float64{1, 1.25, 1.5}

	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(email))))
	identityChoice := identities[int(sum[0])%len(identities)]
	gpu := identityChoice.gpus[int(sum[1])%len(identityChoice.gpus)]
	locale := locales[int(sum[2])%len(locales)]
	window := windows[int(sum[3])%len(windows)]
	ua := strings.ReplaceAll(identityChoice.userAgentFormat, "{major}", major)
	acceptLanguage := locale + ",en;q=0.9"
	return codexBrowserFingerprint{
		UserAgent:           ua,
		Platform:            identityChoice.platform,
		UAPlatform:          identityChoice.uaPlatform,
		UAPlatformVersion:   identityChoice.platformVersion,
		UAArchitecture:      identityChoice.architecture,
		MajorVersion:        major,
		Locale:              locale,
		AcceptLanguage:      acceptLanguage,
		WindowWidth:         window[0],
		WindowHeight:        window[1],
		DeviceScaleFactor:   scales[int(sum[6])%len(scales)],
		HardwareConcurrency: concurrencies[int(sum[4])%len(concurrencies)],
		DeviceMemory:        memories[int(sum[5])%len(memories)],
		WebGLVendor:         gpu[0],
		WebGLRenderer:       gpu[1],
		ProfileKey:          hex.EncodeToString(sum[:8]),
	}
}

func applyCodexBrowserFingerprint(fp codexBrowserFingerprint) chromedp.Action[chromedp.Void] {
	return func(ctx context.Context, target *chromedp.Target) (chromedp.Void, error) {
		if _, err := cdp.Call(ctx, target, page.Enable, page.EnableParams{}); err != nil {
			return chromedp.Void{}, err
		}
		if _, err := cdp.Call(ctx, target, emulation.SetUserAgentOverride, emulation.SetUserAgentOverrideParams{
			UserAgent:      fp.UserAgent,
			AcceptLanguage: fp.AcceptLanguage,
			Platform:       fp.Platform,
			UserAgentMetadata: &emulation.UserAgentMetadata{
				Brands: []*emulation.UserAgentBrandVersion{
					{Brand: "Not_A Brand", Version: "24"},
					{Brand: "Chromium", Version: fp.MajorVersion},
					{Brand: "Google Chrome", Version: fp.MajorVersion},
				},
				Platform:        fp.UAPlatform,
				PlatformVersion: fp.UAPlatformVersion,
				Architecture:    fp.UAArchitecture,
				Mobile:          false,
				Bitness:         "64",
			},
		}); err != nil {
			return chromedp.Void{}, err
		}
		_, _ = cdp.Call(ctx, target, emulation.SetHardwareConcurrencyOverride, emulation.SetHardwareConcurrencyOverrideParams{
			HardwareConcurrency: int64(fp.HardwareConcurrency),
		})
		if _, err := cdp.Call(ctx, target, emulation.SetDeviceMetricsOverride, emulation.SetDeviceMetricsOverrideParams{
			Width:             int64(fp.WindowWidth),
			Height:            int64(fp.WindowHeight),
			ScreenWidth:       int64(fp.WindowWidth),
			ScreenHeight:      int64(fp.WindowHeight),
			DeviceScaleFactor: fp.DeviceScaleFactor,
			Mobile:            false,
		}); err != nil {
			return chromedp.Void{}, err
		}
		languages := []string{fp.Locale, "en"}
		langJSON, err := common.Marshal(languages)
		if err != nil {
			return chromedp.Void{}, err
		}
		script := fmt.Sprintf(`(() => {
  const define = (obj, prop, value) => { try { Object.defineProperty(obj, prop, { get: () => value, configurable: true }); } catch (_) {} };
  define(Navigator.prototype, 'webdriver', false);
  define(Navigator.prototype, 'deviceMemory', %d);
  define(Navigator.prototype, 'hardwareConcurrency', %d);
  define(Navigator.prototype, 'platform', %q);
  define(Navigator.prototype, 'language', %q);
  define(Navigator.prototype, 'languages', %s);
  const patchWebGL = (ctor) => {
    if (!ctor || !ctor.prototype || typeof ctor.prototype.getParameter !== 'function') return;
    const original = ctor.prototype.getParameter;
    ctor.prototype.getParameter = function(param) {
      if (param === 37445) return %q;
      if (param === 37446) return %q;
      return original.apply(this, arguments);
    };
  };
  patchWebGL(window.WebGLRenderingContext);
  patchWebGL(window.WebGL2RenderingContext);
})();`,
			fp.DeviceMemory,
			fp.HardwareConcurrency,
			fp.Platform,
			fp.Locale,
			string(langJSON),
			fp.WebGLVendor,
			fp.WebGLRenderer,
		)
		if _, err := cdp.Call(ctx, target, page.AddScriptToEvaluateOnNewDocument, page.AddScriptToEvaluateOnNewDocumentParams{
			Source: script,
		}); err != nil {
			return chromedp.Void{}, err
		}
		return chromedp.Void{}, nil
	}
}

func submitCodexVerificationCode(browserCtx context.Context, code string) error {
	stepCtx, cancel := context.WithTimeout(browserCtx, 15*time.Second)
	defer cancel()
	fillScript := fmt.Sprintf(`(async () => {
  const visible = el => !!(el && (el.getClientRects().length || el.offsetWidth || el.offsetHeight));
  const inputs = Array.from(document.querySelectorAll('input')).filter(visible);
  const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')?.set;
  const setValue = (el, value) => {
    el.focus();
    if (setter) setter.call(el, value); else el.value = value;
    el.dispatchEvent(new Event('input', { bubbles: true }));
    el.dispatchEvent(new Event('change', { bubbles: true }));
  };
  const digit = %q;
  const segmented = inputs.filter(i => i.inputMode === 'numeric' && i.maxLength === 1);
  if (segmented.length >= 4) {
    for (let i = 0; i < segmented.length; i++) {
      setValue(segmented[i], digit[i] || '');
      await new Promise(resolve => setTimeout(resolve, 30));
    }
    return 'segmented';
  }
  const single = inputs.find(i => i.name === 'code' || i.autocomplete === 'one-time-code');
  if (!single) return '';
  single.setAttribute('data-codex-verification-input', 'true');
  setValue(single, digit);
  return 'single';
})()`, code)
	mode, err := chromedp.Run[string](stepCtx, chromedp.Evaluate[string](fillScript, chromedp.EvalAwaitPromise))
	if err != nil {
		return err
	}
	if mode == "" {
		return errors.New("verification code input is not available")
	}
	clickScript := `(() => {
  const visible = el => !!(el && (el.getClientRects().length || el.offsetWidth || el.offsetHeight));
  const button = Array.from(document.querySelectorAll('button[type="submit"]')).find(b => visible(b) && !b.disabled);
  if (!button) return false;
  button.click();
  return true;
})()`
	deadline := time.Now().Add(8 * time.Second)
	for {
		clicked, err := chromedp.Run[bool](stepCtx, chromedp.Evaluate[bool](clickScript))
		if err != nil {
			return err
		}
		if clicked {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("verification submit button is not available")
		}
		select {
		case <-browserCtx.Done():
			return browserCtx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func codexVisibleWindowOptions(fp codexBrowserFingerprint, display string) []chromedp.ExecAllocatorOption {
	return []chromedp.ExecAllocatorOption{
		chromedp.Flag("headless", false),
		chromedp.Flag("hide-scrollbars", false),
		chromedp.Flag("mute-audio", false),
		chromedp.Flag("enable-automation", false),
		chromedp.Flag("disable-extensions", false),
		chromedp.Flag("disable-blink-features", "AutomationControlled"),
		chromedp.Flag("window-size", fmt.Sprintf("%d,%d", fp.WindowWidth, fp.WindowHeight)),
		chromedp.Flag("window-position", "0,0"),
		chromedp.Flag("force-device-scale-factor", strconv.FormatFloat(fp.DeviceScaleFactor, 'f', -1, 64)),
		chromedp.Flag("lang", fp.Locale),
		chromedp.Flag("accept-lang", fp.AcceptLanguage),
		chromedp.UserAgent(fp.UserAgent),
		chromedp.Env("DISPLAY="+display, "WAYLAND_DISPLAY="),
	}
}

func isRetryableCodexNavigationError(err error) bool {
	if err == nil {
		return false
	}
	message := err.Error()
	for _, marker := range []string{
		"ERR_CERT_VERIFIER_CHANGED",
		"ERR_NETWORK_CHANGED",
		"ERR_CONNECTION_CLOSED",
		"ERR_CONNECTION_RESET",
		"ERR_CONNECTION_TIMED_OUT",
		"ERR_TIMED_OUT",
		"ERR_TUNNEL_CONNECTION_FAILED",
		"ERR_PROXY_CONNECTION_FAILED",
		"ERR_EMPTY_RESPONSE",
		"ERR_SSL_PROTOCOL_ERROR",
	} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}

func isTransientCodexLoginError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	message := err.Error()
	return strings.Contains(message, "page load error") ||
		strings.Contains(message, "net::ERR_") ||
		strings.Contains(message, "context deadline exceeded")
}

func codexLoginRateLimitedFromPage(combined string) bool {
	return strings.Contains(combined, "too many attempts") || strings.Contains(combined, "temporarily locked") || strings.Contains(combined, "try again later")
}

func codexLoginBannedFromPage(combined string) bool {
	for _, phrase := range []string{
		"account has been banned",
		"account has been deactivated",
		"account has been deleted",
		"account has been suspended",
		"account has been disabled",
		"account has been permanently closed",
		"account has been terminated",
		"account has been closed",
		"deleted or deactivated",
		"account was deactivated",
		"account was deleted",
		"account was suspended",
		"account was disabled",
		"account was banned",
		"account was closed",
		"your account is banned",
		"your account is deactivated",
		"your account is suspended",
		"your account is disabled",
		"account is banned",
		"account is deactivated",
		"account is deleted",
		"account is suspended",
		"account is disabled",
		"account is terminated",
		"account is closed",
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
		"账户已被删除",
		"账号已被删除",
		"账户已注销",
		"账号已注销",
	} {
		if strings.Contains(combined, phrase) {
			return true
		}
	}
	return false
}

func codexLoginCodeRejectedFromPage(alerts string, text string) bool {
	alerts = strings.ToLower(alerts)
	text = strings.ToLower(text)
	return strings.Contains(alerts, "incorrect") || strings.Contains(alerts, "invalid") || strings.Contains(alerts, "expired") || strings.Contains(alerts, "wrong") ||
		strings.Contains(text, "incorrect code") || strings.Contains(text, "invalid code") || strings.Contains(text, "code you entered is incorrect") ||
		strings.Contains(text, "code has expired") || strings.Contains(text, "verification code is invalid") || strings.Contains(text, "verification code has expired")
}

func codexLoginErrorFromPage(alerts string, text string, mfaSubmitted bool) error {
	alerts = strings.ToLower(alerts)
	text = strings.ToLower(text)
	combined := alerts + " " + text
	if codexLoginRateLimitedFromPage(combined) {
		return fmt.Errorf("%w: rate limited", ErrCodexLoginFailed)
	}
	if codexLoginBannedFromPage(combined) {
		return ErrCodexLoginAccountBanned
	}
	if mfaSubmitted && codexLoginCodeRejectedFromPage(alerts, text) {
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

func acquireCodexLoginSlot(ctx context.Context, wait bool) error {
	select {
	case codexLoginSlots <- struct{}{}:
		return nil
	default:
	}
	if !wait {
		return ErrCodexLoginBusy
	}
	select {
	case codexLoginSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrCodexLoginFailed, ctx.Err())
	}
}

func releaseCodexLoginSlot() {
	<-codexLoginSlots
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
	verification := input.verification
	loginCtx := ctx
	if verification == nil {
		var cancel context.CancelFunc
		loginCtx, cancel = context.WithTimeout(ctx, codexLoginTimeout)
		defer cancel()
	}
	if err := acquireCodexLoginSlot(loginCtx, waitForSlot); err != nil {
		return nil, err
	}
	defer releaseCodexLoginSlot()

	verifier, challenge, state, err := newCodexLoginPKCE()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	callbacks, unregisterCallback, err := registerCodexLoginCallback(state)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	defer unregisterCallback()

	display, cleanupDisplay, err := startCodexLoginDisplay()
	if err != nil {
		return nil, err
	}
	defer cleanupDisplay()

	browserPath, err := findCodexLoginBrowser()
	if err != nil {
		return nil, err
	}

	profileDir, err := codexLoginProfileDir(email)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	fingerprint := codexBrowserFingerprintForEmail(email, browserPath)

	options := append([]chromedp.ExecAllocatorOption{}, chromedp.DefaultExecAllocatorOptions[:]...)
	options = append(options,
		chromedp.ExecPath(browserPath),
		chromedp.UserDataDir(profileDir),
		chromedp.Flag("no-sandbox", true),
	)
	options = append(options, codexVisibleWindowOptions(fingerprint, display)...)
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

	if err := chromedp.Do(browserCtx, applyCodexBrowserFingerprint(fingerprint)); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, err)
	}
	authorizeURL := buildCodexLoginAuthorizeURL(challenge, state)
	var navigationErr error
	for attempt := 1; attempt <= 3; attempt++ {
		navigationErr = chromedp.Do(browserCtx, chromedp.Navigate(authorizeURL))
		if navigationErr == nil {
			break
		}
		if !isRetryableCodexNavigationError(navigationErr) || attempt == 3 {
			break
		}
		timer := time.NewTimer(time.Duration(attempt) * 400 * time.Millisecond)
		select {
		case <-timer.C:
		case <-loginCtx.Done():
			timer.Stop()
			return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
		}
	}
	if navigationErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrCodexLoginFailed, navigationErr)
	}

	emailSubmitted, passwordSubmitted, consentSubmitted := false, false, false
	var emailAt, passwordAt, consentAt time.Time
	var pendingSub *codexVerifySubmission
	submittedKind := ""
	var submittedAt time.Time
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
			return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
		default:
		}

		snapshot, err := chromedp.Run[codexLoginPageSnapshot](browserCtx, chromedp.Evaluate[codexLoginPageSnapshot](codexLoginSnapshotJS))
		if err != nil {
			if loginCtx.Err() != nil {
				return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
			}
			time.Sleep(codexLoginPollInterval)
			continue
		}
		lowerText := strings.ToLower(snapshot.Text)
		lowerAlerts := strings.ToLower(snapshot.Alerts)
		combined := lowerAlerts + " " + lowerText

		if strings.Contains(strings.ToLower(snapshot.Title), "just a moment") ||
			strings.Contains(lowerText, "performing security verification") ||
			strings.Contains(lowerText, "verify you are human") {
			if time.Since(start) > 45*time.Second {
				return nil, fmt.Errorf("%w: security verification timed out", ErrCodexLoginFailed)
			}
			time.Sleep(codexLoginPollInterval)
			continue
		}

		if codexLoginRateLimitedFromPage(combined) {
			return nil, fmt.Errorf("%w: rate limited", ErrCodexLoginFailed)
		}
		if codexLoginBannedFromPage(combined) {
			return nil, ErrCodexLoginAccountBanned
		}

		if submittedKind != "" && codexLoginCodeRejectedFromPage(lowerAlerts, lowerText) {
			if pendingSub != nil && verification != nil {
				outcome := CodexVerifyOutcome{
					Code:    "codex_totp_rejected",
					Message: "The TOTP verification code was rejected. Try again.",
				}
				if submittedKind == CodexVerifyKindEmail {
					outcome.Code = "codex_email_code_rejected"
					outcome.Message = "The email verification code was rejected. Try again."
				}
				verification.reply(pendingSub, outcome)
				pendingSub = nil
				submittedKind = ""
				submittedAt = time.Time{}
			} else if submittedKind == CodexVerifyKindEmail {
				return nil, ErrCodexLoginEmailCodeRejected
			} else {
				return nil, ErrCodexLoginTOTPRejected
			}
		}

		emailVerificationPage := isCodexLoginVerificationPage(snapshot.URL, lowerText)
		codePage := snapshot.HasCode || strings.Contains(snapshot.URL, "/mfa-challenge")
		if submittedKind == "" && !emailVerificationPage && !codePage {
			if err := codexLoginErrorFromPage(lowerAlerts, lowerText, false); err != nil {
				return nil, err
			}
		}

		if emailVerificationPage && submittedKind == CodexVerifyKindTOTP {
			if pendingSub != nil && verification != nil {
				verification.reply(pendingSub, codexVerifyNeedOutcome(CodexVerifyKindEmail))
				pendingSub = nil
			}
			submittedKind = ""
			submittedAt = time.Time{}
		}

		if emailVerificationPage {
			if !snapshot.HasCode {
				time.Sleep(codexLoginPollInterval)
				continue
			}
			if submittedKind == "" {
				if verification == nil {
					return nil, ErrCodexLoginVerificationRequired
				}
				sub, waitErr := verification.wait(loginCtx, CodexVerifyKindEmail)
				if waitErr != nil {
					return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, waitErr)
				}
				pendingSub = sub
				if submitErr := submitCodexVerificationCode(browserCtx, sub.code); submitErr != nil {
					if loginCtx.Err() != nil {
						return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
					}
					verification.reply(sub, CodexVerifyOutcome{Code: "codex_login_failed", Message: "Codex login failed. Please try again."})
					pendingSub = nil
					time.Sleep(codexLoginPollInterval)
					continue
				}
				submittedKind = CodexVerifyKindEmail
				submittedAt = time.Now()
			} else if time.Since(submittedAt) > 15*time.Second {
				if pendingSub != nil && verification != nil {
					verification.reply(pendingSub, CodexVerifyOutcome{Code: "codex_email_code_rejected", Message: "The email verification code was rejected. Try again."})
					pendingSub = nil
					submittedKind = ""
					submittedAt = time.Time{}
				} else {
					return nil, ErrCodexLoginEmailCodeRejected
				}
			}
			time.Sleep(codexLoginPollInterval)
			continue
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
						return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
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

		if codePage {
			if !snapshot.HasCode {
				if submittedKind == CodexVerifyKindTOTP && time.Since(submittedAt) > 10*time.Second {
					if pendingSub != nil && verification != nil {
						verification.reply(pendingSub, CodexVerifyOutcome{Code: "codex_totp_rejected", Message: "The TOTP verification code was rejected. Try again."})
						pendingSub = nil
						submittedKind = ""
						submittedAt = time.Time{}
					} else {
						return nil, ErrCodexLoginTOTPRejected
					}
				}
				time.Sleep(codexLoginPollInterval)
				continue
			}

			if submittedKind == CodexVerifyKindEmail {
				if len(totpKey) == 0 && pendingSub != nil && verification != nil {
					verification.reply(pendingSub, CodexVerifyOutcome{
						Need:    CodexVerifyKindTOTP,
						Code:    "codex_totp_required",
						Message: "Email verification code accepted. Enter the TOTP verification code.",
					})
					pendingSub = nil
				}
				submittedKind = ""
				submittedAt = time.Time{}
			}

			if submittedKind == CodexVerifyKindTOTP {
				if time.Since(submittedAt) > 10*time.Second {
					if pendingSub != nil && verification != nil {
						verification.reply(pendingSub, CodexVerifyOutcome{Code: "codex_totp_rejected", Message: "The TOTP verification code was rejected. Try again."})
						pendingSub = nil
						submittedKind = ""
						submittedAt = time.Time{}
					} else {
						return nil, ErrCodexLoginTOTPRejected
					}
				}
				time.Sleep(codexLoginPollInterval)
				continue
			}

			code := ""
			switch {
			case len(totpKey) > 0:
				if wait := codexTOTPBoundaryWait(time.Now()); wait > 0 {
					timer := time.NewTimer(wait)
					select {
					case <-timer.C:
					case <-loginCtx.Done():
						timer.Stop()
						return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
					}
				}
				code = generateCodexTOTP(totpKey, time.Now())
			case providedTOTPCode != "":
				code = providedTOTPCode
			case verification != nil:
				sub, waitErr := verification.wait(loginCtx, CodexVerifyKindTOTP)
				if waitErr != nil {
					return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, waitErr)
				}
				pendingSub = sub
				code = sub.code
			default:
				return nil, ErrCodexLoginTOTPRequired
			}
			if submitErr := submitCodexVerificationCode(browserCtx, code); submitErr != nil {
				if loginCtx.Err() != nil {
					return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
				}
				if pendingSub != nil && verification != nil {
					verification.reply(pendingSub, CodexVerifyOutcome{Code: "codex_login_failed", Message: "Codex login failed. Please try again."})
					pendingSub = nil
				}
				time.Sleep(codexLoginPollInterval)
				continue
			}
			submittedKind = CodexVerifyKindTOTP
			submittedAt = time.Now()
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
						return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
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
						return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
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
			return nil, fmt.Errorf("%w: %w", ErrCodexLoginFailed, loginCtx.Err())
		default:
		}
		time.Sleep(codexLoginPollInterval)
	}
}
