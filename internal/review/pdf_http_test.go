package review

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/client"
	"dbfilingreviewer/internal/dbfpclient"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

const pdfTestInput = "%PDF-1.7\n%synthetic\n%%EOF\n"

// pdfTestRequest 用途 构造单件 PDF 或 Word 和 PDF 混合的正式主审。
// 参数 t 为测试环境，token 为本地认证值，mixed 控制是否同时附带备案表 Word。
// 返回值 仅包含合成数据与明确 PDF 授权的请求。
func pdfTestRequest(t *testing.T, token string, mixed bool) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	attachments := `{"id":"pdf","kind":"filing_document"}`
	if mixed {
		word := syntheticRequest(t, token, "")
		if err := word.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		defer word.MultipartForm.RemoveAll()
		src, _, err := word.FormFile("form")
		if err != nil {
			t.Fatal(err)
		}
		defer src.Close()
		target, err := writer.CreateFormFile("form", "form.docx")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.Copy(target, src); err != nil {
			t.Fatal(err)
		}
		attachments += `,{"id":"form","kind":"filing_form"}`
	}
	err := writer.WriteField("manifest", `{"authorizePDF":true,"authorizeOCR":true,"attachments":[`+attachments+`]}`)
	if err != nil {
		t.Fatal(err)
	}
	part, err := writer.CreateFormFile("pdf", "原件.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = io.WriteString(part, pdfTestInput); err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/v1/audits", &buf)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	return r
}

// pdfDateFixture 用途 构造与同批 Word 基线一致的实填日期冲突。
// 参数 id 和 digest 来自模拟服务收到的单件清单。
// 返回值 按物理行列和原文块组织的合成备案表。
func pdfDateFixture(id, digest string) dbfpclient.Document {
	d := dbfpclient.Document{Contract: "dbfp-document-v1", Version: "1.2.0", Producer: "synthetic",
		Source: dbfpclient.Source{AttachmentID: id, SHA256: digest, PageCount: 1}, Coverage: "OPEN", NotObserved: []string{},
		Scopes:  []dbfpclient.Scope{{ID: "table", Code: "F3", Coverage: "OPEN", Binding: []string{}, NotObserved: []string{}}},
		Pages:   []dbfpclient.Page{{Page: 1, Coverage: "CLOSED", Blocks: []string{"a", "b", "c", "d"}}},
		Records: []dbfpclient.Record{}, Tasks: []dbfpclient.Task{}, Gaps: []dbfpclient.Gap{{Target: "table", Reason: "UNCOVERED", Detail: "合成片段"}}}
	for i, value := range []string{"定级时间", "2025年11月4日", "填表日期", "2025年11月3日"} {
		d.Blocks = append(d.Blocks, dbfpclient.Block{ID: d.Pages[0].Blocks[i], Scope: "table", Type: "CELL", Use: "CONTENT", Text: value,
			Cell: &dbfpclient.Cell{Table: "t", Row: i/2 + 1, Column: i%2 + 1, RowSpan: 1, ColumnSpan: 1, Role: []string{"LABEL", "VALUE"}[i%2], Headers: []string{}}})
	}
	return d
}

