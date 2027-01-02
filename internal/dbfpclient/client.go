// Package dbfpclient 通过解析服务的 HTTP 接口提交单件 PDF 并核对回包。
package dbfpclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Client 由审核器后端配置完整 HTTPS 地址和令牌，禁止使用上传者提供的地址。
type Client struct {
	Endpoint  string
	Token     string
	transport http.RoundTripper
}

// 用途 限制后端地址，禁止携带凭据或查询参数，明文仅供回环测试。
// 参数 endpoint 是含请求路径的完整服务地址。
// 返回值 地址合法且传输方式符合要求时为真。
func validEndpoint(endpoint string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" ||
		u.ForceQuery || strings.Contains(endpoint, "#") || u.Path == "" ||
		strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() != "" {
		port, err := strconv.ParseUint(u.Port(), 10, 16)
		if err != nil || port == 0 {
			return false
		}
	}
	return u.Scheme == "https" || u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()
}

// 用途 阻止无效的 Bearer 令牌进入 HTTP 请求或底层错误。
// 参数 token 是从后端受控配置读取的原始令牌。
// 返回值 令牌非空且仅包含可见 ASCII 字符时为真。
func validToken(token string) bool {
	return token != "" && strings.IndexFunc(token, func(r rune) bool {
		return r <= ' ' || r > '~'
	}) == -1
}

// Input 来自主审授权上下文。归档成员使用外层附件 ID 和独立成员 ID。
type Input struct {
	AttachmentID string `json:"attachmentId"`
	MemberID     string `json:"memberId,omitempty"`
	KindHint     string `json:"kindHint,omitempty"`
	AllowOCR     bool   `json:"allowOcr"`
	AllowText    bool   `json:"allowText"`
	AllowVisual  bool   `json:"allowVisual"`
}

// Result 保留类型化文档、作业号和原始回包。Rejected 为真时不应启动字段审核。
type Result struct {
	Document               *Document
	Job, Version, Coverage string
	Rejected               bool
	Page                   int
	Quote                  string
	Raw                    json.RawMessage
}

// HTTPError 返回受控状态，调用者不得用服务端原始错误正文构造审核问题。
type HTTPError struct {
	Status int
	Job    string
}

// Error 用途 仅公开受控 HTTP 状态。
// 参数 无。
// 返回值 不会包含材料、令牌或服务端错误正文的错误描述。
func (e HTTPError) Error() string { return fmt.Sprintf("DBFP HTTP %d", e.Status) }

var jobID = regexp.MustCompile("^job-[0-9]+$")
var errInvalid = errors.New("DBFP 响应未通过身份、版本或契约校验")

// Parse 用途 提交单件原始 PDF，核对回包身份并区分服务异常和材料驳回。
// 参数 ctx 为办件上下文，in 提供来源与授权，src 为原件，size 为字节数。
// 返回值 验源后的文档或驳回回执，失败时返回空结果和安全错误。
func (c Client) Parse(ctx context.Context, in Input, src io.ReaderAt, size int64) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	// 直接调用交接客户端且没有上游预算时，保留原客户端的兜底时限。
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 33*time.Minute)
		defer cancel()
	}
	if !validEndpoint(c.Endpoint) || !validToken(c.Token) || !in.valid() ||
		src == nil || size < 1 || size > 20<<20 {
		return Result{}, errors.New("DBFP 配置、输入或授权不完整")
	}
	// 即使直接用 Client 字面量构造客户端，也不能回落到系统默认信任池。
	if c.transport == nil {
		c = NewService(c.Endpoint, c.Token)
		if c.transport == nil {
			return Result{}, errors.New("DBFP 无法加载专用证书")
		}
	}
	req, digest, err := c.request(ctx, in, src, size)
	if err != nil {
		return Result{}, err
	}
	client := http.Client{
		Transport: c.transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, errors.New("DBFP 请求失败")
	}
	defer resp.Body.Close()
	return c.response(ctx, in, digest, resp)
}

// 用途 拒绝空来源、无效身份编码及超出授权的视觉请求。
// 参数 无。
// 返回值 来源和权限组合符合请求约束时为真。
func (in Input) valid() bool {
	if strings.TrimSpace(in.AttachmentID) == "" || !utf8.ValidString(in.AttachmentID) ||
		!utf8.ValidString(in.MemberID) || in.MemberID != "" && strings.TrimSpace(in.MemberID) == "" ||
		in.AllowVisual && !in.AllowText {
		return false
	}
	switch in.KindHint {
	case "", "filing_form", "classification_report", "filing_document", "certificate", "unknown":
		return true
	}
	return false
}

type uploadSource struct {
	ctx context.Context
	src io.ReaderAt
}

// ReadAt 用途 在每次复制原件前确认办件仍有效，避免取消后继续读取剩余材料。
// 参数 p 为目标缓冲区，off 是原件字节偏移。
// 返回值 已读字节数，以及上下文错误或原始读取错误。
func (s uploadSource) ReadAt(p []byte, off int64) (int, error) {
	if err := s.ctx.Err(); err != nil {
		return 0, err
	}
	return s.src.ReadAt(p, off)
}

// 用途 在一次读取中构造源文件与清单，避免上传内容与摘要不一致。
// 参数 ctx 为办件上下文，in 为身份和授权，src 为 PDF，size 为字节数。
// 返回值 带授权的请求、原件摘要和打包错误。
func (c Client) request(
	ctx context.Context, in Input, src io.ReaderAt, size int64,
) (*http.Request, string, error) {
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	f, err := w.CreateFormFile("source", "source.pdf")
	if err != nil {
		return nil, "", errors.New("DBFP 创建文件字段失败")
	}
	hash := sha256.New()
	source := io.NewSectionReader(uploadSource{ctx, src}, 0, size)
	n, err := io.Copy(io.MultiWriter(f, hash), source)
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}
	if err != nil || n != size {
		return nil, "", errors.New("DBFP 读取原件失败")
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	manifest, err := json.Marshal(struct {
		Input
		SHA string `json:"sha256"`
	}{in, digest})
	if err != nil || w.WriteField("manifest", string(manifest)) != nil || w.Close() != nil {
		return nil, "", errors.New("DBFP 编码失败")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, &buf)
	if err != nil {
		return nil, "", errors.New("DBFP 构造请求失败")
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req, digest, nil
}

// response 用途 校验状态、作业号、媒体类型和响应预算，错误仅保留受控诊断信息。
// 参数 ctx 为办件上下文，in 为身份和授权，digest 为原件摘要，resp 为响应。
// 返回值 通过校验的结果，异常时返回空结果和受控错误。
func (c Client) response(
	ctx context.Context, in Input, digest string, resp *http.Response,
) (Result, error) {
	failure := HTTPError{Status: resp.StatusCode}
	jobs := resp.Header.Values("X-DBFP-Job")
	if len(jobs) == 1 && len(jobs[0]) <= 64 && jobID.MatchString(jobs[0]) {
		failure.Job = jobs[0]
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusUnprocessableEntity {
		return Result{}, failure
	}
	if err != nil || typ != "application/json" || len(resp.Header.Values("Content-Type")) != 1 {
		if resp.StatusCode == http.StatusOK {
			return Result{}, errInvalid
		}
		return Result{}, failure
	}
	if len(jobs) != 1 || !jobID.MatchString(jobs[0]) {
		return Result{}, errInvalid
	}
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil || len(raw) > limit {
		return Result{}, errors.New("DBFP 响应不可读或过大")
	}
	return c.decode(ctx, in, digest, jobs[0], resp.StatusCode, raw)
}
