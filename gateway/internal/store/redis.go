package store

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const redisPrefix = "answergata:v2:"

const (
	trafficPresenceIndexKey   = redisPrefix + "traffic:presence:index"
	trafficPresenceMetaPrefix = redisPrefix + "traffic:presence:meta:"
	trafficRequestPrefix      = redisPrefix + "traffic:req:"
	trafficUserRequestPrefix  = redisPrefix + "traffic:user:req:"
	trafficUserLabelPrefix    = redisPrefix + "traffic:user:labels:"
	trafficRelayEmailPrefix   = redisPrefix + "traffic:relay-key:email:"
	trafficSessionEmailPrefix = redisPrefix + "traffic:session-email:"
	trafficIdentityTTL        = 48*time.Hour + 10*time.Minute
)

type Redis struct {
	client *redis.Client
	aead   cipher.AEAD
}

func NewRedis(ctx context.Context, address, password string, db int, sessionKey [32]byte) (*Redis, error) {
	block, err := aes.NewCipher(sessionKey[:])
	if err != nil {
		return nil, fmt.Errorf("create session cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("create session AEAD: %w", err)
	}
	client := redis.NewClient(&redis.Options{Addr: address, Password: password, DB: db})
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("connect redis: %w", err)
	}
	return &Redis{client: client, aead: aead}, nil
}

func (r *Redis) Close() error { return r.client.Close() }

func (r *Redis) Ping(ctx context.Context) error { return r.client.Ping(ctx).Err() }

func (r *Redis) PutSession(ctx context.Context, session Session) error {
	payload, err := json.Marshal(session)
	if err != nil {
		return err
	}
	key := redisKey("session", session.ID)
	value, err := r.sealValue(key, payload)
	if err != nil {
		return err
	}
	_, err = r.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Set(ctx, key, value, ttlUntil(session.ExpiresAt))
		if relayHash, email := hashRelayAPIKey(session.RelayAPIKey), strings.TrimSpace(session.UserEmail); email != "" {
			// CPA Manager Plus receives only the SHA-256 of the relay API key in
			if relayHash != "" {
				pipe.Set(ctx, trafficRelayEmailPrefix+relayHash, email, trafficIdentityTTL)
			}
			// This is written once per session registration (and refreshed only
			// when an encrypted session is read), avoiding a per-request lookup or
			// write on the high-frequency model path.
			pipe.Set(ctx, trafficSessionEmailPrefix+session.ID, email, trafficIdentityTTL)
		}
		return nil
	})
	return err
}

func (r *Redis) GetSession(ctx context.Context, id string) (Session, error) {
	key := redisKey("session", id)
	value, err := r.client.Get(ctx, key).Result()
	if errors.Is(err, redis.Nil) {
		return Session{}, ErrNotFound
	}
	if err != nil {
		return Session{}, err
	}
	plain, err := r.openValue(key, value)
	if err != nil {
		return Session{}, fmt.Errorf("decrypt session: %w", err)
	}
	var session Session
	if err := json.Unmarshal(plain, &session); err != nil {
		return Session{}, err
	}
	if time.Now().After(session.ExpiresAt) {
		_ = r.client.Del(ctx, key).Err()
		return Session{}, ErrNotFound
	}
	if relayHash, email := hashRelayAPIKey(session.RelayAPIKey), strings.TrimSpace(session.UserEmail); email != "" {
		// Existing websocket clients reconnect with their encrypted session and
		// do not necessarily run bootstrap/PutSession again. Refresh the same
		// non-reversible lookup here so a gateway program restart immediately
		// restores requester attribution for CPA audit events.
		if relayHash != "" {
			if err := r.client.Set(ctx, trafficRelayEmailPrefix+relayHash, email, trafficIdentityTTL).Err(); err != nil {
				return Session{}, fmt.Errorf("refresh relay identity label: %w", err)
			}
		}
		if err := r.client.Set(ctx, trafficSessionEmailPrefix+session.ID, email, trafficIdentityTTL).Err(); err != nil {
			return Session{}, fmt.Errorf("refresh relay identity label: %w", err)
		}
	}
	return session, nil
}

func (r *Redis) DeleteSession(ctx context.Context, id string) error {
	return r.client.Del(ctx, redisKey("session", id)).Err()
}

