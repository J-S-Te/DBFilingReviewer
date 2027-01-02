package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/review"
)

// examplePair 用途 构造两条同检查点、不同实填行的回执，PDF 按相反顺序发布。
// 参数 无。
// 返回值 互相独立的 Word 和 PDF 快照，以及手工标注的段页对应表。
func examplePair() (review.Output, review.Output, plan) {
	word := review.Output{Mode: "local", Coverage: &filingaudit.Coverage{Status: "complete"}}
	pdf := review.Output{Mode: "local", Coverage: &filingaudit.Coverage{Status: "complete",
		PDFParses: []v1.PDFParseStatus{{AttachmentID: "p", Status: "parsed", Coverage: "CLOSED"}}}}
	for i, quote := range []string{"测试甲 90000", "测试乙 80000"} {
		card := filingaudit.AuditConclusion{CheckKey: "value_port", RuleIDs: []string{"assets"}, Conclusion: "defect", Reason: "合成提示"}
		card.Evidence = []filingaudit.Evidence{{AttachmentID: "w", Quote: quote, WordAnchor: filingaudit.WordEvidenceAnchor{Paragraph: i + 1}}}
		word.Coverage.Conclusions = append(word.Coverage.Conclusions, card)
		card.Evidence = []filingaudit.Evidence{{AttachmentID: "p", Quote: strings.ReplaceAll(quote, " ", "\n"), PDFAnchor: filingaudit.PDFEvidenceAnchor{Page: i + 2}}}
		pdf.Coverage.Conclusions = append(pdf.Coverage.Conclusions, card)
	}
	slices.Reverse(pdf.Coverage.Conclusions)
	return word, pdf, plan{Documents: []documentPair{{WordID: "w", PDFID: "p", PageLabels: []string{"封面", "I", "1"},
		Positions: map[int]location{1: {2, "I"}, 2: {3, "1"}}}}}
}

// TestCompare 用途 验证乱序、重复、类别、材料引文和页码变化能独立定位。
// 参数 t 为脱敏快照测试上下文。
// 返回值 无，结果分类错误或输出原文时失败。
func TestCompare(t *testing.T) {
	for _, tc := range []struct {
		name, kind string
		change     func(*filingaudit.Coverage)
	}{
		{"仅换行与排序", "", nil},
		{"漏报", "wordOnly", func(c *filingaudit.Coverage) { c.Conclusions = c.Conclusions[:1] }},
		{"新增", "pdfOnly", func(c *filingaudit.Coverage) {
			c.Conclusions = append(c.Conclusions, filingaudit.AuditConclusion{CheckKey: "value_city", Conclusion: "defect", Evidence: c.Conclusions[0].Evidence})
		}},
		{"改判", "conclusionChanged", func(c *filingaudit.Coverage) { c.Conclusions[1].Conclusion = "pending" }},
		{"重复上报", "duplicateCard", func(c *filingaudit.Coverage) { c.Conclusions = append(c.Conclusions, c.Conclusions[0]) }},
		{"物理页串位", "pageMismatch", func(c *filingaudit.Coverage) { c.Conclusions[0].Evidence[0].PDFAnchor.Page = 2 }},
		{"逻辑标签错位", "labelMismatch", nil},
		{"OCR 数字漂移", "evidenceChanged", func(c *filingaudit.Coverage) { c.Conclusions[1].Evidence[0].Quote = "测试甲90001" }},
		{"重复解析回执", "duplicateParse", func(c *filingaudit.Coverage) { c.PDFParses = append(c.PDFParses, c.PDFParses[0]) }},
		{"重复审核", "duplicateCheck", func(c *filingaudit.Coverage) {
			item := filingaudit.AuditSubcheck{RuleID: "assets", Key: "value_port", ScopeKey: "s1", Status: "issue_found"}
			c.Subchecks = []filingaudit.AuditSubcheck{item, item}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w, d, p := examplePair()
			if tc.change != nil {
				tc.change(d.Coverage)
			}
			if tc.kind == "labelMismatch" {
				p.Documents[0].PageLabels[2] = "2"
			}
			r, err := compare(w, d, p)
			if err != nil {
				t.Fatal(err)
			}
			if tc.kind == "" {
				if r.Status != "consistent" || r.Matched != 2 || r.Locations != 2 || len(r.Differences) != 0 {
					t.Errorf("同源材料未对齐 %+v", r)
				}
			} else if r.Status != "different" || !slices.ContainsFunc(r.Differences, func(v difference) bool { return v.Kind == tc.kind }) {
				t.Errorf("未发现 %s %+v", tc.kind, r)
			}
			if tc.kind == "evidenceChanged" && len(r.Differences) != 1 {
				t.Errorf("同一处变化被报了两次 %+v", r.Differences)
			}
			b, err := json.Marshal(r)
			if err != nil || strings.Contains(string(b), "测试") || strings.Contains(string(b), "合成提示") {
				t.Error("报告泄露原文或编码失败")
			}
		})
	}
}

