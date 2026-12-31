package filingaudit

import (
	"slices"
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
