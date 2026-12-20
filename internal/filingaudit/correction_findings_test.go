package filingaudit

import "testing"

// TestCorrectionFindings 用途 验证跨版本的同项问题、改了一半、已修复及新增的证据约束。
// 参数 t 为合成的两个正式材料版本和核验回执。
// 返回值 无，原文缺失、换件误判或漏报时测试失败。
func TestCorrectionFindings(t *testing.T) {
	rows := []CorrectionRow{
		{Kind: "field", Change: "modified", Label: "联系人", Before: &CorrectionQuote{"old", "旧表", "第2段", "联系人：甲"}, After: &CorrectionQuote{"new", "新表", "第6段", "联系人：乙"}},
		{Kind: "field", Change: "unchanged", Label: "部门", Before: &CorrectionQuote{"old", "旧表", "第3段", "部门：空缺"}, After: &CorrectionQuote{"new", "新表", "第7段", "部门：空缺"}},
		{Kind: "paragraph", Change: "added", After: &CorrectionQuote{"new", "新表", "第8段", "重复说明"}},
	}
	a := Evidence{AttachmentID: "old", FileName: "旧表", Location: "第2段", Quote: "甲"}
	b := Evidence{AttachmentID: "old", FileName: "旧表", Location: "第3段", Quote: "部门：空缺"}
	na := Evidence{AttachmentID: "new", FileName: "新表", Location: "第6段", Quote: "乙"}
	nb := Evidence{AttachmentID: "new", FileName: "新表", Location: "第7段", Quote: "部门：空缺"}
	added := Evidence{AttachmentID: "new", FileName: "新表", Location: "第8段", Quote: "重复说明"}
	old := Issue{ID: "previous", Message: "联系人不符", RuleID: "r1", CheckKey: "user", Status: "confirmed", Evidence: []Evidence{a}}
	next := old
	next.ID = "current"
	next.Evidence = []Evidence{na}
	next.Message = "联系人仍不符"
	verified := &Coverage{Subchecks: []AuditSubcheck{{RuleID: "r1", Key: "user", Status: "checked", Evidence: []Evidence{na}}}}
	if got := CompareCorrectionFindings(rows, []Issue{old}, nil, verified); len(got) != 1 || got[0].Status != "resolved" || got[0].After[0].Quote != "联系人：乙" {
		t.Fatal(got)
	}
	if got := CompareCorrectionFindings(rows, []Issue{old}, nil, nil); len(got) != 1 || got[0].Status != "unverified" {
		t.Fatal(got)
	}
	if got := CompareCorrectionFindings(rows, []Issue{old}, []Issue{next}, verified); len(got) != 1 || got[0].Status != "unresolved" {
		t.Fatal(got)
	}
	old.Evidence = []Evidence{a, b}
	next.Evidence = []Evidence{nb}
	fresh := Issue{Status: "confirmed", RuleID: "r2", Field: "extra", Message: "新增重复说明", Evidence: []Evidence{added}}
	got := CompareCorrectionFindings(rows, []Issue{old}, []Issue{next, fresh}, verified)
	if len(got) != 2 || got[0].Status != "partial" || got[1].Status != "introduced" || got[1].After[0].Location != "第8段" {
		t.Fatal(got)
	}
	old.Evidence[0].Quote = "不存在的依据"
	if skipped := CompareCorrectionFindings(rows, []Issue{old}, nil, verified); skipped[0].Status != "unverified" {
		t.Fatal(skipped)
	}
}

// TestCorrectionPriorHuman 用途 在手工补录只记录附件位置时，验证唯一行可复核而同位置多栏不得猜测。
// 参数 t 为合成原文和本地模型替身测试上下文。
// 返回值 无，错配、多发或丢失实际引文时失败。
func TestCorrectionPriorHuman(t *testing.T) {
	row := correctionSemanticField("受理范围", "仅接待现场申请", "支持现场申请和书面邮寄")
	prev := Issue{Kind: "defect", Status: "confirmed", Source: "human", Message: "缺少邮寄申请方式",
		Evidence: []Evidence{{AttachmentID: row.Before.AttachmentID, FileName: row.Before.FileName, Location: "第8段"}}}
	ctx, client, calls := correctionSemanticClient(t, func(string) string { return `{"status":"resolved","rows":[1]}` })
	for _, many := range []bool{true, false} {
		rows := []CorrectionRow{row}
		if many {
			rows = append(rows, correctionSemanticField("联系单位", "旧单位", "新单位"))
		}
		items, gaps := ReviewCorrectionFindings(ctx, client, rows, []Issue{prev}, nil, nil, nil)
		if len(gaps) > 0 || len(items) != 1 {
			t.Fatal(items, gaps)
		}
		if many {
			if len(*calls) != 0 || items[0].Status != "unverified" {
				t.Fatal("同位置多栏被误判", items)
			}
		} else if len(*calls) != 1 || items[0].Status != "resolved" || items[0].Before[0] != *row.Before || items[0].After[0] != *row.After {
			t.Fatal(items)
		}
	}
}
