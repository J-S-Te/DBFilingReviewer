// Package extraction 实现面向平台的只读取证。它只读取明确提交的 2025 DOCX
// 可见原文并返回事实候选，不执行审核、调用模型、写库或保存结果。
package extraction

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/wordtext"
)

type valueKind int

const (
	valueText valueKind = iota + 1
	valueSelection
	valueStructured
)

type fieldSpec struct {
	semantic, label, scope string
	table                  int
	kind                   valueKind
	aliases                []string
	paragraph              bool
}

// 首批词表只覆盖方案列出的清晰 DOCX 栏目。语义码由审核服务维护，
// 助手据此映射到填写字段；这里不登记助手的 212 项字段目录。
var extractionSpecs = []fieldSpec{
	{"unit_name", "单位名称", "unit", 1, valueText,
		[]string{"单位名称", "运营使用单位名称", "备案单位名称", "定级单位名称"}, true},
	{"object_name", "定级对象名称", "object", 2, valueText,
		[]string{"定级对象名称", "系统名称", "网络名称"}, true},
	{"business_description", "业务描述", "object", 2, valueText,
		[]string{"业务描述", "承载业务情况"}, true},
	{"service_audience", "服务对象", "object", 2, valueSelection,
		[]string{"服务对象"}, true},
	{"technology_selection", "采用技术", "object", 2, valueSelection,
		[]string{"采用技术", "采用技术情况", "技术选择"}, true},
	{"data_item_name", "数据名称", "data_item", 6, valueText,
		[]string{"数据名称"}, false},
	{"data_personal_information", "个人信息涉及情况", "data_item", 6, valueSelection,
		[]string{"个人信息涉及情况"}, false},
	{"data_category", "数据类别", "data_item", 6, valueSelection,
		[]string{"数据类别"}, false},
	{"data_total_volume", "数据总量", "data_item", 6, valueStructured,
		[]string{"数据总量"}, false},
	{"data_growth", "月增长量", "data_item", 6, valueStructured,
		[]string{"月增长量", "数据月增长量"}, false},
	{"data_source", "数据来源", "data_item", 6, valueSelection,
		[]string{"数据来源"}, false},
	{"data_storage_location", "数据存储位置", "data_item", 6, valueSelection,
		[]string{"数据存储位置", "数据存储位置名称"}, false},
}

var reportSectionPattern = regexp.MustCompile(`^R(0[1-9]|1[0-4])(?:[ \t\x{3000}]+|$)`)

type extractor struct {
	result v1.ExtractionResponse
}

// Extract 用途 从已认证的一件 DOCX 中读取受支持的结构化事实和定位。
// 参数 request 为已通过契约校验的参数，data 为原始 DOCX 字节。
// 返回值 始终是可公开的版本化结果；输入解析失败时返回 failed 而非猜测值。
func Extract(request v1.ExtractionRequest, data []byte) v1.ExtractionResponse {
	result := v1.ExtractionResponse{
		ContractVersion: v1.ExtractionContract,
		MaterialKind:    request.MaterialKind,
		FormatScope:     request.FormatScope,
		Status:          v1.ExtractionFailed,
		Items:           make([]v1.ExtractionItem, 0),
	}
	if len(data) == 0 {
		result.UnsupportedReasons = []string{"document_unreadable"}
		return result
	}
	paragraphs, tables, _, _, err := wordtext.DOCXWithTablesAndPictures(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		result.UnsupportedReasons = []string{"document_unreadable"}
		return result
	}
	all := strings.Join(paragraphs, "\n")
	hasForm := strings.Contains(all, "网络安全等级保护备案表")
	if !hasForm {
		for _, table := range tables {
			if number := chineseTableNumber(table.Caption); number == 1 || number == 2 || number == 6 {
				hasForm = true
				break
			}
		}
	}
	hasReport := strings.Contains(all, "定级报告")
	if !hasReport {
		headingCount := 0
		hasBusiness := false
		for _, text := range paragraphs {
			if heading, ok := reportHeading(strings.TrimSpace(text)); ok {
				headingCount++
				hasBusiness = hasBusiness || heading == "R03"
			}
		}
		hasReport = hasBusiness && headingCount >= 2
	}
	if request.MaterialKind == "filing_form" && !hasForm ||
		request.MaterialKind == "classification_report" && !hasReport {
		result.Status = v1.ExtractionUnsupported
		if hasForm || hasReport {
			result.UnsupportedReasons = []string{"material_kind_mismatch"}
		} else {
			result.UnsupportedReasons = []string{"unsupported_document_profile"}
		}
		return result
	}
	inTable := make([]bool, len(paragraphs))
	for _, table := range tables {
		for _, row := range table.Rows {
			for _, cell := range row {
				for i := max(0, cell.FirstParagraph); i < cell.End && i < len(inTable); i++ {
					inTable[i] = true
				}
			}
		}
	}
	e := &extractor{result: result}
	if request.MaterialKind == "filing_form" {
		for tableIndex, table := range tables {
			e.extractTable(tableIndex+1, table)
		}
		for index, text := range paragraphs {
			if inTable[index] {
				continue
			}
			e.extractParagraph(index, text)
		}
	} else {
		e.extractReport(paragraphs, inTable)
	}
	e.applyObjectHints(request.ObjectHints)
	e.finish()
	return e.result
}

