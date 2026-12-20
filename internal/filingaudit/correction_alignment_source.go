package filingaudit

import (
	"regexp"
	"strings"
)

// 一份原件内先按章节、对象和栏名划分，再在各自范围内计算变化。
type correctionGroup struct {
	section, object, label string
	column, table          int
}

type correctionPart struct {
	group correctionGroup
	ref   CorrectionQuote
}

type correctionSource struct {
	doc          Document
	parts        []correctionPart
	name, number string
	limit        int
	gap          string
}

var correctionInline = regexp.MustCompile(`(?:^|[；;，,、\t 　\n]+)([\p{L}0-9（()）_\-]{1,40})[ 　]*[：:\t]`)

// readCorrectionSource 用途 从单次解析的物理行取得可回查的对照片段。
// 参数 doc 为一份材料，budget 为当前批次剩余原文容量。
// 返回值 保留材料身份、片段与读取缺口的来源。
func readCorrectionSource(doc Document, budget *int) correctionSource {
	source := correctionSource{doc: doc}
	if strings.TrimSpace(doc.AttachmentID) == "" || strings.TrimSpace(doc.FileName) == "" {
		source.gap = "缺少原始附件定位"
		return source
	}
	if doc.UnreadableReason != "" || len(doc.Lines) == 0 {
		source.gap = "原文无法完整读取"
		return source
	}
	// 每行及拆分子项另计固定开销，限制大量极短行的索引内存。
	for _, line := range doc.Lines {
		*budget -= 128 + len(line.Text)
		if *budget < 0 || len(line.Text) > 64<<10 {
			source.gap = "原文超过逐项比对容量"
			return source
		}
	}
	var captions map[int]int
	if doc.Kind == form {
		captions = filingCaptionNumbers(doc.Lines)
	}
	table := 0
	for i := 0; i < len(doc.Lines); {
		if number := captions[i]; number > 0 {
			table = number
		}
		end, cells := correctionRowBounds(doc.Lines, i)
		previous := len(source.parts)
		source.limit = previous + *budget/128
		if table > 0 && len(cells) == 1 && end < len(doc.Lines) &&
			correctionSeparateField(doc.Lines[i], doc.Lines[end]) {
			cells = append(cells, 1)
			end++
		}
		source.readRow(doc.Lines[i:end], cells, table)
		*budget -= 128 * (len(source.parts) - previous)
		if *budget < 0 {
			source.parts = nil
			source.gap = "原文超过逐项比对容量"
			return source
		}
		i = end
	}
	if len(source.parts) == 0 {
		source.gap = "没有可定位的原文"
	}
	source.identifyObjects()
	return source
}

// correctionSeparateField 用途 辨认正式备案表文字层中相邻的独立栏名段与取值段。
// 参数 first、second 为连续的两条原始文字行。
// 返回值 确认是已知栏名且下一行是同页独立值时为真。
func correctionSeparateField(first, second Line) bool {
	if first.FormRow != nil || second.FormRow != nil ||
		first.Structure != nil || second.Structure != nil ||
		strings.HasSuffix(first.Location, "页") && first.Location != second.Location {
		return false
	}
	label := strings.TrimRight(fieldText(first.Text), "：:")
	value := fieldText(second.Text)
	return auditFieldLabels[label] != "" && value != "" && !strings.HasPrefix(value, "表") &&
		auditFieldLabels[value] == "" && !strings.ContainsAny(value, "：:\t")
}

var correctionOrdinal = regexp.MustCompile(`^[0-9０-９]{1,2}$`)

// correctionRowBounds 用途 确认连续 Word 单元格或历史逻辑行范围。
// 参数 lines 为一份材料的原文，start 为未处理的首段下标。
// 返回值 行末开区间下标及行内从零开始的单元格起点。
func correctionRowBounds(lines []Line, start int) (int, []int) {
	line := lines[start]
	end := start + 1
	cells := []int{0}
	if row := line.FormRow; row != nil && row.Legacy && len(row.Cells) > 1 {
		end = start
		cells = nil
		for _, cell := range row.Cells {
			if cell.Line != end || cell.End <= end || cell.End > len(lines) {
				return start + 1, nil
			}
			cells = append(cells, cell.Line-start)
			end = cell.End
		}
		return end, cells
	}
	for end < len(lines) && sameWordTableRow(line.Structure, lines[end].Structure) {
		if lines[end].Structure.Column != lines[end-1].Structure.Column {
			cells = append(cells, end-start)
		}
		end++
	}
	return end, cells
}

