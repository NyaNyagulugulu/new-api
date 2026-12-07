package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var contentAuditReadyDB atomic.Pointer[gorm.DB]

// ContentAuditLog is the searchable metadata index for retained relay
// request/response payloads. Payload bodies live in files owned by the
// deployment, never in the primary database.
type ContentAuditLog struct {
	Id                  int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	EventId             string `json:"event_id" gorm:"type:varchar(64);uniqueIndex"`
	SessionId           string `json:"session_id" gorm:"type:varchar(128);index"`
	RequestId           string `json:"request_id" gorm:"type:varchar(128);index"`
	UserId              int    `json:"user_id" gorm:"index:idx_content_audit_user_time,priority:1"`
	Username            string `json:"username" gorm:"type:varchar(64);index"`
	TokenId             int    `json:"token_id" gorm:"index"`
	TokenName           string `json:"token_name" gorm:"type:varchar(128)"`
	ChannelId           int    `json:"channel_id" gorm:"index"`
	ChannelName         string `json:"channel_name" gorm:"type:varchar(255)"`
	CreatedAt           int64  `json:"created_at" gorm:"type:bigint;index;index:idx_content_audit_user_time,priority:2;index:idx_content_audit_kind_time,priority:2"`
	ExpiresAt           int64  `json:"expires_at" gorm:"type:bigint;index"`
	Method              string `json:"method" gorm:"type:varchar(16)"`
	Path                string `json:"path" gorm:"type:varchar(1024)"`
	Kind                string `json:"kind" gorm:"type:varchar(32);index:idx_content_audit_kind_time,priority:1"`
	ModelName           string `json:"model_name" gorm:"type:varchar(255);index"`
	GroupName           string `json:"group" gorm:"column:group_name;type:varchar(64)"`
	Ip                  string `json:"ip" gorm:"type:varchar(64)"`
	UserAgent           string `json:"user_agent" gorm:"type:varchar(512)"`
	StatusCode          int    `json:"status_code"`
	Success             bool   `json:"success" gorm:"index"`
	IsStream            bool   `json:"is_stream"`
	RequestContentType  string `json:"request_content_type" gorm:"type:varchar(255)"`
	ResponseContentType string `json:"response_content_type" gorm:"type:varchar(255)"`
	RequestSize         int64  `json:"request_size"`
	ResponseSize        int64  `json:"response_size"`
	RequestSHA256       string `json:"request_sha256" gorm:"type:varchar(64)"`
	ResponseSHA256      string `json:"response_sha256" gorm:"type:varchar(64)"`
	WebSocketSize       int64  `json:"websocket_size"`
	WebSocketSHA256     string `json:"websocket_sha256" gorm:"type:varchar(64)"`
	RequestPreview      string `json:"-" gorm:"type:text"`
	ResponsePreview     string `json:"-" gorm:"type:text"`
	RequestFile         string `json:"-" gorm:"type:varchar(512)"`
	ResponseFile        string `json:"-" gorm:"type:varchar(512)"`
	WebSocketFile       string `json:"-" gorm:"type:varchar(512)"`
	NodeName            string `json:"node_name" gorm:"type:varchar(255)"`
	HasRequest          bool   `json:"has_request" gorm:"-"`
	HasResponse         bool   `json:"has_response" gorm:"-"`
	HasWebSocket        bool   `json:"has_websocket" gorm:"-"`
}

// ContentAuditSession groups the relay requests that belong to one client
// conversation. The retention clock is refreshed by every new request so a
// session expires 30 days after its last activity.
type ContentAuditSession struct {
	SessionId      string `json:"session_id" gorm:"primaryKey;type:varchar(128)"`
	UserId         int    `json:"user_id" gorm:"index:idx_content_audit_sessions_user_time,priority:1"`
	Username       string `json:"username" gorm:"type:varchar(64);index"`
	TokenId        int    `json:"token_id"`
	TokenName      string `json:"token_name" gorm:"type:varchar(128)"`
	ChannelId      int    `json:"channel_id"`
	ChannelName    string `json:"channel_name" gorm:"type:varchar(255)"`
	ModelName      string `json:"model_name" gorm:"type:varchar(255);index"`
	Kind           string `json:"kind" gorm:"type:varchar(32);index"`
	Title          string `json:"title" gorm:"type:varchar(255)"`
	StartedAt      int64  `json:"started_at" gorm:"type:bigint;index"`
	LastActivityAt int64  `json:"last_activity_at" gorm:"type:bigint;index:idx_content_audit_sessions_user_time,priority:2"`
	ExpiresAt      int64  `json:"expires_at" gorm:"type:bigint;index"`
	RequestCount   int    `json:"request_count"`
	MessageCount   int    `json:"message_count"`
	NodeName       string `json:"node_name" gorm:"type:varchar(255)"`
	MatchSnippet   string `json:"match_snippet,omitempty" gorm:"-"`
	MatchCount     int    `json:"match_count,omitempty" gorm:"-"`
}

