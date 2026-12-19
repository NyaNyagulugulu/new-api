package service

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCodexTOTP(t *testing.T) {
	key, err := normalizeCodexTOTPSecret("gezd gnbv-gy3t qojq gezd gnbv-gy3t qojq")
	require.NoError(t, err)
	assert.Equal(t, "287082", generateCodexTOTP(key, time.Unix(59, 0)))
	assert.Equal(t, "081804", generateCodexTOTP(key, time.Unix(1111111109, 0)))
	assert.Equal(t, "005924", generateCodexTOTP(key, time.Unix(1234567890, 0)))
}

func TestNormalizeCodexTOTPSecretRejectsInvalidValues(t *testing.T) {
	for _, secret := range []string{"", "short", "!!!!!!!!!!!!!!!!", "ABCDEFGHIJKLMNO1"} {
		_, err := normalizeCodexTOTPSecret(secret)
		require.ErrorIs(t, err, ErrCodexLoginInvalidTOTPSecret, secret)
	}
}

func TestCodexLoginPKCEAndAuthorizeURL(t *testing.T) {
	verifier, challenge, state, err := newCodexLoginPKCE()
	require.NoError(t, err)
	sum := sha256.Sum256([]byte(verifier))
	assert.Equal(t, base64.RawURLEncoding.EncodeToString(sum[:]), challenge)
	assert.NotEmpty(t, verifier)
	assert.NotEmpty(t, state)

	raw := buildCodexLoginAuthorizeURL(challenge, state)
	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	assert.Equal(t, "auth.openai.com", parsed.Host)
	assert.Equal(t, "/oauth/authorize", parsed.Path)
	query := parsed.Query()
	assert.Equal(t, codexOAuthClientID, query.Get("client_id"))
	assert.Equal(t, codexLoginRedirectURI, query.Get("redirect_uri"))
	assert.Equal(t, "S256", query.Get("code_challenge_method"))
	assert.Equal(t, challenge, query.Get("code_challenge"))
	assert.Equal(t, state, query.Get("state"))
	assert.Equal(t, "code", query.Get("response_type"))
}

