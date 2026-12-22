package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func newTestRedisStore(t *testing.T) (*RedisStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	return NewRedisStore(rdb, "notifyme:"), mr
}

func TestAPIKeyLifecycle(t *testing.T) {
	ctx := context.Background()
	st, mr := newTestRedisStore(t)

	rawKey, keyHash, err := st.CreateOrRotateAPIKey(ctx, KeyRecord{
		ChatID:    -10042,
		ChatType:  "supergroup",
		ChatTitle: "Build Alerts",
		CreatedBy: 777,
	})
	if err != nil {
		t.Fatalf("CreateOrRotateAPIKey failed: %v", err)
	}
	if !strings.HasPrefix(rawKey, "nm_") {
		t.Fatalf("expected nm_ prefix, got %q", rawKey)
	}
	if keyHash != HashAPIKey(rawKey) {
		t.Fatalf("returned hash does not match SHA-256 of raw key")
	}

	// Ensure raw key is never persisted in Redis keys.
	for _, k := range mr.Keys() {
		if strings.Contains(k, rawKey) {
			t.Fatalf("raw key leaked into redis key name %q", k)
		}
	}

	rec, err := st.LookupAPIKey(ctx, rawKey)
	if err != nil {
		t.Fatalf("LookupAPIKey failed: %v", err)
	}
	if rec.ChatID != -10042 || rec.ChatType != "supergroup" || rec.ChatTitle != "Build Alerts" || rec.CreatedBy != 777 {
		t.Fatalf("unexpected key record: %+v", rec)
	}

	// Rotate key: old key must stop working, new key must resolve to same chat.
	rawKey2, _, err := st.CreateOrRotateAPIKey(ctx, KeyRecord{
		ChatID:    -10042,
		ChatType:  "supergroup",
		ChatTitle: "Build Alerts",
		CreatedBy: 777,
	})
	if err != nil {
		t.Fatalf("rotate failed: %v", err)
	}
	if rawKey2 == rawKey {
		t.Fatal("expected rotated key to differ from old key")
	}
	if _, err := st.LookupAPIKey(ctx, rawKey); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("expected old key to be invalidated, got %v", err)
	}
	if rec2, err := st.LookupAPIKey(ctx, rawKey2); err != nil || rec2.ChatID != -10042 {
		t.Fatalf("expected rotated key to resolve, got rec=%+v err=%v", rec2, err)
	}

	// Revoke key.
	revoked, err := st.RevokeChatAPIKey(ctx, -10042)
	if err != nil || !revoked {
		t.Fatalf("expected revoke=true, got revoked=%v err=%v", revoked, err)
	}
	if _, err := st.LookupAPIKey(ctx, rawKey2); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("expected revoked key to return ErrKeyNotFound, got %v", err)
	}
	revokedAgain, err := st.RevokeChatAPIKey(ctx, -10042)
	if err != nil || revokedAgain {
		t.Fatalf("expected second revoke=false, got revoked=%v err=%v", revokedAgain, err)
	}
}

func TestDedupLifecycleAndScoping(t *testing.T) {
	ctx := context.Background()
	st, mr := newTestRedisStore(t)

	msgID := "550e8400-e29b-41d4-a716-446655440000"

	// Acquire succeeds once for keyA.
	acq, err := st.AcquireDedup(ctx, "hashA", msgID, 30*time.Second)
	if err != nil || !acq {
		t.Fatalf("expected acquire=true, got %v err=%v", acq, err)
	}

	// Duplicate for keyA is rejected.
	acqDup, err := st.AcquireDedup(ctx, "hashA", msgID, 30*time.Second)
	if err != nil || acqDup {
		t.Fatalf("expected duplicate acquire=false, got %v err=%v", acqDup, err)
	}

	// Same UUID under keyB is independent and succeeds.
	acqOther, err := st.AcquireDedup(ctx, "hashB", msgID, 30*time.Second)
	if err != nil || !acqOther {
		t.Fatalf("expected independent keyB acquire=true, got %v err=%v", acqOther, err)
	}

	// Release keyB allows retry to acquire again.
	if err := st.ReleaseDedup(ctx, "hashB", msgID); err != nil {
		t.Fatalf("ReleaseDedup failed: %v", err)
	}
	acqRetry, err := st.AcquireDedup(ctx, "hashB", msgID, 30*time.Second)
	if err != nil || !acqRetry {
		t.Fatalf("expected retry after release to acquire, got %v err=%v", acqRetry, err)
	}

	// Commit extends TTL to dedup TTL.
	if err := st.CommitDedup(ctx, "hashA", msgID, 2*time.Hour); err != nil {
		t.Fatalf("CommitDedup failed: %v", err)
	}
	ttl := mr.TTL("notifyme:dedup:hashA:" + msgID)
	if ttl < time.Hour {
		t.Fatalf("expected committed TTL near 2h, got %v", ttl)
	}
}
