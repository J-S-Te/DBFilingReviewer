package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
	"dbfilingreviewer/internal/material"
	"dbfilingreviewer/internal/review"
)

// 同一行数据分别写入 DOCX 及解析器契约，页码预期由测试独立标注。
type section struct {
	code    string
	heading string
	lines   []string
}

// pairedSources 用途 构造同一办件的表二和定级报告，包含跨材料、跨页及重复业务表述。
// 参数 无。
// 返回值 仅用于离线回归的两份合成材料。
func pairedSources() map[string][]section {
	return map[string][]section{
		"form": {{"F2", "表二 定级对象情况", []string{
			"定级对象名称", "合成甲系统", "服务对象", "☑仅单位内部人员",
			"地理服务范围", "☑跨地市 1 个地市", "网络性质", "☑互联网", "主要协议及端口", "HTTPS/99999",
		}}},
		"report": {
			{"R02", "R02 定级对象构成", []string{"定级对象名称：合成甲系统"}},
			{"R03", "R03 承载业务情况", []string{
				"本系统面向社会公众提供服务。",
				"本系统查询用户手机号。本系统查询用户手机号。",
				"本系统共有注册用户5000人。其中审批子系统有独立注册用户8000人。",
			}},
			{"R04", "R04 承载数据", []string{"本系统不涉及个人信息。"}},
			{"R11", "R11 系统服务受到破坏时所侵害客体的确定", []string{"侵害的客体为社会秩序、公共利益。"}},
			{"R12", "R12 系统服务受到破坏时的侵害程度", []string{
				"侵害程度为一般损害。", "将导致大范围业务瘫痪并造成重大经济损失。",
			}},
		},
	}
}

