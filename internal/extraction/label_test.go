package extraction

import (
	"testing"

	v1 "dbfilingreviewer/api/v1"
)

// TestFormObjectShortLabel 用途 从表二可见的“定级对象”单元格取回名称和证据，限定唯一对象。
// 参数 t 为隔离的合成 DOCX 测试上下文。
// 返回值 无，误认编号、错行、串对象或漏读时失败。
func TestFormObjectShortLabel(t *testing.T) {
	const name = "青禾旧件平台"
	in := v1.ExtractionRequest{ContractVersion: v1.ExtractionContract, MaterialKind: "filing_form",
		FormatScope: v1.ExtractionFormatDOCX2025, ObjectHints: []v1.ExtractionObjectHint{{Ref: "a", Name: name}}}
	for _, label := range []string{"定级对象", "01 定级对象", "定级对象名称", "系统名称", "网络名称"} {
		blocks := []docBlock{{paragraph: "表二 定级对象情况"}, {rows: [][]string{
			{label, name, "定级对象编号", "00000000000"},
			{"定级对象类型（可多选）", "信息系统"},
		}}}
		out := Extract(in, syntheticDOCX(t, blocks))
		if len(out.Items) != 1 {
			t.Errorf("%s 返回 %d 项，应有一个可定位的对象名", label, len(out.Items))
			continue
		}
		item := out.Items[0]
		if item.Source.Semantic != "object_name" || item.NormalizedCandidate != name ||
			item.Ownership.ObjectHintRef != "a" || len(item.Evidence) != 1 || item.Evidence[0].Column != 2 ||
			item.Evidence[0].Quote != name {
			t.Errorf("%s 未绑定真实原件位置", label)
		}
	}
}

// TestShortLabelNotHeading 用途 确保短栏名不泄漏给标题、正文、其他表格或下一个字段。
// 参数 t 为合成取证上下文。
// 返回值 无，错误生成了可采纳对象时失败。
func TestShortLabelNotHeading(t *testing.T) {
	in := v1.ExtractionRequest{ContractVersion: v1.ExtractionContract, MaterialKind: "filing_form", FormatScope: v1.ExtractionFormatDOCX2025}
	blocks := []docBlock{{paragraph: "网络安全等级保护备案表"}, {paragraph: "定级对象：情况说明"},
		{paragraph: "表一 单位基本情况"}, {rows: [][]string{{"定级对象", "其他表文本"}}},
		{paragraph: "表二 定级对象情况"}, {rows: [][]string{
			{"定级对象", "定级对象编号", "1234"}, {"定级对象", "定级对象类型（可多选）"},
			{"定级对象编号", "误读编号"}, {"定级对象情况", "标题"},
		}}}
	for _, item := range Extract(in, syntheticDOCX(t, blocks)).Items {
		if item.Source.Semantic == "object_name" && item.Status == v1.ExtractionExtracted {
			t.Errorf("误判对象名 %s", item.NormalizedCandidate)
		}
	}
}

// TestShortLabelAmbiguousOwnership 用途 保留表二原文证据，禁止按顺序或模糊名称绑定对象。
// 参数 t 为隔离的 DOCX 测试上下文。
// 返回值 无，未匹配、重名或缺少对象时自动绑定则失败。
func TestShortLabelAmbiguousOwnership(t *testing.T) {
	const name = "青禾旧件平台"
	blocks := []docBlock{{paragraph: "表二 定级对象情况"},
		{rows: [][]string{{"01", "定级对象", name, "定级对象编号", "00000000000"}}}}
	for _, hints := range [][]v1.ExtractionObjectHint{
		nil, {{Ref: "b", Name: name + "二期"}}, {{Ref: "a", Name: name}, {Ref: "b", Name: name}},
	} {
		in := v1.ExtractionRequest{ContractVersion: v1.ExtractionContract, MaterialKind: "filing_form",
			FormatScope: v1.ExtractionFormatDOCX2025, ObjectHints: hints}
		out := Extract(in, syntheticDOCX(t, blocks))
		if len(out.Items) != 1 || out.Items[0].Ownership.ObjectHintRef != "" ||
			out.Items[0].NormalizedCandidate != name || out.Items[0].Evidence[0].Column != 3 {
			t.Error("名称未匹配唯一对象时应保留第三列原文且不自动绑定")
		}
	}
}
