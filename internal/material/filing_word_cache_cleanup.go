package material

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const filingWordRetention = 30 * 24 * time.Hour
const filingWordStagingPrefix = ".pending-"

// RunFilingWordCacheCleanup 用途 每日回收 30 天前未使用的转档副本。
// 参数 ctx 为管理服务的后台生命周期。
// 返回值 无，失败时记录错误类型。
func (s *Service) RunFilingWordCacheCleanup(ctx context.Context) {
	if s.filingWordCache == "" {
		return
	}
	ticker := time.NewTicker(24 * time.Hour)
	defer ticker.Stop()
	for {
		work, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := s.pruneFilingWordCache(work, time.Now().Add(-filingWordRetention))
		cancel()
		if err != nil {
			slog.WarnContext(ctx, "备案旧 Word 缓存清理未完成", "error_type", fmt.Sprintf("%T", err))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// pruneFilingWordCache 用途 查出已超过保留期未使用的转档副本。
// 参数 ctx 为清理预算，cutoff 为最晚保留时刻。
// 返回值 清理副本失败时返回错误。
func (s *Service) pruneFilingWordCache(ctx context.Context, cutoff time.Time) error {
	entries, err := os.ReadDir(s.filingWordCache)
	if err != nil {
		return err
	}
	candidates := make(map[string]bool)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := entry.Name()
		key, staging := filingWordCacheKey(name)
		if !entry.IsDir() || key == "" {
			continue
		}
		info, err := entry.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.ModTime().Before(cutoff) {
			continue
		}
		if staging {
			if err := pruneFilingWordCacheEntry(ctx, s.filingWordCache, name, key, cutoff); err != nil {
				return err
			}
		} else {
			candidates[key] = true
		}
	}
	if len(candidates) == 0 {
		return nil
	}

	for key := range candidates {
		if err := pruneFilingWordCacheEntry(ctx, s.filingWordCache, key, key, cutoff); err != nil {
			return err
		}
	}
	return nil
}

// filingWordCacheKey 用途 验证目录为完整摘要副本或可归属到某个摘要锁的暂存副本。
// 参数 name 为缓存根目录中的单一条目名。
// 返回值 规范摘要和是否暂存，旧版无摘要暂存目录不参与自动删除。
func filingWordCacheKey(name string) (key string, staging bool) {
	key = name
	if part, ok := strings.CutPrefix(name, filingWordStagingPrefix); ok {
		key, _, staging = strings.Cut(part, "-")
		if !staging {
			return "", false
		}
	}
	if len(key) != 64 || strings.ToLower(key) != key {
		return "", false
	}
	if _, err := hex.DecodeString(key); err != nil {
		return "", false
	}
	return key, staging
}

// pruneFilingWordCacheEntry 用途 在摘要锁内复查缓存年龄并删除对应目录。
// 参数 ctx、root、name、key、cutoff 为预算、受控目录、条目名、摘要和保留截止点。
// 返回值 内容被占用、消失或已刷新时为空，文件系统错误则返回。
func pruneFilingWordCacheEntry(ctx context.Context, root, name, key string, cutoff time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 锁文件的 inode 不随缓存目录回收，避免等待者和新打开者锁定不同文件。
	file, err := os.OpenFile(filepath.Join(root, key+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return nil
	}
	if err != nil {
		return err
	}
	path := filepath.Join(root, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || !info.ModTime().Before(cutoff) {
		return nil
	}
	return os.RemoveAll(path)
}
