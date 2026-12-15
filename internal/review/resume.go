package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"

	"dbfilingreviewer/internal/filingaudit"
)

const (
	resumeLifetime   = 10 * time.Minute
	maxResumeCases   = 8
	maxResumeBytes   = 4 << 20
	maxResumeEntries = 256
)

type resumeCache struct {
	mu    sync.Mutex
	cases map[[32]byte]*resumeCase
}

type resumeCase struct {
	id, scope [32]byte
	idle      *time.Timer
	receipts  auditReceipts
}

// newResumeCache 用途 为单个已认证服务入口分配独立的短期续审空间。
// 参数 无。
// 返回值 不跨进程或服务实例共享的有界缓存。
func newResumeCache() *resumeCache {
	return &resumeCache{cases: make(map[[32]byte]*resumeCase)}
}

// resumeScope 用途 将审核授权、名录、模型档案、构建版本及全部原件绑定到同一版审核。
// 参数 r 为已校验的上传请求，in 为对应清单，profile 为当前模型档案或本地标识。
// 返回值 只保留不可逆摘要，原件无法完整读取时返回错误。
func resumeScope(r *http.Request, in Input, profile string) ([32]byte, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	// 同案键另作互斥索引，上版差异仅在本次终审后计算。
	in.ResumeKey, in.Previous = "", nil
	if err := enc.Encode([]any{revision, profile, in}); err != nil {
		return [32]byte{}, err
	}
	for _, item := range in.Attachments {
		file := r.MultipartForm.File[item.ID][0]
		if err := enc.Encode([]any{[]byte(file.Filename), file.Size}); err != nil {
			return [32]byte{}, err
		}
		stream, err := file.Open()
		if err != nil {
			return [32]byte{}, err
		}
		n, err := io.Copy(h, stream)
		stream.Close()
		if err != nil {
			return [32]byte{}, err
		}
		if n != file.Size {
			return [32]byte{}, io.ErrUnexpectedEOF
		}
	}
	return [32]byte(h.Sum(nil)), nil
}

// acquire 用途 互斥领取同版回执，拒绝并行重发及同键换案。
// 参数 key 为宿主随机标识，scope 为全部输入的摘要。
// 返回值 由单一请求独占的回执及零状态，拒绝时返回对应 HTTP 状态。
func (c *resumeCache) acquire(key string, scope [32]byte) (*resumeCase, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := sha256.Sum256([]byte(key))
	if entry := c.cases[id]; entry != nil {
		if entry.scope != scope || entry.idle == nil {
			return nil, http.StatusConflict
		}
		if entry.idle.Stop() {
			entry.idle = nil
			return entry, 0
		}
		// 到期回调已启动，不再复用过期回执。
		delete(c.cases, id)
	}
	if len(c.cases) >= maxResumeCases {
		return nil, http.StatusTooManyRequests
	}
	entry := &resumeCase{id: id, scope: scope}
	c.cases[id] = entry
	return entry, 0
}

// release 用途 请求完成后开始空闲倒计时，到期无须新请求即可清除回执。
// 参数 entry 为本次请求独占的缓存项。
// 返回值 无，旧倒计时不会删除同键的新记录。
func (c *resumeCache) release(entry *resumeCase) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry.idle = time.AfterFunc(resumeLifetime, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.cases[entry.id] == entry {
			delete(c.cases, entry.id)
		}
	})
}

// 同案仅一个请求持有，模型引擎通过串行检查点接口读写，不缓存上传文件或请求凭据。
type auditReceipts struct {
	relationsFor [32]byte
	data         map[string][]byte
	size         int
}

// Load 用途 按引擎核验指纹还原独立副本，防止终审修改污染下一次续审。
// 参数 ctx 为审核上下文，key 为服务端生成的回执标识。
// 返回值 还原的回执、命中标志和上下文或解码错误。
func (s *auditReceipts) Load(ctx context.Context, key string) (filingaudit.BatchResult, bool, error) {
	var batch filingaudit.BatchResult
	if err := ctx.Err(); err != nil {
		return batch, false, err
	}
	raw, found := s.data[key]
	if !found {
		return batch, false, nil
	}
	err := json.Unmarshal(raw, &batch)
	return batch, err == nil, err
}

// Save 用途 保留服务端验收的回执，达到单案上限后继续正常审核且不扩大缓存。
// 参数 ctx 为本轮上下文，key 为引擎指纹，batch 为已验收的检查点。
// 返回值 编码失败时返回错误，取消前已验收的回执仍可保存。
func (s *auditReceipts) Save(ctx context.Context, key string, batch filingaudit.BatchResult) error {
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	old, exists := s.data[key]
	if !exists && len(s.data) >= maxResumeEntries {
		return nil
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		return err
	}
	// 新回执超出限额时同键旧版也必须作废，避免下次误归到更新后的首轮范围。
	if exists {
		delete(s.data, key)
		s.size -= len(old) + len(key)
	}
	size := s.size + len(raw) + len(key)
	if size <= maxResumeBytes {
		s.data[key], s.size = raw, size
	}
	return nil
}

// BeforeRequest 用途 防止已取消的审核继续发起模型请求。
// 参数 ctx 为当前请求审核上下文。
// 返回值 任务取消或超时错误，仍有效时返回空。
func (s *auditReceipts) BeforeRequest(ctx context.Context) error {
	return ctx.Err()
}
