// Package client 通过 HTTP 调用独立备案审核服务，不依赖引擎、名录库或模型密钥。
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	v1 "dbfilingreviewer/api/v1"
)

// Client 在宿主后端复用，地址和服务凭据来自受信配置。
type Client struct {
	base, token string
	http        *http.Client
}

type HTTPError struct {
	Status     int
	RetryAfter string
}

// Error 用途 隔离服务响应正文，防止错误日志包含原件或凭据。
// 参数 无。
// 返回值 HTTP 状态说明。
func (e *HTTPError) Error() string { return fmt.Sprintf("备案审核接口返回 HTTP %d", e.Status) }

// New 用途 建立只允许本机明文或 HTTPS 的服务端客户端，禁止转发材料到重定向地址。
// 参数 base 为服务根地址，token 为宿主后端保管的审核服务凭据。
// 返回值 可并发使用的客户端，或不含输入内容的配置错误。
func New(base, token string) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery ||
		len(strings.TrimSpace(token)) < 32 || strings.ContainsAny(token, "\r\n") {
		return nil, errors.New("请核对审核服务根地址和凭据")
	}
	local := u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(local && u.Scheme == "http") {
		return nil, errors.New("跨主机调用须使用 HTTPS")
	}
	return &Client{base: strings.TrimRight(base, "/"), token: token, http: &http.Client{
		Timeout: 11 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

// Ready 用途 验证审核进程可响应，不触发模型。
// 参数 ctx 控制截止时间和取消。
// 返回值 服务未就绪或网络错误，成功返回 nil。
func (c *Client) Ready(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := c.call(ctx, http.MethodGet, v1.ReadyPath, "", nil)
	if err != nil {
		return err
	}
	var state struct{ Status string }
	if json.Unmarshal(raw, &state) != nil || state.Status != "ready" {
		return errors.New("备案审核服务尚未就绪")
	}
	return nil
}

// Audit 用途 调用一次审核，不自动重发可能产生费用的请求。
// 参数 ctx 为宿主任务上下文，in 为同一版材料、授权和可选名录，文件流由调用方关闭。
// 返回值 已解析的快照和完整原始 JSON，或网络、服务状态、契约错误。
func (c *Client) Audit(ctx context.Context, in v1.Request) (*v1.Snapshot, error) {
	body, kind, err := upload(in)
	if err != nil {
		return nil, err
	}
	raw, err := c.call(ctx, http.MethodPost, v1.AuditPath, kind, body)
	if err != nil {
		return nil, err
	}
	var out v1.Snapshot
	if json.Unmarshal(raw, &out) != nil || out.Coverage.Status == "" ||
		len(out.Checks) == 0 && !pdfStoppedSnapshot(in, out) ||
		(out.Mode != "local" && out.Mode != "model" && out.Mode != "partial") ||
		in.ReviewProfile == v1.Comprehensive && out.Comprehensive == nil {
		return nil, errors.New("审核服务未返回所请求的审核快照")
	}
	out.RawJSON = raw
	return &out, nil
}

// pdfStoppedSnapshot 用途 仅接受已授权且有逐件解析状态和缺口的空检查快照。
// 参数 in 为原始办件清单，out 为服务端明确返回的部分审核快照。
// 返回值 原件在审核前停止且快照中每项均能回溯到本批附件时为真。
func pdfStoppedSnapshot(in v1.Request, out v1.Snapshot) bool {
	if !in.AuthorizePDF || out.Mode != "partial" || out.Checks == nil || out.Coverage.Status != "partial" ||
		len(out.Coverage.Gaps) == 0 || len(out.Coverage.PDFParses) == 0 {
		return false
	}
	ids := make(map[string]bool, len(in.Attachments))
	for _, file := range in.Attachments {
		ids[file.ID] = true
	}
	for _, receipt := range out.Coverage.PDFParses {
		if !ids[receipt.AttachmentID] {
			return false
		}
		switch receipt.Status {
		case "rejected":
			if receipt.Code != "ZERO_CHECKBOX" || receipt.Page < 1 || receipt.Quote == "" {
				return false
			}
		case "failed", "parsed":
		default:
			return false
		}
	}
	return true
}

// upload 用途 校验可选续审标识，按清单顺序拼接各原件流和 multipart 头。
// 参数 in 为单版审核请求。
// 返回值 串行读取器、媒体类型，或清单及文件错误。
func upload(in v1.Request) (io.Reader, string, error) {
	if !v1.ValidResumeKey(in.ResumeKey) {
		return nil, "", errors.New("请核对续审标识格式")
	}
	if len(in.Attachments) == 0 || len(in.Attachments) > v1.MaxAttachments ||
		in.AuthorizeOCR && !in.AuthorizePDF || in.AuthorizePDF && in.VisualRecheck != nil ||
		in.AuthorizeImages && !in.AuthorizeText || in.Level < 0 || in.Level > 5 ||
		in.ReviewProfile != "" && in.ReviewProfile != v1.Comprehensive {
		return nil, "", errors.New("请核对审核策略、授权、定级或附件数")
	}
	data, err := json.Marshal(in)
	if err != nil || len(data) > v1.MaxManifestBytes {
		return nil, "", errors.New("审核清单无效或超过 256 KiB")
	}
	var headers bytes.Buffer
	w := multipart.NewWriter(&headers)
	if err := w.WriteField("manifest", string(data)); err != nil {
		return nil, "", err
	}
	seen := map[string]bool{}
	var parts []io.Reader
	for _, a := range in.Attachments {
		if a.Body == nil || a.ID == "" || len(a.ID) > 128 || seen[a.ID] || a.Filename == "" ||
			strings.ContainsAny(a.ID+a.Filename, "\r\n\x00/\\") {
			return nil, "", errors.New("附件标识重复或原件无效")
		}
		seen[a.ID] = true
		if _, err := w.CreateFormFile(a.ID, a.Filename); err != nil {
			return nil, "", err
		}
		parts = append(parts, bytes.NewReader(bytes.Clone(headers.Bytes())), a.Body)
		headers.Reset()
	}
	if err := w.Close(); err != nil {
		return nil, "", err
	}
	parts = append(parts, &headers)
	return io.MultiReader(parts...), w.FormDataContentType(), nil
}

// call 用途 统一发送单次服务请求并限制回包大小。
// 参数 ctx 为任务上下文，method 和 path 为固定的请求方法和路径，kind 为上传类型，body 为请求流。
// 返回值 原始 JSON 或可由宿主区分的错误，不透传不可信响应正文。
func (c *Client) call(ctx context.Context, method, path, kind string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", kind)
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, &HTTPError{res.StatusCode, res.Header.Get("Retry-After")}
	}
	const limit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > limit {
		return nil, errors.New("审核快照超过 64 MiB")
	}
	return raw, nil
}