// pdfTestEndpoint 用途 在回环地址核对出站范围并模拟表单、报告、驳回或异常应答。
// 参数 t 为测试上下文，scenario 为回执类型，count 统计实际请求次数。
// 返回值 测试结束时自动关闭的独立模拟端点。
func pdfTestEndpoint(t *testing.T, scenario string, count *atomic.Int32) string {
	t.Helper()
	data, err := os.ReadFile("../dbfpclient/testdata/rejection.json")
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		var in struct {
			dbfpclient.Input
			SHA string `json:"sha256"`
		}
		fallback := scenario == "failed" && count.Load()%2 == 0 || scenario == "ocr-fallback" && count.Load() == 2
		if r.URL.Path != "/v1/parse" || json.Unmarshal([]byte(r.FormValue("manifest")), &in) != nil || in.AttachmentID != "pdf" || in.MemberID != "" || in.AllowOCR == fallback || in.AllowVisual || in.AllowText {
			t.Error("授权或单件身份错误")
		}
		w.Header().Set("X-DBFP-Job", "job-123")
		if in.AllowOCR && (scenario == "failed" || scenario == "ocr-fallback") {
			w.Header().Set("X-DBFP-Job", "job-456")
		}
		w.Header().Set("Content-Type", "application/json")
		switch scenario {
		case "impact":
			json.NewEncoder(w).Encode(impactReportFixture(in.AttachmentID, in.SHA))
		case "business-data":
			json.NewEncoder(w).Encode(businessReportFixture(in.AttachmentID, in.SHA))
		case "values":
			doc := pdfDateFixture(in.AttachmentID, in.SHA)
			doc.Scopes[0].Code = "F2"
			for i, value := range []string{"地理服务范围", "☑跨地市 1 个地市", "网络性质", "☑互联网"} {
				doc.Blocks[i].Text = value
			}
			for i, value := range []string{"主要协议及端口", "HTTPS/99999"} {
				block := doc.Blocks[i]
				cell := *block.Cell
				cell.Row = 3
				block.Cell = &cell
				block.ID, block.Text = "port"+block.ID, value
				doc.Pages[0].Blocks = append(doc.Pages[0].Blocks, block.ID)
				doc.Blocks = append(doc.Blocks, block)
			}
			json.NewEncoder(w).Encode(doc)
		case "parsed":
			json.NewEncoder(w).Encode(pdfDateFixture(in.AttachmentID, in.SHA))
		case "ocr-fallback":
			if in.AllowOCR {
				http.Error(w, "OCR unavailable", 422)
				return
			}
			json.NewEncoder(w).Encode(pdfDateFixture(in.AttachmentID, in.SHA))
		case "rejected":
			w.WriteHeader(422)
			raw := strings.NewReplacer("synthetic", in.AttachmentID, "4cc51f2c90965148b3b6e42743a9de348a9f38f596d84fccebb211d19fa2b7af", in.SHA).Replace(string(data))
			io.WriteString(w, raw)
		default:
			http.Error(w, "PRIVATE-ERROR", 422)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL + "/v1/parse"
}

// pdfTestHandler 用途 建立指向本机模拟服务的隔离审核入口。
// 参数 t 为测试环境，endpoint 为本机回环解析地址。
// 返回值 有独立内存续审存储的 HTTP 处理器及该测试的服务凭据。
func pdfTestHandler(t *testing.T, endpoint string) (http.Handler, string) {
	t.Helper()
	t.Setenv("DBFP_ENABLED", "true")
	t.Setenv("DBFP_ENDPOINT", endpoint)
	t.Setenv("DBFP_TOKEN", "synthetic-token")
	t.Setenv("DBFP_TIMEOUT", "10s")
	t.Setenv("DBFP_MAX_CONCURRENCY", "2")
	t.Setenv("REVIEW_REDIS_URL", "")
	parser, err := dbfpclient.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	reader := &material.Service{}
	reader.SetPDFParser(parser)
	token := strings.Repeat("a", 32)
	h, err := Handler(token, reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h, token
}

// TestPDFReviewHTTP 用途 贯通正式 HTTP 主审、原件验源、共享日期规则和材料级失败隔离。
// 参数 t 为仅使用回环端点的测试环境。
// 返回值 无，驳回与服务故障混淆、Word 受影响、PDF 未产出真实页码时失败。
func TestPDFReviewHTTP(t *testing.T) {
	for _, scenario := range []string{"parsed", "rejected", "failed"} {
		t.Run(scenario, func(t *testing.T) {
			var count atomic.Int32

			h, token := pdfTestHandler(t, pdfTestEndpoint(t, scenario, &count))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, pdfTestRequest(t, token, scenario != "parsed"))
			var out Output
			wantCount := int32(1)
			if scenario == "failed" {
				wantCount = 2
			}
			if count.Load() != wantCount || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil ||
				out.Coverage == nil || len(out.Coverage.PDFParses) != 1 {
				t.Fatalf("请求失败 %d 次数 %d %.150s", w.Code, count.Load(), w.Body.String())
			}
			receipt := out.Coverage.PDFParses[0]
			rejected := receipt.Code == "ZERO_CHECKBOX" && receipt.Quote != "" && receipt.Page == 1
			if scenario == "failed" && receipt.InitialJob != "job-456" {
				t.Error("补偿失败时丢失首次作业号")
			}
			if scenario == "failed" && receipt.Job != "job-123" {
				t.Errorf("失败时丢失了已校验格式的作业号 %q", receipt.Job)
			}
			if receipt.Status != scenario || strings.Contains(w.Body.String(), "PRIVATE-ERROR") ||
				(scenario == "rejected") != rejected {
				t.Fatalf("回执错误 %+v", receipt)
			}
			for _, c := range out.Coverage.Conclusions {
				if c.Conclusion != "defect" || !strings.Contains(c.Reason, "定级时间") {
					continue
				}
				for _, ref := range c.Evidence {
					pdf := ref.AttachmentID == "pdf" && ref.PDFAnchor.Page == 1 && ref.WordAnchor.Paragraph == 0
					word := ref.AttachmentID == "form" && ref.WordAnchor.Paragraph > 0
					if scenario == "parsed" && pdf || scenario != "parsed" && word {
						return
					}
				}
			}
			t.Errorf("未保留日期缺陷或出处 %+v", out.Coverage.Conclusions)
		})
	}
}

// TestPDFReviewHTTPOCRFallback 用途 验证解析服务拒绝 OCR 时审核改以关闭 OCR 重试并完成规则审核。
// 参数 t 为模拟 OCR 故障解析器的 HTTP 测试环境。
// 返回值 无，仍失败、未记录降级缺口或未产出检查结果时失败。
func TestPDFReviewHTTPOCRFallback(t *testing.T) {
	var count atomic.Int32
	h, token := pdfTestHandler(t, pdfTestEndpoint(t, "ocr-fallback", &count))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, pdfTestRequest(t, token, false))
	var out Output
	if count.Load() != 2 || w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil ||
		out.Coverage == nil || len(out.Coverage.PDFParses) != 1 || out.Coverage.PDFParses[0].Status != "parsed" || len(out.Checks) == 0 {
		t.Fatalf("OCR 降级未完成审核 %d 次数 %d %.150s", w.Code, count.Load(), w.Body.String())
	}
	receipt := out.Coverage.PDFParses[0]
	if receipt.Job != "job-123" || receipt.InitialJob != "job-456" ||
		!receipt.Incomplete {
		t.Error("补偿回执缺少首次作业、最终作业或解析不完整标记")
	}
	defects := 0
	for _, card := range out.Coverage.Conclusions {
		if strings.Contains(card.Reason, "HTTP 422") {
			t.Error("解析故障不应作为业务待核发布")
		}
		if card.Conclusion == "defect" && strings.Contains(card.Reason, "定级时间") {
			defects++
		}
	}
	if defects != 1 {
		t.Errorf("已取证的日期缺陷应仅保留一次，得到 %d", defects)
	}
	found := false
	for _, gap := range out.Coverage.Gaps {
		if gap.Kind == "execution_failed" && strings.Contains(gap.Reason, "HTTP 422") &&
			strings.Contains(gap.Reason, "关闭 OCR") && !strings.Contains(gap.Reason, "OCR 不可用") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("未记录 OCR 降级缺口 %+v", out.Coverage.Gaps)
	}
}

