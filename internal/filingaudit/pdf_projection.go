package filingaudit

import (
	"fmt"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

// pdfProjection 的索引只服务于当前文档，块 ID 和表 ID 均不能跨件使用。
type pdfProjection struct {
	lines   []Line
	blocks  map[string]*dbfpclient.Block
	index   map[string]int
	codes   map[string]string
	tasks   map[string]bool
	fields  map[string][]pdfBlockField
	numbers map[*dbfpclient.Record][]filingFormCell
}

// ProjectPDF 用途 把已验源成功回包映射到共用审核结构，并保留完整原件证据链。
// 参数 doc 为审核器确定的附件身份和类别，parsed 为这一份 PDF 的解析结果。
// 返回值 保留原件物理页、块顺序和已证实读数的文档，未传入回包时保持原状。
func ProjectPDF(doc Document, parsed *dbfpclient.Document) Document {
	if parsed == nil {
		return doc
	}
	p := pdfProjection{
		blocks:  make(map[string]*dbfpclient.Block, len(parsed.Blocks)),
		index:   make(map[string]int, len(parsed.Blocks)),
		codes:   make(map[string]string, len(parsed.Scopes)),
		tasks:   make(map[string]bool, len(parsed.Tasks)),
		fields:  make(map[string][]pdfBlockField),
		numbers: make(map[*dbfpclient.Record][]filingFormCell),
		lines:   make([]Line, 0, len(parsed.Blocks)),
	}
	for i := range parsed.Blocks {
		p.blocks[parsed.Blocks[i].ID] = &parsed.Blocks[i]
	}
	for _, scope := range parsed.Scopes {
		p.codes[scope.ID] = scope.Code
	}
	for _, task := range parsed.Tasks {
		p.tasks[task.ID] = task.State == "SUCCEEDED"
	}
	for _, page := range parsed.Pages {
		for _, id := range page.Blocks {
			if block := p.blocks[id]; block != nil {
				p.addBlock(block, page.Page)
			}
		}
	}
	p.readFields(parsed.Records)
	p.attachStructure()
	p.attachMatrices()
	doc.Lines, doc.ParsedPDF = p.lines, parsed
	projectConclusionTableRows(&doc)
	doc.proof = nil
	projectPDFCertificateSlots(&doc)
	return doc
}

// addBlock 用途 为每个原件块保留唯一位置，隔离图像、非正文及重复表头。
// 参数 block 为当前原件块，page 为从一开始的物理页码。
// 返回值 无，原文在内部留存，只有正文进入文字审核。
func (p *pdfProjection) addBlock(block *dbfpclient.Block, page int) {
	p.index[block.ID] = len(p.lines)
	line := Line{
		Location:   fmt.Sprintf("第 %d 页 · 原文块 %d", page, len(p.lines)+1),
		PDFAnchor:  PDFEvidenceAnchor{Page: page},
		PDFBlockID: block.ID, PDFScope: block.Scope, PDFRawText: block.Text,
		PDFUncertain: block.Use == "UNKNOWN" || block.Type == "UNKNOWN",
	}
	if p.content(block) {
		line.Text = strings.TrimSpace(block.Text)
	}
	p.lines = append(p.lines, line)
}

// content 用途 排除图内标注、脚注和模板等非正文父块辖下的文字。
// 参数 block 为已关联当前原件的候选正文块。
// 返回值 仅同一范围的正文可读，原件中的图注仍可按题注单独读取。
func (p *pdfProjection) content(block *dbfpclient.Block) bool {
	if !pdfContentBlock(block) {
		return false
	}
	if block.Parent == "" || block.Type == "CAPTION" {
		return true
	}
	parent := p.blocks[block.Parent]
	return pdfContentBlock(parent) && parent.Scope == block.Scope
}

// pdfContentBlock 用途 标识可进入原文取数的正文、标题及实际表格。
// 参数 block 为解析服务标注了类型和用途的原件块。
// 返回值 图像、注释、页码、示例及模板等不参加实填值判断。
func pdfContentBlock(block *dbfpclient.Block) bool {
	if block == nil || block.Use != "CONTENT" {
		return false
	}
	switch block.Type {
	case "TITLE", "HEADING", "TEXT", "CAPTION":
		return true
	case "CELL":
		return block.Cell != nil && block.Cell.Role != "REPEATED_HEADER"
	}
	return false
}

type pdfTableID struct {
	scope string
	table string
}

// attachStructure 用途 按原件顺序保留标题路径、同名表的实际身份和行列坐标。
// 参数 无。
// 返回值 无，标题作用域、物理表号与行归属均限定于本件。
func (p *pdfProjection) attachStructure() {
	var headings [9]string
	var scope, section string
	tables := make(map[pdfTableID]int)
	sheets := make(map[string]int)
	rows := make(map[[2]int][]int)
	for i := range p.lines {
		line := &p.lines[i]
		block := p.blocks[line.PDFBlockID]
		if !p.content(block) {
			continue
		}
		if scope != block.Scope || block.Type == "TITLE" {
			scope, section, headings = block.Scope, "", [9]string{}
		}
		if (block.Type == "TITLE" || block.Type == "HEADING") && line.Text != "" {
			level := max(0, min(block.Level, len(headings))-1)
			clear(headings[level:])
			headings[level] = findingText(line.Text, 80)
			section = headingPath(headings)
		}
		if section != "" || block.Cell != nil {
			line.Structure = &wordLocation{Section: section}
		}
		if block.Cell != nil {
			key := pdfTableID{scope, block.Cell.Table}
			if tables[key] == 0 {
				tables[key] = len(tables) + 1
			}
			p.attachCell(line, block, tables[key])
		}
		p.indexFormRow(i, block, sheets, rows)
	}
	for _, indexes := range rows {
		p.attachFormRow(indexes, sheets)
	}
}

// attachCell 用途 映射原件表位及合并、底纹事实，不从等级反推填充或跨表合并。
// 参数 line 为原件行，block 为所在格块，table 为本件唯一物理表号。
// 返回值 无，跨度明细及续格引用保留在解析回包。
func (p *pdfProjection) attachCell(line *Line, block *dbfpclient.Block, table int) {
	cell := block.Cell
	pos := line.Structure
	pos.Table, pos.Row, pos.Column = table, cell.Row, cell.Column
	pos.TableIndex, pos.RawRow, pos.RawCol = table, cell.Row, cell.Column
	pos.ColumnSpan = max(1, cell.ColumnSpan)
	if cell.RowSpan > 1 {
		pos.VerticalMerge = "restart"
	}
	if cell.ContinuationOf != "" {
		start := p.blocks[cell.ContinuationOf]
		if start != nil && start.Scope == block.Scope && start.Cell != nil &&
			start.Cell.Table == cell.Table && start.Cell.Column == cell.Column && start.Cell.Row < cell.Row {
			pos.VerticalMerge = "continue"
		} else {
			line.Text, line.PDFUncertain = "", true
		}
	}
	if cell.Fill == nil {
		return
	}
	fill, ok := pdfReadingValue(*cell.Fill, p.tasks)
	for _, anchor := range cell.Fill.Evidence {
		if ok && anchor.Block == block.ID {
			if fill != "NONE" {
				pos.Fill = fill
			}
			return
		}
	}
	line.PDFUncertain = true
}

// pdfPhysicalCell 用途 验证物理格具备可复核的 PDF 块、范围、页码与行列位置。
// 参数 line 为表格候选行。
// 返回值 真实可读的独立格为真，逻辑格、续格和未决原文为假。
func pdfPhysicalCell(line Line) bool {
	pos := line.Structure
	return !line.PDFUncertain && line.PDFBlockID != "" && line.PDFScope != "" &&
		line.PDFAnchor.Page > 0 && line.Location != "" && pos != nil &&
		pos.Table > 0 && pos.Row > 0 && pos.Column > 0 && pos.VerticalMerge != "continue"
}
