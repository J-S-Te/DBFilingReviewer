package filingaudit

import (
	"slices"
	"strings"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
)

// TestPDFIncompletePublication 用途 验证未识别的扫描内容只记入范围，保留独立原文和其他成员。
// 参数 t 为合成归档中混合材料的测试上下文。
// 返回值 无，重复发布、丢弃可核查事项或虚报通过时失败。
func TestPDFIncompletePublication(t *testing.T) {
	for _, state := range []string{"NOT_RUN", "FAILED"} {
		t.Run(state, func(t *testing.T) {
			d := projectionSample(t, "form")
			d.Tasks = []dbfpclient.Task{{ID: "ocr", Kind: "OCR", State: state, Pages: []int{1}}}
			d.Coverage = "OPEN"
			scan := ProjectPDF(Document{Kind: form, FileName: "包 / 表.pdf", AttachmentID: "zip",
				PDFMemberID: "a", PDFReceipt: &dbfpclient.Result{Job: "job-1"}}, d)
			word := Document{Kind: report, FileName: "包 / 报告.docx", AttachmentID: "zip"}
			other := ProjectPDF(Document{Kind: form, FileName: "包 / 另一表.pdf", AttachmentID: "zip",
				PDFMemberID: "b", PDFReceipt: &dbfpclient.Result{Job: "job-2"}}, projectionSample(t, "form"))
			checkPDFPublication(t, []Document{scan, word, other})
		})
	}
}

// checkPDFPublication 用途 用同名检查点对照审核缺口、逐条问题与终审卡片。
// 参数 t 为测试上下文，docs 首件为未完成 OCR 的 PDF，其他材料作为独立对照。
// 返回值 无，异常泄漏到待核、跨件误删或覆盖状态不正确时失败。
func checkPDFPublication(t *testing.T, docs []Document) {
	t.Helper()
	const placeholder = "请查验原件中本检查项的填写情况。"
	c := &Coverage{Status: "complete"}
	for _, doc := range docs {
		c.recordPDFCoverage(doc)
		c.recordGap(CoverageGap{Kind: GapKindModelIncomplete, AttachmentID: doc.AttachmentID,
			FileName: doc.FileName, SubcheckRuleID: "unit_information", SubcheckKey: "unit_info",
			SubcheckScopeKey: fieldSubcheckScope(doc, ""), Reason: placeholder})
	}
	issue := Issue{ID: "real", RuleID: "unit_information", CheckKey: "different", Status: "pending",
		Message: "单位名称有两个有效读数，请核对原件", Evidence: []Evidence{docs[0].evidenceAt("第 1 页", "单位名称")}}
	issues := PublishTerminalAuditIssues(nil, c, docs)
	for _, item := range issues {
		if strings.Contains(item.Message, "OCR") || item.Message == placeholder && item.publicationScope == fieldSubcheckScope(docs[0], "") {
			t.Errorf("技术缺口被发布为问题 %s", item.Message)
		}
	}
	detail := &ComprehensiveReview{Status: "complete"}
	detail.Publish(docs, c, append(issues, issue), nil, 2)
	if c.Status != "partial" || detail.Status != "partial" || !slices.ContainsFunc(c.Gaps, func(g CoverageGap) bool {
		return g.ReviewKind == "technical" && g.Reason == placeholder && g.FileName == docs[0].FileName
	}) {
		t.Error("原始检查点未保留为未执行范围")
	}
	for _, item := range c.Conclusions {
		if strings.Contains(item.Reason, "OCR") || strings.Contains(item.Reason, "仅部分识别") ||
			item.Reason == placeholder && item.ScopeKey == fieldSubcheckScope(docs[0], "") {
			t.Errorf("技术缺口被重复发布为卡片 %s", item.Reason)
		}
	}
	for _, doc := range docs[1:] {
		if !slices.ContainsFunc(c.Conclusions, func(item AuditConclusion) bool {
			return item.Reason == placeholder && item.ScopeKey == fieldSubcheckScope(doc, "")
		}) {
			t.Errorf("影响了其他成员 %s", doc.FileName)
		}
	}
	if !slices.ContainsFunc(c.Conclusions, func(item AuditConclusion) bool { return item.Reason == issue.Message }) {
		t.Error("有独立原文的待核被误删")
	}
}