// 用途 2025 版表二第一栏印为“定级对象”，仅该表的独立标签可使用简写。
// 参数 table 是中文表号，raw 是一个完整可见单元格。
// 返回值 原有语义定义、同格余文和匹配状态，正文及报告仍使用原词表。
func tableLabel(table int, raw string) (fieldSpec, string, bool) {
	if table == 2 && stripNumbering(collapseSpaces(raw)) == "定级对象" {
		return matchLabel("定级对象名称")
	}
	return matchLabel(raw)
}

// 用途 阻止缺少值单元格的旧件把紧随的编号、类型等表头当作对象名。
// 参数 raw 为名称栏右侧的可见单元格。
// 返回值 属于相邻的结构标签时为真。
func adjacentObjectLabel(raw string) bool {
	switch trimLabelNotes(stripNumbering(collapseSpaces(raw))) {
	case "定级对象编号", "定级对象类型", "定级对象序号", "定级对象总数":
		return true
	}
	return false
}

// 用途 按顶层表格标题限定表一、表二和表六，只在同行栏目中读取值。
// 参数 e 是当前取证上下文，tableIndex 是原文表格序号，table 为解析后的表格。
// 返回值 无，将候选和原件定位追加到当前结果。
func (e *extractor) extractTable(tableIndex int, table wordtext.Table) {
	number := chineseTableNumber(table.Caption)
	if number != 1 && number != 2 && number != 6 {
		return
	}
	for rowIndex, row := range table.Rows {
		columns := make([]int, len(row))
		column := 1
		for i, cell := range row {
			columns[i] = column
			column += max(cell.ColumnSpan, 1)
		}
		for i := 0; i < len(row); i++ {
			labelIndex := i
			spec, remainder, ok := tableLabel(number, row[i].Text)
			if !ok && ordinalOnly(row[i].Text) && i+1 < len(row) {
				if next, value, matched := tableLabel(number, row[i+1].Text); matched {
					spec, remainder, ok, labelIndex = next, value, true, i+1
				}
			}
			if !ok || spec.table != number {
				continue
			}
			valueIndex := labelIndex
			raw := remainder
			if raw == "" && labelIndex+1 < len(row) {
				valueIndex = labelIndex + 1
				raw = row[valueIndex].Text
				if _, _, nextLabel := tableLabel(number, raw); nextLabel ||
					spec.semantic == "object_name" && adjacentObjectLabel(raw) {
					raw = ""
					valueIndex = labelIndex
				}
			}
			cell := row[valueIndex]
			location := cellEvidence(tableIndex, rowIndex+1, columns[valueIndex], cell)
			if valueIndex == labelIndex {
				location.Quote = strings.TrimSpace(row[labelIndex].Text)
			}
			e.addItem(spec, raw, location)
			if labelIndex+1 < len(row) && valueIndex == labelIndex+1 {
				i = valueIndex
			} else {
				i = labelIndex
			}
		}
	}
}