// ContentAuditMessage is the extracted, searchable text of one request or
// response turn. Binary payloads stay in the retained files and are never
// duplicated here.
type ContentAuditMessage struct {
	Id        int64    `json:"id" gorm:"primaryKey;autoIncrement"`
	SessionId string   `json:"session_id" gorm:"type:varchar(128);index:idx_content_audit_messages_session_id,priority:1"`
	EventId   string   `json:"event_id" gorm:"type:varchar(64);index"`
	UserId    int      `json:"user_id" gorm:"index"`
	Role      string   `json:"role" gorm:"type:varchar(32)"`
	Name      string   `json:"name,omitempty" gorm:"type:varchar(128)"`
	Body      LongText `json:"text" gorm:"column:body"`
	Reasoning LongText `json:"reasoning,omitempty"`
	CreatedAt int64    `json:"created_at" gorm:"type:bigint;index"`
}

type ContentAuditMessageInput struct {
	Role      string
	Name      string
	Body      string
	Reasoning string
}

type ContentAuditFilter struct {
	UserId         int
	Username       string
	ModelName      string
	Kind           string
	RequestId      string
	Ip             string
	Query          string
	StartTimestamp int64
	EndTimestamp   int64
	Success        *bool
}

type ContentAuditSessionFilter struct {
	UserId         int
	Username       string
	ModelName      string
	Kind           string
	Query          string
	StartTimestamp int64
	EndTimestamp   int64
}

func contentAuditAvailability(entry *ContentAuditLog) {
	if entry == nil {
		return
	}
	entry.HasRequest = entry.RequestFile != ""
	entry.HasResponse = entry.ResponseFile != ""
	entry.HasWebSocket = entry.WebSocketFile != ""
}

func (f ContentAuditFilter) apply(tx *gorm.DB) (*gorm.DB, error) {
	if f.UserId > 0 {
		tx = tx.Where("user_id = ?", f.UserId)
	}
	if f.Username != "" {
		tx = tx.Where("username = ?", f.Username)
	}
	if f.ModelName != "" {
		tx = tx.Where("model_name = ?", f.ModelName)
	}
	if f.Kind != "" {
		tx = tx.Where("kind = ?", f.Kind)
	}
	if f.RequestId != "" {
		tx = tx.Where("request_id = ?", f.RequestId)
	}
	if f.Ip != "" {
		tx = tx.Where("ip = ?", f.Ip)
	}
	if f.StartTimestamp > 0 {
		tx = tx.Where("created_at >= ?", f.StartTimestamp)
	}
	if f.EndTimestamp > 0 {
		tx = tx.Where("created_at <= ?", f.EndTimestamp)
	}
	if f.Success != nil {
		tx = tx.Where("success = ?", *f.Success)
	}
	if f.Query != "" {
		pattern, err := contentAuditKeywordPattern(f.Query)
		if err != nil {
			return nil, err
		}
		tx = tx.Where(
			"(LOWER(request_preview) LIKE ? ESCAPE '!' OR LOWER(response_preview) LIKE ? ESCAPE '!')",
			pattern,
			pattern,
		)
	}
	return tx, nil
}

func contentAuditKeywordPattern(query string) (string, error) {
	keyword := strings.TrimSpace(query)
	if utf8.RuneCountInString(keyword) < 2 {
		return "", common.NewMessage("Fuzzy search keywords must be at least 2 characters long")
	}
	keyword = strings.ToLower(keyword)
	keyword = strings.ReplaceAll(keyword, "!", "!!")
	keyword = strings.ReplaceAll(keyword, "%", "!%")
	keyword = strings.ReplaceAll(keyword, "_", "!_")
	return "%" + keyword + "%", nil
}

