package material

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"dbfilingreviewer/internal/filingaudit"
)

const filingPackagePDF = "%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n"

// TestAuditPackageDetectsOptionalReviewMaterials 用途 验证按名称或正文识别辅助材料。
// 参数 t 为含辅助附件和无关附件的合成归档与测试上下文。
// 返回值 无。
func TestAuditPackageDetectsOptionalReviewMaterials(t *testing.T) {
	data := buildFilingPackage(t,
		filingPackageFixtureMember{"备案表.pdf", filingPackagePDF},
		filingPackageFixtureMember{"定级报告.pdf", filingPackagePDF},
		filingPackageFixtureMember{"专家意见表.pdf", filingPackagePDF},
		filingPackageFixtureMember{"附件A.pdf", filingPackagePDF},
		filingPackageFixtureMember{"其他说明.txt", "普通说明"},
		filingPackageFixtureMember{"其它证明.pdf", filingPackagePDF},
	)
	archive, err := os.CreateTemp(t.TempDir(), "audit-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if _, err := archive.Write(data); err != nil {
		t.Fatal(err)
	}
	var parsed []string
	budget := int64(maxAuditInputBytes)
	docs := auditPackageContent(t.Context(), archive, Attachment{FileName: "材料.zip", Size: int64(len(data))},
		&budget, maxAuditDocuments, func(_ context.Context, doc filingaudit.Document, name string,
			_ io.ReaderAt, _ int64,
		) (filingaudit.Document, error) {
			parsed = append(parsed, name)
			if name == "附件A.pdf" {
				doc.Lines = []filingaudit.Line{{Text: "附件 2：备案授权书"}}
			}
			if name == "其它证明.pdf" {
				doc.Lines = []filingaudit.Line{{Text: "其他用途的说明，正文提到专家意见表。"}}
			}
			return doc, nil
		}, nil)
	if len(docs) != 4 || !reflect.DeepEqual(parsed[:2], []string{"备案表.pdf", "定级报告.pdf"}) {
		t.Fatalf("主材料应优先且只有相关辅助材料进入预审：%+v，读取 %v", docs, parsed)
	}
	if docs[2].Kind != "expert_opinion" || docs[3].Kind != "authorization_letter" {
		t.Fatalf("未检出两个辅助分支：%+v", docs)
	}
}

// TestAuditPackageKeepsUnclassifiedUnreadableDocument 用途 验证无法识别的附件仍有覆盖记录。
// 参数 t 为只含合成文档的归档及测试上下文。
// 返回值 无。
func TestAuditPackageKeepsUnclassifiedUnreadableDocument(t *testing.T) {
	contents := buildFilingPackage(t,
		filingPackageFixtureMember{"备案表.pdf", filingPackagePDF},
		filingPackageFixtureMember{"定级报告.pdf", filingPackagePDF},
		filingPackageFixtureMember{"附件A.pdf", filingPackagePDF},
		filingPackageFixtureMember{"附件B.pdf", filingPackagePDF},
		filingPackageFixtureMember{"其他说明.txt", "普通说明"},
	)
	archive, err := os.CreateTemp(t.TempDir(), "audit-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if _, err := archive.Write(contents); err != nil {
		t.Fatal(err)
	}
	budget := int64(maxAuditInputBytes)
	docs := auditPackageContent(t.Context(), archive,
		Attachment{ID: "package", FileName: "材料.zip", Size: int64(len(contents))},
		&budget, 3, func(_ context.Context, doc filingaudit.Document, name string,
			_ io.ReaderAt, _ int64,
		) (filingaudit.Document, error) {
			if name == "附件B.pdf" {
				t.Fatal("超过读取件数的文档不能继续解析")
			}
			if name == "附件A.pdf" {
				return doc, errors.New("synthetic document reader failure")
			}
			return doc, nil
		}, nil)
	if len(docs) != 4 {
		t.Fatalf("两份辅助附件均应记为覆盖缺口：%+v", docs)
	}
	for _, doc := range docs[2:] {
		if doc.AttachmentID != "package" || doc.Kind != "" || doc.UnreadableReason == "" ||
			!strings.HasPrefix(doc.FileName, "材料.zip / 附件") {
			t.Fatalf("应保留父附件、归档成员和待识别原因：%+v", doc)
		}
	}
}

// TestAuditSupplementalAliasesRequireRelevantTitles 用途 验证有业务辨识度的别名及普通说明。
// 参数 t 为包含常见别名和反例的测试上下文。
// 返回值 无。
func TestAuditSupplementalAliasesRequireRelevantTitles(t *testing.T) {
	for title, want := range map[string]string{
		"网络安全等级保护定级评审专家意见": filingaudit.ExpertOpinion,
		"备案授权书":   filingaudit.AuthorizationLetter,
		"业务申请授权书": "",
		"法律专家意见":  "",
	} {
		if got := supplementalKind(title); got != want {
			t.Errorf("%q 分类为 %q，预期 %q", title, got, want)
		}
	}
}

type filingPackageFixtureMember struct {
	name, body string
}

// buildFilingPackage 用途 生成不压缩的测试 ZIP，以便构造可定位的成员损坏。
// 参数 t 为测试上下文，members 为成员名及内容。
// 返回值 测试归档字节。
func buildFilingPackage(t *testing.T, members ...filingPackageFixtureMember) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for _, item := range members {
		member, err := writer.CreateHeader(&zip.FileHeader{Name: item.name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write([]byte(item.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}