// extractReport 用途 只读取报告中的显式标签和 R03 正文段落，不推断其他章节含义。
func (e *extractor) extractReport(paragraphs []string, inTable []bool) {
	section := ""
	body := make([]string, 0)
	firstBody := 0
	flush := func() {
		if section == "" {
			return
		}
		evidence := v1.ExtractionEvidence{Precision: "section", Section: section}
		if firstBody > 0 {
			evidence.Paragraph = firstBody
		}
		raw := strings.Join(body, "\n")
		if raw != "" {
			evidence.Quote = body[0]
		}
		for _, spec := range extractionSpecs {
			if spec.semantic == "business_description" {
				e.addItem(spec, raw, evidence)
				break
			}
		}
		section, body, firstBody = "", body[:0], 0
	}
	for index, text := range paragraphs {
		if inTable[index] || strings.TrimSpace(text) == "" {
			continue
		}
		trimmed := strings.TrimSpace(text)
		if heading, matched := reportHeading(trimmed); matched {
			flush()
			if heading == "R03" {
				section = trimmed
				body = body[:0]
				firstBody = index + 1
			}
			continue
		}
		if section != "" {
			body = append(body, trimmed)
		}
		if spec, remainder, matched, isSectionName := matchParagraphLabel(trimmed, false); matched && remainder != "" &&
			(section == "" || !isSectionName) {
			e.addItem(spec, remainder, paragraphEvidence(index, trimmed, section))
		}
	}
	flush()
}

// extractParagraph 用途 读取结构化表格之外明确的标签行或内联值，不读取无标签叙述。
func (e *extractor) extractParagraph(index int, text string) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return
	}
	spec, remainder, matched, _ := matchParagraphLabel(trimmed, true)
	if !matched || remainder == "" {
		return
	}
	e.addItem(spec, remainder, paragraphEvidence(index, trimmed, ""))
}

func matchParagraphLabel(text string, allowData bool) (fieldSpec, string, bool, bool) {
	spec, remainder, ok := matchLabel(text)
	if !ok || !spec.paragraph || spec.table == 6 && !allowData {
		return fieldSpec{}, "", false, false
	}
	return spec, remainder, true, spec.semantic == "business_description"
}

func reportHeading(text string) (string, bool) {
	match := reportSectionPattern.FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	return "R" + match[1], true
}

// matchLabel 用途 匹配去掉印刷栏号后的栏名，只在空白或冒号后保留内联值。
func matchLabel(raw string) (fieldSpec, string, bool) {
	text := stripNumbering(collapseSpaces(raw))
	text = trimLabelNotes(text)
	if text == "" {
		return fieldSpec{}, "", false
	}
	for _, spec := range extractionSpecs {
		for _, alias := range spec.aliases {
			if text == alias {
				return spec, "", true
			}
			if rest, ok := strings.CutPrefix(text, alias); ok && rest != "" {
				first, _ := utf8.DecodeRuneInString(rest)
				if first == ':' || first == '：' || unicode.IsSpace(first) {
					return spec, strings.TrimSpace(strings.TrimLeft(rest, ":：-—–_ \t")), true
				}
			}
		}
	}
	return fieldSpec{}, "", false
}

func collapseSpaces(text string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(text, "\u3000", " ")), " ")
}

func stripNumbering(text string) string {
	text = strings.TrimSpace(text)
	runes := []rune(text)
	i := 0
	for i < len(runes) && i < 3 && unicode.IsDigit(runes[i]) {
		i++
	}
	if i == 0 {
		return text
	}
	rest := strings.TrimLeft(string(runes[i:]), " .．、:：)）")
	return strings.TrimSpace(rest)
}

