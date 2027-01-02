package review

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// TestAuditResumeBoundary 用途 通过 HTTP 验证同版续审键约束、跨版本隔离与旧请求兼容性。
// 参数 t 为合成表单及独立内存服务的测试上下文。
// 返回值 无，错用回执、泄漏内部凭据或合法重试被拒时失败。
func TestAuditResumeBoundary(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	const field = `"resumeKey":"` + key + `",`
	token := strings.Repeat("r", 32)
	reader, err := material.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		extra  string
		status int
	}{
		{`"resumeKey":"short",`, 400},
		{`"resumeKey":"` + key + `/",`, 400},
		{`"resumeKey":"` + strings.Repeat("x", 129) + `",`, 400},
		{field + `"completedWindows":{},`, 400},
		{field + `"relationWindows":{},`, 400},
		{field, 200},
		{field + `"previous":[],`, 200},
		{field + `"level":2,`, 409},
		{field + `"reviewProfile":"comprehensive",`, 409},
		{field + `"unit":{"Name":"另一单位"},`, 409},
		{field + `"directory":{"1":{"Name":"另一单位"}},`, 409},
		{`"level":2,`, 200},
	} {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, syntheticRequest(t, token, tc.extra))
		if res.Code != tc.status || strings.Contains(res.Body.String(), key) {
			t.Errorf("请求 %s，状态应为 %d，实际 %d", tc.extra, tc.status, res.Code)
		}
	}
	other, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	other.ServeHTTP(res, syntheticRequest(t, token, field+`"level":2,`))
	if res.Code != http.StatusOK {
		t.Error("不同服务实例共享了续审身份")
	}
}

// TestResumeIdentity 用途 确认原件、策略版本、业务开关、模型与授权变化不能命中相同审核范围。
// 参数 t 为合成附件和服务端档案测试上下文。
// 返回值 无，摘要只看部分附件或忽略授权时失败。
func TestResumeIdentity(t *testing.T) {
	original := syntheticRequest(t, "test", "")
	raw, err := io.ReadAll(original.Body)
	if err != nil {
		t.Fatal(err)
	}
	key := func(body []byte, profile string, text, image bool) [32]byte {
		r := httptest.NewRequest("POST", "/", bytes.NewReader(body))
		r.Header = original.Header.Clone()
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			t.Fatal(err)
		}
		defer r.MultipartForm.RemoveAll()
		in, err := manifest(r)
		if err != nil {
			t.Fatal(err)
		}
		in.AuthorizeText, in.AuthorizeImages = text, image
		scope, err := resumeScope(r, in, profile)
		if err != nil {
			t.Fatal(err)
		}
		return scope
	}
	base := key(raw, "model", true, false)
	previous := filingaudit.ActiveAuditPolicy()
	t.Cleanup(func() { _ = filingaudit.SetAuditPolicy(previous) })
	changedPolicy := previous
	changedPolicy.BusinessDataChecks = !previous.BusinessDataChecks
	if err := filingaudit.SetAuditPolicy(changedPolicy); err != nil {
		t.Fatal(err)
	}
	if key(raw, "model", true, false) == base {
		t.Fatal("切换业务数据核验后复用了旧回执")
	}
	changedPolicy = previous
	changedPolicy.BusinessContextChecks = !previous.BusinessContextChecks
	if err := filingaudit.SetAuditPolicy(changedPolicy); err != nil {
		t.Fatal(err)
	}
	if key(raw, "model", true, false) == base {
		t.Fatal("切换业务合理性核验后复用了旧回执")
	}
	changedPolicy = previous
	changedPolicy.ImpactReasoningChecks = !previous.ImpactReasoningChecks
	if err := filingaudit.SetAuditPolicy(changedPolicy); err != nil {
		t.Fatal(err)
	}
	if key(raw, "model", true, false) == base {
		t.Fatal("切换定级论证核验后复用了旧回执")
	}
	changedPolicy = previous
	changedPolicy.Version = "policy-changed"
	if err := filingaudit.SetAuditPolicy(changedPolicy); err != nil {
		t.Fatal(err)
	}
	if key(raw, "model", true, false) == base {
		t.Fatal("变更审核策略后误用旧回执")
	}
	if err := filingaudit.SetAuditPolicy(previous); err != nil {
		t.Fatal(err)
	}
	changed := bytes.Clone(raw)
	changed[bytes.LastIndex(changed, []byte("word/document.xml"))] = 'x'
	if key(changed, "model", true, false) == base || key(raw, "other", true, false) == base ||
		key(raw, "model", true, true) == base || key(raw, "model", false, false) == base ||
		key(bytes.Replace(raw, []byte("form.docx"), []byte("form2.docx"), 1), "model", true, false) == base {
		t.Fatal("续审范围未完整绑定输入")
	}
}

// TestResumeCapacityAndLifetime 用途 验证同案互斥、限额、独占续审和到期清除。
// 参数 t 为可控时钟的内存缓存测试上下文。
// 返回值 无，同时领取、未及时释放或超过缓存上限时失败。
func TestResumeCapacityAndLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cache := newResumeCache()
		first, _ := cache.acquire("case", [32]byte{})
		if _, status := cache.acquire("case", [32]byte{}); status != http.StatusConflict {
			t.Fatal("正在审核的同案键不能同时领取")
		}
		cache.release(first)
		time.Sleep(resumeLifetime / 2)
		resumed, status := cache.acquire("case", [32]byte{})
		if status != 0 || resumed != first {
			t.Fatal("同案续审未复用已有回执")
		}
		for i := 1; i < maxResumeCases; i++ {
			entry, _ := cache.acquire(strconv.Itoa(i), [32]byte{})
			cache.release(entry)
		}
		if _, status := cache.acquire("overflow", [32]byte{}); status != http.StatusTooManyRequests {
			t.Fatal("未执行续审数上限")
		}
		time.Sleep(resumeLifetime + time.Second)
		synctest.Wait()
		if len(cache.cases) != 1 {
			t.Fatal("未清除到期记录或错误清除在途任务")
		}
		cache.release(resumed)
		time.Sleep(resumeLifetime + time.Second)
		synctest.Wait()
		if len(cache.cases) != 0 {
			t.Fatal("请求结束后未清除续审记录")
		}
	})
}

// TestResumeReceiptBounds 用途 验证超限不保留过期版本的结果，取出的副本可独立发布。
// 参数 t 为单案缓存上下文。
// 返回值 无，读取结果被调用方污染或更新后仍命中旧回执时失败。
func TestResumeReceiptBounds(t *testing.T) {
	var store auditReceipts
	ctx := t.Context()
	small := filingaudit.BatchResult{Quality: &filingaudit.QualityReview{Status: "complete"}}
	if err := store.Save(ctx, "same", small); err != nil {
		t.Fatal(err)
	}
	small.Quality.Status = "changed"
	got, ok, err := store.Load(ctx, "same")
	if err != nil || !ok || got.Quality.Status != "complete" {
		t.Fatal("调用方污染了缓存中的结果")
	}
	if err := store.Save(ctx, "same", filingaudit.BatchResult{IndustryType: strings.Repeat("x", maxResumeBytes)}); err != nil {
		t.Fatal(err)
	}
	if _, hit, _ := store.Load(ctx, "same"); hit || store.size > maxResumeBytes {
		t.Fatal("超限替换后继续命中了旧结果")
	}
	for i := 0; i <= maxResumeEntries; i++ {
		if err := store.Save(ctx, strconv.Itoa(i), small); err != nil {
			t.Fatal(err)
		}
	}
	if len(store.data) != maxResumeEntries {
		t.Fatal("单案回执数限制未生效")
	}
}
