package filingaudit

import (
	"slices"
	"strings"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
)

// pdfVisualField 用途 为合成字段提供对应原件块和视觉任务。
// 参数 key 为字段名，raw 为实印值，id 为块标识，task 为空时表示文字层。
// 返回值 可定位到本件的单一确定读数。
func pdfVisualField(key, raw, id, task string) dbfpclient.Field {
	origin := "PDF_TEXT"
	if task != "" {
		origin = "VLM"
	}
	anchor := dbfpclient.Anchor{Block: id, Quote: raw, Origin: origin, Task: task}
	return dbfpclient.Field{Key: key, Reading: dbfpclient.Reading{
		State: "OK", Raw: &raw, Evidence: []dbfpclient.Anchor{anchor},
	}}
}

// TestPDFVisualTopology 用途 核验同图端点、无向倒序、图内注释和任务失败的边界。
// 参数 t 为合成拓扑与同报告原文的测试上下文。
// 返回值 无。
func TestPDFVisualTopology(t *testing.T) {
	for _, example := range []string{"topology", "annotation", "failed", "cross", "no-text",
		"connected", "contains", "on_network", "other_network", "wrong-id"} {
		parsed := projectionSample(t, "topology")
		switch example {
		case "annotation":
			parsed = projectionSample(t, "annotation")
		case "failed":
			parsed.Tasks[0].State = "FAILED"
		case "cross":
			parsed.Records[0].Figure = "other"
		case "wrong-id":
			parsed.Records[2].Fields[0].Link = "node1"
		case "connected", "contains", "on_network", "other_network":
			parsed.Records[2].Fields[3] = pdfVisualField("relation", example, "fig", "v")
		}
		const prose = "区域乙与入口甲相连。"
		parsed.Blocks = append(parsed.Blocks, dbfpclient.Block{
			ID: "body", Scope: "diagram", Type: "TEXT", Use: "CONTENT", Text: prose,
		})
		parsed.Pages[0].Blocks = append(parsed.Pages[0].Blocks, "body")
		doc := ProjectPDF(Document{Kind: report, AttachmentID: "a", FileName: "报告.pdf"}, parsed)
		sources := (&DeepSeek{productionSemantic: true}).semanticSources(doc, "case")
		if example == "no-text" {
			doc.Lines = doc.Lines[:2]
		}
		coverage := &Coverage{}
		items := pdfVisualChecks(semanticObject{documents: []Document{doc}}, sources, coverage)
		index := slices.IndexFunc(items, func(c AuditSubcheck) bool {
			return c.Key == "topology_visual_links" && c.Status == "checked"
		})
		if (index >= 0) != (example == "topology" || example == "connected") || len(coverage.Gaps) == 0 {
			t.Fatalf("%s 图示错误或局部回执关闭整图缺口 %+v", example, items)
		}
		if index >= 0 {
			refs := items[index].Evidence
			if len(refs) != 2 || refs[0].PDFAnchor.Page != 1 || refs[0].Location != doc.Lines[1].Location ||
				refs[0].VisualRegionID != parsed.Blocks[1].Image.AssetSHA256 || refs[1].Location != doc.Lines[2].Location {
				t.Fatal("图示或同报告原文定位错误")
			}
			if example == "connected" && strings.ContainsAny(refs[0].Quote, "→↔直") {
				t.Fatal("普通相连被升级为有向或直连关系")
			}
		}
	}
}

// pdfVisualForm 用途 构造同一表四含云平台实填及可定位证明的原件。
// 参数 t 为测试上下文，number 为图中编号。
// 返回值 含原件、平台三项和证明图片的合成回包。
func pdfVisualForm(t *testing.T, number string) *dbfpclient.Document {
	t.Helper()
	p := projectionSample(t, "conflict")
	p.Blocks = append(p.Blocks, dbfpclient.Block{ID: "customer", Scope: "tech",
		Type: "TEXT", Use: "CONTENT", Text: "示例平台 第三级 0001"})
	p.Pages[1].Blocks = append(p.Pages[1].Blocks, "customer")
	p.Records[0].Fields = []dbfpclient.Field{
		pdfVisualField("platform", "示例平台", "pic", "v"),
		pdfVisualField("level", "第三级", "pic", "v"),
		pdfVisualField("number", number, "pic", "v"),
	}
	p.Records = append(p.Records, dbfpclient.Record{ID: "fields", Scope: "tech",
		Group: "F4.customer", Fields: []dbfpclient.Field{
			pdfVisualField("platform", "示例平台", "customer", ""),
			pdfVisualField("level", "第三级", "customer", ""),
			pdfVisualField("number", "0001", "customer", ""),
		}})
	return p
}

