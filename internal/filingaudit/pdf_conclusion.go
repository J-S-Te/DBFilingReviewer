package filingaudit

import (
	"fmt"
	"sort"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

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

// projectConclusionTableRows 用途 在解析器未返回 R14.row 时，从已返回的 R14 结论表单元格布局补出等级行。
// 参数 doc 为已投影字段的审核文档；只有表头、列位置和值格均可核实且没有既有 R14.row 时才补。
// 返回值 无；补出的记录保留原块和物理页证据，不改写解析器原值。
func projectConclusionTableRows(doc *Document) {
	parsed := doc.ParsedPDF
	if parsed == nil {
		return
	}
	for _, record := range parsed.Records {
		if record.Group == "R14.row" {
			return
		}
	}
	scopeCodes := make(map[string]string, len(parsed.Scopes))
	for _, scope := range parsed.Scopes {
		scopeCodes[scope.ID] = scope.Code
	}
	lines := make(map[string]Line, len(doc.Lines))
	for _, line := range doc.Lines {
		lines[line.PDFBlockID] = line
	}
	type tableKey struct{ scope, table string }
	tables := make(map[tableKey][]*dbfpclient.Block)
	for i := range parsed.Blocks {
		block := &parsed.Blocks[i]
		if block.Cell == nil || block.Cell.Table == "" || scopeCodes[block.Scope] != "R14" {
			continue
		}
		key := tableKey{block.Scope, block.Cell.Table}
		tables[key] = append(tables[key], block)
	}
	keys := make([]tableKey, 0, len(tables))
	for key := range tables {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].scope != keys[j].scope {
			return keys[i].scope < keys[j].scope
		}
		return keys[i].table < keys[j].table
	})
	for _, key := range keys {
		rows := make(map[int][]*dbfpclient.Block)
		var rowNumbers []int
		for _, block := range tables[key] {
			if _, exists := rows[block.Cell.Row]; !exists {
				rowNumbers = append(rowNumbers, block.Cell.Row)
			}
			rows[block.Cell.Row] = append(rows[block.Cell.Row], block)
		}
		sort.Ints(rowNumbers)
		for _, headerRow := range rowNumbers {
			headers := make(map[string]*dbfpclient.Block, 4)
			for _, block := range rows[headerRow] {
				role := pdfConclusionHeaderRole(block.Text)
				if role == "" {
					continue
				}
				if headers[role] != nil {
					headers = nil
					break
				}
				headers[role] = block
			}
			if len(headers) != 4 {
				continue
			}
			found := false
			for _, valueRow := range rowNumbers {
				if valueRow <= headerRow {
					continue
				}
				values := make(map[string]*dbfpclient.Block, 4)
				valid := true
				for role, header := range headers {
					var value *dbfpclient.Block
					for _, candidate := range rows[valueRow] {
						if candidate.Cell.Column == header.Cell.Column && candidate.Cell.ColumnSpan <= 1 {
							value = candidate
							break
						}
					}
					if value == nil {
						valid = false
						break
					}
					raw := strings.TrimSpace(value.Text)
					line, ok := lines[value.ID]
					if raw == "" || !ok || line.PDFUncertain || !strings.Contains(line.Text, raw) {
						valid = false
						break
					}
					values[role] = value
				}
				if !valid {
					continue
				}
				fields := make([]dbfpclient.Field, 0, 4)
				for _, role := range []string{"name", "businessLevel", "serviceLevel", "finalLevel"} {
					header, value := headers[role], values[role]
					header.Cell.Role = "HEADER"
					value.Cell.Role = "VALUE"
					value.Cell.Headers = []string{header.ID}
					raw := strings.TrimSpace(value.Text)
					fields = append(fields, dbfpclient.Field{Key: role,
						Reading: dbfpclient.Reading{State: "OK", Raw: &raw,
							Evidence: []dbfpclient.Anchor{{Block: value.ID, Origin: "PDF_OBJECT", Quote: raw}}}})
				}
				parsed.Records = append(parsed.Records, dbfpclient.Record{ID: fmt.Sprintf("pdf-r14-row-%d", len(parsed.Records)+1),
					Scope: key.scope, Group: "R14.row", Fields: fields})
				found = true
			}
			if found {
				break
			}
		}
	}
}

// pdfConclusionHeaderRole 用途 把结论表实际表头文字映射到 R14.row 的字段名。
// 参数 text 为表头单元格原文。
// 返回值 name、businessLevel、serviceLevel、finalLevel 或空。
func pdfConclusionHeaderRole(text string) string {
	role := protectionFieldKeys[comparable(text)]
	switch role {
	case "system":
		return "name"
	case "level":
		return "finalLevel"
	case "business_level":
		return "businessLevel"
	case "system_level":
		return "serviceLevel"
	}
	if comparable(text) == "对象名称" {
		return "name"
	}
	return ""
}