// TestPDFOnlyRejectionStream 用途 只含驳回材料时，首版和最终回执均应提示重交并停止规则核对。
// 参数 t 为模拟解析器和事件流的测试环境。
// 返回值 无，出现空白材料被审核、丢失驳回回执或误发原文时失败。
func TestPDFOnlyRejectionStream(t *testing.T) {
	var count atomic.Int32

	h, token := pdfTestHandler(t, pdfTestEndpoint(t, "rejected", &count))
	req := pdfTestRequest(t, token, false)
	req.Header.Set("Accept", v1.StreamType)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || count.Load() != 1 || strings.Contains(w.Body.String(), "assetSha256") {
		t.Fatalf("无效回执 %d", w.Code)
	}
	dec := json.NewDecoder(w.Body)
	seen := map[string]bool{}
	for dec.More() {
		var event auditEvent
		if err := dec.Decode(&event); err != nil {
			t.Fatal(err)
		}
		c := event.Coverage
		if event.Type == "result" {
			if event.Result == nil || len(event.Result.Checks) != 0 || event.Result.Retryable {
				t.Fatal("驳回后仍自动审核或重试")
			}
			c = event.Result.Coverage
		}
		if event.Type != "initial" && event.Type != "result" {
			continue
		}
		if c == nil || c.Status != "partial" || len(c.PDFParses) != 1 || c.PDFParses[0].Code != "ZERO_CHECKBOX" {
			t.Errorf("事件 %s 遗失驳回", event.Type)
		} else if !slices.ContainsFunc(c.Gaps, func(g filingaudit.CoverageGap) bool {
			return g.AttachmentID == "pdf" && g.ReviewKind == "material" && !g.ScopeOnly
		}) {
			t.Errorf("事件 %s 验源驳回应保留为材料事项", event.Type)
		}
		seen[event.Type] = true
	}
	if !seen["initial"] || !seen["result"] {
		t.Error("首版或终态事件未发出")
	}
}

