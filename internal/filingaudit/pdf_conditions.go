package filingaudit

import (
	"slices"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

// pdfChoiceUncertain 用途 防止独立块中的未决选项被同栏文字中的勾号重新启用。
// 参数 doc 为审核材料，table 为当前物理表，group、key 为解析契约的字段组和选项。
// 返回值 仅同一 PDF 范围明确存在不可信读数时为真，Word 和未提供该记录的旧原件沿用原判断。
func pdfChoiceUncertain(doc Document, table filingSubcheckRows, group, key string) bool {
	if doc.ParsedPDF == nil {
		return false
	}
	for _, line := range doc.Lines {
		if line.Location == table.first {
			return pdfScopeChoiceUncertain(doc.ParsedPDF, line.PDFScope, group, key)
		}
	}
	return false
}

// pdfScopeChoiceUncertain 用途 按解析范围隔离同份文件中重复的技术或材料选项。
// 参数 parsed 为原件回包，scope 为目标范围，group、key 为契约字段组及字段键。
// 返回值 该范围有明确的冲突或未决选项时为真。
func pdfScopeChoiceUncertain(parsed *dbfpclient.Document, scope, group, key string) bool {
	for _, record := range parsed.Records {
		if record.Scope != scope || record.Group != group || record.Figure != "" {
			continue
		}
		for _, field := range record.Fields {
			if field.Key == key && pdfUncertainField(field) {
				return true
			}
		}
	}
	return false
}

// pdfUncertainField 用途 判断结构化字段有无冲突、未决或未知选中状态。
// 参数 field 为解析服务字段。
// 返回值 不应由普通文本替代的未决读数为真。
func pdfUncertainField(field dbfpclient.Field) bool {
	return field.Reading.State == "CONFLICT" || field.Reading.State == "UNRESOLVED" ||
		field.Option != nil && field.Option.Selected == "UNKNOWN"
}

// 表四补充栏使用各技术区自己的契约字段名，不能全都显示成是否采用。
var pdfTechnologyKeys = map[string]string{
	"cloud_role": "role", "cloud_service_mode": "service", "cloud_deployment_mode": "deployment",
	"bigdata_components": "component", "bigdata_export": "export",
	"mobile_application": "application", "mobile_wireless_channel": "channel", "mobile_terminal": "terminal",
	"iot_perception": "perception", "iot_transmission": "transmission",
	"industrial_function": "function", "industrial_components": "component",
}

// pdfGapFieldLabel 用途 为同一块内不同未决字段提供可区分的业务名称。
// 参数 r 为识别记录，f 为需要复核的字段。
// 返回值 受控的栏名，未知字段不将解析器的自由文本带入提示。
func pdfGapFieldLabel(r *dbfpclient.Record, f *dbfpclient.Field) string {
	if tech, ok := strings.CutPrefix(r.Group, "F4."); ok && f.Key != "adopted" {
		for _, spec := range filingBranchCommonFields[tech] {
			if pdfTechnologyKeys[spec.key] == f.Key {
				return branchTitle(spec.labels)
			}
		}
	}
	return firstNonEmpty(pdfFieldLabel(pdfBlockField{record: r, field: f}), "字段")
}

// pdfTechnologyUncertain 用途 阻止表四未决采用栏被表内及跨件检查从文字层重新启用。
// 参数 doc 为原件，scope 为表四范围，labels 为本次读取的原件字段标签。
// 返回值 前提选项未确认时为真，同一分区的其他独立字段仍可读取。
func pdfTechnologyUncertain(doc Document, scope, labels string) bool {
	for _, tech := range filingBranchTechnology {
		group := "F4." + tech.key
		if tech.labels == labels {
			return pdfScopeChoiceUncertain(doc.ParsedPDF, scope, group, "adopted")
		}
		for _, spec := range filingBranchCommonFields[tech.key] {
			if spec.labels == labels && spec.options != "" && pdfScopeChoiceUncertain(doc.ParsedPDF, scope, group, pdfTechnologyKeys[spec.key]) {
				return true
			}
		}
	}
	return false
}

// pdfCertificateDeferred 用途 仅在已明确记录采用状态或平台适用角色未决时暂缓证明比对。
// 参数 parsed 为解析回包，scope 为证明所在表四，technology 为已绑定的技术类型。
// 返回值 需先核实采用状态或角色时为真，未识别技术类型的证明沿用原待核路径。
func pdfCertificateDeferred(parsed *dbfpclient.Document, scope, technology string) bool {
	group := "F4." + technology
	var control string
	switch technology {
	case "cloud":
		control = "cloud_role"
	case "bigdata":
		control = "bigdata_components"
	default:
		return false
	}
	return pdfScopeChoiceUncertain(parsed, scope, group, "adopted") ||
		pdfScopeChoiceUncertain(parsed, scope, group, pdfTechnologyKeys[control])
}

// pdfTechnologyHeading 用途 在值格未决时保留可读的技术分区边界，避免后一分区借用前一分区的选项。
// 参数 row 为表内已投影的可靠前缀。
// 返回值 仅返回独立的采用栏标题，内嵌值、空白值及其他表均不构造新行。
func pdfTechnologyHeading(row *filingFormRow) *filingFormRow {
	if row.Table != 4 || len(row.Cells) != 1 || row.Cells[0].Location == "" {
		return nil
	}
	if slices.ContainsFunc(filingBranchTechnology, func(spec struct{ key, labels string }) bool {
		matched, inline, _ := branchLabel(row.Cells[0].Text, spec.labels)
		return matched && !inline
	}) {
		return row
	}
	return nil
}