func trimLabelNotes(text string) string {
	for _, suffix := range []string{"（可多选）", "(可多选)", "可多选"} {
		text = strings.TrimSpace(strings.TrimSuffix(text, suffix))
	}
	return text
}

func ordinalOnly(raw string) bool {
	text := strings.TrimSpace(raw)
	if text == "" {
		return false
	}
	count := 0
	for _, r := range text {
		if !unicode.IsDigit(r) {
			return false
		}
		count++
	}
	return count <= 3
}

func chineseTableNumber(caption string) int {
	text := strings.TrimSpace(caption)
	if !strings.HasPrefix(text, "表") {
		return 0
	}
	rest := strings.TrimLeft(strings.TrimPrefix(text, "表"), " \t\u3000")
	for _, item := range []struct {
		name string
		n    int
	}{{"一", 1}, {"二", 2}, {"三", 3}, {"四", 4}, {"五", 5}, {"六", 6}} {
		if strings.HasPrefix(rest, item.name) {
			return item.n
		}
	}
	return 0
}

func cellEvidence(table, row, column int, cell wordtext.TableCell) v1.ExtractionEvidence {
	evidence := v1.ExtractionEvidence{Table: table, Row: row, Column: column, Quote: strings.TrimSpace(cell.Text)}
	if cell.Paragraph >= 0 {
		evidence.Paragraph = cell.Paragraph + 1
	}
	if evidence.Paragraph > 0 && table > 0 && row > 0 && column > 0 {
		evidence.Precision = "cell"
	}
	return evidence
}

func paragraphEvidence(index int, quote, section string) v1.ExtractionEvidence {
	evidence := v1.ExtractionEvidence{Quote: quote, Section: section}
	if index >= 0 {
		evidence.Paragraph = index + 1
		evidence.Precision = "paragraph"
	}
	if section != "" {
		evidence.Precision = "section"
	}
	return evidence
}

func (e *extractor) addItem(spec fieldSpec, raw string, evidence v1.ExtractionEvidence) {
	raw = strings.TrimSpace(raw)
	status, candidate, reasons := normalizeValue(spec.kind, raw)
	e.result.Items = append(e.result.Items, v1.ExtractionItem{
		ItemID:              fmt.Sprintf("item-%03d", len(e.result.Items)+1),
		Source:              v1.ExtractionSource{Semantic: spec.semantic, Label: spec.label},
		RawValue:            raw,
		NormalizedCandidate: candidate,
		Status:              status,
		Evidence:            []v1.ExtractionEvidence{evidence},
		Ownership:           v1.ExtractionOwnership{Scope: spec.scope},
		UnsupportedReasons:  reasons,
	})
}

func isBox(r rune) (selected bool, ok bool) {
	switch r {
	case '☑', '☒', '✓', '✔', '√':
		return true, true
	case '□', '☐':
		return false, true
	default:
		return false, false
	}
}

func parseSelection(raw string) ([]string, bool) {
	runes := []rune(raw)
	selected := make([]string, 0, 4)
	saw := false
	for i := 0; i < len(runes); i++ {
		mark, box := isBox(runes[i])
		if !box {
			continue
		}
		saw = true
		j := i + 1
		for j < len(runes) {
			if _, nextBox := isBox(runes[j]); nextBox {
				break
			}
			j++
		}
		if mark {
			fragment := stripOptionNumber(strings.TrimSpace(string(runes[i+1 : j])))
			if fragment != "" {
				selected = append(selected, collapseSpaces(fragment))
			}
		}
		i = j - 1
	}
	return selected, saw
}

func stripOptionNumber(text string) string {
	runes := []rune(strings.TrimSpace(text))
	i := 0
	for i < len(runes) && unicode.IsDigit(runes[i]) {
		i++
	}
	if i > 0 {
		rest := strings.TrimLeft(string(runes[i:]), " .．、:：")
		return strings.TrimSpace(rest)
	}
	return strings.TrimSpace(text)
}

