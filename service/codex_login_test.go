package service

import (
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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
	assert.NoError(t, codexLoginErrorFromPage("", "Check your authenticator app", false))
}

func TestCodexTOTPBoundaryWait(t *testing.T) {
	assert.Zero(t, codexTOTPBoundaryWait(time.Unix(30, 0)))
	assert.Equal(t, 2*time.Second+200*time.Millisecond, codexTOTPBoundaryWait(time.Unix(58, 0)))
}
