package review

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// TestResumeAcrossRestart 用途 验证全新服务重新打开同一卷后只补未完成的质量、跨章窗口。
// 参数 t 为隔离测试目录和模拟模型的测试上下文。
// 返回值 无，重复执行已完成检查或丢失窗口会失败。
func TestResumeAcrossRestart(t *testing.T) {
	model := &resumeStageFixture{ModelClient: &filingaudit.ModelClient{}}
	input := Input{AuthorizeText: true, ReviewProfile: v1.Comprehensive}
	dir := t.TempDir()
	for range 3 {
		cache := testDiskCache(t, dir)
		entry, status := cache.acquire("same-job", [32]byte{1})
		if status != 0 {
			t.Fatalf("同案领取失败 %d", status)
		}
		audit(t.Context(), input, nil, model, &entry.receipts)
		cache.release(entry)
	}
	if model.assess != 1 || model.quality != 2 || model.relations != 2 {
		t.Fatalf("首次合规、补审质量和关系的次数应为 1/2/2，实际 %d/%d/%d", model.assess, model.quality, model.relations)
	}
}

// testDiskCache 用途 创建持有同一服务凭据的独立缓存实例。
// 参数 t 用于报告部署错误，dir 为测试专用目录。
// 返回值 新构建的续审仓。
func testDiskCache(t *testing.T, dir string) *resumeCache {
	t.Helper()
	store, err := newPersistentResumeCache(dir, "0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// TestResumeDiskExclusiveAndAuthentic 用途 校验进程间互斥、版本隔离、密文绑定及损坏保护。
// 参数 t 为提供私有卷的测试上下文。
// 返回值 无，重复并行领取、跨案读到明文或伪造密文通过校验时失败。
func TestResumeDiskExclusiveAndAuthentic(t *testing.T) {
	dir := t.TempDir()
	first, second := testDiskCache(t, dir), testDiskCache(t, dir)
	key := "same-application-review"
	scope := [32]byte{5}
	task, status := first.acquire(key, scope)
	if status != 0 {
		t.Fatal(status)
	}
	if _, status := second.acquire(key, scope); status != http.StatusConflict {
		t.Fatal("同一案重复领取", status)
	}
	const secret = "合成材料已核验"
	if err := task.receipts.Save(t.Context(), "verified", filingaudit.BatchResult{IndustryType: secret}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(task.lock.Name(), "snapshot")
	first.release(task)
	if _, status := second.acquire(key, [32]byte{1}); status != http.StatusConflict {
		t.Fatal("同键切换材料", status)
	}
	raw, err := os.ReadFile(path)
	if err != nil || bytes.Contains(raw, []byte(secret)) || bytes.Contains(raw, []byte("verified")) ||
		strings.Contains(path, key) {
		t.Fatal("密文缺失或公开原件信息", err)
	}
	restored, status := second.acquire(key, scope)
	if status != 0 {
		t.Fatal(status)
	}
	got, ok, err := restored.receipts.Load(t.Context(), "verified")
	second.release(restored)
	if err != nil || !ok || got.IndustryType != secret {
		t.Fatal("同版检查点未恢复")
	}
	other, status := second.acquire("other-application", scope)
	if status != 0 {
		t.Fatal(status)
	}
	target := filepath.Join(other.lock.Name(), "snapshot")
	second.release(other)
	if err := os.WriteFile(target, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, status := first.acquire("other-application", scope); status != http.StatusServiceUnavailable {
		t.Fatal("接受了跨案复制的密文", status)
	}
	rotated, err := newPersistentResumeCache(dir, strings.Repeat("z", 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, status := rotated.acquire(key, scope); status != http.StatusServiceUnavailable {
		t.Fatal("更换凭据后复用了旧记录", status)
	}
}

// TestResumeDiskExpiry 用途 验证间隔超过持久化保留期后不能继续使用已失效的回执。
// 参数 t 为带有可控时钟和私有卷的测试上下文。
// 返回值 无，同案超过保留期还沿用旧记录时失败。
func TestResumeDiskExpiry(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		cache := testDiskCache(t, dir)
		task, status := cache.acquire("case", [32]byte{})
		if status != 0 {
			t.Fatal(status)
		}
		if err := task.receipts.Save(t.Context(), "step", filingaudit.BatchResult{IndustryType: "合成行业"}); err != nil {
			t.Fatal(err)
		}
		cache.release(task)
		time.Sleep(diskResumeTTL + time.Second)
		resumed, status := cache.acquire("case", [32]byte{2})
		if status != 0 {
			t.Fatal("过期仍占用案件范围", status)
		}
		defer cache.release(resumed)
		if _, hit, err := resumed.receipts.Load(t.Context(), "step"); err != nil || hit {
			t.Fatal("复用了过期回执")
		}
	})
}

// TestResumeDiskFailure 用途 持久化失败后终止后续模型请求，不允许服务静默跳过。
// 参数 t 为临时目录和模拟检查点上下文。
// 返回值 无，存储异常被忽略时失败。
func TestResumeDiskFailure(t *testing.T) {
	cache := testDiskCache(t, t.TempDir())
	task, status := cache.acquire("case", [32]byte{})
	if status != 0 {
		t.Fatal(status)
	}
	defer cache.release(task)
	// 利用目录占位令原子替换可复现地失败，无需依赖实际服务卷权限。
	path := filepath.Join(task.lock.Name(), "next")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "block"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := task.receipts.Save(t.Context(), "step", filingaudit.BatchResult{}); err == nil {
		t.Fatal("未发现写入失败")
	}
	if task.receipts.BeforeRequest(t.Context()) == nil || task.receipts.storageError() == nil {
		t.Fatal("存储失败后仍可继续调用")
	}
}

// TestResumeVisualPriorScope 用途 验证仅补审模式把上批回执视为本次审核依据。
// 参数 t 为合成原件的测试上下文。
// 返回值 无，上批回执变更后仍共用补审结果时失败。
func TestResumeVisualPriorScope(t *testing.T) {
	req := syntheticRequest(t, "test", "")
	if err := req.ParseMultipartForm(4 << 20); err != nil {
		t.Fatal(err)
	}
	defer req.MultipartForm.RemoveAll()
	in, err := manifest(req)
	if err != nil {
		t.Fatal(err)
	}
	key := func(prior string) [32]byte {
		req.MultipartForm.Value["prior"] = []string{prior}
		digest, err := resumeScope(req, in, "profile")
		if err != nil {
			t.Fatal(err)
		}
		return digest
	}
	const old, changed = `{"version":1}`, `{"version":2}`
	if key(old) != key(changed) {
		t.Fatal("普通审核受历史差异干扰")
	}
	in.VisualRecheck = &v1.VisualRecheckTarget{AttachmentID: "form", Location: "第 2 段"}
	if key(old) == key(changed) {
		t.Fatal("补审未绑定上批回执")
	}
}

// TestResumeHandlerStorage 用途 验证配置持久目录后跨实例拒绝同标识换案，未配置时兼容旧入口。
// 参数 t 为独立的服务缓存和合成上传上下文。
// 返回值 无，持久化未生效或绕过权限检查时失败。
func TestResumeHandlerStorage(t *testing.T) {
	dir := t.TempDir()
	reader, err := material.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const token = "0123456789abcdef0123456789abcdef"
	const key = `"resumeKey":"0123456789abcdef0123456789abcdef",`
	for _, tc := range []struct {
		dir, extra string
		status     int
	}{
		{dir, key, 200},
		{dir, key, 200},
		{dir, key + `"level":2,`, 409},
		{"", key + `"level":2,`, 200},
	} {
		handler, err := HandlerWithStorage(t.Context(), token, reader, nil, tc.dir)
		if err != nil {
			t.Fatal(err)
		}
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, syntheticRequest(t, token, tc.extra))
		if resp.Code != tc.status {
			t.Fatalf("期望 %d 收到 %d", tc.status, resp.Code)
		}
	}
	if err := os.Chmod(filepath.Join(dir, resumeDirectory), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := HandlerWithStorage(t.Context(), token, reader, nil, dir); err == nil {
		t.Fatal("允许使用其他用户可读的检查点目录")
	}
}

// TestResumeDiskCollection 用途 验证只回收过期自有任务，保留正在执行的任务及其他目录。
// 参数 t 为专用临时卷的测试上下文。
// 返回值 无，未清理过期任务或误删其他目录时失败。
func TestResumeDiskCollection(t *testing.T) {
	cache := testDiskCache(t, t.TempDir())
	held, status := cache.acquire("held", [32]byte{})
	if status != 0 {
		t.Fatal(status)
	}
	defer cache.release(held)
	stale, status := cache.acquire("old", [32]byte{})
	if status != 0 {
		t.Fatal(status)
	}
	cache.release(stale)
	other := filepath.Join(cache.disk.root, "other")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-diskResumeTTL - time.Minute)
	for _, dir := range []string{held.lock.Name(), stale.lock.Name(), other} {
		if err := os.Chtimes(dir, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if err := cache.disk.collect(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(stale.lock.Name()); !os.IsNotExist(err) {
		t.Fatal("过期记录未清理")
	}
	for _, dir := range []string{held.lock.Name(), other} {
		if _, err := os.Stat(dir); err != nil {
			t.Fatal("误清理其他目录")
		}
	}
}

// TestResumeBudget 用途 验证预扣额度与实际用量在同案重启后生效，不可借重试重置。
// 参数 t 为受控的应用缓存上下文。
// 返回值 无，遗漏预扣、返还、空接收者处理或持久化错误时失败。
func TestResumeBudget(t *testing.T) {
	var disabled *auditReceipts
	if err := disabled.saveModelBudget(1, 10); err != nil {
		t.Fatal(err)
	}
	if calls, tokens := disabled.modelBudget(); calls != 0 || tokens != 0 {
		t.Fatal("未申请续审时不应共享计量")
	}
	dir := t.TempDir()
	expectedCalls, expectedTokens := int64(0), int64(0)
	for _, step := range [][2]int64{{3, 100000}, {2, 40000}, {-1, 0}} {
		cache := testDiskCache(t, dir)
		entry, status := cache.acquire("case", [32]byte{})
		if status != 0 {
			t.Fatal(status)
		}
		if calls, tokens := entry.receipts.modelBudget(); calls != expectedCalls || tokens != expectedTokens {
			t.Fatalf("重启后应恢复 %d/%d，实际 %d/%d", expectedCalls, expectedTokens, calls, tokens)
		}
		err := entry.receipts.saveModelBudget(step[0], step[1])
		cache.release(entry)
		if step[0] < 0 {
			if err == nil || entry.receipts.storageError() == nil {
				t.Fatal("非法计量仍允许审核")
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		expectedCalls, expectedTokens = step[0], step[1]
	}
}

// TestResumeSummaryTime 用途 验证终审重试沿用已消耗时间，不把排队、其他阶段或关停计入。
// 参数 t 为可控时钟和服务私有卷的上下文。
// 返回值 无，累计时长遗漏、重复计量或重启后丢失时失败。
func TestResumeSummaryTime(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		for i := range 3 {
			cache := testDiskCache(t, dir)
			entry, status := cache.acquire("case", [32]byte{})
			if status != 0 {
				t.Fatal(status)
			}
			want := time.Duration(i) * 7 * time.Second
			if entry.receipts.summaryElapsed != want {
				t.Fatalf("应恢复 %v 终审耗时，实际 %v", want, entry.receipts.summaryElapsed)
			}
			_, progress, finish := entry.receipts.prepareSummary(t.Context(), "case", nil)
			if err := progress(filingaudit.ReviewingMaterials, nil, 2); err != nil {
				t.Fatal(err)
			}
			time.Sleep(20 * time.Second)
			for _, elapsed := range []time.Duration{5, 2} {
				if err := progress(filingaudit.SummarizingReview, nil, 2); err != nil {
					t.Fatal(err)
				}
				time.Sleep(elapsed * time.Second)
			}
			finish()
			time.Sleep(time.Minute)
			cache.release(entry)
		}
	})
}
