package review

import (
	"context"
	"net/http"
	"os"
	"strings"
)

// ResumeStore 用途 抽象跨请求、跨实例共享续审的占用与加密检查点能力。
// 实现必须：同一 resumeKey 同时只允许一个持有者（冲突 409），同键不同 scope 返回 409，
// 快照以服务凭据派生的密钥加密，成功释放后保留可恢复状态并按 TTL 过期。
type ResumeStore interface {
	Acquire(ctx context.Context, key string, scope [32]byte) (*resumeCase, int)
	Release(ctx context.Context, entry *resumeCase)
	Cleanup(ctx context.Context) error
}

// Acquire 用途 提供导出接口，兼容旧内存与共享目录实现。
func (c *resumeCache) Acquire(ctx context.Context, key string, scope [32]byte) (*resumeCase, int) {
	if err := ctx.Err(); err != nil {
		return nil, http.StatusServiceUnavailable
	}
	return c.acquire(key, scope)
}

// Release 用途 供 handler 通过接口释放本次请求的占用。
func (c *resumeCache) Release(ctx context.Context, entry *resumeCase) {
	c.release(entry)
}

// Cleanup 用途 由服务生命周期定时触发；内存实现无需清理，共享目录沿用其 flock 过期回收。
func (c *resumeCache) Cleanup(ctx context.Context) error {
	if c.disk == nil {
		return nil
	}
	return c.disk.collect()
}

// newResumeStore 用途 按环境选择严格有序的续审后端：显式 Redis 优先，其次共享目录，最后单机内存。
// 参数 ctx 为启动检查期限，dir 为 REVIEW_CACHE_DIR，token 为服务凭据（派生隔离密钥）。
// 返回值 配置的后端或初始化/连接失败错误；未设置任何持久化选项时保持仅内存、无外部依赖。
func newResumeStore(ctx context.Context, dir, token string) (ResumeStore, error) {
	if raw := strings.TrimSpace(os.Getenv("REVIEW_REDIS_URL")); raw != "" {
		return newRedisResumeStore(ctx, raw, token)
	}
	if dir != "" {
		return newPersistentResumeCache(dir, token)
	}
	return newResumeCache(), nil
}
