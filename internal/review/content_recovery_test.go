package review

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

type probeReader struct {
	*material.Service
	fail         bool
	imageConsent []bool
}

// Read 用途 在原件解析边界记录真实授权，允许模拟一次读取异常。
// 参数 ctx 为已鉴权请求，item 与 file 是上传材料，model 为解析器可见的模型。
// 参数 remaining 和 budget 分别限制本次剩余件数和字节。
// 返回值 真实解析器的文档与未读原因，模拟故障时中断。
func (p *probeReader) Read(ctx context.Context, item material.Attachment, file io.ReaderAt,
	model *filingaudit.ModelClient, remaining int, budget *int64,
) []filingaudit.Document {
	if p.fail {
		p.fail = false
		panic("不可回显的读取异常")
	}
	p.imageConsent = append(p.imageConsent, filingaudit.TargetImagesAuthorized(ctx))
	return p.Service.Read(ctx, item, file, model, remaining, budget)
}

// readThroughStream 用途 使用合成上传材料在预检之后运行解析与发布。
// 参数 t 为测试上下文，reader 为可观察的读取器，images 为当前批次图像授权。
// 返回值 同批次全部事件供检查终态。
func readThroughStream(t *testing.T, reader *probeReader, images bool) []auditEvent {
	t.Helper()
	req := syntheticRequest(t, strings.Repeat("p", 32), "")
	req.Header.Set("Accept", v1.StreamType)
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	in, err := manifest(req)
	if err != nil {
		t.Fatal(err)
	}
	in.AuthorizeText, in.AuthorizeImages = images, images
	rec := httptest.NewRecorder()
	serveAudit(rec, req, in, nil, reader, nil, nil, false)
	var events []auditEvent
	dec := json.NewDecoder(rec.Body)
	for dec.More() {
		var event auditEvent
		if err := dec.Decode(&event); err != nil {
			t.Fatal(err)
		}
		events = append(events, event)
	}
	return events
}

// TestContentProcessingRecoversPerJob 用途 验证读取异常后不发布结果、不泄密且下一任务正常。
// 参数 t 为同一服务连续两项合成任务。
// 返回值 无，出现任意一次越权或失败被伪装为成功时失败。
func TestContentProcessingRecoversPerJob(t *testing.T) {
	reader, err := material.New("")
	if err != nil {
		t.Fatal(err)
	}
	probe := &probeReader{Service: reader, fail: true}
	failed := readThroughStream(t, probe, false)
	last := failed[len(failed)-1]
	if last.Type != "error" || last.Result != nil || last.Retained != nil ||
		!strings.Contains(last.Error, "材料正文") || strings.Contains(last.Error, "不可回显") {
		t.Fatal("异常没有正确终止")
	}
	next := readThroughStream(t, probe, false)
	end := next[len(next)-1]
	if end.Type != "result" || end.Result == nil || end.Result.Mode != "local" {
		t.Fatal("第二项未恢复审核")
	}
}

// TestCheckContentsPassesTargetImageAuthorizationToParser 用途 验证本次授权进入解析阶段且不跨案件。
// 参数 t 为真实 Word 解析和受控模型边界的上下文。
// 返回值 无，授权未传递、未授权任务继承图片权限或发生模型请求时失败。
func TestCheckContentsPassesTargetImageAuthorizationToParser(t *testing.T) {
	reader, err := material.New("")
	if err != nil {
		t.Fatal(err)
	}
	probe := &probeReader{Service: reader}
	for _, images := range []bool{true, false} {
		probe.imageConsent = nil
		req := syntheticRequest(t, strings.Repeat("p", 32), "")
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		in, err := manifest(req)
		if err != nil {
			t.Fatal(err)
		}
		in.AuthorizeText, in.AuthorizeImages = images, images
		if _, err = readFiles(t.Context(), req, in, probe, nil); err != nil {
			t.Fatal(err)
		}
		if len(probe.imageConsent) != 2 || probe.imageConsent[0] != images || probe.imageConsent[1] != images {
			t.Fatalf("解析阶段图像授权错误 %v", probe.imageConsent)
		}
	}
}

// TestSalvageReviewAfterPanicKeepsCompletedChecks 用途 异常后保留证据门禁已通过的结果，剔除未完成的终审信息。
// 参数 t 为合成异常快照测试上下文。
// 返回值 无，已有核验丢失、错误被当成终审结果或仍可回写行业时失败。
func TestSalvageReviewAfterPanicKeepsCompletedChecks(t *testing.T) {
	kept := Output{Mode: "model", IndustryType: "行业", Checks: []filingaudit.Result{{RuleID: "seals", Status: "pass", Message: "已核对"}},
		Coverage: &filingaudit.Coverage{Status: "complete"}}
	failure := salvageReviewAfterPanic(kept)
	got := failure.Retained
	if failure.Type != "error" || failure.Result != nil || got == nil || len(got.Checks) != 1 || got.Checks[0].RuleID != "seals" ||
		got.Mode != "partial" || got.IndustryType != "" || !strings.Contains(failure.Error, "已保留") {
		t.Fatal("异常未正确保留核验结果")
	}
	if got.Coverage == nil || got.Coverage.Status != "partial" || len(got.Coverage.Gaps) != 1 ||
		got.Coverage.Gaps[0].Kind != filingaudit.GapKindExecutionFailed {
		t.Fatal("后处理异常不得标记完整")
	}
}

// TestSalvageReviewAfterPanicWithoutChecks 用途 取证前的异常不能带任何待发布数据。
// 参数 t 为合成空结果。
// 返回值 无，错误含伪造复核结果或缺少失败原因时失败。
func TestSalvageReviewAfterPanicWithoutChecks(t *testing.T) {
	got := salvageReviewAfterPanic(Output{})
	if got.Type != "error" || got.Result != nil || got.Retained != nil || !strings.Contains(got.Error, "材料正文") {
		t.Fatal("未核验的材料不应附带结论")
	}
}
