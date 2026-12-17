package review

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	redisResumeTTL      = diskResumeTTL
	redisResumeLockTTL  = time.Hour
	redisResumeTimeout  = 5 * time.Second
	redisResumeOpPrefix = "dbfilingreviewer:resume:v1:"
)

var redisReleaseLeaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0
`)

// redisResumeStore 用途 用 Redis 的原子 SET NX 占用锁、短 TTL 租约和自动过期快照支持无状态多实例续审。
// 所有快照与内存/共享目录实现同为 AES-256-GCM 密文，键与值均不包含明文续审键、材料内容或服务凭据。
type redisResumeStore struct {
	client      *redis.Client
	prefix      string
	cipher      cipher.AEAD
	timeout     time.Duration
	lockTTL     time.Duration
	snapshotTTL time.Duration
}

// newRedisResumeStore 用途 解析 REVIEW_REDIS_URL，建立隔离命名空间并在启动时验证连通性。
// 参数 ctx 为启动期限，rawURL 为可选 redis URL，token 为派生快照加密密钥的服务凭据。
// 返回值 分布式续审存储或不会包含凭据/地址的初始化错误。
func newRedisResumeStore(ctx context.Context, rawURL, token string) (*redisResumeStore, error) {
	if len(strings.TrimSpace(token)) < 32 {
		return nil, errResumeStorage
	}
	options, err := redis.ParseURL(rawURL)
	if err != nil {
		return nil, errResumeStorage
	}
	client := redis.NewClient(options)
	ping, cancel := context.WithTimeout(ctx, redisResumeTimeout)
	defer cancel()
	if err := client.Ping(ping).Err(); err != nil {
		_ = client.Close()
		return nil, errResumeStorage
	}
	h := hmac.New(sha256.New, []byte(token))
	h.Write([]byte("dbfilingreviewer/redis-resume-v1/aes-256-gcm"))
	block, err := aes.NewCipher(h.Sum(nil))
	if err != nil {
		_ = client.Close()
		return nil, errResumeStorage
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		_ = client.Close()
		return nil, errResumeStorage
	}
	namespace := sha256.Sum256([]byte("dbfilingreviewer/redis-resume-v1/" + token))
	return &redisResumeStore{
		client: client, cipher: box,
		prefix:  redisResumeOpPrefix + hex.EncodeToString(namespace[:12]) + ":",
		timeout: redisResumeTimeout, lockTTL: redisResumeLockTTL, snapshotTTL: redisResumeTTL,
	}, nil
}

// Acquire 用途 原子占用同一 resumeKey，并在已存在同版快照时恢复；占用或异版均返回 409。
// 参数 ctx 为请求期限，key 为宿主随机续审键，scope 为审核范围摘要。
// 返回值 独占的续审案例和 0，或 409/429/503 状态。
func (s *redisResumeStore) Acquire(ctx context.Context, key string, scope [32]byte) (*resumeCase, int) {
	id := sha256.Sum256([]byte(key))
	encoded := hex.EncodeToString(id[:])
	lockKey, snapshotKey := s.prefix+"lock:"+encoded, s.prefix+"snap:"+encoded
	lease, err := newResumeLease()
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	claimed, err := s.client.SetNX(ctx, lockKey, lease, s.lockTTL).Result()
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	if !claimed {
		return nil, http.StatusConflict
	}
	entry := &resumeCase{id: id, scope: scope, lease: lease, redis: s}
	entry.receipts.flush = func() error { return s.persist(entry) }
	raw, err := s.client.Get(ctx, snapshotKey).Bytes()
	if errors.Is(err, redis.Nil) {
		if s.persist(entry) != nil {
			s.releaseLease(lease, lockKey)
			return nil, http.StatusServiceUnavailable
		}
		return entry, 0
	}
	if err != nil {
		s.releaseLease(lease, lockKey)
		return nil, http.StatusServiceUnavailable
	}
	if len(raw) > diskResumeBytes {
		s.releaseLease(lease, lockKey)
		return nil, http.StatusServiceUnavailable
	}
	plain, err := s.cipher.Open(nil, nil, raw, id[:])
	var saved diskSnapshot
	if err != nil || json.Unmarshal(plain, &saved) != nil || len(saved.Data) > maxResumeEntries {
		s.releaseLease(lease, lockKey)
		return nil, http.StatusServiceUnavailable
	}
	if time.Since(saved.Saved) >= s.snapshotTTL {
		if s.persist(entry) != nil {
			s.releaseLease(lease, lockKey)
			return nil, http.StatusServiceUnavailable
		}
		return entry, 0
	}
	if saved.Scope != scope {
		s.releaseLease(lease, lockKey)
		return nil, http.StatusConflict
	}
	entry.receipts.summaryElapsed = saved.SummaryElapsed
	entry.receipts.calls, entry.receipts.tokens = saved.Calls, saved.Tokens
	entry.receipts.data = saved.Data
	entry.receipts.relationsFor = saved.RelationsFor
	for key, data := range saved.Data {
		entry.receipts.size += len(key) + len(data)
	}
	if entry.receipts.size > maxResumeBytes || saved.Calls < 0 || saved.Tokens < 0 || saved.SummaryElapsed < 0 {
		s.releaseLease(lease, lockKey)
		return nil, http.StatusServiceUnavailable
	}
	return entry, 0
}

// Release 用途 请求结束时持久化最后状态、释放占用租约；快照保留到 TTL 到期以供续审。
// 参数 ctx 不被用作写入期限（请求取消后也要收口），entry 为本次独占的案例。
func (s *redisResumeStore) Release(_ context.Context, entry *resumeCase) {
	entry.receipts.mu.Lock()
	if entry.receipts.failure == nil {
		if err := s.persist(entry); err != nil {
			entry.receipts.failure = errResumeStorage
		}
	}
	entry.receipts.mu.Unlock()
	s.releaseLease(entry.lease, s.prefix+"lock:"+hex.EncodeToString(entry.id[:]))
}

// Cleanup 用途 Redis 通过键 TTL 自动清理快照与租约；无需主动扫描业务键。
func (s *redisResumeStore) Cleanup(ctx context.Context) error {
	return nil
}

// persist 用途 将已验收的续审回执加密并写入 Redis，同时刷新快照 TTL。
// 参数 entry 为持有租约的续审案例；在 auditReceipts 锁内调用时必须已持有其锁。
// 返回值 存储不可用或密文过大时返回 errResumeStorage。
func (s *redisResumeStore) persist(entry *resumeCase) error {
	snapshot := diskSnapshot{
		Scope: entry.scope, RelationsFor: entry.receipts.relationsFor,
		Calls: entry.receipts.calls, Tokens: entry.receipts.tokens,
		SummaryElapsed: entry.receipts.elapsedSummary(),
		Saved:          time.Now(), Data: entry.receipts.data,
	}
	plain, err := json.Marshal(snapshot)
	if err != nil || len(plain)+s.cipher.Overhead() > diskResumeBytes {
		return errResumeStorage
	}
	raw := s.cipher.Seal(nil, nil, plain, entry.id[:])
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	if err := s.client.Set(ctx, s.prefix+"snap:"+hex.EncodeToString(entry.id[:]), raw, s.snapshotTTL).Err(); err != nil {
		return errResumeStorage
	}
	return nil
}

// releaseLease 用途 只删除仍由本请求持有的锁，避免租约过期后的迟到释放误删新占用者。
// 参数 lease、lockKey 为随机租约与 Redis 键；失败会随 TTL 自然清理，不影响返回给调用方的快照。
func (s *redisResumeStore) releaseLease(lease, lockKey string) {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	_ = redisReleaseLeaseScript.Run(ctx, s.client, []string{lockKey}, lease).Err()
}

// newResumeLease 用途 为一次 Redis 占用生成不可预测的所有权令牌。
func newResumeLease() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}
