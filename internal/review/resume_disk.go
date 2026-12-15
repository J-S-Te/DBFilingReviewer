package review

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	resumeDirectory = ".audit-resume-v1"
	diskResumeTTL   = 24 * time.Hour
	diskResumeCases = 256
	// 加密前的 JSON 包含经过 base64 编码的回执及其指纹。
	diskResumeBytes = 2 * maxResumeBytes
)

var errResumeStorage = errors.New("续审检查点存储不可用")

type resumeDisk struct {
	root   string
	cipher cipher.AEAD
}

type diskSnapshot struct {
	Scope          [32]byte
	RelationsFor   [32]byte
	Calls, Tokens  int64
	SummaryElapsed time.Duration
	Saved          time.Time
	Data           map[string][]byte
}

// newPersistentResumeCache 用途 在服务私有卷中创建按服务凭据隔离的加密检查点。
// 参数 dir 为本机受信缓存目录，token 为用于派生独立存储密钥的服务凭据。
// 返回值 跨进程使用的续审仓或不包含机器路径的错误。
func newPersistentResumeCache(dir, token string) (*resumeCache, error) {
	if dir == "" || len(strings.TrimSpace(token)) < 32 {
		return nil, errResumeStorage
	}
	root := filepath.Join(dir, resumeDirectory)
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, errResumeStorage
	}
	// 仅当服务账户独占目录时才允许缓存，绝不接管或修改已有目录权限。
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errResumeStorage
	}
	h := hmac.New(sha256.New, []byte(token))
	h.Write([]byte("dbfilingreviewer/" + resumeDirectory + "/aes-256-gcm"))
	block, err := aes.NewCipher(h.Sum(nil))
	if err != nil {
		return nil, errResumeStorage
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, errResumeStorage
	}
	return &resumeCache{disk: &resumeDisk{root: root, cipher: box}}, nil
}

// acquire 用途 跨进程领取同一份案件，恢复前验证密文和授权范围。
// 参数 id 为续审键摘要，scope 绑定本次输入和模型版本。
// 返回值 独占回执及零状态，或冲突、已满、服务不可用状态。
func (d *resumeDisk) acquire(id, scope [32]byte) (*resumeCase, int) {
	lock, status := d.claim(hex.EncodeToString(id[:]))
	if status != 0 {
		return nil, status
	}
	entry := &resumeCase{id: id, scope: scope, lock: lock}
	entry.receipts.flush = func() error { return d.persist(entry) }
	if status = d.restore(entry); status != 0 {
		lock.Close()
		return nil, status
	}
	return entry, 0
}

// claim 用途 将目录计数与同案加锁串行化，模型执行仅持有自己的目录锁。
// 参数 name 是固定长度的 SHA-256 十六进制标识。
// 返回值 由调用者关闭的目录锁和零状态，失败时为对应 HTTP 状态。
func (d *resumeDisk) claim(name string) (*os.File, int) {
	root, err := lockResumeDir(d.root, syscall.LOCK_EX)
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	defer root.Close()
	dir := filepath.Join(d.root, name)
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		count, err := d.sweep()
		if err != nil {
			return nil, http.StatusServiceUnavailable
		}
		if count >= diskResumeCases {
			return nil, http.StatusTooManyRequests
		}
		if err = os.Mkdir(dir, 0700); err != nil {
			return nil, http.StatusServiceUnavailable
		}
	}
	lock, err := lockResumeDir(dir, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, http.StatusConflict
	}
	if err != nil {
		return nil, http.StatusServiceUnavailable
	}
	return lock, 0
}

