package filingaudit

import (
	"context"
	"slices"
	"strings"

	"dbfilingreviewer/internal/dbfpclient"
)

// projectPDFCertificateSlots 用途 按同张表四的图像 slot 绑定证明栏，区别已附图和已核实内容。
// 参数 doc 为尚未按对象拆分的 PDF 投影。
// 返回值 无，仅写入现有证明栏定位，不创建可发送的图像。
func projectPDFCertificateSlots(doc *Document) {
	if doc.ParsedPDF == nil || doc.Kind != form && doc.Kind != "filing_document" {
		return
	}
	p := indexPDFVisuals(*doc)
	for id, b := range p.blocks {
		if b.Image == nil || b.Image.Kind != "CERTIFICATE" || p.scopes[b.Scope].Code != "F4" {
			continue
		}
		slot := p.blocks[b.Image.Slot]
		if slot == nil || slot.Scope != b.Scope || !pdfContentBlock(slot) || p.lines[slot.ID].PDFUncertain {
			continue
		}
		if len(p.figures[id]) != 1 {
			continue
		}
		technology := map[string]string{
			"F4.cloudProof": "cloud", "F4.dataProof": "bigdata",
		}[p.figures[id][0].Group]
		if technology == "" || strings.Contains(slot.Text, "云平台") && technology != "cloud" ||
			strings.Contains(slot.Text, "大数据") && technology != "bigdata" {
			continue
		}
		p.lines[id].CertificateTechnology = technology
		p.lines[id].CertificateSlot = p.lines[slot.ID].Location
	}
}

// pdfCertificate 保留同一条记录的三项读数及脱敏依据，不跨记录拼凑。
type pdfCertificate struct {
	cloudCertificateExpected
	technology string
	scope      string
}

// certificate 用途 按一条记录读取可定位的平台名称、等级及编号。
// 参数 r 为表四实填、表四证明或独立证明记录。
// 返回值 同一记录的完整三项及其脱敏原件证据，缺项、错位或编号无效时为空。
func (p pdfVisualIndex) certificate(r dbfpclient.Record) (pdfCertificate, bool) {
	item := pdfCertificate{scope: r.Scope}
	for i, key := range []string{"platform", "level", "number"} {
		raw, field := p.field(r, key)
		if field == nil {
			return pdfCertificate{}, false
		}
		item.fields[i] = raw
		for _, anchor := range field.Reading.Evidence {
			line := p.lines[anchor.Block]
			ref := p.doc.evidenceAt(line.Location, maskPersonalData(raw))
			if key == "number" {
				ref.Quote = platformNumberMask
			}
			ref.PDFAnchor = line.PDFAnchor
			if r.Figure != "" {
				ref.Kind = "image"
				ref.VisualRegionID = p.blocks[r.Figure].Image.AssetSHA256
			}
			item.evidence = append(item.evidence, ref)
		}
	}
	item.fields[0] = comparable(item.fields[0])
	item.fields[1] = certificateProtectionLevel(item.fields[1])
	item.fields[2] = normalizedCertificateNumber(item.fields[2])
	return item, !slices.Contains(item.fields[:], "")
}

// platforms 用途 在本件表四读取云服务客户或大数据应用、资源的实际平台。
// 参数 无。
// 返回值 同记录可独立核验的实填平台；不从证明图反推表格值。
func (p pdfVisualIndex) platforms() []pdfCertificate {
	var entries []pdfCertificate
	for _, record := range p.doc.ParsedPDF.Records {
		if record.Figure != "" || record.Group != "F4.customer" && record.Group != "F4.application" {
			continue
		}
		if entry, ok := p.certificate(record); ok {
			entry.technology = "cloud"
			if record.Group == "F4.application" {
				entry.technology = "bigdata"
			}
			entries = append(entries, entry)
		}
	}
	return entries
}

