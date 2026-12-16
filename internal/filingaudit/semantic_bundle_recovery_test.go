package filingaudit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestSemanticBundleInvalidKeepsRetryableGap 用途 语义包格式无效被保留为待核时仍应标记同版可续审。
// 参数 t 为回环模型测试上下文。
// 返回值 无，未保留可恢复错误时失败。
func TestSemanticBundleInvalidKeepsRetryableGap(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var wire completionInput
		if err := json.NewDecoder(r.Body).Decode(&wire); err != nil || len(wire.Messages) < 2 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		content, _ := wire.Messages[1].Content.(string)
		var input struct {
			Bundle string `json:"semanticBundle"`
		}
		if json.Unmarshal([]byte(content), &input) != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		raw := "{}"
		if input.Bundle == "D" {
			raw = "not-json"
		}
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, raw)
	}))
	defer server.Close()
	model := newDeepSeek(defaultDeepSeekConfig(), "synthetic").WithDefaultSemanticBundles()
	model.endpoint = server.URL
	form := goldenForm("26001", "甲业务系统", "第三级", [4]string{"0", "1", "0", "0"})
	report := goldenReport("26001", "甲业务系统", "第二级", "", false)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	batch, err := model.assessSemanticBundles(ctx, []Document{form, report}, Unit{},
		func(string, []MaterialReview, int) error { return nil }, nil)
	if err != nil {
		t.Fatalf("语义包格式缺口不应升级为整批错误：%v", err)
	}
	if !errors.Is(batch.RecoverableReviewGap(), modelInvalid) {
		t.Fatalf("D 包格式无效应保留可恢复错误，得到 %v", batch.RecoverableReviewGap())
	}
}