// lockResumeDir 用途 以目录本身作为稳定锁，允许持锁期间原子替换检查点文件。
// 参数 dir 为服务私有目录，flags 为加锁模式。
// 返回值 独占锁文件或打开、权限及加锁错误，关闭文件释放锁。
func lockResumeDir(dir string, flags int) (*os.File, error) {
	f, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil || info.Mode().Perm()&0077 != 0 {
		f.Close()
		return nil, errResumeStorage
	}
	if err := syscall.Flock(int(f.Fd()), flags); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// sweep 用途 统计有效任务，只清理已超期且没有请求正在使用的自有目录。
// 参数 无，调用方必须持有仓库根目录锁。
// 返回值 剩余任务数和目录访问错误。
func (d *resumeDisk) sweep() (int, error) {
	entries, err := os.ReadDir(d.root)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, item := range entries {
		if !item.IsDir() || len(item.Name()) != 2*sha256.Size {
			continue
		}
		if _, err := hex.DecodeString(item.Name()); err != nil {
			continue
		}
		count++
		info, err := item.Info()
		if err != nil {
			return count, err
		}
		if time.Since(info.ModTime()) >= diskResumeTTL {
			removed, err := pruneResumeCase(filepath.Join(d.root, item.Name()))
			if err != nil {
				return count, err
			}
			if removed {
				count--
			}
		}
	}
	return count, nil
}

// pruneResumeCase 用途 在锁内复查过期时间，仅删除本服务产生的检查点文件。
// 参数 dir 为经核验的案卷目录。
// 返回值 是否删除了案卷及文件系统错误，正在执行或刚更新的检查点原样保留。
func pruneResumeCase(dir string) (bool, error) {
	lock, err := lockResumeDir(dir, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer lock.Close()
	info, err := lock.Stat()
	if err != nil || time.Since(info.ModTime()) < diskResumeTTL {
		return false, err
	}
	for _, name := range []string{"snapshot", "next"} {
		err := os.Remove(filepath.Join(dir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	err = os.Remove(dir)
	return err == nil, err
}

// restore 用途 校验同版已验收回执，损坏或密钥不匹配时拒绝静默重新计费。
// 参数 entry 为已持有文件锁的任务，包含本次声明的范围。
// 返回值 零代表已恢复或已安全初始化，非零为请求失败状态。
func (d *resumeDisk) restore(entry *resumeCase) int {
	path := filepath.Join(entry.lock.Name(), "snapshot")
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		if d.persist(entry) != nil {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	if err != nil {
		return http.StatusServiceUnavailable
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > diskResumeBytes {
		return http.StatusServiceUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(f, diskResumeBytes+1))
	if err != nil || len(raw) > diskResumeBytes {
		return http.StatusServiceUnavailable
	}
	plain, err := d.cipher.Open(nil, nil, raw, entry.id[:])
	var saved diskSnapshot
	if err != nil || json.Unmarshal(plain, &saved) != nil || len(saved.Data) > maxResumeEntries {
		return http.StatusServiceUnavailable
	}
	if time.Since(saved.Saved) >= diskResumeTTL {
		if d.persist(entry) != nil {
			return http.StatusServiceUnavailable
		}
		return 0
	}
	if saved.Scope != entry.scope {
		return http.StatusConflict
	}
	for key, data := range saved.Data {
		entry.receipts.size += len(key) + len(data)
	}
	if entry.receipts.size > maxResumeBytes || saved.Calls < 0 || saved.Tokens < 0 || saved.SummaryElapsed < 0 {
		return http.StatusServiceUnavailable
	}
	entry.receipts.summaryElapsed = saved.SummaryElapsed
	entry.receipts.calls, entry.receipts.tokens = saved.Calls, saved.Tokens
	entry.receipts.data = saved.Data
	entry.receipts.relationsFor = saved.RelationsFor
	return 0
}

// persist 用途 加密并原子保存已验收回执，绑定任务防止跨案替换。
// 参数 entry 是当前独占任务及已校验回执，不含上传原件或服务凭据。
// 返回值 写入失败时返回存储错误，成功时可从持久卷恢复。
func (d *resumeDisk) persist(entry *resumeCase) error {
	snapshot := diskSnapshot{
		Scope: entry.scope, RelationsFor: entry.receipts.relationsFor,
		Calls: entry.receipts.calls, Tokens: entry.receipts.tokens,
		SummaryElapsed: entry.receipts.elapsedSummary(),
		Saved:          time.Now(), Data: entry.receipts.data,
	}
	plain, err := json.Marshal(snapshot)
	if err != nil || len(plain)+d.cipher.Overhead() > diskResumeBytes {
		return errResumeStorage
	}
	raw := d.cipher.Seal(nil, nil, plain, entry.id[:])
	dir := entry.lock.Name()
	temp := filepath.Join(dir, "next")
	// 上次进程崩溃留下的半份密文不能被用作续审依据。
	if err := os.Remove(temp); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errResumeStorage
	}
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errResumeStorage
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return errResumeStorage
	}
	if os.Rename(temp, filepath.Join(dir, "snapshot")) != nil || entry.lock.Sync() != nil {
		return errResumeStorage
	}
	return nil
}