func contentAuditSessionTitle(messages []ContentAuditMessageInput, entry *ContentAuditLog) string {
	if strings.HasSuffix(entry.SessionId, "_aux_title_generation") {
		return "Title generation"
	}
	for _, message := range messages {
		if message.Role != "user" || !contentAuditMeaningfulTitle(message.Body) {
			continue
		}
		title := strings.Join(strings.Fields(message.Body), " ")
		return contentAuditTruncateRunes(title, 80)
	}
	for _, message := range messages {
		if message.Role != "assistant" || !contentAuditMeaningfulTitle(message.Body) {
			continue
		}
		title := strings.Join(strings.Fields(message.Body), " ")
		return contentAuditTruncateRunes(title, 80)
	}
	fallback := strings.TrimSpace(entry.Username)
	if fallback == "" {
		fallback = strings.TrimSpace(entry.ModelName)
	}
	if fallback == "" {
		fallback = entry.Path
	}
	return contentAuditTruncateRunes(fallback, 80)
}

func contentAuditMeaningfulTitle(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{
		"<system-reminder",
		"background subagent",
		"agent tasks sent a message",
		"time sampled while preparing",
		"the working directory changed",
		"this is an automatically generated checkpoint",
		"the following information describes your current session",
		"a skill is a reusable set",
		"browser time zone for this request",
		"generate a summary of our previous conversation history",
		"you are an ai agent",
		"[tool:",
		"chunk id:",
		"wall time:",
		"process exited with code",
		"exit code:",
		"original token count",
		"> task",
		"build successful",
		"output:",
	} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		return false
	}
	if strings.Contains(lower, "<system_reminder") || strings.Contains(lower, "<system-reminder") {
		return false
	}
	return strings.Count(trimmed, "\"") <= 8
}

func contentAuditTruncateRunes(value string, limit int) string {
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func contentAuditTrimText(value string) string {
	if value == "" {
		return ""
	}
	return strings.TrimSpace(value)
}

func contentAuditFallbackSessionId(entry *ContentAuditLog) string {
	if entry.RequestId != "" {
		return contentAuditScopeSessionId(entry, entry.RequestId)
	}
	if entry.EventId != "" {
		return contentAuditScopeSessionId(entry, entry.EventId)
	}
	return ""
}

func contentAuditScopeSessionId(entry *ContentAuditLog, rawSessionId string) string {
	scoped := fmt.Sprintf("u%d_t%d_%s", entry.UserId, entry.TokenId, rawSessionId)
	if len(scoped) <= 128 {
		return scoped
	}
	sum := sha256.Sum256([]byte(scoped))
	return "sha256_" + hex.EncodeToString(sum[:])
}

func CreateContentAuditLog(entry *ContentAuditLog) error {
	return CreateContentAuditRecord(entry, nil)
}

func CreateContentAuditRecord(entry *ContentAuditLog, messages []ContentAuditMessageInput) error {
	if !ContentAuditReady() {
		return gorm.ErrInvalidDB
	}
	if entry.CreatedAt == 0 {
		entry.CreatedAt = common.GetTimestamp()
	}
	if entry.SessionId == "" {
		entry.SessionId = contentAuditFallbackSessionId(entry)
	}
	if entry.SessionId == "" {
		return fmt.Errorf("content audit session id is required")
	}
	if entry.ExpiresAt == 0 {
		entry.ExpiresAt = entry.CreatedAt + common.ContentAuditRetentionSeconds()
	}
	title := contentAuditSessionTitle(messages, entry)
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(entry).Error; err != nil {
			return err
		}
		rows := make([]*ContentAuditMessage, 0, len(messages))
		for _, message := range messages {
			body := contentAuditTrimText(message.Body)
			reasoning := contentAuditTrimText(message.Reasoning)
			if body == "" && reasoning == "" {
				continue
			}
			rows = append(rows, &ContentAuditMessage{
				SessionId: entry.SessionId,
				EventId:   entry.EventId,
				UserId:    entry.UserId,
				Role:      message.Role,
				Name:      message.Name,
				Body:      LongText(body),
				Reasoning: LongText(reasoning),
				CreatedAt: entry.CreatedAt,
			})
		}
		if len(rows) > 0 {
			if err := tx.Create(&rows).Error; err != nil {
				return err
			}
		}
		session := &ContentAuditSession{
			SessionId:      entry.SessionId,
			UserId:         entry.UserId,
			Username:       entry.Username,
			TokenId:        entry.TokenId,
			TokenName:      entry.TokenName,
			ChannelId:      entry.ChannelId,
			ChannelName:    entry.ChannelName,
			ModelName:      entry.ModelName,
			Kind:           entry.Kind,
			Title:          title,
			StartedAt:      entry.CreatedAt,
			LastActivityAt: entry.CreatedAt,
			ExpiresAt:      entry.ExpiresAt,
			RequestCount:   1,
			MessageCount:   len(rows),
			NodeName:       entry.NodeName,
		}
		requestCountExpr := gorm.Expr("request_count + 1")
		messageCountExpr := gorm.Expr("message_count + ?", len(rows))
		if tx.Dialector.Name() == string(common.DatabaseTypePostgreSQL) {
			tableName := tx.NamingStrategy.TableName("ContentAuditSession")
			requestCountExpr = gorm.Expr(tableName + ".request_count + 1")
			messageCountExpr = gorm.Expr(tableName+".message_count + ?", len(rows))
		}
		err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "session_id"}},
			DoUpdates: clause.Assignments(map[string]any{
				"user_id":          entry.UserId,
				"username":         entry.Username,
				"token_id":         entry.TokenId,
				"token_name":       entry.TokenName,
				"channel_id":       entry.ChannelId,
				"channel_name":     entry.ChannelName,
				"model_name":       entry.ModelName,
				"kind":             entry.Kind,
				"last_activity_at": entry.CreatedAt,
				"expires_at":       entry.ExpiresAt,
				"request_count":    requestCountExpr,
				"message_count":    messageCountExpr,
				"node_name":        entry.NodeName,
			}),
		}).Create(session).Error
		if err != nil {
			return err
		}
		if title == "" {
			return nil
		}
		return tx.Model(&ContentAuditSession{}).
			Where("session_id = ? AND title = ''", entry.SessionId).
			Update("title", title).Error
	})
}