// TestPDFVisualCertificate 用途 确认云平台证明逐项比较、编号脱敏和合订件隔离。
// 参数 t 为证明栏图片及表四原件的测试上下文。
// 返回值 无。
func TestPDFVisualCertificate(t *testing.T) {
	for _, number := range []string{"0001", "0002", "missing", "conflict", "split"} {
		parsed := pdfVisualForm(t, number)
		switch number {
		case "missing":
			parsed.Blocks[1].Image.Slot = "unknown"
		case "conflict":
			parsed.Records[0].Fields[2].Reading = dbfpclient.Reading{State: "CONFLICT"}
		}
		doc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "表.pdf"}, parsed)
		if number == "split" {
			doc.Lines = doc.Lines[:2]
		}
		coverage := &Coverage{}
		checks := pdfVisualChecks(semanticObject{documents: []Document{doc}}, nil, coverage)
		want := map[string]string{"0001": "checked", "0002": "issue_found"}[number]
		if want == "" {
			if len(coverage.Gaps) == 0 || slices.ContainsFunc(checks, func(c AuditSubcheck) bool {
				return c.Status == "checked" || c.Status == "issue_found"
			}) {
				t.Fatalf("%s 缺证时未保留待核 %+v", number, checks)
			}
			continue
		}
		if len(checks) != 1 || checks[0].Key != "cloud_certificate_content" || checks[0].Status != want ||
			len(checks[0].Evidence) < 2 || checks[0].Evidence[0].PDFAnchor.Page != 1 ||
			checks[0].Evidence[1].PDFAnchor.Page != 2 || len(certificateImageEvidence(doc, "cloud")) != 1 {
			t.Fatalf("%s 表四证明比对不完整 %+v", number, checks)
		}
		for _, ref := range checks[0].Evidence {
			if strings.Contains(ref.Quote, "0001") || strings.Contains(ref.Quote, "0002") {
				t.Fatal("编号进入证明引文")
			}
		}
	}
}

// TestPDFVisualSeal 用途 确认仅有匹配本单位的图内红印可进入用章回执。
// 参数 t 为印章、文字层和办件单位的测试上下文。
// 返回值 无。
func TestPDFVisualSeal(t *testing.T) {
	p := projectionSample(t, "topology")
	p.Scopes[0].Code = "F0"
	p.Blocks[1].Image.Kind = "SEAL"
	p.Records = []dbfpclient.Record{{ID: "seal", Group: "F0.seal", Scope: "diagram",
		Figure: "fig", Fields: []dbfpclient.Field{
			pdfVisualField("mark", "红色印章", "fig", "v"),
			pdfVisualField("text", "测试责任单位", "fig", "v"),
		}}}
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "封面.pdf"}, p)
	unit := Unit{Name: "测试责任单位"}
	checks := PlanLocalSealChecks([]Document{doc}, unit)
	if len(checks) != 1 || checks[0].Status != "checked" || len(checks[0].Evidence) != 1 ||
		checks[0].Evidence[0].PDFAnchor != (PDFEvidenceAnchor{Page: 1}) ||
		checks[0].Evidence[0].Location != doc.Lines[1].Location {
		t.Fatalf("印章位置或结果错误 %+v", checks)
	}
	p.Records[0].Fields[1] = pdfVisualField("text", "测试责任单位", "title", "")
	if len(PlanLocalSealChecks([]Document{doc}, unit)) != 0 {
		t.Fatal("文字层单位被用作印文")
	}
}

