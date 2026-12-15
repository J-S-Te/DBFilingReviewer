package review

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/client"
	"dbfilingreviewer/internal/material"
)

// TestHostSDK 用途 用完整 HTTP 服务核实宿主只需协议和客户端即可上传、取证、复用历史。
// 参数 t 为独立临时目录与回环服务的测试上下文。
// 返回值 无。
func TestHostSDK(t *testing.T) {
	token := strings.Repeat("m", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(handler)
	defer srv.Close()
	api, err := client.New(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}
	if err = api.Ready(t.Context()); err != nil {
		t.Fatal(err)
	}
	original := syntheticRequest(t, token, "")
	if err := original.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	defer original.MultipartForm.RemoveAll()
	var req v1.Request
	if err := json.Unmarshal([]byte(original.FormValue("manifest")), &req); err != nil {
		t.Fatal(err)
	}
	req.ReviewProfile = v1.Comprehensive
	files := map[string][]byte{}
	for _, a := range req.Attachments {
		file, _, err := original.FormFile(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(file)
		file.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[a.ID] = data
	}
	for run := 0; run < 2; run++ {
		for i, a := range req.Attachments {
			req.Attachments[i].Filename = "同名文档.docx"
			req.Attachments[i].Body = bytes.NewReader(files[a.ID])
		}
		snapshot, err := api.Audit(t.Context(), req)
		if err != nil {
			t.Fatal(err)
		}
		if snapshot.Mode != "local" || snapshot.Calls != 0 || snapshot.Comprehensive == nil || snapshot.Comprehensive.Status != "partial" || len(snapshot.Checks) != 12 {
			t.Fatal("宿主未取得离线全面审核完整结果")
		}
		if !snapshot.Comprehensive.Published || !reflect.DeepEqual(snapshot.Comprehensive, snapshot.Coverage.Comprehensive) {
			t.Fatal("客户端未保留已发布的全面审核明细")
		}
		found := false
		for _, item := range snapshot.Coverage.Conclusions {
			if item.Conclusion == "pending" && item.ReviewKind == "" {
				t.Fatal("全面审核待核卡未保留分类")
			}
			for _, ref := range item.Evidence {
				if item.Conclusion == "defect" && ref.AttachmentID == "form" && ref.WordAnchor.Paragraph > 0 {
					found = true
				}
			}
		}
		if !found || !json.Valid(snapshot.RawJSON) || !bytes.Contains(snapshot.RawJSON, []byte("subchecks")) {
			t.Fatal("缺少原件定位或完整快照")
		}
		if run > 0 && !bytes.Contains(snapshot.RawJSON, []byte("conclusionDiff")) {
			t.Fatal("上版未参与对比")
		}
		req.Previous = snapshot.Previous()
	}
}

// TestHostClientBoundary 用途 验证限流、无效回包、重定向和取消都不会导致宿主误判或重发。
// 参数 t 为本地 HTTP 测试上下文。
// 返回值 无。
func TestHostClientBoundary(t *testing.T) {
	for _, status := range []int{200, 401, 307, 429, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var count int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count++
				w.Header().Set("Location", "/redirect")
				w.Header().Set("Retry-After", "3")
				w.WriteHeader(status)
				w.Write([]byte(`{"message":"private body"}`))
			}))
			defer srv.Close()
			api, err := client.New(srv.URL, strings.Repeat("m", 32))
			if err != nil {
				t.Fatal(err)
			}
			req := v1.Request{Attachments: []v1.Attachment{{ID: "doc", Kind: "filing_form", Filename: "文件.doc", Body: strings.NewReader("local")}}}
			_, err = api.Audit(t.Context(), req)
			if err == nil || strings.Contains(err.Error(), "private body") || count != 1 {
				t.Fatalf("状态 %d 错误处理失败 %v", status, err)
			}
			var failure *client.HTTPError
			if status != 200 && (!errors.As(err, &failure) || failure.Status != status || failure.RetryAfter != "3") {
				t.Fatal("未保留服务状态")
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if !errors.Is(api.Ready(ctx), context.Canceled) {
				t.Fatal("取消未传递")
			}
		})
	}
}
