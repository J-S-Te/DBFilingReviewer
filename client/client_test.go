package client

import (
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
)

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
