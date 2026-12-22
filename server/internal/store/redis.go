package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

const apiKeyPrefix = "nm_"

// ErrKeyNotFound is returned when an API key or chat registration does not exist.
var ErrKeyNotFound = errors.New("api key not found")

// KeyRecord describes an API key registration bound to a Telegram chat.
type KeyRecord struct {
	ChatID    int64
	ChatType  string
	ChatTitle string
	CreatedBy int64
	CreatedAt time.Time
	KeyHash   string
}

// Store defines persistence operations for API keys and message deduplication.
type Store interface {
	Ping(ctx context.Context) error
	CreateOrRotateAPIKey(ctx context.Context, rec KeyRecord) (rawKey string, keyHash string, err error)
	LookupAPIKey(ctx context.Context, rawKey string) (*KeyRecord, error)
	GetChatKeyHash(ctx context.Context, chatID int64) (string, error)
	RevokeChatAPIKey(ctx context.Context, chatID int64) (bool, error)
	AcquireDedup(ctx context.Context, keyHash, messageID string, lockTTL time.Duration) (bool, error)
	CommitDedup(ctx context.Context, keyHash, messageID string, ttl time.Duration) error
	ReleaseDedup(ctx context.Context, keyHash, messageID string) error
	Close() error
}

// RedisStore implements Store backed by Redis.
type RedisStore struct {
	client *redis.Client
	prefix string
}

// NewRedisStore creates a RedisStore using an existing go-redis client.
func NewRedisStore(client *redis.Client, prefix string) *RedisStore {
	if prefix == "" {
		prefix = "notifyme:"
	}
	return &RedisStore{
		client: client,
		prefix: prefix,
	}
}

// GenerateAPIKey creates a cryptographically random API key with the nm_ prefix.
func GenerateAPIKey() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate random api key: %w", err)
	}
	return apiKeyPrefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

// HashAPIKey returns the lowercase hex SHA-256 digest of a raw API key.
func HashAPIKey(rawKey string) string {
	sum := sha256.Sum256([]byte(rawKey))
	return hex.EncodeToString(sum[:])
}

func (s *RedisStore) apiKeyRedisKey(keyHash string) string {
	return s.prefix + "apikey:" + keyHash
}

func (s *RedisStore) chatKeyRedisKey(chatID int64) string {
	return fmt.Sprintf("%schat:%d:apikey_hash", s.prefix, chatID)
}

func (s *RedisStore) dedupRedisKey(keyHash, messageID string) string {
	return s.prefix + "dedup:" + keyHash + ":" + messageID
}

func (s *RedisStore) Ping(ctx context.Context) error {
	return s.client.Ping(ctx).Err()
}

func (s *RedisStore) Close() error {
	return s.client.Close()
}

func (s *RedisStore) CreateOrRotateAPIKey(ctx context.Context, rec KeyRecord) (string, string, error) {
	rawKey, err := GenerateAPIKey()
	if err != nil {
		return "", "", err
	}
	newHash := HashAPIKey(rawKey)
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}

	chatKey := s.chatKeyRedisKey(rec.ChatID)
	oldHash, err := s.client.Get(ctx, chatKey).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return "", "", fmt.Errorf("check existing chat key: %w", err)
	}

	pipe := s.client.TxPipeline()
	if oldHash != "" && oldHash != newHash {
		pipe.Del(ctx, s.apiKeyRedisKey(oldHash))
	}
	pipe.HSet(ctx, s.apiKeyRedisKey(newHash), map[string]any{
		"chat_id":    strconv.FormatInt(rec.ChatID, 10),
		"chat_type":  rec.ChatType,
		"chat_title": rec.ChatTitle,
		"created_by": strconv.FormatInt(rec.CreatedBy, 10),
		"created_at": rec.CreatedAt.UTC().Format(time.RFC3339),
	})
	pipe.Set(ctx, chatKey, newHash, 0)
	if _, err := pipe.Exec(ctx); err != nil {
		return "", "", fmt.Errorf("store api key in redis: %w", err)
	}

	return rawKey, newHash, nil
}

func (s *RedisStore) LookupAPIKey(ctx context.Context, rawKey string) (*KeyRecord, error) {
	if rawKey == "" {
		return nil, ErrKeyNotFound
	}
	keyHash := HashAPIKey(rawKey)
	fields, err := s.client.HGetAll(ctx, s.apiKeyRedisKey(keyHash)).Result()
	if err != nil {
		return nil, fmt.Errorf("lookup api key: %w", err)
	}
	if len(fields) == 0 {
		return nil, ErrKeyNotFound
	}

	chatID, err := strconv.ParseInt(fields["chat_id"], 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse chat_id: %w", err)
	}
	createdBy, _ := strconv.ParseInt(fields["created_by"], 10, 64)
	createdAt, _ := time.Parse(time.RFC3339, fields["created_at"])

	return &KeyRecord{
		ChatID:    chatID,
		ChatType:  fields["chat_type"],
		ChatTitle: fields["chat_title"],
		CreatedBy: createdBy,
		CreatedAt: createdAt,
		KeyHash:   keyHash,
	}, nil
}

func (s *RedisStore) GetChatKeyHash(ctx context.Context, chatID int64) (string, error) {
	hash, err := s.client.Get(ctx, s.chatKeyRedisKey(chatID)).Result()
	if errors.Is(err, redis.Nil) {
		return "", ErrKeyNotFound
	}
	if err != nil {
		return "", fmt.Errorf("get chat key hash: %w", err)
	}
	return hash, nil
}

func (s *RedisStore) RevokeChatAPIKey(ctx context.Context, chatID int64) (bool, error) {
	chatKey := s.chatKeyRedisKey(chatID)
	oldHash, err := s.client.Get(ctx, chatKey).Result()
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("fetch chat key for revoke: %w", err)
	}

	pipe := s.client.TxPipeline()
	pipe.Del(ctx, s.apiKeyRedisKey(oldHash))
	pipe.Del(ctx, chatKey)
	if _, err := pipe.Exec(ctx); err != nil {
		return false, fmt.Errorf("revoke api key: %w", err)
	}
	return true, nil
}

func (s *RedisStore) AcquireDedup(ctx context.Context, keyHash, messageID string, lockTTL time.Duration) (bool, error) {
	ok, err := s.client.SetNX(ctx, s.dedupRedisKey(keyHash, messageID), "pending", lockTTL).Result()
	if err != nil {
		return false, fmt.Errorf("acquire dedup key: %w", err)
	}
	return ok, nil
}

func (s *RedisStore) CommitDedup(ctx context.Context, keyHash, messageID string, ttl time.Duration) error {
	if err := s.client.Set(ctx, s.dedupRedisKey(keyHash, messageID), "sent", ttl).Err(); err != nil {
		return fmt.Errorf("commit dedup key: %w", err)
	}
	return nil
}

func (s *RedisStore) ReleaseDedup(ctx context.Context, keyHash, messageID string) error {
	if err := s.client.Del(ctx, s.dedupRedisKey(keyHash, messageID)).Err(); err != nil {
		return fmt.Errorf("release dedup key: %w", err)
	}
	return nil
}
