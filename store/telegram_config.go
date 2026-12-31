package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TelegramConfig stores the Telegram bot binding (single row, always ID=1)
type TelegramConfig struct {
	ID            uint      `gorm:"primaryKey"`
	BotToken      string    `gorm:"column:bot_token"`
	ChatID        int64     `gorm:"column:chat_id"`
	Username      string    `gorm:"column:username"` // @username for display
	BoundSenderID *int64    `gorm:"column:bound_sender_id"`
	BoundNonce    string    `gorm:"column:bound_nonce;not null;default:''"`
	BoundAt       time.Time `gorm:"column:bound_at"`
	ModelID       string    `gorm:"column:model_id;default:''"` // AI model used for Telegram replies
	Language      string    `gorm:"column:language;default:''"` // "zh" or "en"; empty = not chosen yet
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// String returns a safe string representation of TelegramConfig with the token masked.
func (tc TelegramConfig) String() string {
	token := "***"
	if tc.BotToken == "" {
		token = "<not set>"
	}
	return fmt.Sprintf("TelegramConfig{ID:%d, ChatID:%d, Username:%q, BotToken:%s, BoundAt:%v}",
		tc.ID, tc.ChatID, tc.Username, token, tc.BoundAt)
}

const (
	BindTokenTTL        = 120 * time.Second
	BindTokenTTLSeconds = 120
)

var (
	ErrBindTokenInvalid       = errors.New("invalid telegram bind token")
	ErrBindTokenExpired       = errors.New("telegram bind token expired")
	ErrTelegramOtherChatBound = errors.New("telegram already bound to another chat")
)

type bindTokenEntry struct {
	userID    string
	epoch     uint64
	expiresAt time.Time
}

// TelegramConfigStore defines the interface for Telegram bot binding operations
type TelegramConfigStore interface {
	Get() (*TelegramConfig, error) // Get current config (may not exist)
	GetContext(ctx context.Context) (*TelegramConfig, error)
	SaveToken(botToken string) error              // Save bot token only (Web UI sets this)
	Save(botToken, modelID string) error          // Save bot token + selected AI model
	BindUser(chatID int64, username string) error // Legacy direct private bind helper
	BackfillBoundSender(chatID, senderID int64) (bool, error)
	IssueBindToken(userID string) (string, time.Time, error)
	ConsumeBindToken(rawToken, userID string, chatID, senderID int64, username string) error
	SetBindTokenNowFunc(fn func() time.Time)
	IsBound() (bool, error)         // Check if any user is bound
	GetBoundChatID() (int64, error) // Get bound chat ID (0 if not bound)
	Unbind() error                  // Remove binding
	SetLanguage(lang string) error  // Set UI language ("en" or "zh")
	GetLanguage() string            // Get UI language; returns "en" if not set
}

type telegramConfigStore struct {
	db            *gorm.DB
	mu            sync.RWMutex
	bindTokens    map[string]bindTokenEntry
	bindEpoch     uint64
	nowFn         func() time.Time
	lastBoundAtMs int64
}

// NewTelegramConfigStore creates a new TelegramConfigStore
func NewTelegramConfigStore(db *gorm.DB) TelegramConfigStore {
	return &telegramConfigStore{db: db, nowFn: time.Now, bindTokens: make(map[string]bindTokenEntry)}
}

func (s *telegramConfigStore) initTables() error {
	return s.db.AutoMigrate(&TelegramConfig{})
}

func (s *telegramConfigStore) Get() (*TelegramConfig, error) {
	return s.GetContext(context.Background())
}

func (s *telegramConfigStore) GetContext(ctx context.Context) (*TelegramConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg TelegramConfig
	if err := s.db.WithContext(ctx).First(&cfg, 1).Error; err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (s *telegramConfigStore) SetBindTokenNowFunc(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		s.nowFn = time.Now
		return
	}
	s.nowFn = fn
}

func (s *telegramConfigStore) BackfillBoundSender(chatID, senderID int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg TelegramConfig
	if err := s.db.First(&cfg, 1).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if cfg.BoundSenderID != nil {
		return *cfg.BoundSenderID == senderID, nil
	}
	if chatID <= 0 || cfg.ChatID == 0 || cfg.ChatID != chatID || senderID != chatID {
		return false, nil
	}
	nonce, err := newBoundNonce()
	if err != nil {
		return false, err
	}
	res := s.db.Model(&TelegramConfig{}).
		Where("id = 1 AND bound_sender_id IS NULL AND chat_id = ?", chatID).
		Updates(map[string]any{"bound_sender_id": senderID, "bound_nonce": nonce, "updated_at": time.Now().UTC()})
	if res.Error != nil {
		return false, res.Error
	}
	var after TelegramConfig
	if err := s.db.First(&after, 1).Error; err != nil {
		return false, err
	}
	return after.BoundSenderID != nil && *after.BoundSenderID == senderID, nil
}

func (s *telegramConfigStore) IssueBindToken(userID string) (string, time.Time, error) {
	uid := strings.TrimSpace(userID)
	if uid == "" {
		return "", time.Time{}, ErrBindTokenInvalid
	}
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", time.Time{}, err
	}
	raw := hex.EncodeToString(buf[:])
	sum := sha256.Sum256(buf[:])
	key := hex.EncodeToString(sum[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowFn().UTC()
	for k, entry := range s.bindTokens {
		if !now.Before(entry.expiresAt) || entry.epoch != s.bindEpoch {
			delete(s.bindTokens, k)
		}
	}
	if s.bindTokens == nil {
		s.bindTokens = make(map[string]bindTokenEntry)
	}
	expiresAt := now.Add(BindTokenTTL)
	s.bindTokens[key] = bindTokenEntry{userID: uid, epoch: s.bindEpoch, expiresAt: expiresAt}
	return raw, expiresAt, nil
}

func (s *telegramConfigStore) ConsumeBindToken(rawToken, userID string, chatID, senderID int64, username string) error {
	rawToken = strings.TrimSpace(rawToken)
	uid := strings.TrimSpace(userID)
	if rawToken == "" || chatID <= 0 || senderID <= 0 {
		return ErrBindTokenInvalid
	}
	rawBytes, err := hex.DecodeString(rawToken)
	if err != nil || len(rawBytes) == 0 {
		return ErrBindTokenInvalid
	}
	sum := sha256.Sum256(rawBytes)
	key := hex.EncodeToString(sum[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.nowFn().UTC()
	entry, ok := s.bindTokens[key]
	if !ok {
		return ErrBindTokenInvalid
	}
	if !now.Before(entry.expiresAt) {
		delete(s.bindTokens, key)
		return ErrBindTokenExpired
	}
	if entry.epoch != s.bindEpoch {
		return ErrBindTokenInvalid
	}
	if uid != "" && entry.userID != uid {
		delete(s.bindTokens, key)
		return ErrBindTokenInvalid
	}

	var cfg TelegramConfig
	err = s.db.First(&cfg, 1).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && cfg.ChatID != 0 && cfg.ChatID != chatID {
		delete(s.bindTokens, key)
		return ErrTelegramOtherChatBound
	}

	delete(s.bindTokens, key)
	nonce, err := newBoundNonce()
	if err != nil {
		return err
	}
	boundAt := s.nextBoundAtLocked(cfg.BoundAt)
	updates := map[string]any{
		"chat_id": chatID, "username": username, "bound_sender_id": senderID,
		"bound_at": boundAt, "bound_nonce": nonce, "updated_at": now,
	}
	if err := s.upsertRowLocked(updates); err != nil {
		return err
	}
	var after TelegramConfig
	if err := s.db.First(&after, 1).Error; err != nil {
		return err
	}
	if after.ChatID != chatID || after.BoundSenderID == nil || *after.BoundSenderID != senderID {
		return ErrBindTokenInvalid
	}
	return nil
}

func (s *telegramConfigStore) nextBoundAtLocked(prev time.Time) time.Time {
	ms := s.nowFn().UTC().UnixMilli()
	if !prev.IsZero() {
		if prevMs := prev.UTC().UnixMilli(); prevMs >= ms {
			ms = prevMs + 1
		}
	}
	if ms <= s.lastBoundAtMs {
		ms = s.lastBoundAtMs + 1
	}
	s.lastBoundAtMs = ms
	return time.UnixMilli(ms).UTC()
}

func (s *telegramConfigStore) upsertRowLocked(updates map[string]any) error {
	res := s.db.Model(&TelegramConfig{}).Where("id = 1").Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		return nil
	}
	if err := s.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&TelegramConfig{ID: 1}).Error; err != nil {
		return err
	}
	return s.db.Model(&TelegramConfig{}).Where("id = 1").Updates(updates).Error
}

func newBoundNonce() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

func (s *telegramConfigStore) SaveToken(botToken string) error {
	return s.Save(botToken, "")
}

func (s *telegramConfigStore) Save(botToken, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg TelegramConfig
	result := s.db.First(&cfg, 1)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	now := time.Now().UTC()
	if result.Error == nil && cfg.BotToken != botToken {
		s.bindEpoch++
		s.bindTokens = make(map[string]bindTokenEntry)
	}
	updates := map[string]any{"bot_token": botToken, "model_id": modelID, "updated_at": now}
	if err := s.upsertRowLocked(updates); err != nil {
		return err
	}
	return nil
}

func (s *telegramConfigStore) BindUser(chatID int64, username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var cfg TelegramConfig
	result := s.db.First(&cfg, 1)
	if result.Error != nil && !errors.Is(result.Error, gorm.ErrRecordNotFound) {
		return result.Error
	}
	now := time.Now().UTC()
	boundAt := s.nextBoundAtLocked(cfg.BoundAt)
	senderID := chatID
	nonce, err := newBoundNonce()
	if err != nil {
		return err
	}
	return s.upsertRowLocked(map[string]any{
		"chat_id": chatID, "username": username, "bound_sender_id": senderID,
		"bound_at": boundAt, "bound_nonce": nonce, "updated_at": now,
	})
}

func (s *telegramConfigStore) IsBound() (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg TelegramConfig
	if err := s.db.First(&cfg, 1).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	return cfg.ChatID != 0, nil
}

func (s *telegramConfigStore) GetBoundChatID() (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg TelegramConfig
	if err := s.db.First(&cfg, 1).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, nil
		}
		return 0, err
	}
	return cfg.ChatID, nil
}

func (s *telegramConfigStore) Unbind() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var prev TelegramConfig
	if err := s.db.First(&prev, 1).Error; err == nil && !prev.BoundAt.IsZero() {
		if prevMs := prev.BoundAt.UTC().UnixMilli(); prevMs > s.lastBoundAtMs {
			s.lastBoundAtMs = prevMs
		}
	}
	s.bindEpoch++
	s.bindTokens = make(map[string]bindTokenEntry)
	return s.db.Model(&TelegramConfig{}).Where("id = 1").Updates(map[string]interface{}{
		"chat_id": 0, "username": "", "bound_sender_id": nil,
		"bound_at": time.Time{}, "bound_nonce": "", "updated_at": time.Now().UTC(),
	}).Error
}

func (s *telegramConfigStore) SetLanguage(lang string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.upsertRowLocked(map[string]any{"language": lang, "updated_at": time.Now().UTC()})
}

func (s *telegramConfigStore) GetLanguage() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var cfg TelegramConfig
	if err := s.db.First(&cfg, 1).Error; err != nil {
		return "en" // default: English
	}
	if cfg.Language == "" {
		return "en"
	}
	return cfg.Language
}
