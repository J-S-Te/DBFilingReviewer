package filingaudit

import (
	"cmp"
	"slices"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

// 只用于没有独立栏名格时路由共用字段检查，不拼接到原文或作为印刷题签。
var pdfFormLabels = map[string]string{
	"F1.01": "单位名称", "F1.02": "统一社会信用代码", "F1.03": "单位地址",
	"F1.04": "邮政编码", "F1.05": "行政区划代码", "F1.06": "单位负责人",
	"F1.07": "网络安全责任部门", "F1.08": "网络安全责任部门联系人",
	"F1.09": "数据安全管理部门", "F1.10": "数据安全管理部门联系人",
	"F1.11": "隶属关系", "F1.12": "单位类型", "F1.13": "行业类别",
	"F1.14": "本次备案的定级对象数量", "F1.15": "定级对象总数", "F1.16": "累计说明",
	"F2.01": "定级对象名称", "F2.02": "定级对象编号", "F2.03": "定级对象类型",
	"F2.04": "承载业务情况", "F2.05": "地理服务范围", "F2.06": "网络平台",
	"F2.07": "网络互联情况", "F2.08": "投入运行时间", "F2.09": "是否分系统",
	"F2.10": "上级系统名称", "F2.11": "上级系统所属单位名称",
	"F3.01": "业务信息安全保护等级", "F3.02": "系统服务安全保护等级",
	"F3.03": "定级对象安全保护等级", "F3.04": "定级时间", "F3.05": "定级报告",
	"F3.06": "专家评审情况", "F3.07": "是否有主管部门", "F3.08": "主管部门名称",
	"F3.09": "主管部门审核情况", "F3.footer": "填表日期",
	"F4.cloud": "是否采用云计算", "F4.bigdata": "是否采用大数据",
	"F4.mobile": "是否采用移动互联", "F4.iot": "是否采用物联网",
	"F4.industrial": "是否采用工业控制",
	"F5.01":         "网络拓扑及说明", "F5.02": "安全组织与制度", "F5.03": "设计或整改方案",
	"F5.04": "产品与证书", "F5.05": "安全服务", "F5.06": "主管部门指导文件",
	"F6.01": "数据名称", "F6.02": "拟定数据级别", "F6.03": "数据类别",
	"F6.04": "数据安全责任部门", "F6.05": "数据安全负责人", "F6.06": "个人信息涉及情况",
	"F6.07": "数据总量", "F6.08": "数据月增长量", "F6.09": "数据来源",
	"F6.10": "单位间数据流转情况", "F6.11": "与其他数据处理者的交互情况",
	"F6.12": "数据存储位置",
}

// pdfFieldLabel 用途 区分同一字段组中另设的独立栏。
// 参数 item 为关联了分组的已核实读数。
// 返回值 共用表单审核识别的栏名，无可用映射时为空。
func pdfFieldLabel(item pdfBlockField) string {
	switch item.record.Group {
	case "F2.05":
		if item.field.Key == "audience" {
			return "服务对象"
		}
	case "F2.06":
		if label := map[string]string{"nature": "网络性质", "deployment": "部署范围",
			"domain": "域名", "sourceIp": "源站IP地址范围", "protocol": "主要协议", "port": "端口"}[item.field.Key]; label != "" {
			return label
		}
	case "F3.footer":
		if item.field.Key == "author" {
			return "填表人"
		}
	}
	return pdfFormLabels[item.record.Group]
}

// pdfPrintedLabel 用途 提取与契约字段对应且原文确有的栏名和栏号。
// 参数 text 为原件文字，label 为对应栏名。
// 返回值 原文中可引用的标签片段，无原文依据时为空。
func pdfPrintedLabel(text, label string) string {
	if label == "" {
		return ""
	}
	before, _, ok := strings.Cut(text, label)
	if !ok || strings.Trim(before, "0123456789０１２３４５６７８９.．、 \t　") != "" {
		return ""
	}
	return before + label
}

// indexFormRow 用途 按表单范围和物理行建索引，纯文字读数按所在块建逻辑行。
// 参数 i 为块序号，block 为原件块，sheets 为逻辑表序，rows 为各行原文下标。
// 返回值 无，不通过页号或重复表名合并不同范围。
func (p *pdfProjection) indexFormRow(i int, block *dbfpclient.Block, sheets map[string]int,
	rows map[[2]int][]int,
) {
	code := p.codes[block.Scope]
	if len(code) != 2 || code[0] != 'F' || code[1] < '1' || code[1] > '6' {
		return
	}
	key := [2]int{0, i}
	if block.Cell != nil {
		key = [2]int{p.lines[i].Structure.Table, block.Cell.Row}
	} else if fields := p.fields[block.ID]; len(fields) == 0 || pdfFieldLabel(fields[0]) == "" {
		return
	}
	if _, ok := sheets[block.Scope]; !ok {
		sheets[block.Scope] = len(sheets)
	}
	rows[key] = append(rows[key], i)
}

// attachFormRow 用途 将原件格按列关联到本行，缺乏物理格时仍使用原文块定位。
// 参数 indexes 为同一行的块下标，sheets 为每个独立表的序号。
// 返回值 无，任一格无法可靠辨认时不据本行断言空白。
func (p *pdfProjection) attachFormRow(indexes []int, sheets map[string]int) {
	first := &p.lines[indexes[0]]
	scope := first.PDFScope
	row := &filingFormRow{Table: int(p.codes[scope][1] - '0'), Page: sheets[scope]}
	row.Legacy = first.Structure == nil || first.Structure.Table == 0
	if !row.Legacy {
		slices.SortStableFunc(indexes, func(a, b int) int {
			return cmp.Compare(p.lines[a].Structure.Column, p.lines[b].Structure.Column)
		})
	}
	for _, i := range indexes {
		line := p.lines[i]
		if line.PDFUncertain {
			first.FormRow = pdfTechnologyHeading(row)
			return
		}
		fields := p.fields[line.PDFBlockID]
		cell := filingFormCell{Text: maskPersonalData(line.Text), Line: i, End: i + 1, Location: line.Location}
		if len(fields) == 0 {
			row.Cells = append(row.Cells, cell)
			continue
		}
		p.appendFormCell(row, cell, fields)
	}
	if len(row.Cells) > 0 {
		first.FormRow = row
	}
}

// appendFormCell 用途 按字段组分离同格多个值，保留当前块的原件位置。
// 参数 row 为当前行，cell 为所在原件格，fields 为同一块对应的字段。
// 返回值 无，同一字段的单位和数量合读，不同记录不相互借值。
func (p *pdfProjection) appendFormCell(row *filingFormRow, cell filingFormCell, fields []pdfBlockField) {
	// PDF 合并标签栏的续行没有第一列格位，首字段位于后续物理列时不得补造首栏标签，
	// 否则会把表一 14/15 等按标签合并的数量块拆成多个块。
	inferLabel := len(row.Cells) == 0
	if inferLabel && cell.Line >= 0 && cell.Line < len(p.lines) {
		if position := p.lines[cell.Line].Structure; position != nil && position.Table > 0 && position.Column > 1 {
			inferLabel = false
		}
	}
	split := false
	for len(fields) > 0 {
		label := pdfFieldLabel(fields[0])
		record := fields[0].record
		end := 1
		for end < len(fields) && fields[end].record == record && pdfFieldLabel(fields[end]) == label {
			end++
		}
		split = split || end < len(fields)
		if split {
			cell.Text = maskPersonalData(pdfFieldText("", "", fields[:end]))
		}
		digits := p.numbers[record]
		if len(digits) == 0 || digits[0].Line == cell.Line {
			appendPDFFormValue(row, cell, label, split, inferLabel, digits)
		}
		fields = fields[end:]
	}
}

// appendPDFFormValue 用途 对同格标签与值分栏，缺少印刷标签时仅添加内部匹配键。
// 参数 row 为当前行，cell 为值格，label 为路由键，split 表示多栏，digits 为编号槽。
// 返回值 无，路由键没有原件引证，槽位则保留各自物理块。
func appendPDFFormValue(row *filingFormRow, cell filingFormCell, label string, split, inferLabel bool,
	digits []filingFormCell,
) {
	printed := pdfPrintedLabel(cell.Text, label)
	switch {
	case printed != "":
		heading := cell
		heading.Text = printed
		row.Cells = append(row.Cells, heading)
		cell.Text = strings.TrimLeft(cell.Text[len(printed):], " ：:\t　")
	case (split || inferLabel) && label != "":
		row.Cells = append(row.Cells, filingFormCell{Text: label, Line: -1, End: -1})
	}
	if len(digits) > 0 {
		row.Cells = append(row.Cells, digits...)
	} else {
		row.Cells = append(row.Cells, cell)
	}
}

// readNumberSlots 用途 每个编号只按槽号整理一次，保留实印前导零和已确认的空白格。
// 参数 record 为同一表二的单条编号记录。
// 返回值 含独立数字槽时为真，断号、重号或越界引用将阻止回退到拼接的残号。
func (p *pdfProjection) readNumberSlots(record *dbfpclient.Record) bool {
	var digits []*dbfpclient.Field
	for i := range record.Fields {
		if record.Fields[i].Key == "digit" {
			digits = append(digits, &record.Fields[i])
		}
	}
	if len(digits) == 0 {
		return false
	}
	slices.SortFunc(digits, func(a, b *dbfpclient.Field) int { return cmp.Compare(a.Slot, b.Slot) })
	for j, digit := range digits {
		raw, ok := pdfReadingValue(digit.Reading, p.tasks)
		var index int
		if ok {
			id := digit.Reading.Evidence[0].Block
			index, ok = p.index[id]
			ok = ok && p.content(p.blocks[id]) && p.lines[index].PDFScope == record.Scope
		}
		if !ok || digit.Slot != j+1 {
			for _, field := range record.Fields {
				p.markUncertain(record.Scope, field.Reading.Evidence)
			}
			return true
		}
		p.numbers[record] = append(p.numbers[record], filingFormCell{
			Line: index, End: index + 1, Location: p.lines[index].Location, Text: raw,
		})
		p.addField(pdfBlockField{record, digit, raw})
	}
	return true
}
