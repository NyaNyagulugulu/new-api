package model

import (
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"gorm.io/gorm"
)

const (
	CodexAuthStatusActive                  = "active"
	CodexAuthStatusReloginPending          = "relogin_pending"
	CodexAuthStatusReauthRequired          = "reauth_required"
	CodexAuthStatusLoginFailed             = "login_failed"
	CodexAuthStatusEmailVerificationNeeded = "email_verification_required"
	CodexAuthStatusTOTPVerificationNeeded  = "totp_verification_required"
	CodexAuthStatusBanned                  = "banned"
)

// CodexAccount is a pooled Codex credential. It has its own identity and does
// not occupy a row in the channels table.
type CodexAccount struct {
	Id                   int    `json:"id"`
	Name                 string `json:"name" gorm:"index"`
	Email                string `json:"email" gorm:"index"`
	Key                  string `json:"-" gorm:"type:text;not null"`
	PasswordCiphertext   string `json:"-" gorm:"type:text"`
	TOTPSecretCiphertext string `json:"-" gorm:"type:text"`
	AuthStatus           string `json:"auth_status" gorm:"type:varchar(64);index"`
	AuthUpdatedTime      int64  `json:"auth_updated_time" gorm:"bigint"`
	BaseURL              string `json:"base_url" gorm:"type:varchar(255)"`
	Models               string `json:"models" gorm:"type:text"`
	Group                string `json:"group" gorm:"type:varchar(64);index"`
	PoolGroup            string `json:"pool_group" gorm:"type:varchar(64);index"`
	Proxy                string `json:"proxy" gorm:"type:varchar(255)"`
	Status               int    `json:"status" gorm:"index"`
	Priority             int64  `json:"priority" gorm:"bigint"`
	Weight               uint   `json:"weight" gorm:"bigint"`
	TestModel            string `json:"test_model" gorm:"type:varchar(128)"`
	DisabledReason       string `json:"disabled_reason" gorm:"type:varchar(255)"`
	CreatedTime          int64  `json:"created_time" gorm:"bigint"`
	UpdatedTime          int64  `json:"updated_time" gorm:"bigint"`
}

func (a *CodexAccount) GetModels() []string {
	if strings.TrimSpace(a.Models) == "" {
		return []string{}
	}
	raw := strings.Split(strings.Trim(a.Models, ","), ",")
	models := make([]string, 0, len(raw))
	for _, item := range raw {
		if modelName := strings.TrimSpace(item); modelName != "" {
			models = append(models, modelName)
		}
	}
	return models
}

func (a *CodexAccount) GetBaseURL() string {
	if baseURL := strings.TrimSpace(a.BaseURL); baseURL != "" {
		return baseURL
	}
	return constant.GetChannelBaseURL(constant.ChannelTypeCodex)
}

func (a *CodexAccount) GetPriority() int64 {
	return a.Priority
}

func (a *CodexAccount) GetWeight() uint {
	return a.Weight
}

func (a *CodexAccount) AuthUsable() bool {
	return a.AuthStatus == "" || a.AuthStatus == CodexAuthStatusActive
}

func (a *CodexAccount) Insert() error {
	now := time.Now().Unix()
	if a.CreatedTime == 0 {
		a.CreatedTime = now
	}
	a.UpdatedTime = now
	return DB.Create(a).Error
}

func GetCodexAccountById(id int) (*CodexAccount, error) {
	if id <= 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var account CodexAccount
	if err := DB.First(&account, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &account, nil
}

func GetCodexAccountByEmail(email string) (*CodexAccount, error) {
	normalized := strings.ToLower(strings.TrimSpace(email))
	if normalized == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var account CodexAccount
	if err := DB.Where("LOWER(email) = ?", normalized).Order("id ASC").First(&account).Error; err != nil {
		return nil, err
	}
	return &account, nil
}

func UpdateCodexAccount(id int, fields map[string]any) error {
	if id <= 0 {
		return errors.New("invalid Codex account ID")
	}
	if fields == nil {
		fields = map[string]any{}
	}
	fields["updated_time"] = time.Now().Unix()
	return DB.Model(&CodexAccount{}).Where("id = ?", id).Updates(fields).Error
}

func DeleteCodexAccountById(id int) error {
	if id <= 0 {
		return errors.New("invalid Codex account ID")
	}
	return DB.Delete(&CodexAccount{}, id).Error
}