// readRow 用途 拆分物理表格的一行，保留同一值格内的全部原文段落。
// 参数 lines 为物理行原段，cells 为各格起点，table 为最近正式题签的表号。
// 返回值 无，片段依次加入当前材料。
func (s *correctionSource) readRow(lines []Line, cells []int, table int) {
	if row := lines[0].FormRow; row != nil && row.Table > 0 && row.Table < len(filingTableLabels) {
		table = row.Table
	}
	if len(cells) < 2 {
		for _, line := range lines {
			s.readLine(line, correctionGroup{table: table})
		}
		return
	}

	if table > 0 && len(cells) > 2 && cells[1] == 1 &&
		correctionOrdinal.MatchString(fieldText(lines[0].Text)) &&
		correctionCellLabel.MatchString(fieldText(lines[1].Text)) {
		cells = cells[1:]
	}
	cells = append(cells, len(lines))
	group := correctionGroup{table: table}
	for col, start := range cells[:len(cells)-1] {
		end := cells[col+1]
		text := strings.TrimRight(fieldText(lines[start].Text), ":：")
		// 只将单段短栏名用作右侧值格的标签，复选框自身必须参与比较。
		if col%2 == 0 && col+2 < len(cells) && end == start+1 && text != "" &&
			len(text) <= 144 && !strings.ContainsAny(text, "☑☒√✓✔□☐：:。；") &&
			(col == 0 || auditFieldLabels[text] != "" || correctionCellLabel.MatchString(text)) {
			group = correctionGroup{label: text, table: table}
			continue
		}
		for _, line := range lines[start:end] {
			s.readLine(line, group)
		}
		group.column++
	}
}

var correctionCellLabel = regexp.MustCompile(`^[\p{Han}]{2,12}$`)

// readLine 用途 保留原始片段和出处，同一行多个独立字段分别取证。
// 参数 line 为单个原文段，group 为已有的表格栏名与列归属。
// 返回值 无，缺少定位时记录读取缺口。
func (s *correctionSource) readLine(line Line, group correctionGroup) {
	text := fieldText(line.Text)
	if text == "" {
		if strings.HasSuffix(line.Location, "页") {
			s.gap = "部分页面没有可对照文字"
		}
		return
	}
	if strings.TrimSpace(line.Location) == "" {
		s.gap = "部分原文缺少物理定位"
		return
	}
	if line.Structure != nil {
		group.section = line.Structure.Section
	}
	add := func(quote string) {
		// 即使整张表落在同一物理行，也只允许多登记一个片段以触发超限。
		if len(s.parts) > s.limit {
			return
		}
		ref := CorrectionQuote{AttachmentID: s.doc.AttachmentID, FileName: s.doc.FileName,
			Location: line.Location, Quote: quote}
		s.parts = append(s.parts, correctionPart{group: group, ref: ref})
	}
	if group.label == "" && len(text) <= 4096 {
		matches := correctionInline.FindAllStringSubmatchIndex(text, 65)
		if len(matches) > 0 && len(matches) <= 64 && matches[0][0] == 0 &&
			!strings.Contains(text, "://") {
			for i, match := range matches {
				end := len(text)
				if i+1 < len(matches) {
					end = matches[i+1][0]
				}
				group.label = text[match[2]:match[3]]
				add(text[match[2]:end])
			}
			return
		}
	}
	add(text)
}

// identifyObjects 用途 识别单件的唯一对象以及同一原件内依次出现的不同对象。
// 参数 无。
// 返回值 无，多对象材料以明确的对象栏起点隔离同名字段。
func (s *correctionSource) identifyObjects() {
	names, numbers := map[string]bool{}, map[string]bool{}
	anchors := make(map[int]string)
	for i, part := range s.parts {
		label := headingPrefix.ReplaceAllString(part.group.label, "")
		key := auditFieldLabels[label]
		if label == "定级对象" && part.group.table == 2 {
			key = "system"
		}
		if key != "system" && key != "object" {
			continue
		}
		value := part.ref.Quote
		if tail, ok := strings.CutPrefix(value, part.group.label); ok && strings.ContainsAny(tail, ":：\t") {
			value = strings.TrimSpace(strings.TrimLeft(tail, ":：\t 　"))
		}
		if !filled(value) || len(value) > 240 {
			continue
		}
		switch key {
		case "system":
			s.name = codeValue(value)
			names[s.name] = true
			anchors[i] = s.name
		case "object":
			if part.group.column != 0 {
				continue
			}
			s.number = s.objectNumber(i, value)
			if s.number == "" {
				continue
			}
			numbers[s.number] = true
			anchors[i] = s.number
		}
	}
	if len(names) <= 1 && len(numbers) <= 1 {
		return
	}
	s.name, s.number = "", ""
	owner := ""
	for i := range s.parts {
		if current := anchors[i]; current != "" {
			owner = current
		}
		s.parts[i].group.object = owner
	}
}

// objectNumber 用途 将连续分格编号仅用作材料匹配键，引用仍对应独立值格。
// 参数 index 为首次出现编号的片段下标，value 为该格实填原文。
// 返回值 规范化的完整编号，分格不完整时为空。
func (s correctionSource) objectNumber(index int, value string) string {
	group := s.parts[index].group
	for i := index + 1; i < len(s.parts) && i <= index+legacyObjectNumberLength; i++ {
		next := s.parts[i]
		expected := group
		expected.column++
		if next.group != expected {
			break
		}
		group = expected
		if len(next.ref.Quote) > 18 {
			return ""
		}
		value += next.ref.Quote
	}
	number := objectNumberValue(value)
	if number == "" && group.column == 0 {
		return codeValue(value)
	}
	return number
}