// writeWord 用途 将合成材料编码为实际主审能读取的段落和两列表格。
// 参数 w 为上传文件，parts 为按顺序排列的表单或报告章节。
// 返回值 写入失败时返回错误。
func writeWord(w io.Writer, parts []section) error {
	z := zip.NewWriter(w)
	f, err := z.Create("word/document.xml")
	if err != nil {
		return err
	}
	var doc bytes.Buffer
	doc.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>`)
	paragraph := func(s string) {
		doc.WriteString("<w:p><w:r><w:t>")
		xml.EscapeText(&doc, []byte(s))
		doc.WriteString("</w:t></w:r></w:p>")
	}
	for _, part := range parts {
		paragraph(part.heading)
		if part.code != "F2" {
			for _, s := range part.lines {
				paragraph(s)
			}
			continue
		}
		doc.WriteString("<w:tbl>")
		for i, s := range part.lines {
			if i%2 == 0 {
				doc.WriteString("<w:tr>")
			}
			doc.WriteString("<w:tc>")
			paragraph(s)
			doc.WriteString("</w:tc>")
			if i%2 == 1 {
				doc.WriteString("</w:tr>")
			}
		}
		doc.WriteString("</w:tbl>")
	}
	doc.WriteString("</w:body></w:document>")
	if _, err = doc.WriteTo(f); err != nil {
		return err
	}
	return z.Close()
}

// parsedSource 用途 按页提供合成回包，保留表格物理行列及每章所属范围。
// 参数 parts 为原文章节，id 为服务收到的附件标识，digest 为同份上传文件的摘要。
// 返回值 交给正式解析客户端验证来源和引用关系的解析文档。
func parsedSource(parts []section, id, digest string) dbfpclient.Document {
	d := dbfpclient.Document{Contract: "dbfp-document-v1", Version: "1.2.0", Producer: "synthetic",
		Source:   dbfpclient.Source{AttachmentID: id, SHA256: digest, PageCount: len(parts)},
		Coverage: "CLOSED", NotObserved: []string{}, Records: []dbfpclient.Record{},
		Tasks: []dbfpclient.Task{}, Gaps: []dbfpclient.Gap{}}
	for n, s := range parts {
		d.Scopes = append(d.Scopes, dbfpclient.Scope{ID: s.code, Code: s.code, Coverage: "CLOSED",
			Binding: []string{}, NotObserved: []string{}})
		page := dbfpclient.Page{Page: n + 1, Coverage: "CLOSED"}
		for i, text := range append([]string{s.heading}, s.lines...) {
			b := dbfpclient.Block{ID: fmt.Sprintf("p%d-%d", n, i), Type: "TEXT", Use: "CONTENT", Scope: s.code, Text: text}
			if i == 0 {
				b.Type, b.Level = "HEADING", 1
			} else if s.code == "F2" {
				b.Type = "CELL"
				b.Cell = &dbfpclient.Cell{Table: "t", Row: (i + 1) / 2, Column: (i-1)%2 + 1,
					RowSpan: 1, ColumnSpan: 1, Role: []string{"LABEL", "VALUE"}[(i-1)%2], Headers: []string{}}
			}
			d.Blocks = append(d.Blocks, b)
			page.Blocks = append(page.Blocks, b.ID)
		}
		d.Pages = append(d.Pages, page)
	}
	return d
}

// pairedHandler 用途 仅替换外部解析服务，经回环地址验证正式上传、授权、验源和回执。
// 参数 t 为测试环境，sources 为模拟解析原件，calls 记录解析请求总数。
// 返回值 使用内存状态且不连接模型的审核处理器。
func pairedHandler(t *testing.T, sources map[string][]section, calls *atomic.Int32) http.Handler {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		job := calls.Add(1)
		var in struct {
			dbfpclient.Input
			Digest string `json:"sha256"`
		}
		if r.URL.Path != "/v1/parse" || json.Unmarshal([]byte(r.FormValue("manifest")), &in) != nil ||
			!in.AllowOCR || in.AllowText || in.AllowVisual {
			t.Error("解析授权或请求不符")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-DBFP-Job", fmt.Sprintf("job-%d", job))
		parts := sources[strings.TrimPrefix(in.AttachmentID, "p-")]
		if err := json.NewEncoder(w).Encode(parsedSource(parts, in.AttachmentID, in.Digest)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REVIEW_REDIS_URL", "")
	t.Setenv("DBFP_ENABLED", "true")
	t.Setenv("DBFP_TOKEN", "synthetic-token")
	t.Setenv("DBFP_ENDPOINT", srv.URL+"/v1/parse")
	parser, err := dbfpclient.FromEnv()
	if err != nil {
		t.Fatal(err)
	}
	reader := &material.Service{}
	reader.SetPDFParser(parser)
	h, err := review.Handler(strings.Repeat("x", 32), reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// uploadPair 用途 通过标准主审分别上传同一办件的两个版本。
// 参数 t 为测试环境，h 为审核入口，sources 为两份原件，pdf 指定哪些材料走解析器。
// 返回值 正式主审发布的最终快照。
func uploadPair(t *testing.T, h http.Handler, sources map[string][]section, pdf ...string) review.Output {
	t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	var items []map[string]string
	for _, key := range []string{"form", "report"} {
		kind := map[string]string{"form": "filing_form", "report": "classification_report"}[key]
		id, ext := key, ".docx"
		if slices.Contains(pdf, key) {
			id, ext = "p-"+key, ".pdf"
		}
		items = append(items, map[string]string{"id": id, "kind": kind})
		f, err := w.CreateFormFile(id, id+ext)
		if err != nil {
			t.Fatal(err)
		}
		if ext == ".pdf" {
			_, err = fmt.Fprintf(f, "%%PDF-1.7\n%%synthetic-%s\n%%%%EOF\n", key)
		} else {
			err = writeWord(f, sources[key])
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	raw, err := json.Marshal(map[string]any{"attachments": items, "authorizePDF": len(pdf) > 0, "authorizeOCR": len(pdf) > 0})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.WriteField("manifest", string(raw)); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/audits", &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("x", 32))
	res := httptest.NewRecorder()
	h.ServeHTTP(res, req)
	var out review.Output
	if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &out) != nil || out.Coverage == nil || out.Calls != 0 {
		t.Fatalf("主审失败 HTTP %d 模型调用%d", res.Code, out.Calls)
	}
	return out
}

// expectedCards 用途 独立标注定级报告和备案表中已知的四处矛盾及两处业务疑点。
// 参数 无。
// 返回值 每个应当只发布一次的检查点和对应结论。
func expectedCards() map[string]string {
	return map[string]string{
		"value_city": "pending", "value_port": "defect", "relation_audience": "defect",
		"business_use_personal": "defect", "business_context_users": "defect",
		"impact_review_service_degree": "pending",
	}
}

// samplePlan 用途 将人工标注的 Word 段号对应到物理页和预期逻辑页。
// 参数 无。
// 返回值 含未标注页、罗马数字及正文重新编号的同源映射。
func samplePlan() plan {
	return plan{Keys: slices.Sorted(maps.Keys(expectedCards())), Documents: []documentPair{
		{WordID: "form", PDFID: "p-form", PageLabels: []string{""},
			Positions: map[int]location{5: {1, ""}, 7: {1, ""}, 9: {1, ""}, 11: {1, ""}}},
		{WordID: "report", PDFID: "p-report", PageLabels: []string{"I", "II", "1", "2", "3"},
			Positions: map[int]location{4: {2, "II"}, 5: {2, "II"}, 6: {2, "II"}, 8: {3, "1"}, 12: {5, "3"}, 13: {5, "3"}}},
	}}
}

// checkPublished 用途 按独立标注逐条验证最终结论和子项，确保重复原句只产生一条反馈。
// 参数 t 为测试上下文，out 为单次主审的终态快照，pdf 指定 PDF 附件。
// 返回值 无，证据归属、规则次数或结论有误时失败。
func checkPublished(t *testing.T, out review.Output, pdf []string) {
	t.Helper()
	if len(out.Coverage.PDFParses) != len(pdf) {
		t.Fatal("PDF 回执数量异常")
	}
	for _, parse := range out.Coverage.PDFParses {
		if parse.Status != "parsed" || parse.Coverage != "CLOSED" {
			t.Fatal("未获得完整解析结果")
		}
	}
	expected := expectedCards()
	want := maps.Clone(expected)
	checked := map[string]int{}
	for _, s := range out.Coverage.Subchecks {
		if _, ok := want[s.Key]; ok {
			checked[s.Key]++
		}
	}
	for _, c := range out.Coverage.Conclusions {
		if _, ok := expected[c.CheckKey]; !ok && c.Conclusion != "defect" {
			continue
		}
		if c.Conclusion != want[c.CheckKey] || checked[c.CheckKey] != 1 {
			t.Errorf("意外结论 %s %s 检查次数%d", c.CheckKey, c.Conclusion, checked[c.CheckKey])
		}
		delete(want, c.CheckKey)
		n := 2
		if c.CheckKey == "value_city" {
			n = 1
		}
		if len(c.Evidence) != n {
			t.Errorf("%s 引文数量%d", c.CheckKey, len(c.Evidence))
		}
		for _, e := range c.Evidence {
			id := strings.TrimPrefix(e.AttachmentID, "p-")
			isPDF := slices.Contains(pdf, id)
			if !e.HasDirectQuote() || (e.PDFAnchor.Page > 0) != isPDF ||
				(e.WordAnchor.Paragraph > 0) == isPDF || strings.HasPrefix(e.AttachmentID, "p-") != isPDF {
				t.Errorf("%s 证据原件或位置错误", c.CheckKey)
			}
		}
	}
	if len(want) > 0 {
		t.Errorf("遗漏 %v", want)
	}
}

// TestPairedAudit 用途 通过正式 HTTP 审核对账全 Word、全 PDF 及两种混合办件。
// 参数 t 为回环测试环境。
// 返回值 无，缺陷或待核遗漏、重复、错误判定或定位错误时失败。
func TestPairedAudit(t *testing.T) {
	sources := pairedSources()
	var calls atomic.Int32
	h := pairedHandler(t, sources, &calls)
	var word, pdf review.Output
	for _, tc := range []struct {
		name  string
		files []string
	}{
		{"Word", nil}, {"PDF", []string{"form", "report"}},
		{"Word表和PDF报告", []string{"report"}}, {"PDF表和Word报告", []string{"form"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := calls.Load()
			out := uploadPair(t, h, sources, tc.files...)
			if got := calls.Load() - before; int(got) != len(tc.files) {
				t.Errorf("PDF %d 份，解析 %d 次", len(tc.files), got)
			}
			checkPublished(t, out, tc.files)
			switch tc.name {
			case "Word":
				word = out
			case "PDF":
				pdf = out
			}
		})
	}
	if t.Failed() {
		return
	}
	p := samplePlan()
	r, err := compare(word, pdf, p)
	p.Keys = nil
	all, fullErr := compare(word, pdf, p)
	if fullErr != nil || all.Checks < 6 || len(all.Differences) > 2 {
		t.Fatalf("共享子项或正式结论存在未解释差异 %+v %v", all, fullErr)
	}
	for _, d := range all.Differences {
		if d.Kind != "reasonChanged" || d.Word < 1 || d.PDF < 1 {
			t.Fatalf("待核章节未对齐 %+v", d)
		}
		a, b := word.Coverage.Conclusions[d.Word-1], pdf.Coverage.Conclusions[d.PDF-1]
		if a.Conclusion != "pending" || b.Conclusion != "pending" || len(a.ReviewLocations) != 1 || len(b.ReviewLocations) != 1 ||
			a.ReviewLocations[0].Label != b.ReviewLocations[0].Label ||
			!slices.Contains([]string{"核查报告 R09", "核查报告 R13"}, a.ReviewLocations[0].Label) {
			t.Errorf("非预期的原因差异 %+v", d)
		}
	}
	t.Logf("双方共用子项状态一致 %d 条，原文不足的待核原因差异 %d 条", all.Checks, len(all.Differences))
	// 仅提供表二和部分报告章节，六项都有结论也不能宣称整案完整。
	if err != nil || r.Status != "incomplete" || len(r.Differences) != 0 || r.Matched != 6 ||
		r.Locations != 11 || r.Word.Seals != 0 || r.PDF.Seals != 1 {
		t.Fatalf("对账异常 %+v %v", r, err)
	}
	t.Logf("预设业务问题一致 %d 项，核实段页对应 %d 处，PDF 签章单列 %d 项", r.Matched, r.Locations, r.PDF.Seals)
}

// TestOCRDrift 用途 让解析回包中的端口读数与同源表单相异，验证漏项和新增只报告一次。
// 参数 t 为仅替代 PDF 解析器的主审测试上下文。
// 返回值 无，无法区分差异方向、干扰其他检查或重复提示时失败。
func TestOCRDrift(t *testing.T) {
	for _, tc := range []struct{ name, word, read, want string }{
		{"错误端口被识别为正常", "HTTPS/99999", "HTTPS/443", "wordOnly"},
		{"正常端口被识别为错误", "HTTPS/443", "HTTPS/99999", "pdfOnly"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, parsed := pairedSources(), pairedSources()
			src["form"][0].lines[9] = tc.word
			parsed["form"][0].lines[9] = tc.read
			var calls atomic.Int32
			h := pairedHandler(t, parsed, &calls)
			word := uploadPair(t, h, src)
			pdf := uploadPair(t, h, src, "form", "report")
			r, err := compare(word, pdf, samplePlan())
			if err != nil || calls.Load() != 2 || r.Matched != 5 || len(r.Differences) != 1 ||
				!r.Differences[0].CheckChanged || r.Differences[0].Kind != tc.want || r.Differences[0].Key != "value_port" {
				t.Errorf("单字段读数变化没有准确定位 %+v %v", r, err)
			}
		})
	}
}

// TestConsistentCorrections 用途 确认改正六处问题后，双端都不再发布旧问题。
// 参数 t 为合成材料主审测试环境。
// 返回值 无，任何被改正的检查点仍报错或产生新缺陷时失败。
func TestConsistentCorrections(t *testing.T) {
	src := pairedSources()
	row := src["form"][0].lines
	row[5], row[9] = "☑跨地市 3 个地市", "HTTPS/443"
	business := src["report"][1].lines
	business[0] = "本系统仅供单位内部工作人员使用。"
	business[2] = "本系统共有注册用户5000人。其中审批子系统有独立注册用户800人。"
	src["report"][2].lines[0] = "本系统处理用户手机号等个人信息。"
	src["report"][4].lines[1] = "仅影响少数内部人员，短时即可恢复。"
	var calls atomic.Int32
	h := pairedHandler(t, src, &calls)
	targets := expectedCards()
	for _, files := range [][]string{nil, {"form", "report"}} {
		out := uploadPair(t, h, src, files...)
		for _, c := range out.Coverage.Conclusions {
			if _, target := targets[c.CheckKey]; target || c.Conclusion == "defect" {
				t.Errorf("改正后错误提示 %s %s", c.CheckKey, c.Conclusion)
			}
		}
		for _, p := range out.Coverage.PDFParses {
			if p.Status != "parsed" {
				t.Error("解析失败不能验证问题消失")
			}
		}
		if len(out.Coverage.PDFParses) != len(files) || len(out.Coverage.Subchecks) == 0 {
			t.Error("审核或解析回执缺失")
		}
	}
	if calls.Load() != 2 {
		t.Errorf("两份 PDF 解析 %d 次", calls.Load())
	}
}