// TestPDFNonAuditBoundary 用途 确认其他入口无法继承主审外发原件权限。
// 参数 t 为真实本地处理器和合成清单的测试上下文。
// 返回值 无，非主审接受外发授权或出站时失败。
func TestPDFNonAuditBoundary(t *testing.T) {
	var count atomic.Int32

	h, token := pdfTestHandler(t, pdfTestEndpoint(t, "parsed", &count))
	for _, path := range []string{v1.HistoryPath, v1.PreparePath, v1.CorrectionPath} {
		r := pdfTestRequest(t, token, false)
		r.URL.Path = path
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Errorf("%s 应拒绝原件授权，收到 %d", path, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, syntheticRequest(t, token, `"authorizePDF":true,`))
	if count.Load() != 0 || w.Code != 200 {
		t.Error("纯 Word 受解析器影响或其他入口触发 PDF 提交")
	}
}

// TestPDFSlowServiceKeepsWordSlot 用途 验证慢解析服务不会占满多个审核名额。
// 参数 t 为仅运行本机阻塞端点的测试环境。
// 返回值 无，并发超限未拒绝、Word 阻塞或已受理请求未结束时失败。
func TestPDFSlowServiceKeepsWordSlot(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
		w.WriteHeader(503)
	}))
	defer server.Close()
	defer close(release)
	t.Setenv("REVIEW_MAX_CONCURRENCY", "2")
	h, token := pdfTestHandler(t, server.URL+"/v1/parse")
	first := pdfTestRequest(t, token, false)
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.ServeHTTP(httptest.NewRecorder(), first)
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("解析服务未接收首件")
	}
	second := httptest.NewRecorder()
	h.ServeHTTP(second, pdfTestRequest(t, token, false))
	if second.Code != http.StatusTooManyRequests {
		t.Fatalf("慢解析占满全部审核名额 %d", second.Code)
	}
	word := httptest.NewRecorder()
	h.ServeHTTP(word, syntheticRequest(t, token, ""))
	if word.Code != http.StatusOK {
		t.Error("并发 Word 请求未正常完成")
	}
	release <- struct{}{}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("首件未结束")
	}
}

// TestPDFHostReceivesStop 用途 从宿主 Go 客户端读取整批只有驳回或技术故障的审核快照。
// 参数 t 为双回环服务和合成材料的测试环境。
// 返回值 无，客户端把正式拒绝当作异版快照、或将失败当作审核通过时失败。
func TestPDFHostReceivesStop(t *testing.T) {
	for _, scenario := range []string{"failed", "rejected"} {
		var count atomic.Int32

		h, token := pdfTestHandler(t, pdfTestEndpoint(t, scenario, &count))
		service := httptest.NewServer(h)
		t.Cleanup(service.Close)
		host, err := client.New(service.URL, token)
		if err != nil {
			t.Fatal(err)
		}
		for _, profile := range []string{"", v1.Comprehensive} {
			in := v1.Request{ReviewProfile: profile, AuthorizePDF: true, AuthorizeOCR: true, Attachments: []v1.Attachment{
				{ID: "pdf", Filename: "表.pdf", Kind: "filing_document", Body: strings.NewReader(pdfTestInput)},
			}}
			out, err := host.Audit(t.Context(), in)
			if err != nil {
				t.Fatalf("不能读取 %s 的终态 %v", scenario, err)
			}
			if out.Mode != "partial" || out.Checks == nil || len(out.Checks) != 0 || out.Coverage.Status != "partial" || len(out.Coverage.PDFParses) != 1 || out.Coverage.PDFParses[0].Status != scenario {
				t.Fatal("宿主未收到明确的解析中止快照")
			}
		}
	}
}