func GetContentAuditLogs(filter ContentAuditFilter, startIdx int, limit int) ([]*ContentAuditLog, int64, error) {
	query, err := filter.apply(DB.Model(&ContentAuditLog{}))
	if err != nil {
		return nil, 0, err
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	entries := make([]*ContentAuditLog, 0)
	if err := query.Order("created_at DESC").Order("id DESC").Offset(startIdx).Limit(limit).Find(&entries).Error; err != nil {
		return nil, 0, err
	}
	for _, entry := range entries {
		contentAuditAvailability(entry)
	}
	return entries, total, nil
}

func GetContentAuditSessions(filter ContentAuditSessionFilter, startIdx int, limit int) ([]*ContentAuditSession, int64, error) {
	query := DB.Model(&ContentAuditSession{}).
		Where("session_id NOT LIKE ?", "%aux_title_generation")
	if filter.UserId > 0 {
		query = query.Where("user_id = ?", filter.UserId)
	}
	if filter.Username != "" {
		query = query.Where("username = ?", filter.Username)
	}
	if filter.ModelName != "" {
		query = query.Where("model_name = ?", filter.ModelName)
	}
	if filter.Kind != "" {
		query = query.Where("kind = ?", filter.Kind)
	}
	if filter.StartTimestamp > 0 {
		query = query.Where("last_activity_at >= ?", filter.StartTimestamp)
	}
	if filter.EndTimestamp > 0 {
		query = query.Where("last_activity_at <= ?", filter.EndTimestamp)
	}
	var pattern string
	if filter.Query != "" {
		parsed, err := contentAuditKeywordPattern(filter.Query)
		if err != nil {
			return nil, 0, err
		}
		pattern = parsed
		matchingSessions := DB.Model(&ContentAuditMessage{}).
			Select("session_id").
			Where(
				"(LOWER(body) LIKE ? ESCAPE '!' OR LOWER(reasoning) LIKE ? ESCAPE '!' OR LOWER(name) LIKE ? ESCAPE '!')",
				pattern,
				pattern,
				pattern,
			)
		query = query.Where("session_id IN (?)", matchingSessions)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	sessions := make([]*ContentAuditSession, 0)
	if err := query.
		Order("last_activity_at DESC").
		Order("session_id ASC").
		Offset(startIdx).
		Limit(limit).
		Find(&sessions).Error; err != nil {
		return nil, 0, err
	}
	if pattern != "" && len(sessions) > 0 {
		if err := contentAuditAttachMatches(sessions, pattern, filter.Query); err != nil {
			return nil, 0, err
		}
	}
	return sessions, total, nil
}

type contentAuditMatchCountRow struct {
	SessionId string
	Total     int64
	FirstId   int64
}

func contentAuditAttachMatches(sessions []*ContentAuditSession, pattern, query string) error {
	ids := make([]string, 0, len(sessions))
	for _, session := range sessions {
		ids = append(ids, session.SessionId)
	}
	counts := make([]contentAuditMatchCountRow, 0, len(sessions))
	if err := DB.Model(&ContentAuditMessage{}).
		Select("session_id, COUNT(*) AS total, MIN(id) AS first_id").
		Where("session_id IN ?", ids).
		Where(
			"(LOWER(body) LIKE ? ESCAPE '!' OR LOWER(reasoning) LIKE ? ESCAPE '!' OR LOWER(name) LIKE ? ESCAPE '!')",
			pattern,
			pattern,
			pattern,
		).
		Group("session_id").
		Scan(&counts).Error; err != nil {
		return err
	}
	countBySession := make(map[string]int, len(counts))
	firstIds := make([]int64, 0, len(counts))
	for _, row := range counts {
		countBySession[row.SessionId] = int(row.Total)
		firstIds = append(firstIds, row.FirstId)
	}
	matches := make([]*ContentAuditMessage, 0, len(firstIds))
	if err := DB.Select("session_id", "body", "reasoning", "name").Where("id IN ?", firstIds).Find(&matches).Error; err != nil {
		return err
	}
	snippetBySession := make(map[string]string, len(ids))
	for _, message := range matches {
		if snippetBySession[message.SessionId] != "" {
			continue
		}
		snippet := contentAuditMatchSnippet(string(message.Body), query)
		if snippet == "" {
			snippet = contentAuditMatchSnippet(string(message.Reasoning), query)
		}
		if snippet == "" {
			snippet = contentAuditMatchSnippet(message.Name, query)
		}
		snippetBySession[message.SessionId] = snippet
	}
	for _, session := range sessions {
		session.MatchCount = countBySession[session.SessionId]
		session.MatchSnippet = snippetBySession[session.SessionId]
	}
	return nil
}

func contentAuditMatchSnippet(text, query string) string {
	query = strings.TrimSpace(query)
	if text == "" || query == "" {
		return ""
	}
	runes := []rune(text)
	lowerRunes := []rune(strings.ToLower(text))
	queryRunes := []rune(strings.ToLower(query))
	index := contentAuditRuneIndex(lowerRunes, queryRunes)
	if index < 0 {
		return ""
	}
	start := max(0, index-40)
	end := min(len(runes), index+len(queryRunes)+80)
	snippet := strings.Join(strings.Fields(string(runes[start:end])), " ")
	if start > 0 {
		snippet = "…" + snippet
	}
	if end < len(runes) {
		snippet += "…"
	}
	return snippet
}

func contentAuditRuneIndex(haystack, needle []rune) int {
	if len(needle) == 0 || len(needle) > len(haystack) {
		return -1
	}
	for i := 0; i <= len(haystack)-len(needle); i++ {
		matched := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				matched = false
				break
			}
		}
		if matched {
			return i
		}
	}
	return -1
}

