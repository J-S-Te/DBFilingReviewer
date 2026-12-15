package scripts

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/material"
	"dbfilingreviewer/internal/review"
)

// TestReviewerLoopback 用途 对实际服务进程验证身份、私有缓存、预读和流式审核，同一套检查可运行于 CI 镜像。
// 参数 t 为合成材料测试上下文，默认使用本地隔离服务，CI 只允许显式回环端口。
// 返回值 无，运行版本不符、出现模型调用、材料定位失败或重审丢失时失败。
func TestReviewerLoopback(t *testing.T) {
	endpoint, token, revision := reviewEndpoint(t)
	client := http.Client{
		Transport:     &http.Transport{},
		Timeout:       20 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	send := func(path string, authorized bool, status int) *http.Response {
		req := loopbackRequest(t, endpoint, path)
		if authorized {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		req.Header.Set("X-Reviewer-Revision", revision)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != status || authorized && res.Header.Get("X-Reviewer-Revision") != revision {
			t.Fatalf("审核接口 %s 返回非预期状态或版本 %d", path, res.StatusCode)
		}
		return res
	}
	send(v1.ProfilePath, false, http.StatusUnauthorized)
	profile := send(v1.ProfilePath, true, http.StatusOK)
	var identity struct {
		Revision, Profile          string
		TextEnabled, ImagesEnabled bool
	}
	if json.NewDecoder(profile.Body).Decode(&identity) != nil || identity.Revision != revision ||
		identity.Profile == "" || identity.TextEnabled || identity.ImagesEnabled {
		t.Fatal("预期独立的本地审核服务且不启用模型")
	}
	prepared := send(v1.PreparePath, true, http.StatusOK)
	var ok struct{ Prepared bool }
	if json.NewDecoder(prepared.Body).Decode(&ok) != nil || !ok.Prepared {
		t.Fatal("原件预读失败")
	}
	for range 2 {
		verifyAuditStream(t, send(v1.AuditPath, true, http.StatusOK))
	}
}

// reviewEndpoint 用途 为开发机和镜像检查创建仅本机可达的无模型测试入口。
// 参数 t 用于管理临时目录和测试服务生命周期。
// 返回值 回环入口、临时凭据与预期构建标识。
func reviewEndpoint(t *testing.T) (string, string, string) {
	t.Helper()
	if port := os.Getenv("REVIEWER_CI_PORT"); port != "" {
		n, err := strconv.Atoi(port)
		token := os.Getenv("REVIEWER_CI_TOKEN")
		revision := os.Getenv("GITHUB_SHA")
		if err != nil || n < 1 || n > 65535 || len(token) < 32 || len(revision) != 40 {
			t.Fatal("测试镜像端口、临时凭据或构建标识无效")
		}
		return "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(n)), token, revision
	}
	dir := t.TempDir()
	token := strings.Repeat("v", 32)
	reader, err := material.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	handler, err := review.HandlerWithStorage(t.Context(), token, reader, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server.URL, token, "development"
}

// loopbackRequest 用途 在内存生成一份能确定发现日期差异的合成备案表。
// 参数 t 为测试上下文，base 为受控回环服务，path 为预读、能力查询或审核路径。
// 返回值 不含真实材料及外部模型授权的请求。
func loopbackRequest(t *testing.T, base, path string) *http.Request {
	t.Helper()
	if path == v1.ProfilePath {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	manifest := v1.Request{Attachments: []v1.Attachment{{ID: "form", Kind: "filing_form"}}}
	if path == v1.AuditPath {
		manifest.ReviewProfile = v1.Comprehensive
		manifest.ResumeKey = strings.Repeat("c", 32)
	}
	meta, err := form.CreateFormField("manifest")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.NewEncoder(meta).Encode(manifest); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("form", "合成备案表.docx")
	if err != nil {
		t.Fatal(err)
	}
	doc := zip.NewWriter(part)
	file, err := doc.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	const xml = `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:r><w:t>表三（1/1）定级对象定级情况</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>定级时间</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:r><w:t>2026年5月9日</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:p><w:r><w:t>填表日期</w:t></w:r></w:p></w:tc>
<w:tc><w:p><w:r><w:t>2026年5月8日</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`
	if _, err = io.WriteString(file, xml); err != nil {
		t.Fatal(err)
	}
	if err = doc.Close(); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+path, &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	if path == v1.AuditPath {
		req.Header.Set("Accept", v1.StreamType)
	}
	return req
}

// verifyAuditStream 用途 验证初审和终态顺序，要求本地日期缺陷包含可追溯依据。
// 参数 t 为回环测试上下文，response 为独立服务的流式响应。
// 返回值 无，错误事件、异常模式、缺少可定位缺陷或缺失唯一终态时失败。
func verifyAuditStream(t *testing.T, response *http.Response) {
	t.Helper()
	if response.Header.Get("Content-Type") != v1.StreamType {
		t.Fatal("服务未提供流式审核")
	}
	dec := json.NewDecoder(response.Body)
	var initial, finished, located bool
	for {
		var ev struct {
			Type     string
			Version  int
			Coverage *v1.Coverage
			Result   *v1.Snapshot
		}
		err := dec.Decode(&ev)
		if err == io.EOF {
			break
		}
		if err != nil || ev.Version != 1 || finished {
			t.Fatal("事件流版本、边界或状态异常")
		}
		switch ev.Type {
		case "progress":
		case "initial":
			initial = ev.Coverage != nil
		case "result":
			out := ev.Result
			if !initial || out == nil || out.Mode != "local" || out.Calls != 0 || out.Comprehensive == nil ||
				out.Coverage.Status != "partial" || len(out.Checks) != 12 {
				t.Fatal("本地审核模式和覆盖异常")
			}
			finished = true
			for _, item := range out.Coverage.Conclusions {
				if item.Conclusion != "defect" || !strings.Contains(item.Reason, "定级时间") {
					continue
				}
				for _, ref := range item.Evidence {
					if ref.AttachmentID == "form" && ref.WordAnchor.Paragraph > 0 {
						located = true
					}
				}
			}
		default:
			t.Fatalf("本地审核出现非预期事件 %q", ev.Type)
		}
	}
	if !finished || !located {
		t.Fatal("未返回带原文定位的日期不一致结论")
	}
}
