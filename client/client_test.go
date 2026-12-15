package client

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
)

// TestSnapshotCatalogFailures 用途 核实宿主可读取目录故障和跨章重试状态，目录错误不计推理调用。
// 参数 t 为新版快照及兼容旧版字段的测试上下文。
// 返回值 无，故障详情缺失、计量混用或无法识别待补审时失败。
func TestSnapshotCatalogFailures(t *testing.T) {
	var out v1.Snapshot
	raw := []byte(`{"catalogFailures":[{"httpStatus":503,"reason":"unavailable","message":"目录不可用",
		"attempts":2,"durationMs":345}],"coverage":{"quality":{"status":"partial",
			"unfinishedRanges":[{"objectId":"a","fileName":"甲.docx","start":"第 1 段","reason":"超时","retryable":true}]}},
		"comprehensive":{"status":"partial","relationRetryable":true}}`)
	if err := json.Unmarshal(raw, &out); err != nil || len(out.CatalogFailures) != 1 ||
		out.Comprehensive == nil || !out.Comprehensive.RelationRetryable {
		t.Fatalf("目录失败与跨章补审标记缺失 %v", err)
	}
	quality := out.Coverage.Quality
	if quality == nil || len(quality.UnfinishedRanges) != 1 ||
		!quality.UnfinishedRanges[0].Retryable || quality.UnfinishedRanges[0].ObjectID != "a" {
		t.Fatal("同版未完成范围缺失")
	}
	failure := out.CatalogFailures[0]
	if failure.HTTPStatus != 503 || failure.Attempts != 2 || failure.DurationMS != 345 ||
		failure.Message != "目录不可用" || failure.Reason != "unavailable" ||
		len(out.Usage) != 0 || out.Calls != 0 {
		t.Error("目录故障未独立于推理计量")
	}
}

// TestConfigurationBoundary 用途 确保凭据只随受信根地址发送，不进入明文远端或查询串。
// 参数 t 为客户端配置测试上下文。
// 返回值 无。
func TestConfigurationBoundary(t *testing.T) {
	token := strings.Repeat("k", 32)
	for _, base := range []string{"http://example.org", "https://bad:pass@example.org", "https://example.org?a=1", "https://example.org/#frag"} {
		if _, err := New(base, token); err == nil {
			t.Errorf("非法服务根地址 %q", base)
		}
	}
	for _, base := range []string{"https://review.example.org/api", "http://127.0.0.1:18446", "http://[::1]:18446"} {
		if _, err := New(base, token); err != nil {
			t.Error(err)
		}
	}
}

// TestUploadBoundary 用途 校验不允许把未授权的图片、重复 ID 或伪造文件名传出。
// 参数 t 为上传协议负例。
// 返回值 无。
func TestUploadBoundary(t *testing.T) {
	doc := v1.Attachment{ID: "a", Filename: "备案.docx", Body: strings.NewReader("document"), Kind: "filing_form"}
	for _, r := range []v1.Request{
		{AuthorizeImages: true, Attachments: []v1.Attachment{doc}},
		{Attachments: []v1.Attachment{doc, doc}},
		{Attachments: []v1.Attachment{{ID: "b", Filename: "../a.docx", Body: doc.Body}}},
		{Attachments: []v1.Attachment{{ID: "b\n", Filename: doc.Filename, Body: doc.Body}}},
		{ReviewProfile: "unknown", Attachments: []v1.Attachment{doc}},
	} {
		if _, _, err := upload(r); err == nil {
			t.Error("未拒绝无效清单")
		}
	}
}

// TestResumeKeyUpload 用途 确认客户端只转交显式提供的合法续审键。
// 参数 t 为内存上传测试上下文。
// 返回值 无，客户端自行开通续审或接收无效标识时失败。
func TestResumeKeyUpload(t *testing.T) {
	for _, key := range []string{"", strings.Repeat("d", 32), "bad", strings.Repeat("u", 129)} {
		in := v1.Request{ResumeKey: key, Attachments: []v1.Attachment{{
			ID: "file", Filename: "材料.doc", Kind: "filing_form", Body: strings.NewReader("body"),
		}}}
		reader, _, err := upload(in)
		if key == "bad" || len(key) > 128 {
			if err == nil {
				t.Error("未拒绝不合规的续审键")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(reader)
		if err != nil || strings.Contains(string(body), `"resumeKey"`) != (key != "") ||
			key != "" && !strings.Contains(string(body), key) {
			t.Error("续审键未按原始清单上传")
		}
	}
}