func (r *Redis) PutTicket(ctx context.Context, token string, ticket Ticket) error {
	payload, err := json.Marshal(ticket)
	if err != nil {
		return err
	}
	return r.client.Set(ctx, redisKey("ticket", token), payload, ttlUntil(ticket.ExpiresAt)).Err()
}

func (r *Redis) ConsumeTicket(ctx context.Context, token string) (Ticket, error) {
	value, err := r.client.GetDel(ctx, redisKey("ticket", token)).Bytes()
	if errors.Is(err, redis.Nil) {
		return Ticket{}, ErrNotFound
	}
	if err != nil {
		return Ticket{}, err
	}
	var ticket Ticket
	if err := json.Unmarshal(value, &ticket); err != nil {
		return Ticket{}, err
	}
	if time.Now().After(ticket.ExpiresAt) {
		return Ticket{}, ErrNotFound
	}
	return ticket, nil
}

func (r *Redis) UseNonce(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return r.client.SetNX(ctx, redisKey("nonce", key), "1", ttl).Result()
}

func (r *Redis) Allow(ctx context.Context, key string, limit int, window time.Duration) (bool, error) {
	result, err := r.client.Eval(ctx, `
local count = redis.call('INCR', KEYS[1])
if count == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[2]) end
if count > tonumber(ARGV[1]) then return 0 end
return 1`, []string{redisKey("rate", key)}, limit, window.Milliseconds()).Int()
	return result == 1, err
}

func (r *Redis) AcquireLease(ctx context.Context, key, leaseID string, limit int, ttl time.Duration) (bool, error) {
	result, err := r.client.Eval(ctx, `
local now = tonumber(ARGV[3])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now)
if redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[1]) then
  return 0
end
redis.call('ZADD', KEYS[1], now + tonumber(ARGV[2]), ARGV[4])
redis.call('PEXPIRE', KEYS[1], ARGV[2])
return 1`, []string{redisKey("lease", key)}, limit, ttl.Milliseconds(), time.Now().UnixMilli(), leaseID).Int()
	return result == 1, err
}

func (r *Redis) RefreshLease(ctx context.Context, key, leaseID string, ttl time.Duration) error {
	return r.client.Eval(ctx, `
if redis.call('ZSCORE', KEYS[1], ARGV[2]) then
  redis.call('ZADD', KEYS[1], tonumber(ARGV[1]) + tonumber(ARGV[3]), ARGV[2])
  redis.call('PEXPIRE', KEYS[1], ARGV[3])
end
return 1`, []string{redisKey("lease", key)}, time.Now().UnixMilli(), leaseID, ttl.Milliseconds()).Err()
}

func (r *Redis) ReleaseLease(ctx context.Context, key, leaseID string) error {
	return r.client.ZRem(ctx, redisKey("lease", key), leaseID).Err()
}

func (r *Redis) UpsertTrafficPresence(ctx context.Context, connectionID, userID, userEmail, deviceID string, ttl time.Duration) error {
	if connectionID == "" {
		return errors.New("traffic presence connection id is empty")
	}
	now := time.Now().UnixMilli()
	expires := now + ttl.Milliseconds()
	metaKey := trafficPresenceMetaKey(connectionID)
	accountHash := hashTrafficIdentity(userID)
	terminalHash := hashTrafficIdentity(deviceID)
	_, err := r.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.ZAdd(ctx, trafficPresenceIndexKey, redis.Z{Score: float64(expires), Member: connectionID})
		pipe.HSet(ctx, metaKey, "account_hash", accountHash, "account_email", strings.TrimSpace(userEmail), "terminal_hash", terminalHash, "updated_at_ms", now)
		pipe.PExpire(ctx, metaKey, ttl)
		pipe.PExpire(ctx, trafficPresenceIndexKey, ttl)
		return nil
	})
	return err
}

func (r *Redis) RefreshTrafficPresence(ctx context.Context, connectionID string, ttl time.Duration) error {
	if connectionID == "" {
		return nil
	}
	now := time.Now().UnixMilli()
	expires := now + ttl.Milliseconds()
	metaKey := trafficPresenceMetaKey(connectionID)
	_, err := r.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.ZAdd(ctx, trafficPresenceIndexKey, redis.Z{Score: float64(expires), Member: connectionID})
		pipe.HSet(ctx, metaKey, "updated_at_ms", now)
		pipe.PExpire(ctx, metaKey, ttl)
		pipe.PExpire(ctx, trafficPresenceIndexKey, ttl)
		return nil
	})
	return err
}