// TestIncomplete 用途 阻止解析失败、审核中断、缺标注及空快照被当作有效一致。
// 参数 t 为多个未完成状态的测试环境。
// 返回值 无，误放行或无效配对未拒绝时失败。
func TestIncomplete(t *testing.T) {
	for _, tc := range []string{"标注两边均缺", "未闭合", "补偿后仅部分可用", "缺定位", "缺页码标签", "解析失败", "缺回执", "空结论", "未完成", "重复映射", "串附件"} {
		t.Run(tc, func(t *testing.T) {
			w, d, p := examplePair()
			switch tc {
			case "标注两边均缺":
				p.Keys = []string{"value_city", "value_port"}
			case "补偿后仅部分可用":
				d.Coverage.PDFParses[0].Incomplete = true
			case "未闭合":
				d.Coverage.PDFParses[0].Coverage = "OPEN"
			case "缺定位":
				delete(p.Documents[0].Positions, 1)
			case "缺页码标签":
				p.Documents[0].PageLabels = nil
			case "解析失败":
				d.Coverage.PDFParses[0].Status = "failed"
			case "缺回执":
				d.Coverage.PDFParses = nil
			case "空结论":
				w.Coverage.Conclusions = nil
				d.Coverage.Conclusions = nil
			case "未完成":
				w.TimedOut = true
			case "重复映射":
				p.Documents = append(p.Documents, p.Documents[0])
			case "串附件":
				d.Coverage.Conclusions[0].Evidence[0].AttachmentID = "other"
			}
			r, err := compare(w, d, p)
			if tc == "重复映射" || tc == "串附件" {
				if err == nil {
					t.Error("应拒绝来源不明的比较")
				}
			} else if err != nil || r.Status != "incomplete" || len(r.Limitations) == 0 {
				t.Errorf("执行缺口应单列 %+v %v", r, err)
			}
		})
	}
}

// TestCheckCoverage 用途 检查没有新问题卡时也能发现一侧漏审或审核状态改变。
// 参数 t 为独立子项回执测试上下文。
// 返回值 无，忽略缺失、误比跨格式范围键或把电子稿不适用算成漏审时失败。
func TestCheckCoverage(t *testing.T) {
	w, d, p := examplePair()
	w.Coverage.Subchecks = []filingaudit.AuditSubcheck{
		{RuleID: "assets", Key: "value_port", ScopeKey: "word-row", Status: "checked"},
		{RuleID: "seals", Key: "report_seal", ScopeKey: "word-report", Status: "not_applicable"},
	}
	d.Coverage.Subchecks = []filingaudit.AuditSubcheck{{RuleID: "assets", Key: "value_port", ScopeKey: "pdf-cell", Status: "checked"}}
	r, err := compare(w, d, p)
	if err != nil || r.Status != "consistent" {
		t.Errorf("相同子项错配 %+v %v", r, err)
	}
	d.Coverage.Subchecks[0].Status = "insufficient_evidence"
	for _, items := range [][]filingaudit.AuditSubcheck{d.Coverage.Subchecks, nil} {
		d.Coverage.Subchecks = items
		r, err = compare(w, d, p)
		if err != nil || r.Status != "different" || len(r.Differences) != 1 || r.Differences[0].Kind != "checkChanged" {
			t.Errorf("未发现审核覆盖差异 %+v %v", r, err)
		}
	}
}