// pdfProofCompare 用途 复用既有平台三项比较和近似名称待核规则，保留双方原件。
// 参数 job 为本次比对所属材料，proof 为本张证明读数，expected 为表四实填。
// 返回值 仅针对这一个平台的比对回执。
func pdfProofCompare(job targetVisionJob, proof, expected pdfCertificate) AuditSubcheck {
	title := "云平台备案证明内容"
	if expected.technology == "bigdata" {
		title = "大数据平台备案证明内容"
	}
	key := expected.technology + "_certificate_content"
	var quotes []string
	for _, ref := range proof.evidence {
		if !slices.Contains(quotes, ref.Quote) {
			quotes = append(quotes, ref.Quote)
		}
	}
	quote := strings.Join(quotes, " ")
	out := compareCertificateVisionFields(job, key, title, quote, proof.fields, expected.fields, expected.evidence)
	out.certificateReading = usageDigest([]byte(strings.Join(proof.fields[:], "\x00")))
	if job.doc.Kind == "certificate" {
		out.Evidence = slices.Concat(proof.evidence, out.Evidence[1:])
		out.target = out.Evidence[0]
		out.Message = strings.ReplaceAll(out.Message, "证明图", "独立备案证明")
		if out.finding.Kind != "" {
			out.finding.Evidence, out.finding.Text = out.Evidence, out.Message
		}
	}
	return out
}