// TestPDFVisualStandaloneProof 用途 核验独立 PDF 证明可唯一对应 Word 表四，多个对象同平台时留待复核。
// 参数 t 为合成的跨格式材料测试上下文。
// 返回值 无。
func TestPDFVisualStandaloneProof(t *testing.T) {
	parsed := projectionSample(t, "proof")
	// Word 实填规则会跳过带“示例”字样的模板文字，改用无模板标记的合成名称。
	parsed.Blocks[0].Text = strings.ReplaceAll(parsed.Blocks[0].Text, "示例平台", "合成平台")
	parsed.Records[0].Fields[1] = pdfVisualField("platform", "合成平台", "text", "")
	proof := ProjectPDF(Document{Kind: "certificate", AttachmentID: "proof", FileName: "证明.pdf"}, parsed)
	doc := cloudCertificateSetFixture(t, "合成平台", "第三级", "0001")
	doc.AttachmentID = "form"
	ctx := WithPDFCertificates(t.Context(), []Document{doc, proof})
	coverage := &Coverage{}
	items := pdfIndependentCertificates(ctx, []Document{doc}, coverage)[doc.materialKey()]
	if len(items) != 1 || items[0].Status != "checked" || len(items[0].Evidence) < 2 ||
		items[0].Evidence[0].AttachmentID != "proof" || items[0].Evidence[0].Kind != "" ||
		items[0].Evidence[0].PDFAnchor.Page != 1 ||
		items[0].Evidence[len(items[0].Evidence)-1].AttachmentID != "form" {
		t.Fatalf("独立证明未绑定 Word 实填 %+v，缺口 %+v", items, coverage.Gaps)
	}
	other := doc
	other.AttachmentID = "other"
	if len(pdfIndependentCertificates(ctx, []Document{doc, other}, coverage)) != 0 || len(coverage.Gaps) == 0 {
		t.Fatal("跨对象复用了同一平台的证明")
	}
	parsed.Coverage = "OPEN"
	ctx = WithPDFCertificates(t.Context(), []Document{proof})
	coverage = &Coverage{}
	if len(pdfIndependentCertificates(ctx, []Document{doc}, coverage)) != 0 || len(coverage.Gaps) == 0 {
		t.Fatal("证明范围不完整时判定唯一配对")
	}
}

// TestPDFVisualPublication 用途 确认证明栏和图文差异在终态问题中仍指向原图及表四实填。
// 参数 t 为独立规则合并、定位和发布的测试上下文。
// 返回值 无。
func TestPDFVisualPublication(t *testing.T) {
	doc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "表.pdf"}, pdfVisualForm(t, "0002"))
	images := certificateImageEvidence(doc, "cloud")
	if len(images) != 1 || images[0].PDFAnchor.Page != 1 {
		t.Errorf("证明栏未保留图像物理页 %+v", images)
	}
	docs := []Document{doc}
	batch := BatchResult{Coverage: &Coverage{}}
	receipts := pdfVisualChecks(semanticObject{documents: docs}, nil, batch.Coverage)
	results := mergeTargetVisionReceipts(nil, batch.Coverage, receipts)
	results = EnforceEvidenceBoundResults(results)
	coverage := AuditCoverage(docs, batch, results, true)
	results = EnforceCoverageGapState(results, coverage)
	issues := PublishTerminalAuditIssues(results, coverage, docs)
	issues, _ = PublishEvidenceLocations(docs, results, coverage, issues)
	AttachWordEvidenceAnchors(docs, results, coverage, issues)
	for _, issue := range issues {
		if issue.RuleID != "filing_certificate" || issue.Field != "cloud_certificate_content" {
			continue
		}
		hasImage := slices.ContainsFunc(issue.Evidence, func(ref Evidence) bool {
			return ref.Kind == "image" && ref.PDFAnchor.Page == 1 && ref.Location == doc.Lines[1].Location
		})
		hasText := slices.ContainsFunc(issue.Evidence, func(ref Evidence) bool {
			return ref.Kind == "" && ref.PDFAnchor.Page == 2 && ref.Location == doc.Lines[3].Location
		})
		if hasImage && hasText {
			return
		}
	}
	t.Fatal("终态问题中未保留可定位的证明与表格双边证据")
}

// TestPDFVisualNumberRedaction 用途 确认无标题的 PDF 号码值格仅供本地比对，不进入语义提示。
// 参数 t 为两类平台字段及未加标签编号的测试上下文。
// 返回值 无。
func TestPDFVisualNumberRedaction(t *testing.T) {
	for _, group := range []string{"F4.customer", "F4.application", "R02.tech", "P0.certificate"} {
		parsed := pdfVisualForm(t, "0002")
		parsed.Records[2].Group = group
		parsed.Scopes[0].Code, _, _ = strings.Cut(group, ".")
		doc := ProjectPDF(Document{Kind: form, AttachmentID: "a", FileName: "表.pdf"}, parsed)
		sources := (&DeepSeek{productionSemantic: true}).semanticSources(doc, "case")
		var masked bool
		for _, source := range sources {
			if strings.Contains(source.Prompt.Text, "0001") {
				t.Fatalf("%s 号码明文进入语义来源", group)
			}
			masked = masked || strings.Contains(source.Prompt.Text, platformNumberMask)
		}
		if !masked || !strings.Contains(doc.Lines[3].PDFRawText, "0001") {
			t.Fatalf("%s 编号位置或原始字段丢失", group)
		}
	}
}
