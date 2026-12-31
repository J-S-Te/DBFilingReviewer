package filingaudit

// pdfConclusionGrades 用途 将已确认列头的结论行映射到共享等级字段及原文索引。
// 参数 doc 为报告，lines 是当前待核行集。
// 返回值 各等级实填记录，未定位或无法识别的行不参加比较。
func pdfConclusionGrades(doc Document, lines []Line) []protectionField {
	indexes := make(map[string]int, len(lines))
	for i, l := range lines {
		indexes[l.Location] = i
	}
	var fields []protectionField
	for _, column := range []string{"businessLevel", "serviceLevel", "finalLevel"} {
		for _, v := range pdfRecordValues(doc, "R14.row", column) {
			i, ok := indexes[v.source.Location]
			grade := levelValue(v.text)
			if ok && grade != "" {
				fields = append(fields, protectionField{pdfConclusionRoles[column], i, value{grade, v.source}})
			}
		}
	}
	return fields
}

// RebasePDFRows 用途 在合订材料拆分后按唯一原文块重建表格行下标。
// 参数 lines 为分割后的独立行集。
// 返回值 无，不完整的跨界行只保留可见原文。
func RebasePDFRows(lines []Line) {
	locations := make(map[string]int, len(lines))
	for i, l := range lines {
		locations[l.Location] = i
	}
	for i, l := range lines {
		if l.FormRow != nil {
			lines[i].FormRow = scopedFilingFormRow(l.FormRow, locations, len(lines))
		}
	}
}
