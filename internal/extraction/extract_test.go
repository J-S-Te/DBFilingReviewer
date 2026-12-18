package extraction

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"slices"
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
)

type docBlock struct {
	paragraph string
	rows      [][]string
}

func syntheticDOCX(t *testing.T, blocks []docBlock) []byte {
	t.Helper()
	var body strings.Builder
	for _, block := range blocks {
		if block.rows == nil {
			writeParagraph(&body, block.paragraph)
			continue
		}
		body.WriteString("<w:tbl>")
		for _, row := range block.rows {
			body.WriteString("<w:tr>")
			for _, cell := range row {
				body.WriteString("<w:tc>")
				writeParagraph(&body, cell)
				body.WriteString("</w:tc>")
			}
			body.WriteString("</w:tr>")
		}
		body.WriteString("</w:tbl>")
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	part, err := zw.Create("word/document.xml")
	if err != nil {
		t.Fatal(err)
	}
	document := `<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>` + body.String() + `</w:body></w:document>`
	if _, err := part.Write([]byte(document)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}

func writeParagraph(out *strings.Builder, text string) {
	out.WriteString("<w:p><w:r><w:t xml:space=\"preserve\">")
	_ = xml.EscapeText(out, []byte(text))
	out.WriteString("</w:t></w:r></w:p>")
}

func filingBlocks() []docBlock {
	return []docBlock{
		{paragraph: "网络安全等级保护备案表（2025年版）"},
		{paragraph: "表一 单位基本情况"},
		{rows: [][]string{
			{"01 单位名称", "青禾测试医院"},
			{"02 统一社会信用代码", "91330000TEST000001"},
			{"05 行政区划代码", "330100"},
		}},
		{paragraph: "表二 定级对象情况"},
		{rows: [][]string{
			{"01", "定级对象名称", "青禾预约服务系统"},
			{"03 采用技术", "☑2 云计算技术 □3 物联网技术"},
			{"04 业务描述", "面向患者提供预约挂号和报告查询服务。"},
			{"05 服务对象", "□1 单位内部人员 ☑3 两者均包括"},
		}},
		{paragraph: "表六（1/2）数据摸底调查表"},
		{rows: [][]string{
			{"01 数据名称", "预约挂号记录"},
			{"06 个人信息涉及情况", "☑3 涉及一般个人信息 □4 不涉及"},
			{"07 数据总量", "☑1 12 GB □2 ____ 万条"},
			{"09 数据来源", "☑1 自主产生 □9 其他"},
		}},
		{paragraph: "表六（2/2）数据摸底调查表"},
		{rows: [][]string{
			{"01 数据名称", "设备运行日志"},
			{"06 个人信息涉及情况", "□3 涉及一般个人信息 ☑4 不涉及"},
			{"07 数据总量", "8 TB"},
		}},
	}
}

func TestExtractFilingFormCandidatesAndLocations(t *testing.T) {
	params := v1.ExtractionRequest{
		ContractVersion: v1.ExtractionContract,
		MaterialKind:    "filing_form",
		FormatScope:     v1.ExtractionFormatDOCX2025,
		ObjectHints: []v1.ExtractionObjectHint{
			{Ref: "obj-1", Name: "青禾预约服务系统"},
			{Ref: "obj-2", Name: "其他系统"},
		},
	}
	result := Extract(params, syntheticDOCX(t, filingBlocks()))
	if result.ContractVersion != v1.ExtractionContract || result.Status != v1.ExtractionPartial {
		t.Fatalf("协议或总状态不符合预期: %+v", result)
	}
	bySemantic := map[string][]v1.ExtractionItem{}
	for _, item := range result.Items {
		if item.ItemID == "" || item.Source.Label == "" || len(item.Evidence) != 1 {
			t.Fatalf("逐项结果缺少语义、标签或定位: %+v", item)
		}
		bySemantic[item.Source.Semantic] = append(bySemantic[item.Source.Semantic], item)
		if item.Source.Semantic != "unit_name" && item.Ownership.ObjectHintRef != "obj-1" {
			t.Errorf("对象或数据项应关联唯一匹配线索 %s: %+v", item.Source.Semantic, item.Ownership)
		}
	}
	want := map[string]string{
		"unit_name":            "青禾测试医院",
		"object_name":          "青禾预约服务系统",
		"technology_selection": "云计算技术",
		"business_description": "面向患者提供预约挂号和报告查询服务。",
		"service_audience":     "两者均包括",
		"data_source":          "自主产生",
	}
	for semantic, candidate := range want {
		items := bySemantic[semantic]
		if len(items) != 1 || items[0].Status != v1.ExtractionExtracted || items[0].NormalizedCandidate != candidate {
			t.Errorf("%s 候选不正确: %+v", semantic, items)
		}
	}
	if items := bySemantic["data_item_name"]; len(items) != 2 || items[0].RawValue != "预约挂号记录" ||
		items[1].RawValue != "设备运行日志" || items[0].ItemID == items[1].ItemID {
		t.Fatalf("多张表六的数据名称应分别返回: %+v", items)
	}
	if items := bySemantic["data_personal_information"]; len(items) != 2 ||
		items[0].NormalizedCandidate != "涉及一般个人信息" || items[1].NormalizedCandidate != "不涉及" {
		t.Fatalf("各张表六的个人信息选项应分别规范化: %+v", items)
	}
	volume := bySemantic["data_total_volume"]
	if len(volume) != 2 || volume[0].Status != v1.ExtractionAmbiguous || volume[0].NormalizedCandidate != "" ||
		!slices.Contains(volume[0].UnsupportedReasons, "structured_value_requires_mapping") ||
		volume[0].RawValue != "☑1 12 GB □2 ____ 万条" ||
		volume[1].Status != v1.ExtractionExtracted || volume[1].NormalizedCandidate != "8 TB" {
		t.Fatalf("复杂容量原文应保留并避免猜测: %+v", volume)
	}
	unit := bySemantic["unit_name"][0]
	location := unit.Evidence[0]
	if location.Precision != "cell" || location.Table != 1 || location.Row != 1 || location.Column != 2 || location.Paragraph <= 0 {
		t.Fatalf("单位名称应指向实际表格单元格: %+v", location)
	}
	dataLocation := bySemantic["data_item_name"][1].Evidence[0]
	if dataLocation.Precision != "cell" || dataLocation.Table != 4 {
		t.Fatalf("第二张表六应保留独立物理位置: %+v", dataLocation)
	}
	if !slices.Contains(result.UnsupportedReasons, "structured_value_requires_mapping") {
		t.Errorf("总结果应公开未规范化原因: %+v", result.UnsupportedReasons)
	}
}

func TestExtractReportSectionsAndExplicitLabels(t *testing.T) {
	data := syntheticDOCX(t, []docBlock{
		{paragraph: "青禾预约服务系统网络安全等级保护定级报告"},
		{paragraph: "定级对象名称：青禾预约服务系统"},
		{paragraph: "R01 责任主体"},
		{paragraph: "青禾测试医院负责建设及运行。"},
		{paragraph: "R02 定级对象构成"},
		{paragraph: "系统由预约模块和查询模块组成。"},
		{paragraph: "R03 承载业务情况"},
		{paragraph: "面向患者提供预约挂号服务。"},
		{paragraph: "服务对象：患者及院内工作人员"},
		{paragraph: "R04 承载数据情况"},
		{paragraph: "承载预约挂号记录。"},
	})
	params := v1.ExtractionRequest{ContractVersion: v1.ExtractionContract, MaterialKind: "classification_report",
		FormatScope: v1.ExtractionFormatDOCX2025, ObjectHints: []v1.ExtractionObjectHint{{Ref: "object:one", Name: "青禾预约服务系统"}}}
	result := Extract(params, data)
	if result.Status != v1.ExtractionExtracted || len(result.Items) != 3 {
		t.Fatalf("报告只应读取明确对象和 R03: %+v", result)
	}
	seen := map[string]v1.ExtractionItem{}
	for _, item := range result.Items {
		seen[item.Source.Semantic] = item
		if item.Ownership.ObjectHintRef != "object:one" {
			t.Errorf("报告对象字段应带唯一线索: %+v", item.Ownership)
		}
	}
	if item := seen["object_name"]; item.NormalizedCandidate != "青禾预约服务系统" || item.Evidence[0].Precision != "paragraph" {
		t.Errorf("对象名称定位不正确: %+v", item)
	}
	if item := seen["business_description"]; !strings.Contains(item.RawValue, "预约挂号服务") ||
		strings.Contains(item.RawValue, "R04") || strings.Contains(item.RawValue, "承载预约挂号记录") ||
		item.Evidence[0].Precision != "section" || !strings.Contains(item.Evidence[0].Section, "R03") {
		t.Errorf("R03 正文必须止于下一节并标明章节定位: %+v", item)
	}
	if item := seen["service_audience"]; item.NormalizedCandidate != "患者及院内工作人员" || item.Evidence[0].Precision != "section" {
		t.Errorf("显式服务对象标签应保留 chapter 范围: %+v", item)
	}
}

func TestExtractUnsupportedAndFailedAreStructured(t *testing.T) {
	params := v1.ExtractionRequest{ContractVersion: v1.ExtractionContract, MaterialKind: "filing_form", FormatScope: v1.ExtractionFormatDOCX2025}
	unsupported := Extract(params, syntheticDOCX(t, []docBlock{{paragraph: "网络安全等级保护备案表"}, {paragraph: "不在首批范围的说明"}}))
	if unsupported.Status != v1.ExtractionUnsupported || unsupported.Items == nil || len(unsupported.Items) != 0 ||
		!slices.Equal(unsupported.UnsupportedReasons, []string{"no_supported_items"}) {
		t.Fatalf("缺少可靠栏目时应返回结构化 unsupported: %+v", unsupported)
	}
	mismatchParams := params
	mismatchParams.MaterialKind = "classification_report"
	mismatch := Extract(mismatchParams, syntheticDOCX(t, filingBlocks()))
	if mismatch.Status != v1.ExtractionUnsupported || !slices.Contains(mismatch.UnsupportedReasons, "material_kind_mismatch") {
		t.Fatalf("材料类别不符不得猜测: %+v", mismatch)
	}
	failed := Extract(params, []byte("not a docx"))
	if failed.Status != v1.ExtractionFailed || failed.Items == nil || len(failed.Items) != 0 ||
		!slices.Equal(failed.UnsupportedReasons, []string{"document_unreadable"}) {
		t.Fatalf("损坏原件应返回结构化 failed: %+v", failed)
	}
	structural := Extract(params, syntheticDOCX(t, []docBlock{
		{paragraph: "表二 定级对象情况"},
		{rows: [][]string{{"01 定级对象名称", "仅按结构识别的合成系统"}}},
	}))
	if structural.Status != v1.ExtractionExtracted || len(structural.Items) != 1 ||
		structural.Items[0].Source.Semantic != "object_name" {
		t.Fatalf("有明确表二结构时不应被无标题误拒: %+v", structural)
	}
}

func TestExtractBlankAndUncheckedOptionReasons(t *testing.T) {
	data := syntheticDOCX(t, []docBlock{
		{paragraph: "网络安全等级保护备案表"},
		{paragraph: "表二 定级对象情况"},
		{rows: [][]string{
			{"01 定级对象名称", ""},
			{"05 服务对象", "□1 单位内部人员 □2 社会公众"},
			{"04 业务描述", "提供___服务"},
		}},
	})
	result := Extract(v1.ExtractionRequest{ContractVersion: v1.ExtractionContract, MaterialKind: "filing_form", FormatScope: v1.ExtractionFormatDOCX2025}, data)
	if result.Status != v1.ExtractionPartial || len(result.Items) != 3 {
		t.Fatalf("空白和未选项应逐项保留原因: %+v", result)
	}
	for _, item := range result.Items {
		if item.NormalizedCandidate != "" || item.Status == v1.ExtractionExtracted {
			t.Errorf("不得为空白或占位内容生成候选: %+v", item)
		}
	}
	if !slices.Contains(result.UnsupportedReasons, "blank_value") ||
		!slices.Contains(result.UnsupportedReasons, "no_selected_option") ||
		!slices.Contains(result.UnsupportedReasons, "value_contains_placeholder") {
		t.Fatalf("缺少逐项原因汇总: %+v", result.UnsupportedReasons)
	}
}