// TestPartialScanCoreFields 用途 验证扫描件仅一页有正文时，未取证的双边检查保留在审核范围。
// 参数 t 为带真实字段矩阵和合成解析页的测试上下文。
// 返回值 无，技术占位出卡、漏记未执行范围或同批独立原文被遮挡时失败。
func TestPartialScanCoreFields(t *testing.T) {
	d := &dbfpclient.Document{Coverage: "OPEN",
		Pages: []dbfpclient.Page{
			{Page: 1, Coverage: "OPEN", Blocks: []string{"h"}},
			{Page: 2, Coverage: "OPEN", Blocks: []string{"p"}},
			{Page: 3, Coverage: "CLOSED", Blocks: []string{"text"}},
		},
		Blocks: []dbfpclient.Block{
			{ID: "h", Type: "HEADING", Use: "CONTENT", Text: "表一"},
			{ID: "p", Type: "IMAGE", Use: "CONTENT"},
			{ID: "text", Type: "TEXT", Use: "CONTENT", Text: "已识别的正文"},
		}}
	doc := ProjectPDF(Document{AttachmentID: "a", FileName: "表.pdf", Kind: form,
		PDFReceipt: &dbfpclient.Result{Job: "job-1"}}, d)
	checks := semanticCoreMatrixWithDatePolicy(semanticObject{documents: []Document{doc}, unresolved: true}, true)
	c := &Coverage{Status: "complete", Subchecks: checks}
	c.recordPDFCoverage(doc)
	recordRequiredFieldGaps(c)
	docs := []Document{doc}
	issues := PublishTerminalAuditIssues(nil, c, docs)
	BuildAuditConclusions(c, issues, doc)
	if !slices.ContainsFunc(c.Gaps, func(g CoverageGap) bool {
		return g.SubcheckKey == "core_object_name" && g.ScopeOnly && g.ReviewKind == "technical"
	}) {
		t.Error("未标记未执行的双边核对")
	}
	for _, item := range c.Conclusions {
		if item.CheckKey == "core_object_name" {
			t.Errorf("未定位双边字段不应发布为业务问题 %s", item.Reason)
		}
	}
}

// TestPDFRecognitionBoundary 用途 验证半数边界、同件不同范围及同字段实证相互隔离。
// 参数 t 为两页合成文档的测试上下文。
// 返回值 无，非受限部分或独立业务待核被技术缺口遮挡时失败。
func TestPDFRecognitionBoundary(t *testing.T) {
	d := &dbfpclient.Document{Coverage: "OPEN",
		Pages: []dbfpclient.Page{
			{Page: 1, Coverage: "OPEN", Blocks: []string{"h"}},
			{Page: 2, Coverage: "OPEN", Blocks: []string{"p"}},
		},
		Blocks: []dbfpclient.Block{
			{ID: "h", Type: "HEADING", Use: "CONTENT", Text: "标题"},
			{ID: "p", Type: "TEXT", Use: "CONTENT", Text: "已识别正文"},
		}}
	doc := ProjectPDF(Document{Kind: form}, d)
	if pdfRecognitionLimited(doc) {
		t.Error("恰好半数页面无正文不能升级为整件受限")
	}
	d.Tasks = []dbfpclient.Task{{Kind: "OCR", State: "FAILED", Pages: []int{1}}}
	doc.ScopeID, doc.Lines = "second", doc.Lines[1:]
	if pdfRecognitionLimited(doc) {
		t.Error("其他范围的 OCR 失败不应影响第二页")
	}
	c := Coverage{
		Gaps: []CoverageGap{{ScopeOnly: true, ReviewKind: "technical", SubcheckRuleID: "unit_information",
			SubcheckKey: "unit_info", SubcheckScopeKey: "same"}},
		Conclusions: []AuditConclusion{{Conclusion: "pending", CheckKey: "unit_info", ScopeKey: "same",
			RuleIDs: []string{"unit_information"}, Evidence: []Evidence{{Quote: "需核实的正文"}}}},
	}
	c.routePendingCards()
	if c.Conclusions[0].ReviewKind != "material" {
		t.Error("同字段的范围说明不能改变有独立证据的待核去向")
	}
}
