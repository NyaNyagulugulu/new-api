package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	CodexVerifyKindEmail = "email"
	CodexVerifyKindTOTP  = "totp"

	codexVerifySubmitTimeout = 90 * time.Second
	codexVerifyStartTimeout  = 60 * time.Second
)

var (
	ErrCodexVerificationNotAvailable = errors.New("verification is not available for this account")
	ErrCodexVerificationCodeInvalid  = errors.New("invalid verification code")
	errCodexVerificationFinished     = errors.New("codex verification session finished")

	codexVerifySessionsMu sync.Mutex
	codexVerifySessions   = map[int]*codexVerifySession{}
)

// CodexVerifyOutcome is returned to the console after a verification code is
// submitted. Need is non-empty when the login advanced to another factor.
type CodexVerifyOutcome struct {
	Success bool
	Need    string
	Code    string
	Message string
}

type codexVerifySubmission struct {
	kind  string
	code  string
	reply chan CodexVerifyOutcome
	once  sync.Once
}

func (s *codexVerifySubmission) respond(outcome CodexVerifyOutcome) {
	s.once.Do(func() {
		s.reply <- outcome
	})
}

type codexVerifySession struct {
	accountID int

	submitMu     sync.Mutex
	mu           sync.Mutex
	kind         string
	currentSub   *codexVerifySubmission
	finishedFlag bool
	finishResult CodexVerifyOutcome

	submissions  chan *codexVerifySubmission
	stateChanged chan struct{}
	finished     chan struct{}
}

func newCodexVerifySession(accountID int) *codexVerifySession {
	return &codexVerifySession{
		accountID:    accountID,
		submissions:  make(chan *codexVerifySubmission, 4),
		stateChanged: make(chan struct{}, 1),
		finished:     make(chan struct{}),
	}
}

func registerCodexVerifySession(accountID int) *codexVerifySession {
	codexVerifySessionsMu.Lock()
	defer codexVerifySessionsMu.Unlock()
	if existing, ok := codexVerifySessions[accountID]; ok && !existing.isFinished() {
		return existing
	}
	session := newCodexVerifySession(accountID)
	codexVerifySessions[accountID] = session
	return session
}

func getCodexVerifySession(accountID int) *codexVerifySession {
	if accountID <= 0 {
		return nil
	}
	codexVerifySessionsMu.Lock()
	defer codexVerifySessionsMu.Unlock()
	return codexVerifySessions[accountID]
}

func removeCodexVerifySession(accountID int, session *codexVerifySession) {
	if accountID <= 0 || session == nil {
		return
	}
	codexVerifySessionsMu.Lock()
	if current, ok := codexVerifySessions[accountID]; ok && current == session {
		delete(codexVerifySessions, accountID)
	}
	codexVerifySessionsMu.Unlock()
}

func (s *codexVerifySession) isFinished() bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.finishedFlag
}

func (s *codexVerifySession) notifyStateChanged() {
	select {
	case s.stateChanged <- struct{}{}:
	default:
	}
}

func (s *codexVerifySession) waitingKind() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finishedFlag {
		return ""
	}
	return s.kind
}

