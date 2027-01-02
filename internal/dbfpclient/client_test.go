package dbfpclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

// 用途 读取交接包合成回包，避免测试依赖仓库以外的文件。
// 参数 t 记录测试失败，name 是不带扩展名的回包文件名。
// 返回值 JSON 原文，读取失败则终止当前测试。
func sample(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// 用途 用合成来源校验文档，允许在测试中单独修改办件授权。
// 参数 raw 为回包正文，in 为本次请求身份与授权。
// 返回值 文档结果或校验错误。
func decodeSample(raw []byte, in Input) (Result, error) {
	var source struct{ Source Source }
	if err := json.Unmarshal(raw, &source); err != nil {
		return Result{}, err
	}
	return (Client{}).decode(
		context.Background(), in, source.Source.SHA256, "job-1", http.StatusOK, raw,
	)
}

var authorized = Input{
	AttachmentID: "synthetic", AllowOCR: true, AllowText: true, AllowVisual: true,
}

// TestDocumentRoundTrip 用途 确保合成样例的重复项、冲突读数、空槽及证据完整保留。
// 参数 t 记录测试失败。
// 返回值 无。
func TestDocumentRoundTrip(t *testing.T) {
	names := []string{"form", "report", "annotation", "conflict", "proof", "topology", "document"}
	for _, name := range names {
		raw := sample(t, name)
		r, err := decodeSample(raw, authorized)
		if err != nil || r.Document == nil || r.Rejected || !bytes.Equal(r.Raw, raw) {
			t.Fatalf("%s 未正确接收文档：%v", name, err)
		}
		if len(r.Document.PagesByBlock()) != len(r.Document.Blocks) {
			t.Fatal(name, "原件页映射不完整")
		}
		out, err := json.Marshal(r.Document)
		var got, want any
		if err != nil || json.Unmarshal(raw, &want) != nil ||
			json.Unmarshal(out, &got) != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(name, "回包字段丢失")
		}
	}
}

// TestAuthorization 用途 禁止使用未授权或失败通道的读数，允许明确未执行的任务。
// 参数 t 记录测试失败。
// 返回值 无。
func TestAuthorization(t *testing.T) {
	denied := Input{AttachmentID: "synthetic"}
	if _, err := decodeSample(sample(t, "document"), denied); err != nil {
		t.Fatal("未执行的 OCR 不应阻止接收原件证据", err)
	}
	for _, channel := range []string{"OCR", "VLM"} {
		in := authorized
		if channel == "OCR" {
			in.AllowOCR = false
		} else {
			in.AllowVisual = false
		}
		r, err := decodeSample(sample(t, "conflict"), in)
		if err == nil || r.Document != nil || r.Rejected {
			t.Error("误用未授权通道", channel)
		}
	}
}

// TestInvalidDocument 用途 验源、引用、字段状态或契约错误时不得输出可用文档。
// 参数 t 记录测试失败。
// 返回值 无。
func TestInvalidDocument(t *testing.T) {
	for _, tc := range []struct{ file, before, after string }{
		{"document", `"version": "1.0.0"`, `"version": "9.0.0"`},
		{"document", `"blocks": [`, `"new":0,"blocks": [`},
		{"document", `"memberId": null,`, ""},
		{"document", `"notObserved": []`, `"notObserved": null`},
		{"document", `"objectId": null`, `"wrong": null`},
		{"document", `"records": []`, `"records": [],"records":[]`},
		{"document", `"page": 1`, `"page": 2`},
		{"document", `"target": "ocr"`, `"target": "ocr", "task":"bad"`},
		{"document", `"type": "TEXT"`, `"type": "CELL"`},
		{"document", `"attachmentId": "synthetic"`, `"attachmentId": "other"`},
		{"document", `"attachmentId":`, `"attachmentId":"other", "attachmentId":`},
		{"document", `"text":`, `"Text":`},
		{"conflict", `"block": "pic"`, `"block": "x"`},
		{"conflict", `"task": "o"`, `"task": "v"`},
		{"conflict", `"task": "o"`, `"task": "retry"`},
		{"conflict", `"state": "SUCCEEDED"`, `"state": "FAILED"`},
		{"conflict", `"state": "CONFLICT"`, `"state": "CONFLICT", "raw":"6"`},
		{"conflict", `"slot": "slot"`, `"slot": "missing"`},
		{"form", `"selected": "YES"`, `"selected": "undecided"`},
		{"form", `"slot": 1`, `"slot": 0`},
		{"form", `"origin": "PDF_TEXT"`, `"origin": "OCR"`},
		{"report", `"figure": "fig"`, `"figure": "title"`},
	} {
		raw := sample(t, tc.file)
		bad := bytes.Replace(raw, []byte(tc.before), []byte(tc.after), 1)
		if !json.Valid(bad) || bytes.Equal(raw, bad) {
			t.Fatal("测试没有构造出目标回包", tc.before)
		}
		if r, err := decodeSample(bad, authorized); err == nil || r.Document != nil || r.Rejected {
			t.Error("错误接收无效回包", tc.before, tc.after)
		}
	}
}

