package material

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/filingpolicy"
	"dbfilingreviewer/internal/wordtext"
)

const maxAuditDocuments, maxAuditInputBytes = 32, 80 << 20

// AuditDocumentReader 读取备案材料的正文和证据，并保留原件的归属与名称。
type AuditDocumentReader func(context.Context, filingaudit.Document, string, io.ReaderAt, int64) (
	filingaudit.Document, error,
)

// AuditEvidenceReader 在原件仍可读时，为同一来源已分类的审核范围补充证据。
type AuditEvidenceReader func(context.Context, []filingaudit.Document, string, io.ReaderAt, int64)

// readAuditSource 用途 解析一次原件，在原来的内容流上给已确定归属的材料取证。
// 参数 ctx、doc、name、source、size、remaining、parseFailure、read、evidence 为任务、
// 原件信息、实际文件名、内容流、大小、可用件数、解析失败说明、解析及取证函数。
// 返回值 已识别的范围或有具体覆盖原因的记录。
func readAuditSource(ctx context.Context, doc filingaudit.Document, name string, source io.ReaderAt,
	size int64, remaining int, parseFailure string, read AuditDocumentReader, evidence AuditEvidenceReader,
) []filingaudit.Document {
	parsed := doc
	var err error
	canReadEvidence := true
	if strings.EqualFold(path.Ext(name), ".doc") {
		var cleanup func()
		source, size, cleanup, _, err = openFilingWord(ctx, name, source, size, false)
		if err == nil {
			defer cleanup()
			name = strings.TrimSuffix(name, path.Ext(name)) + ".docx"
		} else {
			canReadEvidence = false
			if errors.Is(err, wordtext.ErrDOCConverterUnavailable) {
				parseFailure = "旧版 DOC 缺少 LibreOffice Writer，待人工核对原件正文"
			}
		}
	}
	if err == nil {
		parsed, err = read(ctx, doc, name, source, size)
	}
	parsed.AttachmentID, parsed.FileName, parsed.Kind = doc.AttachmentID, doc.FileName, doc.Kind
	parsed.ScopeID = doc.ScopeID
	if parsed.PDFReceipt != nil {
		if parsed.ParsedPDF == nil {
			return []filingaudit.Document{parsed}
		}
		// 已验源的 PDF 仅使用同一回包取证，不能再次按本地页号提取图像。
		return routeParsedPDF(parsed, remaining)
	}
	if err != nil {
		parsed.Lines = nil
		parsed.UnreadableReason = parseFailure
	}
	var docs []filingaudit.Document
	if doc.Kind == filingpolicy.DirectDocumentKind {
		docs = routeDirectAuditDocument(parsed, remaining)
	} else if err != nil {
		docs = retainedAuditDocument(parsed)
	} else {
		docs = retainedAuditDocument(classifyAuditDocument(parsed))
	}
	if canReadEvidence && evidence != nil && len(docs) != 0 && ctx.Err() == nil &&
		docs[0].Kind != "" && docs[0].Kind != filingpolicy.DirectDocumentKind {
		evidence(ctx, docs, name, source, size)
	}
	return docs
}

// classifyAuditDocument 用途 从正文标题识别候选附件并保留空白原件的覆盖缺口。
// 参数 doc 为已读取的独立上传或归档成员。
// 返回值 包含材料类别或无法判断类别原因的文档。
func classifyAuditDocument(doc filingaudit.Document) filingaudit.Document {
	if doc.Kind == "" {
		doc.Kind = supplementalHeadingKind(doc.Lines)
		if !slices.ContainsFunc(doc.Lines, func(line filingaudit.Line) bool {
			return strings.TrimSpace(line.Text) != ""
		}) {
			doc.UnreadableReason = "辅助附件没有可读取正文，材料类别待核实"
		}
	}
	return doc
}

// retainedAuditDocument 用途 保留识别成功或仍需人工确定范围的材料。
// 参数 doc 为已读取或具有具体读取缺口的附件。
// 返回值 可进入预审或覆盖记录的一项，已读且无关的材料返回空。
func retainedAuditDocument(doc filingaudit.Document) []filingaudit.Document {
	if doc.Kind == "" && doc.UnreadableReason == "" {
		if !hasOfficialFilingTitle(doc.Lines) {
			return nil
		}
		doc.UnreadableReason = "材料类别无法识别，未纳入内容审核"
	}
	return []filingaudit.Document{doc}
}