func (s *codexVerifySession) finishOutcome() (CodexVerifyOutcome, bool) {
	if s == nil {
		return CodexVerifyOutcome{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.finishedFlag {
		return CodexVerifyOutcome{}, false
	}
	return s.finishResult, true
}

func (s *codexVerifySession) setKind(kind string) {
	s.mu.Lock()
	if s.finishedFlag {
		s.mu.Unlock()
		return
	}
	changed := s.kind != kind
	s.kind = kind
	s.mu.Unlock()
	if changed {
		markCodexVerificationStatus(s.accountID, kind)
		s.notifyStateChanged()
	}
}

func (s *codexVerifySession) wait(ctx context.Context, kind string) (*codexVerifySubmission, error) {
	if s == nil {
		return nil, ErrCodexVerificationNotAvailable
	}
	s.setKind(kind)
	for {
		select {
		case sub := <-s.submissions:
			if sub.kind != "" && sub.kind != kind {
				sub.respond(codexVerifyNeedOutcome(kind))
				continue
			}
			s.mu.Lock()
			if s.finishedFlag {
				result := s.finishResult
				s.mu.Unlock()
				sub.respond(result)
				return nil, errCodexVerificationFinished
			}
			s.currentSub = sub
			s.mu.Unlock()
			return sub, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.finished:
			return nil, errCodexVerificationFinished
		}
	}
}

func (s *codexVerifySession) reply(sub *codexVerifySubmission, outcome CodexVerifyOutcome) {
	if s == nil || sub == nil {
		return
	}
	s.mu.Lock()
	if s.currentSub == sub {
		s.currentSub = nil
	}
	s.mu.Unlock()
	sub.respond(outcome)
}

func (s *codexVerifySession) finish(outcome CodexVerifyOutcome) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.finishedFlag {
		s.mu.Unlock()
		return
	}
	s.finishedFlag = true
	s.finishResult = outcome
	current := s.currentSub
	s.currentSub = nil
	s.kind = ""
	s.mu.Unlock()

	if current != nil {
		current.respond(outcome)
	}
	close(s.finished)
	s.notifyStateChanged()
	removeCodexVerifySession(s.accountID, s)
}

func (s *codexVerifySession) submit(ctx context.Context, kind string, code string) (CodexVerifyOutcome, error) {
	if s == nil {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}
	s.submitMu.Lock()
	defer s.submitMu.Unlock()

	if outcome, done := s.finishOutcome(); done {
		return outcome, nil
	}
	sub := &codexVerifySubmission{kind: kind, code: code, reply: make(chan CodexVerifyOutcome, 1)}
	select {
	case s.submissions <- sub:
	case <-s.finished:
		if outcome, done := s.finishOutcome(); done {
			return outcome, nil
		}
		return CodexVerifyOutcome{Code: "codex_login_failed", Message: "Codex login failed. Please try again."}, nil
	case <-ctx.Done():
		return CodexVerifyOutcome{Code: "codex_verification_expired", Message: "Verification timed out. Please try again."}, nil
	}

	select {
	case outcome := <-sub.reply:
		return outcome, nil
	case <-s.finished:
		if outcome, done := s.finishOutcome(); done {
			return outcome, nil
		}
		return CodexVerifyOutcome{Code: "codex_login_failed", Message: "Codex login failed. Please try again."}, nil
	case <-ctx.Done():
		return CodexVerifyOutcome{Code: "codex_verification_expired", Message: "Verification timed out. Please try again."}, nil
	}
}

func (s *codexVerifySession) waitUntilReady(ctx context.Context) (CodexVerifyOutcome, error) {
	if s == nil {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}
	for {
		if outcome, done := s.finishOutcome(); done {
			return outcome, nil
		}
		if kind := s.waitingKind(); kind != "" {
			return codexVerifyNeedOutcome(kind), nil
		}
		select {
		case <-s.stateChanged:
		case <-s.finished:
		case <-ctx.Done():
			return CodexVerifyOutcome{Code: "codex_verification_expired", Message: "Verification timed out. Please try again."}, nil
		}
	}
}

func codexVerifyNeedOutcome(kind string) CodexVerifyOutcome {
	if kind == CodexVerifyKindEmail {
		return CodexVerifyOutcome{
			Need:    CodexVerifyKindEmail,
			Code:    "codex_verification_required",
			Message: "Enter the email verification code.",
		}
	}
	return CodexVerifyOutcome{
		Need:    CodexVerifyKindTOTP,
		Code:    "codex_totp_required",
		Message: "Enter the TOTP verification code.",
	}
}

func markCodexVerificationStatus(accountID int, kind string) {
	if accountID <= 0 {
		return
	}
	status := model.CodexAuthStatusTOTPVerificationNeeded
	if kind == CodexVerifyKindEmail {
		status = model.CodexAuthStatusEmailVerificationNeeded
	}
	if err := model.UpdateCodexAccount(accountID, map[string]any{
		"auth_status":       status,
		"auth_updated_time": time.Now().Unix(),
	}); err != nil {
		common.SysError(common.LogText("codex account verification: update account_id=%d status=%s failed: %v", accountID, status, err))
	}
}

func normalizeCodexVerifyKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case CodexVerifyKindEmail:
		return CodexVerifyKindEmail
	case CodexVerifyKindTOTP:
		return CodexVerifyKindTOTP
	default:
		return ""
	}
}

