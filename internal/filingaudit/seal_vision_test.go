package filingaudit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestVisionSealChecksMatchAndMismatch 用途 验证盖章页使用现有视觉通道，
// 仅红章清晰且印文与备案单位一致时生成已核回执，印文不同则保持待核。
// 参数 t 为测试上下文。
// 返回值 无。
func TestVisionSealChecksMatchAndMismatch(t *testing.T) {
	var mismatch atomic.Bool
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("未复用已有视觉凭据")
		}
		content := `{"red_seal":true,"readable":true,"seal_text":"合成测试单位","reason":"红色圆章清晰"}`
		if mismatch.Load() {
			content = `{"red_seal":true,"readable":true,"seal_text":"其他单位","reason":"印文不一致"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{
			"message": map[string]string{"content": content}, "finish_reason": "stop"}},
			"usage": map[string]int{"prompt_tokens": 60, "completion_tokens": 25}})
	}))
	defer server.Close()
	model := newDeepSeek(DeepSeekConfig{Model: "fixture", VisionModel: "fixture-vision", TimeoutSeconds: 2}, "fixture-key")
	model.endpoint = server.URL
	model.config.IncludeImages = true
	doc := Document{Kind: form, AttachmentID: "form", FileName: "备案表.pdf"}
	doc.SealImages = []Image{{RuleID: "seals", Location: "第 1 页", MIME: "image/jpeg",
		Data: []byte("fixture-seal-page"), PDFAnchor: PDFEvidenceAnchor{Page: 1}}}
	ctx := WithTargetImageAuthorization(t.Context())
	checks := PlanVisionSealChecks(ctx, []Document{doc}, model, Unit{Name: "合成测试单位"})
	if len(checks) != 1 || checks[0].Status != "checked" || len(checks[0].Evidence) != 1 ||
		checks[0].Evidence[0].Quote != "合成测试单位" || checks[0].Evidence[0].Kind != "image" ||
		checks[0].Evidence[0].PDFAnchor.Page != 1 {
		t.Fatalf("清晰一致的印章复核回执错误: %+v", checks)
	}
	if repeated := PlanVisionSealChecks(ctx, []Document{doc}, model, Unit{Name: "合成测试单位"}); len(repeated) != 1 || repeated[0].Status != "checked" {
		t.Fatalf("同图复核复用缓存回执错误: %+v", repeated)
	}
	if requests.Load() != 1 {
		t.Fatalf("同图同页复核不应重复调用视觉模型，实际 %d 次", requests.Load())
	}
	mismatch.Store(true)
	doc.SealImages[0].Data = []byte("fixture-seal-page-mismatch")
	if denied := PlanVisionSealChecks(ctx, []Document{doc}, model, Unit{Name: "合成测试单位"}); len(denied) != 0 {
		t.Fatalf("印文不一致时不得生成已核回执: %+v", denied)
	}
	if requests.Load() != 2 {
		t.Fatalf("图像内容变化后应重新调用视觉模型，实际 %d 次", requests.Load())
	}
	if denied := PlanVisionSealChecks(t.Context(), []Document{doc}, model, Unit{Name: "合成测试单位"}); len(denied) != 0 {
		t.Fatal("未授权外发图像时不得调用或生成已核回执")
	}
	if requests.Load() != 2 {
		t.Fatal("未授权外发时不得调用视觉模型")
	}
}

// TestVisionSealUsesStructuredFilingUnit 用途 验证 PDF 表一 01 的结构化单位名
// 不会因普通段落缺少标签而被名录名称取代，避免印文比对使用错误基准。
// 参数 t 为测试上下文。
// 返回值 无。
func TestVisionSealUsesStructuredFilingUnit(t *testing.T) {
	label := "第 3 页 · 原文块 39"
	value := "第 3 页 · 原文块 40"
	doc := Document{Kind: form, FileName: "备案表.pdf", Lines: []Line{
		{Location: label, Text: "01单位名称", FormRow: &filingFormRow{Table: 1, Cells: []filingFormCell{
			{Text: "01", Line: 0, End: 1, Location: label},
			{Text: "单位名称", Line: 0, End: 1, Location: label},
			{Text: "建德市发展和改革局", Line: 1, End: 2, Location: value},
		}}},
		{Location: value, Text: "建德市发展和改革局"},
	}}
	if got := visionSealUnitName([]Document{doc}, Unit{Name: "名录中的其他单位"}); got != "建德市发展和改革局" {
		t.Fatalf("盖章印文比对单位错误：%q", got)
	}
}