// filingOfficialTitles 是 2025 版正式模板的标题，只用于判断无法分类的文稿是否仍应按备案主材料登记缺口。
var filingOfficialTitles = []string{"网络安全等级保护定级报告", "网络安全等级保护备案表"}

// hasOfficialFilingTitle 用途 判断文稿是否带有正式备案模板标题，避免从正文语义猜测材料类别。
// 参数 lines 为原件正文。
// 返回值 前 12 个非空、标题样式的段落与正式模板标题一致时为真。
func hasOfficialFilingTitle(lines []filingaudit.Line) bool {
	checked := 0
	for _, line := range lines {
		text := strings.TrimSpace(line.Text)
		if text == "" {
			continue
		}
		compact := strings.Join(strings.Fields(text), "")
		if utf8.RuneCountInString(compact) <= 72 && !strings.ContainsAny(compact, "。；：:、，,《》【】") {
			for _, title := range filingOfficialTitles {
				if compact == title || strings.HasSuffix(compact, title) || strings.HasPrefix(compact, title) {
					return true
				}
			}
		}
		checked++
		if checked == 12 {
			break
		}
	}
	return false
}

// auditPackageContent 用途为按安全归档规则读取备案包成员并记录覆盖缺口。
// 参数 ctx、file、item、budget、remaining、read、evidence 为任务、归档、附件、限额、解析及取证。
// 返回值 保留外层附件标识及成员名的正文集合，或材料包未能读取的原因。
func auditPackageContent(ctx context.Context, file io.ReaderAt, item Attachment,
	budget *int64, remaining int, read AuditDocumentReader, evidence AuditEvidenceReader,
) []filingaudit.Document {
	archive, err := zip.NewReader(file, item.Size)
	if err != nil {
		return unreadableAuditPackage(item, "备案材料包无法打开")
	}
	members, err := filingPackageMembers(archive, maxPackageSize)
	if err != nil {
		return unreadableAuditPackage(item, "备案材料包的归档成员无法安全读取")
	}
	required, err := requiredFilingPackageFiles(members)
	if err != nil {
		return unreadableAuditPackage(item, "备案材料包无法定位本批所需的主材料")
	}
	var result []filingaudit.Document
	ordered := []*zip.File{required[filingPackageForm], required[filingPackageReport]}
	for _, member := range members {
		if filingaudit.IsSupplementalMaterial(auditMaterialKind("", member.Name)) {
			ordered = append(ordered, member)
		}
	}
	for _, member := range members {
		if auditMaterialKind("", member.Name) == "" && auditDocumentFormat(member.Name) &&
			!filingPackageMetadata(member.Name) {
			ordered = append(ordered, member)
		}
	}
	positions := make(map[*zip.File]int, len(archive.File))
	for i, member := range archive.File {
		positions[member] = i + 1
	}
	for _, member := range ordered {
		if ctx.Err() != nil {
			break
		}
		if len(result) >= remaining || *budget <= 0 {
			result = append(result, filingaudit.Document{AttachmentID: item.ID,
				FileName: item.FileName + " / " + member.Name, Kind: auditMaterialKind("", member.Name),
				UnreadableReason: "归档成员超过本批读取数量或字节上限"})
			continue
		}
		result = append(result, readAuditMember(ctx, member, positions[member], item, budget, read, evidence)...)
	}
	return result
}

// unreadableAuditPackage 记录无法枚举或校验的备案包及其原件标识。
// 参数 item 为上传的备案材料包，reason 为无法读取的具体原因。
// 返回值 与原附件关联的覆盖缺口。
func unreadableAuditPackage(item Attachment, reason string) []filingaudit.Document {
	return []filingaudit.Document{{AttachmentID: item.ID, FileName: item.FileName,
		Kind: item.Kind, UnreadableReason: reason}}
}