func (r *Redis) RemoveTrafficPresence(ctx context.Context, connectionID string) error {
	if connectionID == "" {
		return nil
	}
	_, err := r.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.ZRem(ctx, trafficPresenceIndexKey, connectionID)
		pipe.Del(ctx, trafficPresenceMetaKey(connectionID))
		return nil
	})
	return err
}

func (r *Redis) RecordTrafficRequest(ctx context.Context, userID, userEmail string, at time.Time) error {
	minute := at.UTC().Truncate(time.Minute).Unix()
	key := trafficRequestPrefix + strconv.FormatInt(minute, 10)
	hour := at.UTC().Truncate(time.Hour).Unix()
	userHash := hashTrafficIdentity(userID)
	userKey := trafficUserRequestPrefix + strconv.FormatInt(hour, 10)
	labelKey := trafficUserLabelPrefix + strconv.FormatInt(hour, 10)
	_, err := r.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.Incr(ctx, key)
		pipe.Expire(ctx, key, 48*time.Hour+10*time.Minute)
		pipe.ZIncrBy(ctx, userKey, 1, userHash)
		pipe.Expire(ctx, userKey, 48*time.Hour+10*time.Minute)
		if email := strings.TrimSpace(userEmail); email != "" {
			pipe.HSet(ctx, labelKey, userHash, email)
			pipe.Expire(ctx, labelKey, 48*time.Hour+10*time.Minute)
		}
		return nil
	})
	return err
}

func trafficPresenceMetaKey(connectionID string) string {
	return trafficPresenceMetaPrefix + connectionID
}

func hashTrafficIdentity(value string) string {
	digest := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func hashRelayAPIKey(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(trimmed))
	return fmt.Sprintf("%x", digest[:])
}

func (r *Redis) GetContext(ctx context.Context, sessionID, conversationID string) (ContextState, error) {
	value, err := r.client.Get(ctx, redisKey("context", sessionID, conversationID)).Bytes()
	if errors.Is(err, redis.Nil) {
		return ContextState{}, ErrNotFound
	}
	if err != nil {
		return ContextState{}, err
	}
	var state ContextState
	if err := json.Unmarshal(value, &state); err != nil {
		return ContextState{}, err
	}
	if time.Now().After(state.ExpiresAt) {
		return ContextState{}, ErrNotFound
	}
	return state, nil
}

func (r *Redis) AppendContext(ctx context.Context, next ContextState, expected uint64, idempotencyKey string, maxBytes int) (ContextState, bool, error) {
	contextKey := redisKey("context", next.SessionID, next.ConversationID)
	idempotencyRedisKey := redisKey("context-idempotency", next.SessionID, next.ConversationID, idempotencyKey)
	var result ContextState
	var duplicate bool
	err := r.client.Watch(ctx, func(tx *redis.Tx) error {
		if idempotencyKey != "" {
			if _, err := tx.Get(ctx, idempotencyRedisKey).Result(); err == nil {
				current, getErr := tx.Get(ctx, contextKey).Bytes()
				if getErr != nil {
					return getErr
				}
				if getErr = json.Unmarshal(current, &result); getErr != nil {
					return getErr
				}
				duplicate = true
				return nil
			} else if !errors.Is(err, redis.Nil) {
				return err
			}
		}
		var current ContextState
		value, err := tx.Get(ctx, contextKey).Bytes()
		if err == nil {
			if err = json.Unmarshal(value, &current); err != nil {
				return err
			}
		} else if !errors.Is(err, redis.Nil) {
			return err
		}
		if current.Revision != expected {
			return ErrRevisionConflict
		}
		// Resolve an already-committed append before applying the candidate
		// ciphertext limit, matching Memory. A retry may have been constructed
		// from the newer context but must ACK its original committed operation.
		if maxBytes > 0 && len(next.Ciphertext) > maxBytes {
			return ErrContextTooLarge
		}
		next.Revision = expected + 1
		payload, err := json.Marshal(next)
		if err != nil {
			return err
		}
		_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
			pipe.Set(ctx, contextKey, payload, ttlUntil(next.ExpiresAt))
			if idempotencyKey != "" {
				pipe.Set(ctx, idempotencyRedisKey, next.Revision, ttlUntil(next.ExpiresAt))
			}
			return nil
		})
		result = next
		return err
	}, contextKey, idempotencyRedisKey)
	return result, duplicate, err
}