// TestRejectWrongIdentity 用途 确认仅完整、验源、获授权的 422 才能触发重新导出。
// 参数 t 记录测试失败。
// 返回值 无。
func TestRejectWrongIdentity(t *testing.T) {
	raw := sample(t, "rejection")
	var d struct{ Source Source }
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ before, after string }{
		{"ZERO_CHECKBOX", "OTHER"},
		{"REJECTED", "NOT_REJECTED"},
		{"PDF_TEXT", "OCR"},
		{`"page": 1`, `"page": 2`},
		{`"memberId": ""`, `"memberId": null`},
		{`"memberId": ""`, `"memberId": "other"`},
		{d.Source.SHA256, strings.Repeat("0", 64)},
		{`"quote":`, `"unknown":`},
		{`"code":`, `"code":"OTHER", "code":`},
	} {
		bad := bytes.Replace(raw, []byte(tc.before), []byte(tc.after), 1)
		in := Input{AttachmentID: "synthetic"}
		r, err := (Client{}).decode(t.Context(), in, d.Source.SHA256, "job-123", 422, bad)
		if err == nil || r.Rejected || r.Raw != nil {
			t.Error("错误接收驳回", tc.before, tc.after)
		}
	}
}

// TestParseAPI 用途 通过回环 HTTP 核对每件 PDF 的上传、摘要、授权和结果分流。
// 参数 t 记录测试失败。
// 返回值 无。
func TestParseAPI(t *testing.T) {
	pdf := []byte("synthetic input")
	sha := fmt.Sprintf("%x", sha256.Sum256(pdf))
	for status, name := range map[int]string{200: "document", 422: "rejection"} {
		raw := sample(t, name)
		var doc struct{ Source Source }
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		raw = bytes.Replace(raw, []byte(doc.Source.SHA256), []byte(sha), 1)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			verifyUpload(t, r, pdf, sha)
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("X-DBFP-Job", "job-1")
			w.WriteHeader(status)
			w.Write(raw)
		}))
		t.Cleanup(server.Close)
		client := NewService(server.URL+"/v1/parse", "test")
		result, err := client.Parse(t.Context(), authorized, bytes.NewReader(pdf), int64(len(pdf)))
		if status == 422 && (result.Page != 1 || result.Quote != "本表中有选择的地方请在选项左侧“0”划“√”") {
			t.Error("未保留已验源的原句和物理页")
		}
		if status == 200 && result.Quote != "" {
			t.Error("普通文档不应有驳回原文")
		}
		if err != nil || result.Rejected != (status == 422) ||
			(result.Document != nil) != (status == 200) || result.Job != "job-1" ||
			!bytes.Equal(result.Raw, raw) {
			t.Fatal("回包分流错误", err)
		}
	}
}

// 用途 从本地测试服务实际收到的 multipart 请求核对身份和授权。
// 参数 t 记录失败，r 为上传请求，pdf 为原件，sha 为预期摘要。
// 返回值 无。
func verifyUpload(t *testing.T, r *http.Request, pdf []byte, sha string) {
	t.Helper()
	if r.Method != "POST" || r.URL.Path != "/v1/parse" ||
		r.Header.Get("Authorization") != "Bearer test" || r.ParseMultipartForm(1<<20) != nil {
		t.Error("HTTP 请求不符合交接协议")
		return
	}
	file, header, err := r.FormFile("source")
	if err != nil {
		t.Error(err)
		return
	}
	defer file.Close()
	uploaded, err := io.ReadAll(file)
	var manifest struct {
		Input
		SHA string `json:"sha256"`
	}
	if err != nil || header.Filename != "source.pdf" || !bytes.Equal(uploaded, pdf) ||
		len(r.MultipartForm.File["source"]) != 1 || len(r.MultipartForm.Value["manifest"]) != 1 ||
		json.Unmarshal([]byte(r.FormValue("manifest")), &manifest) != nil ||
		manifest.SHA != sha || manifest.Input != authorized {
		t.Error("上传内容、身份或授权错误")
	}
}