// TestPDFBusinessExtensions 用途 经正式主审接口验证 PDF 的确定错误和疑点，以及同批 Word 的原日期缺陷。
// 参数 t 为仅使用回环解析服务和合成材料的测试上下文。
// 返回值 无，漏报、重复调用、证据错位或误判待核时失败。
func TestPDFBusinessExtensions(t *testing.T) {
	old := filingaudit.ActiveAuditPolicy()
	t.Cleanup(func() { _ = filingaudit.SetAuditPolicy(old) })
	t.Setenv("FILING_AUDIT_POLICY_JSON", `{"version":"both","filingValueChecks":true,"filingRelationChecks":true}`)
	if err := filingaudit.ApplyAuditPolicyFromEnv(); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	h, token := pdfTestHandler(t, pdfTestEndpoint(t, "values", &calls))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, pdfTestRequest(t, token, true))
	var out Output
	if w.Code != 200 || calls.Load() != 1 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Coverage == nil {
		t.Fatalf("审核失败 %d 调用 %d", w.Code, calls.Load())
	}
	word, port, city := false, 0, 0
	for _, c := range out.Coverage.Conclusions {
		for _, ref := range c.Evidence {
			if c.Conclusion == "defect" && strings.Contains(c.Reason, "定级时间") && ref.WordAnchor.Paragraph > 0 {
				word = true
			}
			if ref.PDFAnchor.Page != 1 {
				continue
			}
			if strings.Contains(ref.Quote, "99999") && c.Conclusion == "defect" && strings.Contains(c.Reason, "端口") {
				port++
			}
			if strings.Contains(ref.Quote, "跨地市") && c.Conclusion == "pending" && strings.Contains(c.Reason, "计数口径") {
				city++
			}
		}
	}
	if !word || port != 1 || city != 1 {
		t.Errorf("Word 原问题 %v，端口缺陷 %d，范围待核 %d", word, port, city)
		for _, c := range out.Coverage.Conclusions {
			if strings.Contains(c.Reason, "端口") || strings.Contains(c.Reason, "地市") {
				t.Logf("%s %s %s 证据 %d", c.CheckKey, c.Conclusion, c.Reason, len(c.Evidence))
			}
		}
	}
}

// TestBusinessRelationsTerminalPublication 用途 验证双边缺陷通过本地及模型核验后的终态发布路径。
// 参数 t 为合成 PDF 表二和 Word 报告的审核上下文。
// 返回值 无，报告证据丢失、缺陷被覆盖或重复发布时失败。
func TestBusinessRelationsTerminalPublication(t *testing.T) {
	previous := filingaudit.ActiveAuditPolicy()
	t.Cleanup(func() { _ = filingaudit.SetAuditPolicy(previous) })
	policy := filingaudit.DefaultAuditPolicy()
	policy.FilingRelationChecks = true
	if err := filingaudit.SetAuditPolicy(policy); err != nil {
		t.Fatal(err)
	}
	parsed := pdfDateFixture("form", "")
	parsed.Scopes[0].Code = "F2"
	for i, value := range []string{"定级对象名称", "合成甲系统", "服务对象", "☑仅单位内部人员"} {
		parsed.Blocks[i].Text = value
	}
	doc := filingaudit.ProjectPDF(filingaudit.Document{AttachmentID: "form", FileName: "合成备案表.pdf", Kind: "filing_form"}, &parsed)
	other := filingaudit.Document{AttachmentID: "report", FileName: "合成报告.docx", Kind: "classification_report", Lines: []filingaudit.Line{
		{Location: "第 1 段", Text: "R02 定级对象构成"}, {Location: "第 2 段", Text: "定级对象名称：合成甲系统"},
		{Location: "第 3 段", Text: "R03 承载业务情况"}, {Location: "第 4 段", Text: "本系统面向社会公众提供服务。"},
	}}
	docs := []filingaudit.Document{doc, other}
	for i, out := range []Output{Audit(t.Context(), Input{}, docs, nil), reviewReceipts(t, docs, v1.Unit{}, &receiptModel{})} {
		if out.Coverage == nil {
			t.Fatal("缺少正式审核回执")
		}
		found := 0
		for _, card := range out.Coverage.Conclusions {
			if card.Conclusion != "defect" || !strings.Contains(card.Reason, "社会公众") {
				continue
			}
			pdf, word := false, false
			for _, ref := range card.Evidence {
				if ref.AttachmentID == "form" && ref.PDFAnchor.Page == 1 {
					pdf = true
				}
				if ref.AttachmentID == "report" && strings.Contains(ref.Quote, "社会公众") {
					word = true
				}
			}
			if pdf && word {
				found++
			}
		}
		if found != 1 {
			t.Errorf("终态路径 %d 双边缺陷数量 %d", i, found)
		}
	}
}

