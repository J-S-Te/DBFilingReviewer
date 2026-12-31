package material

import (
	"strings"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/filingpolicy"
)

// routeParsedPDF 用途 根据实际章节及正文核实 PDF 类别，按原件顺序拆分合订件。
// 参数 doc 为已完成结构化取证的材料，remaining 为本次剩余逻辑件数。
// 返回值 独立的材料范围，无法安全归属时只返回待核记录。
func routeParsedPDF(doc filingaudit.Document, remaining int) []filingaudit.Document {
	kinds := make(map[string]string)
	for _, s := range doc.ParsedPDF.Scopes {
		switch {
		case strings.HasPrefix(s.Code, "F"):
			kinds[s.ID] = directAuditForm
		case strings.HasPrefix(s.Code, "R"):
			kinds[s.ID] = directAuditReport
		case s.Code == "P0":
			kinds[s.ID] = "certificate"
		}
	}
	var headings []directAuditHeading
	proof := false
	for i, line := range doc.Lines {
		kind := kinds[line.PDFScope]
		if kind == "certificate" {
			proof = true
			continue
		}
		if kind == "" || line.PDFUncertain || strings.TrimSpace(line.Text) == "" {
			continue
		}
		if len(headings) == 0 || headings[len(headings)-1].kind != kind {
			headings = append(headings, directAuditHeading{kind: kind, index: i, body: true})
		}
	}
	direct := doc.Kind == filingpolicy.DirectDocumentKind
	mismatch := len(headings) > 1 || len(headings) == 1 && doc.Kind != headings[0].kind
	switch {
	case len(headings) == 0 && proof && direct:
		doc.Kind = "certificate"
	case len(headings) == 0:
		doc.UnreadableReason = "PDF 未取得能确认主材料范围的正文，请核对扫描页和识别权限"
	case len(headings) > 2 || !direct && mismatch:
		doc.UnreadableReason = "PDF 章节与材料类别或顺序不符，请人工确认原件范围"
		doc.Lines = nil
	case len(headings) == 2:
		return splitDirectAuditDocument(doc, headings, headings, remaining)
	case len(headings) == 1:
		doc.Kind = headings[0].kind
	}
	return []filingaudit.Document{doc}
}