// TestTransportFailures 用途 普通失败、重定向和非 JSON 的 422 不得泄密或重试。
// 参数 t 记录测试失败。
// 返回值 无。
func TestTransportFailures(t *testing.T) {
	for _, status := range []int{302, 403, 422, 429, 504} {
		var calls atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.URL.Path != "/v1/parse" {
				t.Error("错误跟随重定向")
			}
			w.Header().Set("Location", "/other")
			http.Error(w, "private message", status)
		}))
		t.Cleanup(server.Close)
		client := NewService(server.URL+"/v1/parse", "private-token")
		r, err := client.Parse(t.Context(), authorized, strings.NewReader("pdf"), 3)
		var code HTTPError
		if calls.Load() != 1 || !errors.As(err, &code) || code.Status != status || r.Rejected ||
			r.Document != nil || strings.Contains(err.Error(), "private") {
			t.Error(status, err)
		}
	}
}

// TestMemberIdentity 用途 验证归档成员的作业标识和原件摘要不能在同名成员间复用。
// 参数 t 记录测试失败。
// 返回值 无。
func TestMemberIdentity(t *testing.T) {
	raw := sample(t, "form")
	raw = bytes.Replace(raw, []byte(`"memberId": null`), []byte(`"memberId": "m-1"`), 1)
	sha := strings.Repeat("a", 64)
	for _, tc := range []struct {
		member, digest, job string
		ok                  bool
	}{
		{"m-1", sha, "job-1", true},
		{"m-2", sha, "job-1", false},
		{"", sha, "job-1", false},
		{"m-1", sha, "", false},
		{"m-1", sha, "wrong", false},
		{"m-1", strings.Repeat("0", 64), "job-1", false},
	} {
		in := authorized
		in.MemberID = tc.member
		r, err := (Client{}).decode(t.Context(), in, tc.digest, tc.job, 200, raw)
		if (err == nil) != tc.ok || (r.Document != nil) != tc.ok {
			t.Error("成员身份校验错误", tc.member, tc.job)
		}
	}
}

// TestNoInvalidUpload 用途 拒绝非法授权、源文件大小错误和已取消请求，不提交材料。
// 参数 t 记录测试失败。
// 返回值 无。
func TestNoInvalidUpload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("不应上传此原件")
	}))
	defer server.Close()
	client := NewService(server.URL+"/v1/parse", "test")
	for _, tc := range []struct {
		in   Input
		size int64
	}{
		{Input{}, 3},
		{Input{AttachmentID: "a", AllowVisual: true}, 3},
		{Input{AttachmentID: "a", KindHint: "invalid"}, 3},
		{authorized, 0},
		{authorized, (20 << 20) + 1},
		{authorized, 4},
	} {
		if _, err := client.Parse(t.Context(), tc.in, strings.NewReader("pdf"), tc.size); err == nil {
			t.Fatal("无效输入被接受")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := client.Parse(ctx, authorized, strings.NewReader("pdf"), 3)
	if !errors.Is(err, context.Canceled) {
		t.Error("未在读取前响应取消", err)
	}
}

// TestUnknownGroup 用途 阻止未知字段组通过合法章节前缀进入正文投影。
// 参数 t 记录测试失败。
// 返回值 无。
func TestUnknownGroup(t *testing.T) {
	raw := bytes.Replace(sample(t, "form"), []byte(`"F2.02"`), []byte(`"F2.invalid"`), 1)
	if r, err := decodeSample(raw, authorized); err == nil || r.Document != nil {
		t.Error("错误接收未知字段组")
	}
}

// TestBodyType 用途 错误的成功响应不能被发布为已成功的 HTTP 200 或材料驳回。
// 参数 t 记录测试失败。
// 返回值 无。
func TestBodyType(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("private message"))
	}))
	defer server.Close()
	client := NewService(server.URL+"/v1/parse", "test")
	r, err := client.Parse(t.Context(), authorized, strings.NewReader("pdf"), 3)
	if !errors.Is(err, errInvalid) || r.Rejected || r.Document != nil {
		t.Error("错误的 200 回包应按契约不匹配处理", err)
	}
}