// readAuditMember 用途为限量读取单个归档成员并记录读取失败的原因。
// 参数 ctx、member、position、item 为任务、成员、原始归档序号和外层附件。
// 参数 budget、read、evidence 为读取余量、解析及取证。
// 返回值 保留材料标识和可读取内容的文档，无法解析时仅返回标识。
func readAuditMember(ctx context.Context, member *zip.File, position int, item Attachment, budget *int64,
	read AuditDocumentReader, evidence AuditEvidenceReader,
) []filingaudit.Document {
	doc := filingaudit.Document{AttachmentID: item.ID, FileName: item.FileName + " / " + member.Name,
		Kind: auditMaterialKind("", member.Name)}
	if !auditDocumentFormat(member.Name) {
		doc.UnreadableReason = "归档成员的格式暂不可解析"
		return []filingaudit.Document{doc}
	}
	size := member.UncompressedSize64
	if size == 0 || size > maxDocumentSize || size > uint64(*budget) {
		doc.UnreadableReason = "归档成员为空或超过读取字节上限"
		return []filingaudit.Document{doc}
	}
	*budget -= int64(size)
	var content bytes.Buffer
	if err := readFilingPackageMember(member, &content); err != nil {
		doc.UnreadableReason = "归档成员无法读取"
		return []filingaudit.Document{doc}
	}
	if _, ok := ctx.Value(pdfPermissionKey{}).(pdfPermission); ok {
		doc.PDFMemberID = "member-" + strconv.Itoa(position)
	}
	return readAuditSource(ctx, doc, member.Name, bytes.NewReader(content.Bytes()), int64(content.Len()),
		1, "归档成员的正文无法解析", read, evidence)
}

// auditMaterialKind 依据已登记类别和常见正式材料名称组织同类证据。
// 参数 kind、name 为保存的材料类别和用于显示的原件名。
// 返回值 预审使用的材料类别。
func auditMaterialKind(kind, name string) string {
	switch kind {
	case "filing_form", "classification_report", "filing_package",
		filingpolicy.DirectDocumentKind, filingaudit.ExpertOpinion, filingaudit.AuthorizationLetter:
		return kind
	}
	return materialTitleKind(name)
}

var supplementalTitlePrefix = regexp.MustCompile(
	`^附件[\t 　]*[0-9一二三四五六七八九十]+[\t 　]*[.．_、：:－-][\t 　]*`,
)
var supplementalTitleSuffix = regexp.MustCompile(`(?i)(?:\s*[（(][0-9]+[）)]|[_ .-]*(?:修订|签章|扫描|正式|盖章|签字)(?:版|件)?)$`)

// supplementalKind 按实际标题或有辨识度的文件名识别两个辅助材料类别。
// 参数 title 为单独标题或不含扩展名的文件名。
// 返回值 识别出的辅助材料类别，普通说明返回空。
func supplementalKind(title string) string {
	switch kind := materialTitleKind(title); kind {
	case filingaudit.ExpertOpinion, filingaudit.AuthorizationLetter:
		return kind
	}
	return ""
}

// supplementalHeadingKind 检查目录之前的独立标题，允许通用文件名的附件进入预审。
// 参数 lines 为在本地解析出的实际正文。
// 返回值 识别出的辅助材料类别，未读到明确标题时为空。
func supplementalHeadingKind(lines []filingaudit.Line) string {
	checked := 0
	for _, line := range lines {
		title := strings.TrimSpace(line.Text)
		if title == "" {
			continue
		}
		if directAuditContentsTitle(strings.Join(strings.Fields(title), "")) {
			break
		}
		title = supplementalTitlePrefix.ReplaceAllString(title, "")
		if !strings.ContainsAny(title, "。；：:、") && len([]rune(title)) <= 72 {
			if kind := supplementalKind(title); kind != "" {
				return kind
			}
		}
		checked++
		if checked == 8 {
			break
		}
	}
	return ""
}

// auditDocumentFormat 确认附件能使用既有有界正文解析器。
// 参数 name 为备案附件或归档成员文件名。
// 返回值 支持本地提取正文时为真。
func auditDocumentFormat(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".doc", ".docx", ".pdf", ".xlsx":
		return true
	}
	return false
}

// auditMaterialPriority 保证直接上传的主材料早于辅助材料使用解析限额。
// 参数 kind 为已识别的材料类别。
// 返回值 越小越先读取。
func auditMaterialPriority(kind string) int {
	switch kind {
	case "filing_form", "classification_report", "filing_package":
		return 0
	case filingpolicy.DirectDocumentKind:
		return 1
	case filingaudit.ExpertOpinion, filingaudit.AuthorizationLetter:
		return 2
	}
	return 3
}
