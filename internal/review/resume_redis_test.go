package review

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

func redisTestStore(t *testing.T, addr, token string) *redisResumeStore {
	t.Helper()
	store, err := newRedisResumeStore(t.Context(), "redis://"+addr+"/0", token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.client.Close() })
	return store
}

// TestRedisResumeStoreExclusiveScopeEncryptedTTL 用途 验证 Redis 跨实例占用 409、异版 409、
// 密文不含明文且以 TTL 过期，续审快照可跨两个 store 恢复。
func TestRedisResumeStoreExclusiveScopeEncryptedTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	const token = "0123456789abcdef0123456789abcdef"
	first := redisTestStore(t, mr.Addr(), token)
	second := redisTestStore(t, mr.Addr(), token)
	key := "same-application-review"
	scope := [32]byte{5}
	task, status := first.Acquire(t.Context(), key, scope)
	if status != 0 {
		t.Fatalf("first acquire status=%d", status)
	}
	if _, status := second.Acquire(t.Context(), key, scope); status != http.StatusConflict {
		t.Fatalf("跨实例占用应 409，实际 %d", status)
	}
	const secret = "合成材料已核验"
	if err := task.receipts.Save(t.Context(), "verified", filingaudit.BatchResult{IndustryType: secret}); err != nil {
		t.Fatal(err)
	}
	id := sha256.Sum256([]byte(key))
	redisKey := first.prefix + "snap:" + hex.EncodeToString(id[:])
	raw, err := mr.Get(redisKey)
	if err != nil || strings.Contains(raw, secret) || strings.Contains(raw, "verified") ||
		strings.Contains(redisKey, key) {
		t.Fatalf("快照未加密或键暴露续审键：%v", err)
	}
	first.Release(t.Context(), task)
	if _, status := second.Acquire(t.Context(), key, [32]byte{1}); status != http.StatusConflict {
		t.Fatalf("跨实例异版应 409，实际 %d", status)
	}
	restored, status := second.Acquire(t.Context(), key, scope)
	if status != 0 {
		t.Fatalf("同版恢复失败：%d", status)
	}
	got, ok, err := restored.receipts.Load(t.Context(), "verified")
	second.Release(t.Context(), restored)
	if err != nil || !ok || got.IndustryType != secret {
		t.Fatalf("Redis 续审快照未恢复：%v %v %q", err, ok, got.IndustryType)
	}
	mr.FastForward(redisResumeTTL + time.Second)
	expired, status := second.Acquire(t.Context(), key, [32]byte{9})
	if status != 0 {
		t.Fatalf("TTL 过期后应允许新 scope：%d", status)
	}
	second.Release(t.Context(), expired)
}

// TestRedisResumeStoreClaimTTLAndCorruptSnapshot 用途 验证进程崩溃后占用租约按 TTL 释放，
// 且破坏密文不会被静默当成新审核或误放行。
func TestRedisResumeStoreClaimTTLAndCorruptSnapshot(t *testing.T) {
	mr := miniredis.RunT(t)
	const token = "0123456789abcdef0123456789abcdef"
	first := redisTestStore(t, mr.Addr(), token)
	second := redisTestStore(t, mr.Addr(), token)
	key := "crash-case"
	scope := [32]byte{7}
	task, status := first.Acquire(t.Context(), key, scope)
	if status != 0 {
		t.Fatal(status)
	}
	if err := task.receipts.Save(t.Context(), "step", filingaudit.BatchResult{IndustryType: "合成行业"}); err != nil {
		t.Fatal(err)
	}
	// 不调用 Release，模拟进程崩溃；锁 TTL 到期后可重新领取并恢复，快照仍保留。
	mr.FastForward(redisResumeLockTTL + time.Second)
	restored, status := second.Acquire(t.Context(), key, scope)
	if status != 0 {
		t.Fatalf("崩溃后租约过期应可领取：%d", status)
	}
	if got, hit, err := restored.receipts.Load(t.Context(), "step"); err != nil || !hit || got.IndustryType != "合成行业" {
		t.Fatalf("租约过期不应丢快照：%v %v", hit, err)
	}
	second.Release(t.Context(), restored)
	id := sha256.Sum256([]byte(key))
	redisKey := first.prefix + "snap:" + hex.EncodeToString(id[:])
	if err := mr.Set(redisKey, "not-a-valid-ciphertext"); err != nil {
		t.Fatal(err)
	}
	if _, status := second.Acquire(t.Context(), key, scope); status != http.StatusServiceUnavailable {
		t.Fatalf("损坏密文应 503，实际 %d", status)
	}
}

// TestRedisResumeKeyAcrossInstancesHTTP409 用途 验证 REVIEW_REDIS_URL 之外的环境接入形态：
// 两个 HTTP handler 对应不同 ResumeStore 实例，第一个占用 resumeKey 时第二个返回 409。
func TestRedisResumeKeyAcrossInstancesHTTP409(t *testing.T) {
	mr := miniredis.RunT(t)
	const token = "0123456789abcdef0123456789abcdef"
	const key = "0123456789abcdef0123456789abcdef"
	first := redisTestStore(t, mr.Addr(), token)
	second := redisTestStore(t, mr.Addr(), token)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hold, status := first.Acquire(t.Context(), key, [32]byte{1})
	if status != 0 {
		t.Fatal(status)
	}
	defer first.Release(t.Context(), hold)
	handler, err := handlerWithResumes(token, reader, nil, second, 4)
	if err != nil {
		t.Fatal(err)
	}
	extra := `"resumeKey":"` + key + `",`
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, syntheticRequest(t, token, extra))
	if res.Code != http.StatusConflict || strings.Contains(res.Body.String(), key) {
		t.Fatalf("跨实例 resumeKey 占用应 409，实际 %d %q", res.Code, res.Body.String())
	}
}

// TestRedisURLEnvEnablesDistributedResumeStore 用途 验证只配置 REVIEW_REDIS_URL 时 HandlerWithStorage
// 自动选用 Redis（即使 REVIEW_CACHE_DIR 同时存在），跨实例占用仍返回 409。
func TestRedisURLEnvEnablesDistributedResumeStore(t *testing.T) {
	mr := miniredis.RunT(t)
	const token = "0123456789abcdef0123456789abcdef"
	const key = "0123456789abcdef0123456789abcdef"
	t.Setenv("REVIEW_REDIS_URL", "redis://"+mr.Addr()+"/0")
	dir := t.TempDir()
	reader, err := material.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	first := redisTestStore(t, mr.Addr(), token)
	hold, status := first.Acquire(t.Context(), key, [32]byte{1})
	if status != 0 {
		t.Fatal(status)
	}
	defer first.Release(t.Context(), hold)
	handler, err := HandlerWithStorage(t.Context(), token, reader, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, syntheticRequest(t, token, `"resumeKey":"`+key+`",`))
	if res.Code != http.StatusConflict {
		t.Fatalf("REVIEW_REDIS_URL 未自动启用 Redis ResumeStore：%d", res.Code)
	}
}