// businessReportFixture 用途 构造含重复动作、用户规模矛盾与独立疑点的合成解析回包。
// 参数 id、digest 为单份附件标识及原件摘要。
// 返回值 带报告标题、业务与承载数据原文位置的合成 PDF 结果。
func businessReportFixture(id, digest string) dbfpclient.Document {
	d := pdfDateFixture(id, digest)
	d.Scopes[0].Code = "R03"
	d.Scopes = append(d.Scopes, dbfpclient.Scope{ID: "data", Code: "R04", Coverage: "OPEN", Binding: []string{}, NotObserved: []string{}})
	d.Gaps = append(d.Gaps, dbfpclient.Gap{Target: "data", Reason: "UNCOVERED", Detail: "合成数据片段"})
	for i, text := range []string{"网络安全等级保护定级报告", "本系统查询用户手机号，但不保存。本系统查询用户手机号。", "本系统维护学生档案。本系统共有注册用户5000人。其中审批子系统有独立注册用户8000人。", "本系统不涉及个人信息。本系统仅保存系统日志。"} {
		b := &d.Blocks[i]
		b.Text, b.Cell, b.Type = text, nil, "TEXT"
		if i == 0 {
			b.Type = "TITLE"
		}
		if i == 3 {
			b.Scope = "data"
		}
	}
	return d
}

// TestBusinessDataPublication 用途 通过实际主审和合成模型回执路径核实问题、疑点、页码及旧 Word 缺陷。
// 参数 t 为使用本地回环解析端点和合成办件的测试环境。
// 返回值 无，重复解析、回执遗漏或重复发布时失败。
func TestBusinessDataPublication(t *testing.T) {
	var calls atomic.Int32
	h, token := pdfTestHandler(t, pdfTestEndpoint(t, "business-data", &calls))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, pdfTestRequest(t, token, true))
	var out Output
	if w.Code != 200 || calls.Load() != 1 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Coverage == nil {
		t.Fatalf("主审返回%d，调用%d次", w.Code, calls.Load())
	}
	parsed := businessReportFixture("r", "")
	doc := filingaudit.ProjectPDF(filingaudit.Document{AttachmentID: "r", FileName: "合成.pdf", Kind: "classification_report"}, &parsed)
	final := reviewReceipts(t, []filingaudit.Document{doc}, v1.Unit{}, &receiptModel{})
	for i, result := range []Output{out, final} {
		if result.Coverage == nil {
			t.Fatal("缺少主审回执")
		}
		defect, pending, scale, word := 0, 0, 0, false
		for _, card := range result.Coverage.Conclusions {
			for _, ref := range card.Evidence {
				if card.Conclusion == "defect" && strings.Contains(card.Reason, "定级时间") && ref.WordAnchor.Paragraph > 0 {
					word = true
				}
			}
			if card.CheckKey != "business_use_personal" && card.CheckKey != "business_use_inventory" &&
				card.CheckKey != "business_context_users" {
				continue
			}
			if len(card.Evidence) < 2 || card.Evidence[0].PDFAnchor.Page != 1 || card.Evidence[1].PDFAnchor.Page != 1 {
				t.Error("PDF 两侧位置丢失")
			}
			if card.CheckKey == "business_context_users" && card.Conclusion == "defect" {
				scale++
			}
			if card.CheckKey == "business_use_personal" && card.Conclusion == "defect" {
				defect++
			}
			if card.CheckKey == "business_use_inventory" && card.Conclusion == "pending" {
				pending++
			}
		}
		if defect != 1 || pending != 1 || scale != 1 || i == 0 && !word {
			t.Errorf("路径%d，个人信息缺陷%d，数据待核%d，用户规模缺陷%d，原Word问题%v", i, defect, pending, scale, word)
		}
	}
}