func validateCodexVerificationCode(kind string, code string) (string, error) {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > 32 {
		return "", ErrCodexVerificationCodeInvalid
	}
	switch kind {
	case CodexVerifyKindTOTP, CodexVerifyKindEmail:
		if len(code) != 6 {
			return "", ErrCodexVerificationCodeInvalid
		}
		for _, ch := range code {
			if ch < '0' || ch > '9' {
				return "", ErrCodexVerificationCodeInvalid
			}
		}
	default:
		return "", ErrCodexVerificationCodeInvalid
	}
	return code, nil
}

// CodexVerificationKindForAccount returns which one-time verification factor
// the account needs in the console. It never exposes credential material.
func CodexVerificationKindForAccount(account *model.CodexAccount) string {
	if account == nil {
		return ""
	}
	hasPassword := strings.TrimSpace(account.PasswordCiphertext) != ""
	hasTOTP := strings.TrimSpace(account.TOTPSecretCiphertext) != ""
	switch account.AuthStatus {
	case model.CodexAuthStatusEmailVerificationNeeded:
		return CodexVerifyKindEmail
	case model.CodexAuthStatusTOTPVerificationNeeded:
		return CodexVerifyKindTOTP
	case model.CodexAuthStatusReauthRequired,
		model.CodexAuthStatusLoginFailed:
		if hasPassword && !hasTOTP {
			return CodexVerifyKindTOTP
		}
	}
	return ""
}

func HasPendingCodexVerification(accountID int) bool {
	session := getCodexVerifySession(accountID)
	return session != nil && !session.isFinished()
}

// VerifyCodexAccount submits a one-time email or TOTP code. When a login is
// already waiting for a code, the code is handed to that live browser session.
// Otherwise a fresh login is started and pauses on the verification screen.
func VerifyCodexAccount(ctx context.Context, accountID int, kind string, code string) (CodexVerifyOutcome, error) {
	account, err := model.GetCodexAccountById(accountID)
	if err != nil {
		return CodexVerifyOutcome{}, err
	}
	if account.AuthStatus == model.CodexAuthStatusBanned {
		return CodexVerifyOutcome{Code: "codex_account_banned", Message: "This account has been banned or deactivated."}, nil
	}
	if account.Status == common.ChannelStatusManuallyDisabled {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}
	if strings.TrimSpace(account.PasswordCiphertext) == "" {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}

	kind = normalizeCodexVerifyKind(kind)
	if kind == "" {
		kind = CodexVerificationKindForAccount(account)
	}
	if kind == "" && strings.TrimSpace(account.TOTPSecretCiphertext) == "" {
		kind = CodexVerifyKindTOTP
	}
	if kind == "" {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}
	code, err = validateCodexVerificationCode(kind, code)
	if err != nil {
		return CodexVerifyOutcome{Code: "codex_invalid_verification_code", Message: "Enter a valid verification code."}, nil
	}

	ctx, cancel := context.WithTimeout(ctx, codexVerifySubmitTimeout)
	defer cancel()

	session := getCodexVerifySession(accountID)
	if session == nil {
		session, _ = startCodexAccountReloginWithSession(accountID, true)
	}
	if session == nil {
		// A relogin may just be starting; wait briefly for its session.
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) && session == nil {
			time.Sleep(100 * time.Millisecond)
			session = getCodexVerifySession(accountID)
		}
	}
	if session == nil {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}
	return session.submit(ctx, kind, code)
}

// StartCodexAccountVerification starts a fresh login and waits until the
// browser reaches an email or TOTP verification screen so the console can
// render the matching code input.
func StartCodexAccountVerification(ctx context.Context, accountID int) (CodexVerifyOutcome, error) {
	account, err := model.GetCodexAccountById(accountID)
	if err != nil {
		return CodexVerifyOutcome{}, err
	}
	if account.AuthStatus == model.CodexAuthStatusBanned || account.Status == common.ChannelStatusManuallyDisabled {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}
	if strings.TrimSpace(account.PasswordCiphertext) == "" {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}

	ctx, cancel := context.WithTimeout(ctx, codexVerifyStartTimeout)
	defer cancel()

	session := getCodexVerifySession(accountID)
	if session == nil {
		session, _ = startCodexAccountReloginWithSession(accountID, true)
	}
	if session == nil {
		return CodexVerifyOutcome{}, ErrCodexVerificationNotAvailable
	}
	return session.waitUntilReady(ctx)
}
