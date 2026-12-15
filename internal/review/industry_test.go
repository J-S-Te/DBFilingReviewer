package review

import (
	"archive/zip"
	"bytes"
	v1 "dbfilingreviewer/api/v1"
	"encoding/json"
	"io"
	"net/http/httptest"
	"slices"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
)

// TestPrecheckKeepsSelectedOtherIndustryText 用途 检查「其他」实填说明从原件到公开快照的无损传递。
// 参数 t 为合成 Word 原件和本地审核上下文。
// 返回值 无，模型或本地审核遗失原文、错误发布行业时失败。
func TestPrecheckKeepsSelectedOtherIndustryText(t *testing.T) {
	const otherText = "数字档案  整理服务（公益）"
	doc := filingIndustryFormDocument(t, "□022银行 ☑99其他 "+otherText)
	for _, useModel := range []bool{false, true} {
		name := "本地规则"
		if useModel {
			name = "模型预审"
		}
		t.Run(name, func(t *testing.T) {
			docs := []filingaudit.Document{doc}
			var result Output
			if useModel {
				result = reviewReceipts(t, docs, v1.Unit{}, &receiptModel{industry: "其他"})
				if result.IndustryType != "其他" {
					t.Error("已核行业未保留")
				}
			} else {
				result.runAudit(t.Context(), Input{}, docs, nil, nil, nil,
					&auditStream{writer: httptest.NewRecorder(), cancel: func() {}})
				if result.IndustryType != "" {
					t.Error("仅本地行业不应提供写入依据")
				}
			}
			assertOtherIndustryResult(t, result, otherText)
			raw, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			var saved Output
			if err = json.Unmarshal(raw, &saved); err != nil {
				t.Fatal(err)
			}
			assertOtherIndustryResult(t, saved, otherText)
		})
	}
}

// TestPrecheckPublishesIndustryConflictAfterModelPass 用途 确认已完成模型的单位信息
// 仍保留原件多选缺陷，并同步到覆盖和问题清单。
// 参数 t 为本地审核流程、完整模型替身和合成表一的测试上下文。
// 返回值 无。
func TestPrecheckPublishesIndustryConflictAfterModelPass(t *testing.T) {
	doc := filingIndustryFormDocument(t, "☑022银行 ☑99其他 不送审的实填说明")
	assessor := &receiptModel{}
	for _, rule := range filingaudit.Rules() {
		check := filingaudit.Result{RuleID: rule.ID, Status: "manual", Message: "该项需人工确认。"}
		if rule.ID == filingaudit.UnitInformationRuleID {
			check.Status, check.Message = "pass", "单位信息已核对。"
			check.Evidence = []filingaudit.Evidence{{AttachmentID: doc.AttachmentID,
				FileName: doc.FileName, Location: doc.Lines[0].Location, Quote: doc.Lines[0].Text}}
		}
		assessor.checks = append(assessor.checks, check)
	}
	job := reviewReceipts(t, []filingaudit.Document{doc}, v1.Unit{}, assessor)
	if !slices.ContainsFunc(job.Checks, func(check filingaudit.Result) bool {
		return check.RuleID == filingaudit.UnitInformationRuleID && check.Status == "fail" &&
			check.Industry != nil && check.Industry.Status == "manual" &&
			check.Industry.OtherText == "不送审的实填说明"
	}) {
		t.Fatalf("终态应保留单位信息多选及本地实填说明：%+v", job.Checks)
	}
	if job.Coverage == nil || !slices.ContainsFunc(job.Coverage.RuleExecutions, func(execution filingaudit.RuleExecution) bool {
		return execution.RuleID == filingaudit.UnitInformationRuleID && execution.Status == "issue_found"
	}) {
		t.Fatalf("已确认的多选应计入单位信息缺陷覆盖：%+v", job.Coverage)
	}
	confirmed := 0
	for _, item := range job.Issues {
		if item.Status == "confirmed" {
			confirmed++
		}
	}
	if confirmed != 1 || !slices.ContainsFunc(job.Issues, func(issue filingaudit.Issue) bool {
		return issue.RuleID == filingaudit.UnitInformationRuleID && issue.Status == "confirmed" &&
			issue.Field == "filing_industry" && len(issue.Evidence) == 2
	}) {
		t.Fatalf("多选应成为一条单独可复查的确认缺陷：%+v", job.Issues)
	}
}

// assertOtherIndustryResult 用途 检查真实预审批次公开的附加说明和行业证据归属。
// 参数 t、job、otherText 为测试上下文、终审原始或重新解码的批次和预期说明。
// 返回值 无。
func assertOtherIndustryResult(t *testing.T, job Output, otherText string) {
	t.Helper()
	for _, check := range job.Checks {
		if check.RuleID != filingaudit.UnitInformationRuleID {
			continue
		}
		industry := check.Industry
		if industry == nil || industry.Status != "verified" || industry.Label != "其他" ||
			industry.OtherText != otherText || industry.Evidence == nil || industry.Evidence.WordAnchor.Paragraph == 0 {
			t.Fatalf("应保留规范类别、原样说明和原件定位：%+v", industry)
		}
		return
	}
	t.Fatal("预审批次缺少单位信息")
}

// filingIndustryFormDocument 用途 用真实 Word 表格解析流程构建含行业选项的备案材料。
// 参数 t 为测试上下文，options 为合成备案表行业选项及其说明。
// 返回值 保留了表一字段位置的解析材料。
func filingIndustryFormDocument(t *testing.T, options string) filingaudit.Document {
	t.Helper()
	var raw bytes.Buffer
	writer := zip.NewWriter(&raw)
	entry, err := writer.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	document := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
		<w:p><w:r><w:t>表一 单位基本情况</w:t></w:r></w:p>
		<w:tbl><w:tr><w:tc><w:p><w:r><w:t>13 行业类别</w:t></w:r></w:p></w:tc>
		<w:tc><w:p><w:r><w:t xml:space="preserve">` + options + `</w:t></w:r></w:p>
		</w:tc></w:tr></w:tbl></w:body></w:document>`
	if _, err := io.WriteString(entry, document); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	const name = "合成备案表.docx"
	lines, err := filingaudit.Parse(t.Context(), name, bytes.NewReader(raw.Bytes()), int64(raw.Len()), nil)
	if err != nil {
		t.Fatal(err)
	}
	return filingaudit.Document{AttachmentID: "form", FileName: name, Kind: "filing_form", Lines: lines}
}