// impactReportFixture 用途 模拟仅有章节范围、没有显式 R 编号标题的定级报告解析回包。
// 参数 id 为当前附件，digest 为合成文件摘要。
// 返回值 含有明确受损程度和实际业务后果的开放范围 PDF 片段。
func impactReportFixture(id, digest string) dbfpclient.Document {
	d := pdfDateFixture(id, digest)
	d.Scopes[0].Code = "R11"
	d.Scopes = append(d.Scopes, dbfpclient.Scope{ID: "effect", Code: "R12", Coverage: "OPEN", Binding: []string{}, NotObserved: []string{}})
	d.Gaps = append(d.Gaps, dbfpclient.Gap{Target: "effect", Reason: "UNCOVERED", Detail: "合成影响分析片段"})
	for i, text := range []string{"网络安全等级保护定级报告", "侵害的客体为社会秩序、公共利益。", "侵害程度为一般损害。", "将导致大范围业务瘫痪并造成重大经济损失。"} {
		b := &d.Blocks[i]
		b.Text, b.Cell, b.Type = text, nil, "TEXT"
		if i == 0 {
			b.Type = "TITLE"
		}
		if i >= 2 {
			b.Scope = "effect"
		}
	}
	return d
}

// TestImpactReasoningPublication 用途 通过主审 HTTP 和合成终审验证新待核不覆盖原有 Word 问题。
// 参数 t 为独立回环解析服务与合成办件的测试上下文。
// 返回值 无，重复解析、重复提示、错误定级或丢失物理页时失败。
func TestImpactReasoningPublication(t *testing.T) {
	var calls atomic.Int32
	h, token := pdfTestHandler(t, pdfTestEndpoint(t, "impact", &calls))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, pdfTestRequest(t, token, true))
	var out Output
	if w.Code != 200 || calls.Load() != 1 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Coverage == nil {
		t.Fatalf("主审返回%d，解析%d次", w.Code, calls.Load())
	}
	parsed := impactReportFixture("r", "")
	doc := filingaudit.ProjectPDF(filingaudit.Document{AttachmentID: "r", FileName: "合成.pdf", Kind: "classification_report"}, &parsed)
	final := reviewReceipts(t, []filingaudit.Document{doc}, v1.Unit{}, &receiptModel{})
	for i, result := range []Output{out, final} {
		if result.Coverage == nil {
			t.Fatal("未生成审核回执")
		}
		n, word := 0, false
		for _, card := range result.Coverage.Conclusions {
			if card.Conclusion == "defect" && strings.Contains(card.Reason, "定级时间") {
				for _, ref := range card.Evidence {
					word = word || ref.WordAnchor.Paragraph > 0
				}
			}
			if card.CheckKey != "impact_review_service_degree" {
				continue
			}
			n++
			if card.Conclusion != "pending" || len(card.Evidence) != 2 || card.Evidence[0].PDFAnchor.Page != 1 || card.Evidence[1].PDFAnchor.Page != 1 {
				t.Errorf("定级待核状态或双边页码错误 %s 引文%d", card.Conclusion, len(card.Evidence))
			}
		}
		if n != 1 || i == 0 && !word {
			t.Errorf("路径%d 定级疑点%d 原有Word日期缺陷%v", i, n, word)
		}
	}
}
