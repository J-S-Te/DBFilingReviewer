package material

import (
	"context"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/reportextract"
	"io"
	"strings"
)

const maxDocumentSize = 20 << 20
const maxPackageSize = 200 << 20

type Service struct{ attachmentDir, filingWordCache string }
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
	ctx = s.filingWordContext(ctx)
	var originals []filingaudit.Line
	read := func(ctx context.Context, doc filingaudit.Document, name string, source io.ReaderAt, size int64) (filingaudit.Document, error) {
		lines, err := model.ParsePreparedReviewMaterial(ctx, name, source, size, reportextract.FilingPDFText, reportextract.AttachFilingPDFBoxes)
		doc.Lines = lines
		originals = lines
		return doc, err
	}
	evidence := func(ctx context.Context, docs []filingaudit.Document, name string, source io.ReaderAt, size int64) {
		readFilingEvidence(ctx, docs, originals, name, source, size, model, nil)
	}
	if item.Kind == "filing_package" && strings.HasSuffix(strings.ToLower(item.FileName), ".zip") {
		return auditPackageContent(ctx, file, item, budget, remaining, read, evidence)
	}
	doc := filingaudit.Document{AttachmentID: item.ID, FileName: item.FileName, Kind: item.Kind}
	if item.Size <= 0 || item.Size > *budget || item.Size > maxDocumentSize {
		doc.UnreadableReason = "材料为空或超过本批读取字节上限"
		return []filingaudit.Document{doc}
	}
	*budget -= item.Size
	return readAuditSource(ctx, doc, item.FileName, file, item.Size, remaining, "原件正文无法解析", read, evidence)
}
