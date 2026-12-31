package material

import (
	"context"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/reportextract"
	"io"
	"slices"
	"strings"
)

const maxDocumentSize = 20 << 20
const maxPackageSize = 200 << 20

type Service struct {
	attachmentDir, filingWordCache string
	pdf                            *pdfProcessor
}
type Attachment struct {
	ID, FileName, Kind string
	Size               int64
}

// New 用途 在私有工作目录启用旧文档转档缓存，空目录表示禁用持久化。
// 参数 dir 为服务独占的本地目录。
// 返回值 材料处理器和初始化错误。
func New(dir string) (*Service, error) {
	s := &Service{attachmentDir: dir}
	if dir != "" {
		return s, s.EnableFilingWordCache()
	}
	return s, nil
}

// Read 用途 按实际材料归属解析单份附件或安全展开备案包，再提取证据。
// 参数 ctx 控制时限，item 为宿主附件，file 为原始内容，model 仅在已授权识图时提供，remaining 为剩余件数，budget 为剩余解压字节。
// 返回值 带原始附件标识、定位锚点和不可读原因的材料。
func (s *Service) Read(ctx context.Context, item Attachment, file io.ReaderAt, model *filingaudit.ModelClient, remaining int, budget *int64) []filingaudit.Document {
	return s.read(ctx, item, file, model, remaining, budget, true)
}

// ReadText 用途 只预读正文与坐标，避免历史台账取证和预读触发图像处理。
// 参数 ctx 为读取上下文，item 与 file 标识原件及其内容，remaining 和 budget 限制数量、字节。
// 返回值 主辅材料的解析结果及原件不可读原因。
func (s *Service) ReadText(ctx context.Context, item Attachment, file io.ReaderAt, remaining int, budget *int64) []filingaudit.Document {
	return s.read(ctx, item, file, nil, remaining, budget, false)
}

// read 用途 为主审和本地取证共用正文提取和解包逻辑。
// 参数 ctx 控制时限，item 和 file 提供元数据和内容，model 为可选图像模型。
// 参数 remaining 与 budget 限制数量和字节数，withEvidence 控制是否提取额外证据。
// 返回值 文档及未能读取的原因。
func (s *Service) read(ctx context.Context, item Attachment, file io.ReaderAt, model *filingaudit.ModelClient,
	remaining int, budget *int64, withEvidence bool,
) []filingaudit.Document {
	ctx = s.filingWordContext(ctx)
	var originals []filingaudit.Line
	read := func(ctx context.Context, doc filingaudit.Document, name string, source io.ReaderAt, size int64) (filingaudit.Document, error) {
		if withEvidence && shouldParsePDF(ctx, doc, name, item.Kind) {
			return s.readPDF(ctx, doc, source, size, model), nil
		}
		lines, err := model.ParsePreparedReviewMaterial(ctx, name, source, size, reportextract.FilingPDFText, reportextract.AttachFilingPDFBoxes)
		doc.Lines = lines
		originals = lines
		return doc, err
	}
	var evidence AuditEvidenceReader
	if withEvidence {
		evidence = func(ctx context.Context, docs []filingaudit.Document, name string, source io.ReaderAt, size int64) {
			readFilingEvidence(ctx, docs, originals, name, source, size, model, nil)
		}
	}
	return readAuditAttachment(ctx, item, file, remaining, budget, read, evidence)
}

// readAuditAttachment 用途 在同一原件和剩余预算下完成正文解析及后续取证。
// 参数 ctx 控制取消，item 标识原件，file 为内容，remaining 和 budget 限制件数及字节数。
// 参数 read 和 evidence 分别提取正文、定位证据。
// 返回值 识别出的主辅材料、归档成员及具体未读原因。
func readAuditAttachment(ctx context.Context, item Attachment, file io.ReaderAt, remaining int,
	budget *int64, read AuditDocumentReader, evidence AuditEvidenceReader,
) []filingaudit.Document {
	if item.Kind == "filing_package" && strings.HasSuffix(strings.ToLower(item.FileName), ".zip") {
		return auditPackageContent(ctx, file, item, budget, remaining, read, evidence)
	}
	doc := filingaudit.Document{AttachmentID: item.ID, FileName: item.FileName, Kind: auditMaterialKind(item.Kind, item.FileName)}
	if item.Size <= 0 || item.Size > *budget || item.Size > maxDocumentSize {
		doc.UnreadableReason = "材料为空或超过本批读取字节上限"
		return []filingaudit.Document{doc}
	}
	*budget -= item.Size
	return readAuditSource(ctx, doc, item.FileName, file, item.Size, remaining, "原件正文无法解析", read, evidence)
}

// SortForAudit 用途 优先为主材料分配本批读取预算，同类材料保留上传顺序。
// 参数 items 为宿主清单和真实上传文件名组成的附件列表。
// 返回值 无，原地稳定排序。
func SortForAudit(items []Attachment) {
	slices.SortStableFunc(items, func(a, b Attachment) int {
		return auditMaterialPriority(auditMaterialKind(a.Kind, a.FileName)) -
			auditMaterialPriority(auditMaterialKind(b.Kind, b.FileName))
	})
}