func GetContentAuditLogByEventId(eventId string) (*ContentAuditLog, error) {
	var entry ContentAuditLog
	if err := DB.Where("event_id = ?", eventId).Take(&entry).Error; err != nil {
		return nil, err
	}
	contentAuditAvailability(&entry)
	return &entry, nil
}

func GetContentAuditSessionBySessionId(sessionId string) (*ContentAuditSession, error) {
	var session ContentAuditSession
	if err := DB.Where("session_id = ?", sessionId).Take(&session).Error; err != nil {
		return nil, err
	}
	return &session, nil
}

func GetContentAuditLogsBySessionIds(ctx context.Context, sessionIds []string) ([]*ContentAuditLog, error) {
	if len(sessionIds) == 0 {
		return nil, nil
	}
	entries := make([]*ContentAuditLog, 0)
	err := DB.WithContext(ctx).
		Where("session_id IN ?", sessionIds).
		Find(&entries).Error
	return entries, err
}

func GetContentAuditMessagePage(ctx context.Context, sessionId, keyword string, beforeTime, beforeId int64, limit int) ([]*ContentAuditMessage, bool, error) {
	query := DB.WithContext(ctx).Where("session_id = ?", sessionId)
	if keyword != "" {
		pattern, err := contentAuditKeywordPattern(keyword)
		if err != nil {
			return nil, false, err
		}
		query = query.Where("(LOWER(body) LIKE ? ESCAPE '!' OR LOWER(reasoning) LIKE ? ESCAPE '!' OR LOWER(name) LIKE ? ESCAPE '!')", pattern, pattern, pattern)
	}
	if beforeId > 0 {
		query = query.Where("(created_at < ? OR (created_at = ? AND id < ?))", beforeTime, beforeTime, beforeId)
	}
	limit = min(max(limit, 1), 20)
	messages := make([]*ContentAuditMessage, 0)
	if err := query.Order("created_at DESC, id DESC").Limit(limit + 1).Find(&messages).Error; err != nil {
		return nil, false, err
	}
	hasOlder := len(messages) > limit
	if hasOlder {
		messages = messages[:limit]
	}
	slices.Reverse(messages)
	return messages, hasOlder, nil
}

