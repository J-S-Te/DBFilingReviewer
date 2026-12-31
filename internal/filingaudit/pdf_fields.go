package filingaudit

import (
	"sort"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

// pdfReadingValue 用途 核对实印值、已证实空白和关联取证任务的执行状态。
// 参数 reading 为原件读数，tasks 按任务 ID 标明是否执行成功。
// 返回值 可靠读数及可信标志，已确认空白返回空串和真，不确定读数返回假。
func pdfReadingValue(reading dbfpclient.Reading, tasks map[string]bool) (string, bool) {
	if reading.Placeholder || reading.Raw == nil || len(reading.Evidence) == 0 {
		return "", false
	}
	for _, anchor := range reading.Evidence {
		if anchor.Block == "" || anchor.Task != "" && !tasks[anchor.Task] ||
			(anchor.Origin == "VLM" || anchor.Origin == "OCR") && anchor.Task == "" {
			return "", false
		}
	}
	raw := *reading.Raw
	return raw, reading.State == "OK" && raw != "" || reading.State == "BLANK" && raw == ""
}

// pdfRecordValues 用途 按契约分组和字段检索同一材料范围的可引用实填值。
// 参数 doc 为原件或已划分的材料，group 为字段组编码，key 为组内字段名。
// 返回值 保留重复记录和真实页码的读数，候选、占位、未知勾选及越界引用不返回。
func pdfRecordValues(doc Document, group, key string) []value {
	parsed := doc.ParsedPDF
	if parsed == nil {
		return nil
	}
	lines := make(map[string]*Line, len(doc.Lines))
	for i := range doc.Lines {
		lines[doc.Lines[i].PDFBlockID] = &doc.Lines[i]
	}
	tasks := make(map[string]bool, len(parsed.Tasks))
	for _, task := range parsed.Tasks {
		tasks[task.ID] = task.State == "SUCCEEDED"
	}
	var blocks map[string]*dbfpclient.Block
	if group == "R14.row" {
		blocks = make(map[string]*dbfpclient.Block)
		for i := range parsed.Blocks {
			b := &parsed.Blocks[i]
			if lines[b.ID] != nil && b.Cell != nil && pdfContentBlock(b) {
				blocks[b.ID] = b
			}
		}
	}
	var values []value
	for _, record := range parsed.Records {
		if record.Group != group || record.Figure != "" {
			continue
		}
		for _, field := range record.Fields {
			raw, ok := pdfReadingValue(field.Reading, tasks)
			if field.Key != key || !ok || raw == "" ||
				field.Option != nil && field.Option.Selected != "YES" {
				continue
			}
			if field.Option != nil {
				raw = field.Option.Label
			}
			for _, anchor := range field.Reading.Evidence {
				line := lines[anchor.Block]
				if line == nil || line.PDFScope != record.Scope || line.PDFUncertain ||
					!strings.Contains(line.Text, raw) {
					continue
				}
				if blocks != nil && !pdfReportHeaderMatches(blocks, lines, anchor.Block, key) {
					continue
				}
				ref := doc.evidenceAt(line.Location, evidenceQuote(raw))
				ref.PDFAnchor = line.PDFAnchor
				values = append(values, value{raw, ref})
				break
			}
		}
	}
	return values
}

// pdfReportHeaderMatches 用途 校验结论表真实列头、物理列跨度及其等级角色。
// 参数 blocks、lines 为当前范围的原件格与投影行，id 为值格标识，key 为记录字段名。
// 返回值 值格有同范围、同表、同列且角色一致的明确列头时为真。
func pdfReportHeaderMatches(blocks map[string]*dbfpclient.Block, lines map[string]*Line,
	id, key string,
) bool {
	b := blocks[id]
	if b == nil || b.Cell.Role != "VALUE" || b.Cell.ColumnSpan > 1 {
		return false
	}
	matched := false
	for _, header := range b.Cell.Headers {
		h := blocks[header]
		if h == nil || h.Scope != b.Scope || h.Cell.Table != b.Cell.Table ||
			lines[header].PDFUncertain {
			return false
		}
		if h.Cell.Role != "HEADER" || h.Cell.Row >= b.Cell.Row ||
			b.Cell.Column < h.Cell.Column || b.Cell.Column-h.Cell.Column >= max(1, h.Cell.ColumnSpan) {
			continue
		}
		name := comparable(lines[header].Text)
		role := protectionFieldKeys[name]
		switch name {
		case "对象名称":
			role = "system"
		case "业务信息等级":
			role = "business_level"
		case "系统服务等级":
			role = "system_level"
		}
		if role == "" {
			continue
		}
		if role != pdfConclusionRoles[key] || matched {
			return false
		}
		matched = true
	}
	return matched
}

var pdfConclusionRoles = map[string]string{
	"name": "system", "finalLevel": "level",
	"businessLevel": "business_level", "serviceLevel": "system_level",
}

// pdfBlockField 只存同一原件块对应的可判读值，完整候选与证据保留在 ParsedPDF。
type pdfBlockField struct {
	record *dbfpclient.Record
	field  *dbfpclient.Field
	text   string
}

// readFields 用途 关联同范围结构化读数与原文块，避免文字层覆盖已核实的视觉读数。
// 参数 records 为当前原件全部字段组。
// 返回值 无，不可判读内容仅保留原文与证据链。
func (p *pdfProjection) readFields(records []dbfpclient.Record) {
	for i := range records {
		record := &records[i]
		if record.Figure != "" || !strings.HasPrefix(record.Group, p.codes[record.Scope]+".") {
			continue
		}
		if record.Group == "F2.02" && p.readNumberSlots(record) {
			continue
		}
		for j := range record.Fields {
			field := &record.Fields[j]
			raw, ok := pdfReadingValue(field.Reading, p.tasks)
			if field.Option != nil {
				raw, ok = pdfMarkedOption(field.Option, ok && raw != "")
			}
			if !ok {
				p.markUncertain(record.Scope, field.Reading.Evidence)
				for _, candidate := range field.Reading.Candidates {
					p.markUncertain(record.Scope, candidate.Evidence)
				}
				continue
			}
			p.addField(pdfBlockField{record, field, raw})
		}
	}
	for i := range p.lines {
		line := &p.lines[i]
		if line.PDFUncertain {
			line.Text = ""
		} else if fields := p.fields[line.PDFBlockID]; len(fields) != 0 {
			line.Text = pdfFieldText(line.PDFBlockID, line.Text, fields)
		}
	}
}

// markUncertain 用途 阻止未决、冲突或占位读数经文字回退重新参与审核。
// 参数 scope 为记录范围，anchors 为主读数或候选的原件证据。
// 返回值 无，仅标记当前范围中实际可定位的原件块。
func (p *pdfProjection) markUncertain(scope string, anchors []dbfpclient.Anchor) {
	for _, anchor := range anchors {
		if i, ok := p.index[anchor.Block]; ok && p.lines[i].PDFScope == scope {
			p.lines[i].PDFUncertain = true
		}
	}
}

// addField 用途 将同一读数只登记在可支撑该读数的实际正文块，避免多证据重复计数。
// 参数 item 为已检查状态与任务的结构化读数。
// 返回值 无，多个原文片段无法独立支持完整值时只保留原件证据。
func (p *pdfProjection) addField(item pdfBlockField) {
	anchors := item.field.Reading.Evidence
	for _, anchor := range anchors {
		block := p.blocks[anchor.Block]
		if !p.content(block) || block.Scope != item.record.Scope ||
			block.Type == "CAPTION" || block.Type == "TITLE" || block.Type == "HEADING" {
			continue
		}
		if len(anchors) > 1 && (item.text == "" ||
			!strings.Contains(block.Text, item.text) && !strings.Contains(anchor.Quote, item.text)) {
			continue
		}
		p.fields[block.ID] = append(p.fields[block.ID], item)
		break
	}
}

// pdfMarkedOption 用途 使用契约确认的状态统一勾选符号并保留印刷编号和补填内容。
// 参数 option 为当前选项，known 表示其标记有可核验的实印值。
// 返回值 供原有复选规则读取的选项和可辨认标记，未知项不推定为未选。
func pdfMarkedOption(option *dbfpclient.Option, known bool) (string, bool) {
	if !known || option.Selected != "YES" && option.Selected != "NO" {
		return "", false
	}
	mark := "□"
	if option.Selected == "YES" {
		mark = "☑"
	}
	text := option.Label
	if option.Number != nil && !strings.HasPrefix(text, *option.Number) {
		text = *option.Number + text
	}
	if option.Supplement != nil && !strings.HasSuffix(text, *option.Supplement) {
		text += *option.Supplement
	}
	return mark + text, true
}

// pdfFieldText 用途 沿用完整原文，仅在视觉读数优先或已证明空白时改用可核验字段。
// 参数 original 为文字层内容，fields 为该原件块的实印值及选项。
// 返回值 供规则读取的文字，不向原件添加缺少依据的标签或空位。
func pdfFieldText(blockID, original string, fields []pdfBlockField) string {
	type textGroup struct {
		label string
		parts []string
	}
	var groups []*textGroup
	byLabel := make(map[string]*textGroup)
	var parts []string
	rebuild := false
	for _, item := range fields {
		if item.text != "" {
			parts = append(parts, item.text)
		}
		rebuild = rebuild || item.field.Option != nil || item.text == "" ||
			!strings.Contains(original, item.text)
		label := pdfFieldLabel(item)
		group := byLabel[label]
		if group == nil {
			group = &textGroup{label: label}
			byLabel[label] = group
			groups = append(groups, group)
		}
		if item.text != "" {
			group.parts = append(group.parts, item.text)
		}
	}
	if fields[0].field.Slot > 0 {
		if len(parts) < len(fields) {
			// 只保留真实空格符号，不能把缺失的槽位压缩成连续数字。
			if strings.ContainsAny(original, "□☐") {
				return original
			}
			return ""
		}
		rebuild = !strings.Contains(original, strings.Join(parts, " ")) &&
			!strings.Contains(original, strings.Join(parts, ""))
	}
	if !rebuild {
		return original
	}
	if synced, ok := pdfSyncedOptionText(blockID, original, fields); ok {
		return synced
	}
	var rebuilt []string
	for _, group := range groups {
		if len(group.parts) == 0 {
			continue
		}
		value := strings.Join(group.parts, " ")
		if prefix := pdfFieldTextPrefix(original, group.label); prefix != "" {
			value = prefix + " " + value
		}
		rebuilt = append(rebuilt, value)
	}
	return strings.Join(rebuilt, " ")
}

// pdfSyncedOptionText 用途 只在勾选状态有变化时替换原件勾选符号，保留“附件名称”等非字段原文。
// 参数 blockID 为当前原文块，original 为原文，fields 为同块字段。
// 返回值 同步后的原文及是否可以原地更新；选项证据不完整时退回整块重建。
func pdfSyncedOptionText(blockID, original string, fields []pdfBlockField) (string, bool) {
	type edit struct {
		at   int
		size int
		text string
	}
	var edits []edit
	options := 0
	for _, item := range fields {
		if item.field.Option == nil {
			if item.text == "" || !strings.Contains(original, item.text) {
				return "", false
			}
			continue
		}
		option := item.field.Option
		if option.Selected != "YES" && option.Selected != "NO" {
			return "", false
		}
		quote := ""
		for _, anchor := range item.field.Reading.Evidence {
			if anchor.Block == blockID && anchor.Quote != "" && strings.Contains(original, anchor.Quote) {
				quote = anchor.Quote
				break
			}
		}
		if quote == "" {
			return "", false
		}
		offset := strings.IndexAny(quote, "☑☒✓✔√□☐")
		if offset < 0 {
			return "", false
		}
		start := strings.Index(original, quote)
		if start < 0 {
			return "", false
		}
		marker := string([]rune(quote[offset:])[0])
		mark := "□"
		if option.Selected == "YES" {
			mark = "☑"
		}
		edits = append(edits, edit{at: start + offset, size: len(marker), text: mark})
		options++
	}
	if options == 0 || pdfCheckboxCount(original) != options {
		return "", false
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].at < edits[j].at })
	for i := 1; i < len(edits); i++ {
		if edits[i].at < edits[i-1].at+edits[i-1].size {
			return "", false
		}
	}
	out := []byte(original)
	for _, edit := range edits {
		if edit.size != len(edit.text) || edit.at+edit.size > len(out) {
			return "", false
		}
		copy(out[edit.at:edit.at+edit.size], edit.text)
	}
	return string(out), true
}

// pdfCheckboxCount 用途 核对原文实际勾选符号数量，避免原地更新遗漏未被字段覆盖的选项。
// 参数 text 为原文。
// 返回值 可识别勾选符号的数量。
func pdfCheckboxCount(text string) int {
	count := 0
	for _, ch := range text {
		if strings.ContainsRune("☑☒✓✔√□☐", ch) {
			count++
		}
	}
	return count
}

// pdfFieldTextPrefix 用途 重建文本时恢复原件中实际存在的栏名，避免同一块多字段丢失后续标签。
// 参数 original 为原始文字层，label 为当前字段组对应栏名。
// 返回值 可引用的栏名片段；原件未出现该栏名时为空，不伪造标签。
func pdfFieldTextPrefix(original, label string) string {
	if label == "" || !strings.Contains(original, label) {
		return ""
	}
	if printed := pdfPrintedLabel(original, label); printed != "" {
		return printed
	}
	return label
}