// certificateCheck 用途 核对同表四同技术的证明栏与平台三项，拒绝借用其他栏的实填。
// 参数 b 为证明图块，platforms 为本材料已确认的各平台。
// 返回值 有唯一配对时返回比对回执，其余情况返回空回执。
func (p pdfVisualIndex) certificateCheck(b *dbfpclient.Block, platforms []pdfCertificate) AuditSubcheck {
	image := p.image(b, "filing_certificate")
	slot := p.blocks[b.Image.Slot]
	if slot == nil || slot.Scope != b.Scope || image.CertificateTechnology == "" ||
		p.lines[slot.ID].Location != p.lines[b.ID].CertificateSlot {
		return AuditSubcheck{}
	}
	records := p.figures[b.ID]
	if len(records) != 1 {
		return AuditSubcheck{}
	}
	proof, ok := p.certificate(records[0])
	if !ok {
		return AuditSubcheck{}
	}
	var entries []pdfCertificate
	for _, entry := range platforms {
		if entry.technology == image.CertificateTechnology && entry.scope == b.Scope {
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return AuditSubcheck{}
	}
	expected := entries[0]
	if len(entries) > 1 || p.scopes[b.Scope].Coverage != "CLOSED" {
		expected, ok = uniquePDFPlatform(entries, proof)
		if !ok {
			return AuditSubcheck{}
		}
	}
	return pdfProofCompare(targetVisionJob{doc: p.doc, image: image}, proof, expected)
}

// wordProofPlatforms 用途 从 Word 的物理表四复用云平台及大数据字段和适用性核验。
// 参数 doc 为与独立 PDF 证明同批的 Word 备案表。
// 返回值 字段与证据可用于比对的平台列表。
func wordProofPlatforms(doc Document) []pdfCertificate {
	var entries []pdfCertificate
	for _, table := range filingSubcheckTables(doc, 4) {
		cloud, applicable := compareCloudFormCells(doc, table.rows)
		if applicable {
			for _, entry := range cloud {
				entry.fields[0] = comparable(entry.fields[0])
				if len(entry.evidence) > 0 && !slices.Contains(entry.fields[:], "") {
					entries = append(entries, pdfCertificate{cloudCertificateExpected: entry, technology: "cloud"})
				}
			}
		}
		fields, refs, applicable := compareBigdataFormCells(doc, table.rows)
		if applicable && len(refs) > 0 && !slices.Contains(fields[:], "") {
			fields[0] = comparable(fields[0])
			entries = append(entries, pdfCertificate{
				cloudCertificateExpected: cloudCertificateExpected{fields, refs}, technology: "bigdata"})
		}
	}
	return entries
}

type pdfCertificateKey struct{}

type pdfStandaloneProof struct {
	identity Document
	proof    pdfCertificate
}

// WithPDFCertificates 用途 只保留独立证明的本机比对字段和定位，让原文与模型输入隔离。
// 参数 ctx 为本案上下文，docs 为分离独立证明前的原件列表。
// 返回值 带独立证明的审核上下文，无此证明时沿用原上下文。
func WithPDFCertificates(ctx context.Context, docs []Document) context.Context {
	var proofs []pdfStandaloneProof
	for _, doc := range docs {
		if doc.Kind != "certificate" || doc.ParsedPDF == nil {
			continue
		}
		p := indexPDFVisuals(doc)
		identity := Document{Kind: doc.Kind, FileName: doc.FileName,
			AttachmentID: doc.AttachmentID, ScopeID: doc.ScopeID}
		if !completePDFRange(doc) {
			proofs = append(proofs, pdfStandaloneProof{identity: identity})
			continue
		}
		before := len(proofs)
		for _, record := range doc.ParsedPDF.Records {
			if record.Group != "P0.certificate" || p.scopes[record.Scope].Code != "P0" {
				continue
			}
			proof, ok := p.certificate(record)
			if !ok {
				proof = pdfCertificate{}
			}
			proofs = append(proofs, pdfStandaloneProof{identity, proof})
		}
		if before == len(proofs) {
			proofs = append(proofs, pdfStandaloneProof{identity: identity})
		}
	}
	if len(proofs) == 0 {
		return ctx
	}
	return context.WithValue(ctx, pdfCertificateKey{}, proofs)
}

// pdfIndependentCertificates 用途 在全批内按平台名或编号去歧义，独立证明正文不进入模型。
// 参数 ctx 为本案上下文，docs 为全批主材料，coverage 为无法归属或读数不完整时的待核台账。
// 返回值 以唯一匹配的备案表身份索引的本地证明回执。
func pdfIndependentCertificates(ctx context.Context, docs []Document, coverage *Coverage) map[materialKey][]AuditSubcheck {
	proofs, _ := ctx.Value(pdfCertificateKey{}).([]pdfStandaloneProof)
	if len(proofs) == 0 {
		return nil
	}
	var platforms []pdfCertificate
	complete := true
	for _, doc := range docs {
		if doc.Kind != form {
			continue
		}
		if doc.ParsedPDF != nil {
			complete = complete && completePDFRange(doc)
			platforms = append(platforms, indexPDFVisuals(doc).platforms()...)
		} else {
			platforms = append(platforms, wordProofPlatforms(doc)...)
		}
	}
	out := make(map[materialKey][]AuditSubcheck)
	for _, item := range proofs {
		proof := item.proof
		entry, unique := uniquePDFPlatform(platforms, proof)
		if !complete || !unique || len(proof.evidence) == 0 {
			coverage.AddKind(GapKindFieldUnverified, item.identity, "",
				"独立备案证明无法唯一对应表四平台，请核对平台名称、等级及备案编号。")
			continue
		}
		job := targetVisionJob{doc: item.identity,
			image: Image{Location: proof.evidence[0].Location, RuleID: "filing_certificate"}}
		key := entry.evidence[0].materialKey()
		out[key] = append(out[key], pdfProofCompare(job, proof, entry))
	}
	return out
}

// pdfCertificateHandled 用途 避免为本对象已有实际证明回执的字段重复要求读图。
// 参数 key 为证明内容检查点，checks 为已隔离到本对象的本地核验回执。
// 返回值 已有正式比对或可定位的具体待核时为真。
func pdfCertificateHandled(key string, checks []AuditSubcheck) bool {
	return slices.ContainsFunc(checks, func(check AuditSubcheck) bool {
		return check.RuleID == "filing_certificate" && check.Key == key && len(check.Evidence) >= 2
	})
}

// uniquePDFPlatform 用途 阻止多个对象、多个平台或互相矛盾的字段指向不同对象。
// 参数 entries 为同批表四平台，proof 为一份独立证明。
// 返回值 唯一对应的平台及其是否可确认。
func uniquePDFPlatform(entries []pdfCertificate, proof pdfCertificate) (pdfCertificate, bool) {
	var matched pdfCertificate
	for _, entry := range entries {
		if entry.fields[0] != proof.fields[0] && entry.fields[2] != proof.fields[2] {
			continue
		}
		if matched.technology != "" {
			return pdfCertificate{}, false
		}
		matched = entry
	}
	return matched, matched.technology != ""
}