func hasBlankMarker(text string) bool {
	for _, marker := range []string{"___", "＿＿", "（请填写", "(请填写", "请选择"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func normalizeValue(kind valueKind, raw string) (string, string, []string) {
	if raw == "" {
		return v1.ExtractionUnsupported, "", []string{"blank_value"}
	}
	switch kind {
	case valueSelection:
		selected, saw := parseSelection(raw)
		if saw {
			if len(selected) == 0 {
				return v1.ExtractionUnsupported, "", []string{"no_selected_option"}
			}
			candidate := strings.Join(selected, "；")
			if hasBlankMarker(candidate) {
				return v1.ExtractionAmbiguous, "", []string{"selection_contains_blank_fill"}
			}
			return v1.ExtractionExtracted, candidate, nil
		}
		if hasBlankMarker(raw) {
			return v1.ExtractionAmbiguous, "", []string{"value_contains_placeholder"}
		}
		return v1.ExtractionExtracted, collapseInline(raw), nil
	case valueStructured:
		if hasBlankMarker(raw) || containsBox(raw) {
			return v1.ExtractionAmbiguous, "", []string{"structured_value_requires_mapping"}
		}
		return v1.ExtractionExtracted, collapseInline(raw), nil
	default:
		if containsBox(raw) {
			return v1.ExtractionAmbiguous, "", []string{"value_contains_selection_markers"}
		}
		if hasBlankMarker(raw) {
			return v1.ExtractionAmbiguous, "", []string{"value_contains_placeholder"}
		}
		return v1.ExtractionExtracted, collapseInline(raw), nil
	}
}

func containsBox(text string) bool {
	for _, r := range text {
		if _, ok := isBox(r); ok {
			return true
		}
	}
	return false
}

func collapseInline(text string) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), "\n")
	for i := range lines {
		lines[i] = collapseSpaces(lines[i])
	}
	return strings.Join(lines, "\n")
}

func (e *extractor) applyObjectHints(hints []v1.ExtractionObjectHint) {
	if len(hints) == 0 {
		return
	}
	name := ""
	for _, item := range e.result.Items {
		if item.Source.Semantic != "object_name" || item.Status != v1.ExtractionExtracted {
			continue
		}
		key := matchKey(item.NormalizedCandidate)
		if key == "" || name != "" && name != key {
			return
		}
		name = key
	}
	if name == "" {
		return
	}
	ref := ""
	for _, hint := range hints {
		if hint.Name != "" && matchKey(hint.Name) == name {
			if ref != "" {
				return
			}
			ref = hint.Ref
		}
	}
	if ref == "" {
		return
	}
	for i := range e.result.Items {
		if scope := e.result.Items[i].Ownership.Scope; scope == "object" || scope == "data_item" {
			e.result.Items[i].Ownership.ObjectHintRef = ref
		}
	}
}

func matchKey(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(text) {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (e *extractor) finish() {
	if len(e.result.Items) == 0 {
		e.result.Status = v1.ExtractionUnsupported
		if len(e.result.UnsupportedReasons) == 0 {
			e.result.UnsupportedReasons = []string{"no_supported_items"}
		}
		return
	}
	extracted, ambiguous := 0, 0
	for _, item := range e.result.Items {
		switch item.Status {
		case v1.ExtractionExtracted:
			extracted++
		case v1.ExtractionAmbiguous:
			ambiguous++
		}
		for _, reason := range item.UnsupportedReasons {
			e.result.UnsupportedReasons = appendUnique(e.result.UnsupportedReasons, reason)
		}
	}
	switch {
	case extracted == len(e.result.Items):
		e.result.Status = v1.ExtractionExtracted
	case extracted > 0 || ambiguous > 0:
		e.result.Status = v1.ExtractionPartial
	default:
		e.result.Status = v1.ExtractionUnsupported
		if len(e.result.UnsupportedReasons) == 0 {
			e.result.UnsupportedReasons = []string{"no_supported_items"}
		}
	}
}

func appendUnique(values []string, value string) []string {
	for _, existing := range values {
		if existing == value {
			return values
		}
	}
	return append(values, value)
}