func (r *Redis) DeleteContext(ctx context.Context, sessionID, conversationID string) error {
	return r.client.Del(ctx, redisKey("context", sessionID, conversationID)).Err()
}

func (r *Redis) BeginStream(ctx context.Context, sessionID, streamID string, ttl time.Duration) (bool, error) {
	return r.client.SetNX(ctx, redisKey("stream-key", sessionID, streamID), "1", ttl).Result()
}

func (r *Redis) StreamExists(ctx context.Context, sessionID, streamID string) (bool, error) {
	count, err := r.client.Exists(ctx, redisKey("stream-key", sessionID, streamID)).Result()
	return count > 0, err
}

func (r *Redis) CompleteStream(ctx context.Context, sessionID, streamID string, ttl time.Duration) error {
	return r.client.PExpire(ctx, redisKey("stream-key", sessionID, streamID), ttl).Err()
}

func (r *Redis) AppendStreamEvent(ctx context.Context, sessionID, streamID string, record StreamRecord, maxCount, maxBytes int, ttl time.Duration) error {
	record.ExpiresAt = time.Now().Add(ttl)
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	key := redisKey("stream", sessionID, streamID)
	sealed, err := r.sealValue(key, payload)
	if err != nil {
		return err
	}
	_, err = r.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.RPush(ctx, key, sealed)
		pipe.LTrim(ctx, key, int64(-maxCount), -1)
		pipe.PExpire(ctx, key, ttl)
		return nil
	})
	if err != nil {
		return err
	}
	items, err := r.client.LRange(ctx, key, 0, -1).Result()
	if err != nil {
		return err
	}
	total := 0
	trim := 0
	for index := len(items) - 1; index >= 0; index-- {
		total += len(items[index])
		if total > maxBytes {
			trim = index + 1
			break
		}
	}
	if trim > 0 {
		return r.client.LTrim(ctx, key, int64(trim), -1).Err()
	}
	return nil
}

func (r *Redis) GetStreamEvents(ctx context.Context, sessionID, streamID string, from uint64) ([]StreamRecord, error) {
	key := redisKey("stream", sessionID, streamID)
	items, err := r.client.LRange(ctx, key, 0, -1).Result()
	if errors.Is(err, redis.Nil) || len(items) == 0 {
		exists, existsErr := r.StreamExists(ctx, sessionID, streamID)
		if existsErr != nil {
			return nil, existsErr
		}
		if exists {
			return []StreamRecord{}, nil
		}
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	all := make([]StreamRecord, 0, len(items))
	for _, item := range items {
		var record StreamRecord
		plain, openErr := r.openValue(key, item)
		if openErr != nil {
			return nil, openErr
		}
		if err = json.Unmarshal(plain, &record); err != nil {
			return nil, err
		}
		all = append(all, record)
	}
	if time.Now().After(all[len(all)-1].ExpiresAt) || from < all[0].EventIndex {
		return nil, ErrNotFound
	}
	result := make([]StreamRecord, 0, len(all))
	for _, record := range all {
		if record.EventIndex >= from {
			result = append(result, record)
		}
	}
	return result, nil
}

func (r *Redis) sealValue(key string, payload []byte) (string, error) {
	nonce := make([]byte, r.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := r.aead.Seal(nil, nonce, payload, []byte(key))
	return base64.RawURLEncoding.EncodeToString(append(nonce, sealed...)), nil
}

func (r *Redis) openValue(key, value string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil || len(raw) < r.aead.NonceSize() {
		return nil, fmt.Errorf("invalid encrypted value")
	}
	return r.aead.Open(nil, raw[:r.aead.NonceSize()], raw[r.aead.NonceSize():], []byte(key))
}

func redisKey(kind string, fields ...string) string {
	hash := sha256.New()
	for _, field := range fields {
		hash.Write([]byte(field))
		hash.Write([]byte{0})
	}
	return redisPrefix + kind + ":" + base64.RawURLEncoding.EncodeToString(hash.Sum(nil))
}

func ttlUntil(expires time.Time) time.Duration {
	ttl := time.Until(expires)
	if ttl <= 0 {
		return time.Millisecond
	}
	return ttl
}
