package filingaudit

import "strings"

// pdfIndustrySelectionRow 用途 从解析器按页拆分的 F1.13 选项记录合并表一 13 的全部实际勾选。
// 参数 doc 为已投影的 PDF 备案表。
// 返回值 合并后的行业类别勾选行；没有可核验选项记录时为假。
func pdfIndustrySelectionRow(doc Document) (unitSelectionRow, bool) {
	row := unitSelectionRow{field: unitIndustrySelection}
	parsed := doc.ParsedPDF
	if parsed == nil {
		return row, false
	}
	tasks := make(map[string]bool, len(parsed.Tasks))
	for _, task := range parsed.Tasks {
		tasks[task.ID] = task.State == "SUCCEEDED"
	}
	lines := make(map[string]Line, len(doc.Lines))
	for _, line := range doc.Lines {
		lines[line.PDFBlockID] = line
	}
	complete, found := true, false
	for _, record := range parsed.Records {
		if record.Group != "F1.13" {
			continue
		}
		for _, field := range record.Fields {
			if field.Option == nil {
				continue
			}
			found = true
			_, known := pdfReadingValue(field.Reading, tasks)
			if !known || field.Option.Selected != "YES" && field.Option.Selected != "NO" {
				complete = false
			}
			for _, anchor := range field.Reading.Evidence {
				line, ok := lines[anchor.Block]
				if !ok || line.Location == "" || line.PDFUncertain {
					continue
				}
				if row.heading == "" {
					row.heading = line.Location
				}
				if field.Option.Selected != "YES" {
					break
				}
				quote := strings.TrimSpace(anchor.Quote)
				if quote == "" || !strings.Contains(line.Text, quote) {
					if marked, ok := pdfMarkedOption(field.Option, true); ok && strings.Contains(line.Text, marked) {
						quote = marked
					} else {
						complete = false
						break
					}
				}
				ref := doc.evidenceAt(line.Location, evidenceQuote(quote))
				ref.PDFAnchor = line.PDFAnchor
				row.marks = append(row.marks, ref)
				break
			}
		}
	}
	row.complete = complete && row.heading != ""
	return row, found && row.heading != ""
}