// TestDuplicateConflict 用途 重复复制同一个候选及其证据不能满足两个竞争读数的要求。
// 参数 t 记录测试失败。
// 返回值 无。
func TestDuplicateConflict(t *testing.T) {
	var d Document
	if err := json.Unmarshal(sample(t, "conflict"), &d); err != nil {
		t.Fatal(err)
	}
	reading := &d.Records[1].Fields[0].Reading
	reading.Candidates[1] = reading.Candidates[0]
	bad, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeSample(bad, authorized); err == nil {
		t.Error("接受了完全重复的候选证据")
	}
}

type cancelingSource struct {
	cancel context.CancelFunc
	reads  int
}

// ReadAt 用途 模拟办件在读取首段原件时被取消。
// 参数 p 为当前段目标缓冲区，off 是原件读取偏移。
// 返回值 已填充的字节数和空错误。
func (src *cancelingSource) ReadAt(p []byte, off int64) (int, error) {
	src.reads++
	if off == 0 {
		src.cancel()
	}
	clear(p)
	return len(p), nil
}

// TestCancelDuringRead 用途 取消时不再继续拷贝剩余原件或提交请求。
// 参数 t 记录测试失败。
// 返回值 无。
func TestCancelDuringRead(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("取消后不应继续上传")
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	src := &cancelingSource{cancel: cancel}
	client := NewService(server.URL+"/v1/parse", "test")
	_, err := client.Parse(ctx, authorized, src, 1<<20)
	if !errors.Is(err, context.Canceled) || src.reads != 1 {
		t.Error("取消后仍在读取后续原件", src.reads, err)
	}
}

// TestOCRRejection 用途 OCR 驳回仅在办件授权且证据任务执行成功时成立。
// 参数 t 记录测试失败。
// 返回值 无。
func TestOCRRejection(t *testing.T) {
	var receipt rejection
	if err := json.Unmarshal(sample(t, "rejection"), &receipt); err != nil {
		t.Fatal(err)
	}
	receipt.Origin = "OCR"
	receipt.OCR.RequestSHA256 = strings.Repeat("a", 64)
	for _, tc := range []struct {
		state       string
		allow, want bool
	}{
		{"SUCCEEDED", true, true},
		{"SUCCEEDED", false, false},
		{"FAILED", true, false},
		{"NOT_RUN", true, false},
	} {
		receipt.OCR.State = tc.state
		body, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		in := Input{AttachmentID: "synthetic", AllowOCR: tc.allow}
		r, err := (Client{}).decode(t.Context(), in, receipt.Source.SHA256, "job-1", 422, body)
		if (err == nil) != tc.want || r.Rejected != tc.want || (r.Quote != "") != tc.want {
			t.Error("OCR 驳回条件校验错误", tc.state, tc.allow)
		}
	}
}

// TestPDFErrorJobFiltering 用途 仅允许单个符合解析服务格式的作业号用于排障。
// 参数 t 为无网络的响应校验上下文。
// 返回值 无，伪造、多值或过长的头部进入技术提示时失败。
func TestPDFErrorJobFiltering(t *testing.T) {
	for _, jobs := range [][]string{{"job-123"}, {"job-private"}, {"job-1", "job-2"}, {"job-" + strings.Repeat("9", 1024)}} {
		resp := &http.Response{StatusCode: 429, Header: http.Header{}}
		for _, job := range jobs {
			resp.Header.Add("X-DBFP-Job", job)
		}
		_, err := (Client{}).response(t.Context(), authorized, "", resp)
		var status HTTPError
		if !errors.As(err, &status) || (status.Job == "job-123") != (jobs[0] == "job-123") || (jobs[0] != "job-123" && status.Job != "") {
			t.Error("技术失败时未正确过滤作业号")
		}
	}
}