func GetExpiredContentAuditSessions(ctx context.Context, timestamp int64, limit int) ([]*ContentAuditSession, error) {
	if limit <= 0 {
		limit = 100
	}
	sessions := make([]*ContentAuditSession, 0, limit)
	err := DB.WithContext(ctx).
		Where("expires_at <= ?", timestamp).
		Order("expires_at ASC").
		Limit(limit).
		Find(&sessions).Error
	return sessions, err
}

func DeleteContentAuditSessions(ctx context.Context, sessionIds []string) (int64, error) {
	if len(sessionIds) == 0 {
		return 0, nil
	}
	var deleted int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("session_id IN ?", sessionIds).Delete(&ContentAuditMessage{}).Error; err != nil {
			return err
		}
		if err := tx.Where("session_id IN ?", sessionIds).Delete(&ContentAuditLog{}).Error; err != nil {
			return err
		}
		result := tx.Where("session_id IN ?", sessionIds).Delete(&ContentAuditSession{})
		deleted = result.RowsAffected
		return result.Error
	})
	return deleted, err
}

func GetExpiredContentAuditLogs(ctx context.Context, timestamp int64, limit int) ([]*ContentAuditLog, error) {
	if limit <= 0 {
		limit = 100
	}
	entries := make([]*ContentAuditLog, 0, limit)
	err := DB.WithContext(ctx).
		Where("expires_at <= ?", timestamp).
		Order("expires_at ASC").
		Limit(limit).
		Find(&entries).Error
	return entries, err
}

func DeleteContentAuditLogs(ctx context.Context, ids []int64) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	result := DB.WithContext(ctx).Where("id IN ?", ids).Delete(&ContentAuditLog{})
	return result.RowsAffected, result.Error
}

func MigrateContentAuditLogs() error {
	if err := DB.AutoMigrate(&ContentAuditLog{}, &ContentAuditSession{}, &ContentAuditMessage{}); err != nil {
		return err
	}
	MarkContentAuditReady()
	return nil
}

func MarkContentAuditReady() {
	contentAuditReadyDB.Store(DB)
}

func ContentAuditReady() bool {
	return DB != nil && contentAuditReadyDB.Load() == DB
}

// RefreshContentAuditReady lets a non-master node discover a table migrated by
// the master after this process started.
func RefreshContentAuditReady() bool {
	if ContentAuditReady() {
		return true
	}
	if DB == nil {
		return false
	}
	if !DB.Migrator().HasTable(&ContentAuditLog{}) ||
		!DB.Migrator().HasTable(&ContentAuditSession{}) ||
		!DB.Migrator().HasTable(&ContentAuditMessage{}) {
		return false
	}
	MarkContentAuditReady()
	return true
}
