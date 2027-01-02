package filingaudit

import (
	"slices"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

// pdfVisualIndex 只索引当前材料的原件块。合订件拆分后不能按整件页号借用其他对象的证据。
type pdfVisualIndex struct {
	doc     Document
	lines   map[string]*Line
	blocks  map[string]*dbfpclient.Block
	scopes  map[string]dbfpclient.Scope
	tasks   map[string]bool
	figures map[string][]dbfpclient.Record
}

// indexPDFVisuals 用途 关联已拆分材料的原文块、结构化记录和任务状态。
// 参数 doc 为带验源回包的当前材料。
// 返回值 限于当前材料的只读检索表。
func indexPDFVisuals(doc Document) pdfVisualIndex {
	p := pdfVisualIndex{doc: doc, lines: make(map[string]*Line), blocks: make(map[string]*dbfpclient.Block),
		scopes: make(map[string]dbfpclient.Scope), tasks: make(map[string]bool),
		figures: make(map[string][]dbfpclient.Record)}
	for i := range doc.Lines {
		line := &doc.Lines[i]
		if line.PDFBlockID != "" && line.PDFAnchor.Page > 0 && line.Location != "" {
			p.lines[line.PDFBlockID] = line
		}
	}
	for _, scope := range doc.ParsedPDF.Scopes {
		p.scopes[scope.ID] = scope
	}
	for _, task := range doc.ParsedPDF.Tasks {
		p.tasks[task.ID] = task.State == "SUCCEEDED"
	}
	for i := range doc.ParsedPDF.Blocks {
		b := &doc.ParsedPDF.Blocks[i]
		line := p.lines[b.ID]
		if line != nil && line.PDFScope == b.Scope && b.Use == "CONTENT" {
			p.blocks[b.ID] = b
		}
	}
	for _, r := range doc.ParsedPDF.Records {
		if b := p.blocks[r.Figure]; b != nil && b.Scope == r.Scope {
			p.figures[r.Figure] = append(p.figures[r.Figure], r)
		}
	}
	return p
}

// field 用途 拒绝重复、未决及跨图跨范围的读数，区分图内观察和原文实印。
// 参数 r 为单条记录，key 为字段名。
// 返回值 唯一确定的读数和字段，缺证时两者均为空。
func (p pdfVisualIndex) field(r dbfpclient.Record, key string) (string, *dbfpclient.Field) {
	var found *dbfpclient.Field
	for i := range r.Fields {
		if r.Fields[i].Key == key {
			if found != nil {
				return "", nil
			}
			found = &r.Fields[i]
		}
	}
	if found == nil {
		return "", nil
	}
	raw, ok := pdfReadingValue(found.Reading, p.tasks)
	if !ok || strings.TrimSpace(raw) == "" {
		return "", nil
	}
	for _, anchor := range found.Reading.Evidence {
		b := p.blocks[anchor.Block]
		if b == nil || b.Scope != r.Scope {
			return "", nil
		}
		if r.Figure != "" {
			if b.ID != r.Figure || b.Image == nil || !slices.Contains([]string{"VLM", "OCR", "PDF_OBJECT"}, anchor.Origin) {
				return "", nil
			}
		} else if !pdfContentBlock(b) || p.lines[b.ID].PDFUncertain || !strings.Contains(p.lines[b.ID].Text, raw) {
			return "", nil
		}
	}
	return strings.TrimSpace(raw), found
}

// image 用途 仅构造用于本机图文比对的图片定位，保留服务端原图摘要。
// 参数 b 为当前图像块，rule 为所属规则。
// 返回值 带物理页和摘要、不包含外发数据或虚构坐标的图片。
func (p pdfVisualIndex) image(b *dbfpclient.Block, rule string) Image {
	line := p.lines[b.ID]
	return Image{Location: line.Location, PDFAnchor: line.PDFAnchor, RuleID: rule,
		visualSourceDigest: b.Image.AssetSHA256, Topology: rule == "assets",
		CertificateTechnology: line.CertificateTechnology}
}

// pdfVisualChecks 用途 在已有审核对象内复用解析服务观察，不生成任何视觉请求。
// 参数 object 为本次对象，sources 为已有脱敏原文，coverage 为本轮覆盖台账。
// 返回值 仅含具体图文事实的本地回执，无法核实的图像另记缺口。
func pdfVisualChecks(object semanticObject, sources []preparedSource, coverage *Coverage) []AuditSubcheck {
	var checks []AuditSubcheck
	for _, doc := range object.documents {
		if doc.ParsedPDF == nil || !IsPDFSealMaterial(doc.FileName) {
			continue
		}
		p := indexPDFVisuals(doc)
		platforms := p.platforms()
		for _, line := range doc.Lines {
			b := p.blocks[line.PDFBlockID]
			if b == nil || b.Image == nil || b.Type != "IMAGE" {
				continue
			}
			switch {
			case doc.Kind == report && b.Image.Kind == "TOPOLOGY" && p.scopes[b.Scope].Code == "R02":
				checks = append(checks, p.topologyChecks(b, sources)...)
				p.gap(coverage, line, "assets", "report_topology_scope",
					"请对照 PDF 拓扑原图和 R02 正文核实尚无图文双边依据的关系及设备数量。")
			case doc.Kind == form && b.Image.Kind == "CERTIFICATE" && p.scopes[b.Scope].Code == "F4":
				if pdfCertificateDeferred(doc.ParsedPDF, b.Scope, line.CertificateTechnology) ||
					filingCertificateVisualNotApplicable(doc, p.image(b, "filing_certificate")) {
					continue
				}
				key := ""
				if line.CertificateTechnology != "" {
					key = line.CertificateTechnology + "_certificate_content"
				}
				if !object.unresolved {
					check := p.certificateCheck(b, platforms)
					if check.Status != "" {
						checks = append(checks, check)
						if check.Status != "insufficient_evidence" {
							continue
						}
					}
				}
				p.gap(coverage, line, "filing_certificate", key,
					"请核实 PDF 证明与表四实填平台的对应关系及名称、等级和编号。")
			}
		}
	}
	return checks
}

// gap 用途 保存图像证据未闭合的位置，不据缺口判断材料缺项。
// 参数 coverage 为本轮台账，line 为原件行，rule、key 和 reason 分别为规则、检查项和原因。
// 返回值 无。
func (p pdfVisualIndex) gap(coverage *Coverage, line Line, rule, key, reason string) {
	coverage.recordGap(CoverageGap{AttachmentID: p.doc.AttachmentID, FileName: p.doc.FileName,
		ScopeID: p.doc.ScopeID, Location: line.Location, Kind: GapKindVisualUnverified,
		SubcheckRuleID: rule, SubcheckKey: key, Reason: reason})
}

// pdfSealChecks 用途 仅用本件指定用章范围中明确的红印及单位印文生成核章回执。
// 参数 doc 为备案表或报告，unit 为已绑定的可信单位。
// 返回值 单一同图核章回执，署名、印文或原件范围不明时留待人工核实。
func pdfSealChecks(doc Document, unit Unit) []AuditSubcheck {
	if !IsPDFSealMaterial(doc.FileName) || unit.DirectoryUnbound || doc.Kind != form && doc.Kind != report {
		return nil
	}
	code := "F0"
	if doc.Kind == report {
		code = "R00"
	}
	p := indexPDFVisuals(doc)
	var ref Evidence
	for _, record := range doc.ParsedPDF.Records {
		b := p.blocks[record.Figure]
		if b == nil || record.Group != code+".seal" || p.scopes[record.Scope].Code != code {
			continue
		}
		mark, _ := p.field(record, "mark")
		name, _ := p.field(record, "text")
		if b.Image == nil || b.Image.Kind != "SEAL" || ref.Location != "" ||
			!slices.Contains([]string{"红色印章", "红章", "红色公章"}, mark) ||
			comparable(name) != comparable(unit.Name) {
			return nil
		}
		line := p.lines[b.ID]
		ref = doc.evidenceAt(line.Location, name)
		ref.Kind, ref.VisualRegionID, ref.PDFAnchor = "image", b.Image.AssetSHA256, line.PDFAnchor
	}
	if ref.Location == "" {
		return nil
	}
	check := initialSealSubcheck(doc)
	if check.Status == "issue_found" {
		return nil
	}
	check.Status, check.Message = "checked", "已定位红色印章，印文与备案单位一致"
	check.Evidence, check.target = []Evidence{ref}, ref
	return []AuditSubcheck{check}
}
