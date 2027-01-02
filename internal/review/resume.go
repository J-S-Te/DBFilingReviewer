package review

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	v1 "dbfilingreviewer/api/v1"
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
	disk  *resumeDisk
}

type resumeCase struct {
	id, scope [32]byte
	idle      *time.Timer
	receipts  auditReceipts
	lock      *os.File
	lease     string
	redis     *redisResumeStore
}

// newResumeCache 用途 为单个已认证服务入口分配独立的短期续审空间。
// 参数 无。
// 返回值 不跨进程或服务实例共享的有界缓存。
func newResumeCache() *resumeCache {
	return &resumeCache{cases: make(map[[32]byte]*resumeCase)}
}

// resumeScope 用途 将业务策略、授权、名录、模型档案、构建版本及原件绑定到同一版审核。
// 参数 r 为已校验的上传请求，in 为对应清单，profile 为当前模型档案或本地标识。
// 返回值 只保留不可逆摘要，原件无法完整读取时返回错误。
func resumeScope(r *http.Request, in Input, profile string) ([32]byte, error) {
	h := sha256.New()
	enc := json.NewEncoder(h)
	// 同案键另作互斥索引，上版差异仅在本次终审后计算。
	in.ResumeKey, in.Previous = "", nil
	// 宿主可能仅重排附件，摘要按唯一身份排序，真实主审仍按原清单处理。
	in.Attachments = slices.Clone(in.Attachments)
	slices.SortFunc(in.Attachments, func(a, b v1.Attachment) int { return strings.Compare(a.ID, b.ID) })
	scope := []any{revision, profile, filingaudit.RulesDictDigest(), filingaudit.ActiveAuditPolicy(), in}
	if err := enc.Encode(scope); err != nil {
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
	// 补审会直接更新上次发布的整批结果，必须与本次目标图一起绑定。
	if in.VisualRecheck != nil {
		stream, err := openPrior(r)
		if err != nil {
			return [32]byte{}, err
		}
		defer stream.Close()
		if _, err := io.Copy(h, stream); err != nil {
			return [32]byte{}, err
		}
	}
	return [32]byte(h.Sum(nil)), nil
}

// openPrior 用途 为回执解码和单图补审指纹提供同一份受限数据源。
// 参数 r 为通过认证和表单解析的请求。
// 返回值 由调用方关闭的历史快照流，缺失、重复、超限或读取失败时返回错误。
func openPrior(r *http.Request) (io.ReadCloser, error) {
	values, files := r.MultipartForm.Value["prior"], r.MultipartForm.File["prior"]
	if len(values)+len(files) != 1 {
		return nil, http.ErrMissingFile
	}
	if len(values) == 1 {
		if size := len(values[0]); size == 0 || size > v1.MaxPriorBytes {
			return nil, io.ErrUnexpectedEOF
		}
		return io.NopCloser(strings.NewReader(values[0])), nil
	}
	if files[0].Size <= 0 || files[0].Size > v1.MaxPriorBytes {
		return nil, io.ErrUnexpectedEOF
	}
	return files[0].Open()
}

// acquire 用途 互斥领取同版回执，拒绝并行重发及同键换案。
// 参数 key 为宿主随机标识，scope 为全部输入的摘要。
// 返回值 由单一请求独占的回执及零状态，拒绝时返回对应 HTTP 状态。
func (c *resumeCache) acquire(key string, scope [32]byte) (*resumeCase, int) {
	id := sha256.Sum256([]byte(key))
	if c.disk != nil {
		return c.disk.acquire(id, scope)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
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

// release 用途 请求完成后释放本案文件锁，内存模式开始空闲倒计时。
// 参数 entry 为本次请求独占的缓存项。
// 返回值 无，旧倒计时不会删除同键的新记录。
func (c *resumeCache) release(entry *resumeCase) {
	if entry.lock != nil {
		// 旧回调可能迟到。先终止本次写入资格，再释放案卷锁给下一个请求。
		entry.receipts.mu.Lock()
		defer entry.receipts.mu.Unlock()
		entry.receipts.failure = errResumeStorage
		entry.lock.Close()
		return
	}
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
	mu             sync.Mutex
	flush          func() error
	failure        error
	relationsFor   [32]byte
	calls, tokens  int64
	summaryElapsed time.Duration
	summaryStarted time.Time
	data           map[string][]byte
	size           int
}

// Load 用途 按引擎核验指纹还原独立副本，防止终审修改污染下一次续审。
// 参数 ctx 为审核上下文，key 为服务端生成的回执标识。
// 返回值 还原的回执、命中标志和上下文或解码错误。
func (s *auditReceipts) Load(ctx context.Context, key string) (filingaudit.BatchResult, bool, error) {
	var batch filingaudit.BatchResult
	if err := ctx.Err(); err != nil {
		return batch, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return batch, false, s.failure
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
// 返回值 编码或持久化失败时返回错误，取消前已验收的回执仍可保存。
func (s *auditReceipts) Save(ctx context.Context, key string, batch filingaudit.BatchResult) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(key, batch)
}

// saveLocked 用途 在持有回执锁时完成一次保存，确保指纹和对应结果同批发布。
// 参数 key 为检查点名称，batch 为已完成的审核回执。
// 返回值 编码或持久化时的错误。
func (s *auditReceipts) saveLocked(key string, batch filingaudit.BatchResult) error {
	if s.failure != nil {
		return s.failure
	}
	if s.data == nil {
		s.data = make(map[string][]byte)
	}
	old, exists := s.data[key]
	if !exists && len(s.data) >= maxResumeEntries {
		return nil
	}
	raw, err := json.Marshal(batch)
	if err != nil {
		s.failure = err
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
	if s.flush != nil && (exists || size <= maxResumeBytes) {
		s.failure = s.flush()
	}
	return s.failure
}

// BeforeRequest 用途 防止已取消的审核继续发起模型请求。
// 参数 ctx 为当前请求审核上下文。
// 返回值 任务取消或超时错误，仍有效时返回空。
func (s *auditReceipts) BeforeRequest(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.storageError()
}

// storageError 用途 将引擎已捕获的落盘错误传回服务，防止错误声称可续审。
// 参数 无，允许未请求续审时的空接收者。
// 返回值 最近一次持久化错误，未启用或写入成功时为空。
func (s *auditReceipts) storageError() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.failure
}

// modelBudget 用途 加载本案已使用和在途预扣的模型额度，续审沿用同一预算。
// 参数 无，无续审标识时接收者为空。
// 返回值 累计请求数和累计令牌数，首次审核返回两个零值。
func (s *auditReceipts) modelBudget() (int64, int64) {
	if s == nil {
		return 0, 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls, s.tokens
}

// saveModelBudget 用途 在模型请求前预扣额度并在返回后按实际用量结算。
// 参数 calls 为本案累计调用次数，tokens 为累计令牌数，调用方串行结算。
// 返回值 负额度或持久化失败时返回错误，并阻止进一步调用。
func (s *auditReceipts) saveModelBudget(calls, tokens int64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failure != nil {
		return s.failure
	}
	if calls < 0 || tokens < 0 {
		s.failure = errResumeStorage
		return s.failure
	}
	if s.calls == calls && s.tokens == tokens {
		return nil
	}
	s.calls, s.tokens = calls, tokens
	if s.flush != nil {
		s.failure = s.flush()
	}
	return s.failure
}
