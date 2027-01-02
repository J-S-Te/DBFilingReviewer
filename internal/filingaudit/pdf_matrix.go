package filingaudit

import (
	"slices"
	"strconv"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

// pdfMatrixAxes 按物理轴序号索引原件块，重复位置留空以免推测唯一性。
type pdfMatrixAxes struct {
	rows, columns map[int]string
}

// attachMatrices 用途 仅在定级报告指定范围内按物理表分别恢复等级矩阵。
// 参数 无。
// 返回值 无，轴名、交叉格文字和底纹都从对应原件块取得。
func (p *pdfProjection) attachMatrices() {
	tables := make(map[int][]int)
	for i, line := range p.lines {
		code := p.codes[line.PDFScope]
		if code != "R09" && code != "R13" || line.Structure == nil ||
			line.Structure.Table == 0 || line.PDFUncertain || line.Structure.VerticalMerge == "continue" {
			continue
		}
		table := line.Structure.Table
		tables[table] = append(tables[table], i)
	}
	for _, indexes := range tables {
		if !p.isGradeMatrix(indexes) {
			continue
		}
		number := 1
		if p.codes[p.lines[indexes[0]].PDFScope] == "R13" {
			number = 2
		}
		p.attachMatrix(number, indexes)
	}
}

// isGradeMatrix 用途 过滤定级章节内与等级计算无关的普通表格。
// 参数 indexes 为同一物理表的有效单元格下标。
// 返回值 有矩阵记录或实际确认两种轴名时为真，不由表格形状推断用途。
func (p *pdfProjection) isGradeMatrix(indexes []int) bool {
	var subject, degree bool
	for _, i := range indexes {
		line := p.lines[i]
		for _, item := range p.fields[line.PDFBlockID] {
			if item.record.Group == "R09.matrix" || item.record.Group == "R13.matrix" {
				return true
			}
		}
		switch p.blocks[line.PDFBlockID].Cell.Role {
		case "LABEL":
			subject = subject || protectionSubjectIndex(line.Text) >= 0
		case "HEADER":
			degree = degree || slices.Contains(protectionDegrees[:], comparable(line.Text))
		}
		if subject && degree {
			return true
		}
	}
	return false
}

// attachMatrix 用途 从单张矩阵的原始轴和对应值格生成审核坐标。
// 参数 number 为业务信息或系统服务表号，indexes 为同一张表的有效格下标。
// 返回值 无，缺少同行同列标题、跨度不唯一或表头引用有误时不采纳交叉格。
func (p *pdfProjection) attachMatrix(number int, indexes []int) {
	axes := pdfMatrixAxes{rows: make(map[int]string), columns: make(map[int]string)}
	for _, i := range indexes {
		id := p.lines[i].PDFBlockID
		cell := p.blocks[id].Cell
		switch {
		case cell.Role == "LABEL" && cell.RowSpan <= 1:
			pdfIndexAxis(axes.rows, cell.Row, id)
		case cell.Role == "HEADER" && cell.ColumnSpan <= 1 && cell.RowSpan <= 1 &&
			(cell.Column > 1 || slices.Contains(protectionDegrees[:], comparable(p.lines[i].Text))):
			pdfIndexAxis(axes.columns, cell.Column, id)
		}
	}
	rows := p.matrixCoordinates(axes.rows, true)
	columns := p.matrixCoordinates(axes.columns, false)
	for _, i := range indexes {
		id := p.lines[i].PDFBlockID
		cell := p.blocks[id].Cell
		row, column := axes.rows[cell.Row], axes.columns[cell.Column]
		if cell.Role != "VALUE" || cell.RowSpan > 1 || cell.ColumnSpan > 1 ||
			rows[row] == 0 || columns[column] == 0 || !p.matchMatrixHeaders(cell, row, column) {
			continue
		}
		p.setMatrixCell(row, number, 0, rows[row])
		p.setMatrixCell(column, number, columns[column], 0)
		p.setMatrixCell(id, number, columns[column], rows[row])
	}
}

// pdfIndexAxis 用途 标记同一物理轴有多处标题的歧义。
// 参数 axis 为轴索引，position 为行或列号，id 为标题块 ID。
// 返回值 无，同一位置重复时不再提供唯一标题。
func pdfIndexAxis(axis map[int]string, position int, id string) {
	if _, exists := axis[position]; exists {
		id = ""
	}
	axis[position] = id
}

// matrixCoordinates 用途 完整轴保留原件顺序，片段仅按实际可确认的轴名映射。
// 参数 axis 为物理位置对应的标题块，subject 表示读取客体行而非损害程度列。
// 返回值 块到模板坐标的映射，无法确定的轴不参与等级判定。
func (p *pdfProjection) matrixCoordinates(axis map[int]string, subject bool) map[string]int {
	coords := make(map[string]int)
	var first int
	for position := range axis {
		if first == 0 || position < first {
			first = position
		}
	}
	complete := len(axis) == 3 && axis[first] != "" && axis[first+1] != "" && axis[first+2] != ""
	for position, id := range axis {
		if id == "" {
			continue
		}
		text := p.lines[p.index[id]].Text
		switch {
		case complete:
			coords[id] = position - first + 1
		case subject:
			coords[id] = protectionSubjectIndex(text) + 1
		default:
			coords[id] = slices.Index(protectionDegrees[:], comparable(text)) + 1
		}
	}
	return coords
}

// matchMatrixHeaders 用途 验证交叉格声明的表头均属同一张表并指向同行、同列标题。
// 参数 cell 为等级格，row 和 column 分别为同行客体、同列损害程度的原文块。
// 返回值 明确声明的表头必须匹配，未声明时按同一物理行列归属。
func (p *pdfProjection) matchMatrixHeaders(cell *dbfpclient.Cell, row, column string) bool {
	if len(cell.Headers) == 0 {
		return true
	}
	if !slices.Contains(cell.Headers, row) || !slices.Contains(cell.Headers, column) {
		return false
	}
	for _, id := range cell.Headers {
		block := p.blocks[id]
		if block == nil || block.Scope != p.blocks[row].Scope || block.Cell == nil ||
			block.Cell.Table != cell.Table {
			return false
		}
	}
	return true
}

// setMatrixCell 用途 为共享核对规则提供实际单元格文字及原始底纹。
// 参数 id 为原文块标识，number 为矩阵业务序号，x、y 为列与行的审核坐标。
// 返回值 无，物理行列仍由原件位置保存。
func (p *pdfProjection) setMatrixCell(id string, number, x, y int) {
	line := &p.lines[p.index[id]]
	line.Matrix = &matrixCell{Table: number, X: x, Y: y, physicalTable: line.Structure.Table,
		ActualText: maskPersonalData(strings.Join(strings.Fields(line.Text), " ")),
		DirectFill: line.Structure.Fill}
}

// pdfMatrixComplete 用途 在对应物理矩阵内核实交叉格的坐标、文字和底纹来源。
// 参数 doc 为报告材料，table 为 1 业务信息矩阵或 2 系统服务矩阵。
// 返回值 Word 沿用原有取证；PDF 仅接受完整九格或有闭合范围支撑的可靠片段。
func pdfMatrixComplete(doc Document, table int) bool {
	d := doc.ParsedPDF
	if d == nil {
		return true
	}
	if doc.UnreadableReason != "" {
		return false
	}
	var scope string
	var physical int
	positions := make(map[[2]int]bool)
	targets := make(map[string]bool)
	pages := make(map[int]bool)
	grades := 0
	for _, line := range doc.Lines {
		cell := line.Matrix
		if cell == nil || cell.Table != table {
			continue
		}
		pos := [2]int{cell.X, cell.Y}
		if !pdfPhysicalCell(line) || positions[pos] || cell.X < 0 || cell.Y < 0 || cell.X > 3 || cell.Y > 3 ||
			physical != 0 && (physical != line.Structure.Table || scope != line.PDFScope) {
			return false
		}
		scope, physical = line.PDFScope, line.Structure.Table
		positions[pos], pages[line.PDFAnchor.Page] = true, true
		grade := cell.X > 0 && cell.Y > 0
		targets[line.PDFBlockID] = grade
		if grade {
			if levelValue(cell.ActualText) == "" {
				return false
			}
			grades++
		}
	}
	if grades == 0 {
		return false
	}
	// 投影已验证底纹任务和锚点。未返回底纹与明确返回 NONE 在显示文字中都为空。
	for _, b := range d.Blocks {
		if targets[b.ID] && (b.Cell == nil || b.Cell.Fill == nil || b.Cell.Fill.State != "OK") {
			return false
		}
	}
	return pdfMatrixRangeUsable(d, scope, targets, pages, grades == 9)
}

// pdfMatrixRangeUsable 用途 隔离其他章节缺口，同时拒绝直接指向当前格、轴或矩阵记录的缺口。
// 参数 d 为解析回包，scope 为矩阵范围，targets 为格块索引，pages 为所在页，full 表示九格齐全。
// 返回值 当前矩阵可独立取证时为真，片段另须其章节、页面均已闭合。
func pdfMatrixRangeUsable(d *dbfpclient.Document, scope string, targets map[string]bool, pages map[int]bool, full bool) bool {
	for _, r := range d.Records {
		if r.Scope == scope && (r.Group == "R09.matrix" || r.Group == "R13.matrix") {
			targets[r.ID] = false
		}
	}
	for _, g := range d.Gaps {
		if _, direct := targets[g.Target]; direct {
			return false
		}
		// 完整矩阵能独立证明自身的读数，页内仍有未归属内容时不据此推断整页或对象完整。
		if full && (g.Reason == "UNCOVERED" || g.Reason == "UNBOUND") {
			continue
		}
		if g.Target == scope {
			return false
		}
		if raw, ok := strings.CutPrefix(g.Target, "page:"); ok {
			if number, err := strconv.Atoi(raw); err == nil && pages[number] {
				return false
			}
		}
	}
	if full {
		return true
	}
	for _, b := range d.Blocks {
		if b.Scope == scope && b.Cell != nil && b.Cell.Role == "VALUE" {
			if _, ok := targets[b.ID]; !ok {
				return false
			}
		}
	}
	for _, page := range d.Pages {
		if pages[page.Page] && page.Coverage != "CLOSED" {
			return false
		}
	}
	return slices.ContainsFunc(d.Scopes, func(s dbfpclient.Scope) bool {
		return s.ID == scope && s.Coverage == "CLOSED"
	})
}

// pdfMatrixTextReliable 用途 单独核对固定文字的原格位置，不要求其他格的底纹已读完。
// 参数 doc 为定级报告，index 为待判定模板差异的行下标。
// 返回值 原格没有直接缺口且在本张物理表内坐标唯一时为真。
func pdfMatrixTextReliable(doc Document, index int) bool {
	line := doc.Lines[index]
	if !pdfPhysicalCell(line) || line.Matrix == nil || doc.UnreadableReason != "" {
		return false
	}
	for _, gap := range doc.ParsedPDF.Gaps {
		if gap.Target == line.PDFBlockID {
			return false
		}
	}
	for i, other := range doc.Lines {
		if i != index && other.Matrix != nil && matrixPhysicalTable(other) == matrixPhysicalTable(line) &&
			other.Matrix.X == line.Matrix.X && other.Matrix.Y == line.Matrix.Y {
			return false
		}
	}
	return true
}
