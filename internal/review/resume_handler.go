package review

import (
	"context"
	"errors"
	"log"
	"net/http"
	"syscall"
	"time"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// HandlerWithStorage 用途 为独立服务启用重启可恢复的续审，未配置目录沿用进程内缓存。
// 参数 ctx 控制定时回收，token 为服务密钥，reader 为原件处理器，client 为可选模型，
// dir 是与 Word 缓存共用的服务私有卷。
// 返回值 审核处理器或身份、目录和存储初始化错误。
func HandlerWithStorage(ctx context.Context, token string, reader *material.Service,
	client *filingaudit.ModelClient, dir string,
) (http.Handler, error) {
	if err := filingaudit.ApplyRulesDictFromEnvIfConfigured(); err != nil {
		return nil, err
	}
	maxConcurrency, err := reviewConcurrencyFromEnv()
	if err != nil {
		return nil, err
	}
	store, err := newResumeStore(ctx, dir, token)
	if err != nil {
		return nil, err
	}
	handler, err := handlerWithResumes(token, reader, client, store, maxConcurrency)
	if err != nil {
		return nil, err
	}
	if err := store.Cleanup(ctx); err != nil {
		return nil, errResumeStorage
	}
	go runResumeCleanup(ctx, store)
	return handler, nil
}

// runResumeCleanup 用途 由服务生命周期每 15 分钟调用当前后端的 TTL 清理。
// 参数 ctx 为服务生命周期，store 为内存/共享目录/Redis 实现；内存/Redis 自动过期时为空操作。
func runResumeCleanup(ctx context.Context, store ResumeStore) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := store.Cleanup(ctx); err != nil {
				log.Print("续审检查点清理失败，请检查服务私有卷")
			}
		}
	}
}

// runCleanup 用途 服务长时间空闲时也清除过期检查点，日志不含目录或案件内容。
// 参数 ctx 为审核服务生命周期。
// 返回值 无，关闭服务时退出。
func (d *resumeDisk) runCleanup(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := d.collect(); err != nil {
				log.Print("续审检查点清理失败，请检查服务私有卷")
			}
		}
	}
}

// collect 用途 在未被其他进程占用时回收过期案件。
// 参数 无。
// 返回值 存储错误，正在进行并发清理时由下个周期接续。
func (d *resumeDisk) collect() error {
	lock, err := lockResumeDir(d.root, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	_, err = d.sweep()
	return err
}