func TestExtractCodexJWTExpiry(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"exp":1767225600}`))
	token := "e30." + payload + ".sig"
	expiry, ok := extractCodexJWTExpiry(token)
	require.True(t, ok)
	assert.Equal(t, time.Unix(1767225600, 0), expiry)
}

func TestCodexLoginErrorFromPage(t *testing.T) {
	assert.ErrorIs(t, codexLoginErrorFromPage("", "Incorrect email address or password.", false), ErrCodexLoginInvalidCredentials)
	assert.ErrorIs(t, codexLoginErrorFromPage("Incorrect code. Please try again.", "", true), ErrCodexLoginTOTPRejected)
	assert.ErrorIs(t, codexLoginErrorFromPage("Too many attempts", "", false), ErrCodexLoginFailed)
	assert.ErrorIs(t, codexLoginErrorFromPage("", "Your account has been deactivated.", false), ErrCodexLoginAccountBanned)
	assert.ErrorIs(t, codexLoginErrorFromPage("Access to your account has been restricted.", "", false), ErrCodexLoginAccountBanned)
	assert.NoError(t, codexLoginErrorFromPage("", "Check your authenticator app", false))
}

func TestCodexTOTPBoundaryWait(t *testing.T) {
	assert.Zero(t, codexTOTPBoundaryWait(time.Unix(30, 0)))
	assert.Equal(t, 2*time.Second+200*time.Millisecond, codexTOTPBoundaryWait(time.Unix(58, 0)))
}

func TestCodexLoginRejectsMalformedTOTPCode(t *testing.T) {
	_, err := LoginCodexAccount(context.Background(), CodexLoginInput{
		Email:    "user@example.com",
		Password: "password",
		TOTPCode: "12345",
	}, "")
	require.ErrorIs(t, err, ErrCodexLoginInvalidTOTPCode)
	_, err = LoginCodexAccount(context.Background(), CodexLoginInput{
		Email:    "user@example.com",
		Password: "password",
		TOTPCode: "12A456",
	}, "")
	require.ErrorIs(t, err, ErrCodexLoginInvalidTOTPCode)
}

func newCodexAuthTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	previous := model.DB
	model.DB = db
	t.Cleanup(func() {
		model.DB = previous
		require.NoError(t, sqlDB.Close())
	})
	require.NoError(t, db.AutoMigrate(&model.CodexAccount{}, &model.LoginEncryptionKey{}))
	require.NoError(t, model.InitPasswordEncryption())
	return db
}

func TestSaveCodexAccountLoginPersistsEncryptedCredentials(t *testing.T) {
	db := newCodexAuthTestDB(t)
	input := CodexLoginInput{
		Email:      "User@Example.com",
		Password:   "correct horse battery staple",
		TOTPSecret: "abcd efgh-ijkl mnop",
	}
	account, err := SaveCodexAccountLogin(input, &CodexOAuthKey{
		AccessToken:  "access-token-1",
		RefreshToken: "refresh-token-1",
		AccountID:    "account-1",
		Email:        "User@Example.com",
		Type:         "codex",
	}, "")
	require.NoError(t, err)
	require.Positive(t, account.Id)
	assert.Equal(t, "user@example.com", account.Email)
	assert.Equal(t, model.CodexAuthStatusActive, account.AuthStatus)
	assert.NotContains(t, account.PasswordCiphertext, input.Password)
	assert.NotContains(t, account.TOTPSecretCiphertext, "ABCDEFGHIJKLMNOP")

	password, err := common.DecryptServerSecret(codexPasswordSecretDomain, account.PasswordCiphertext)
	require.NoError(t, err)
	assert.Equal(t, input.Password, password)
	totpSecret, err := common.DecryptServerSecret(codexTOTPSecretDomain, account.TOTPSecretCiphertext)
	require.NoError(t, err)
	assert.Equal(t, "ABCDEFGHIJKLMNOP", totpSecret)

	firstPasswordCiphertext := account.PasswordCiphertext
	updated, err := SaveCodexAccountLogin(CodexLoginInput{
		Email:    "user@example.com",
		Password: "new password",
	}, &CodexOAuthKey{
		AccessToken:  "access-token-2",
		RefreshToken: "refresh-token-2",
		AccountID:    "account-1",
		Email:        "user@example.com",
		Type:         "codex",
	}, "")
	require.NoError(t, err)
	assert.Equal(t, account.Id, updated.Id)
	assert.NotEqual(t, firstPasswordCiphertext, updated.PasswordCiphertext)
	assert.Equal(t, account.TOTPSecretCiphertext, updated.TOTPSecretCiphertext)
	var count int64
	require.NoError(t, db.Model(&model.CodexAccount{}).Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

func TestSaveCodexAccountLoginDoesNotPersistOneTimeTOTPCode(t *testing.T) {
	newCodexAuthTestDB(t)
	account, err := SaveCodexAccountLogin(CodexLoginInput{
		Email:    "user@example.com",
		Password: "stored-password",
		TOTPCode: "123456",
	}, &CodexOAuthKey{
		AccessToken:  "access-token",
		RefreshToken: "refresh-token",
		AccountID:    "account-1",
		Email:        "user@example.com",
	}, "")
	require.NoError(t, err)
	t.Cleanup(func() { ClearPoolAccountCooldown(account.Id) })
	assert.Empty(t, account.TOTPSecretCiphertext)
}

func TestReloginCodexAccountRecoversCredential(t *testing.T) {
	db := newCodexAuthTestDB(t)
	account, err := SaveCodexAccountLogin(CodexLoginInput{
		Email:      "user@example.com",
		Password:   "stored-password",
		TOTPSecret: "abcd efgh-ijkl mnop",
	}, &CodexOAuthKey{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		AccountID:    "account-1",
		Email:        "user@example.com",
	}, "")
	require.NoError(t, err)
	MarkPoolAccountCooldown(account.Id, time.Hour)
	t.Cleanup(func() { ClearPoolAccountCooldown(account.Id) })

	var loginInput CodexLoginInput
	reloginCodexAccount(context.Background(), account.Id, func(_ context.Context, input CodexLoginInput, _ string) (*CodexOAuthKey, error) {
		loginInput = input
		return &CodexOAuthKey{
			AccessToken:  "new-access",
			RefreshToken: "new-refresh",
			AccountID:    "account-1",
			Email:        input.Email,
		}, nil
	})

	assert.Equal(t, "user@example.com", loginInput.Email)
	assert.Equal(t, "stored-password", loginInput.Password)
	assert.Equal(t, "ABCDEFGHIJKLMNOP", loginInput.TOTPSecret)
	var stored model.CodexAccount
	require.NoError(t, db.First(&stored, account.Id).Error)
	assert.Equal(t, model.CodexAuthStatusActive, stored.AuthStatus)
	assert.Contains(t, stored.Key, "new-access")
	assert.NotContains(t, stored.Key, "old-access")
	assert.False(t, poolAccountCoolingDown(account.Id, time.Now()))
}

func TestReloginCodexAccountMarksActionRequired(t *testing.T) {
	for _, tc := range []struct {
		name       string
		loginErr   error
		noPassword bool
		wantStatus string
	}{
		{name: "email verification", loginErr: ErrCodexLoginVerificationRequired, wantStatus: model.CodexAuthStatusEmailVerificationNeeded},
		{name: "banned account", loginErr: ErrCodexLoginAccountBanned, wantStatus: model.CodexAuthStatusBanned},
		{name: "stored login has no TOTP secret", loginErr: ErrCodexLoginTOTPRequired, wantStatus: model.CodexAuthStatusReauthRequired},
		{name: "rejected credentials", loginErr: ErrCodexLoginInvalidCredentials, wantStatus: model.CodexAuthStatusLoginFailed},
		{name: "missing stored credentials", noPassword: true, wantStatus: model.CodexAuthStatusReauthRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newCodexAuthTestDB(t)
			account := &model.CodexAccount{
				Name:       "account",
				Email:      "user@example.com",
				Key:        `{"access_token":"old","account_id":"account-1"}`,
				Status:     common.ChannelStatusEnabled,
				AuthStatus: model.CodexAuthStatusReloginPending,
			}
			if !tc.noPassword {
				saved, err := SaveCodexAccountLogin(CodexLoginInput{
					Email:    "user@example.com",
					Password: "stored-password",
				}, &CodexOAuthKey{
					AccessToken:  "old",
					RefreshToken: "refresh",
					AccountID:    "account-1",
					Email:        "user@example.com",
				}, "")
				require.NoError(t, err)
				account = saved
			} else {
				require.NoError(t, db.Create(account).Error)
			}
			t.Cleanup(func() { ClearPoolAccountCooldown(account.Id) })

			reloginCodexAccount(context.Background(), account.Id, func(context.Context, CodexLoginInput, string) (*CodexOAuthKey, error) {
				return nil, tc.loginErr
			})

			var stored model.CodexAccount
			require.NoError(t, db.First(&stored, account.Id).Error)
			assert.Equal(t, tc.wantStatus, stored.AuthStatus)
			assert.True(t, poolAccountCoolingDown(account.Id, time.Now()))
		})
	}
}

func TestProcessChannelErrorStartsCodexAccountReloginOnUnauthorized(t *testing.T) {
	db := newCodexAuthTestDB(t)
	account, err := SaveCodexAccountLogin(CodexLoginInput{
		Email:    "user@example.com",
		Password: "stored-password",
	}, &CodexOAuthKey{
		AccessToken:  "old-access",
		RefreshToken: "old-refresh",
		AccountID:    "account-1",
		Email:        "user@example.com",
	}, "")
	require.NoError(t, err)
	t.Cleanup(func() { ClearPoolAccountCooldown(account.Id) })

	started := make(chan int, 1)
	previousRunner := codexAccountReloginRunner
	codexAccountReloginRunner = func(_ context.Context, accountID int) {
		started <- accountID
	}
	t.Cleanup(func() { codexAccountReloginRunner = previousRunner })

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set("pool_account_id", account.Id)
	c.Set("auto_ban", false)
	apiErr := types.NewOpenAIError(
		errors.New("Encountered invalidated oauth token for user, failing request"),
		types.ErrorCodeBadResponseStatusCode,
		http.StatusUnauthorized,
	)
	ProcessChannelError(c, types.ChannelError{
		ChannelId:   66,
		ChannelType: constant.ChannelTypeAccountPool,
		ChannelName: "Codex pool",
	}, apiErr, nil)

	select {
	case accountID := <-started:
		assert.Equal(t, account.Id, accountID)
	case <-time.After(2 * time.Second):
		t.Fatal("automatic re-login was not started")
	}
	var stored model.CodexAccount
	require.NoError(t, db.First(&stored, account.Id).Error)
	assert.Equal(t, model.CodexAuthStatusReloginPending, stored.AuthStatus)
	assert.True(t, poolAccountCoolingDown(account.Id, time.Now()))
}

func TestRefreshCodexOAuthTokenClassifiesInvalidatedSession(t *testing.T) {
	for _, tc := range []struct {
		name       string
		statusCode int
		wantErr    error
	}{
		{
			name:       "invalidated refresh token",
			statusCode: http.StatusBadRequest,
			wantErr:    ErrCodexOAuthRefreshInvalidated,
		},
		{
			name:       "temporary upstream failure",
			statusCode: http.StatusInternalServerError,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.statusCode)
				_, _ = w.Write([]byte(`{"error":{"message":"Your session has ended. Please log in again.","type":"invalid_request_error","code":"refresh_token_invalidated"}}`))
			}))
			defer server.Close()

			_, err := refreshCodexOAuthToken(context.Background(), server.Client(), server.URL, "client", "refresh-token")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else {
				require.Error(t, err)
				assert.NotErrorIs(t, err, ErrCodexOAuthRefreshInvalidated)
			}
		})
	}
}
