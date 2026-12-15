package review

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
)

// TestPlatformUploadLimits 用途 保留平台允许的工作簿与大归档，普通接口仍按原契约拒绝。
// 参数 t 指定合成表单及尺寸边界。
// 返回值 无，错误放开旧接口或单文档和总量限制失效时失败。
func TestPlatformUploadLimits(t *testing.T) {
	for _, path := range []string{v1.AuditPath, v1.HistoryPath, v1.PreparePath} {
		req := syntheticRequest(t, strings.Repeat("x", 32), "")
		req.URL.Path = path
		req.Header.Set("Accept", v1.StreamType)
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		f := req.MultipartForm.File["form"][0]
		f.Filename = "材料.xlsx"
		if _, err := manifest(req); err == nil {
			t.Fatal("普通客户端不能扩展工作簿类型")
		}
		req.Header.Set("X-Reviewer-Platform", "v1")
		if _, err := manifest(req); err != nil {
			t.Errorf("平台工作簿被拒绝 %s %v", path, err)
		}
		f.Size = v1.MaxDocumentBytes + 1
		if _, err := manifest(req); err == nil {
			t.Fatal("工作簿超过单件上限")
		}
		f.Filename = "归档.zip"
		f.Size = 200<<20 - req.MultipartForm.File["report"][0].Size
		metadata := req.MultipartForm.Value["manifest"]
		metadata[0] = strings.Replace(metadata[0], "filing_form", "filing_package", 1)
		if _, err := manifest(req); err != nil {
			t.Errorf("合法大归档被拒绝 %s %v", path, err)
		}
		f.Size++
		if _, err := manifest(req); err == nil {
			t.Fatal("归档超过平台上限")
		}
		f.Size--
		req.Header.Del("X-Reviewer-Platform")
		if _, err := manifest(req); err == nil {
			t.Fatal("普通客户端放宽了传输限制")
		}
	}
}

type overrunReader struct {
	*material.Service
	reads int
}

// Read 用途 模拟解析器读满 32 份材料后留下超额范围。
// 参数 ctx 控制取消，item 与 file 为上传原件，model 为模型，remaining 和 budget 为解析限额。
// 返回值 已读取的合成材料和未执行的缺口。
func (reader *overrunReader) Read(ctx context.Context, item material.Attachment, file io.ReaderAt, model *filingaudit.ModelClient, remaining int, budget *int64) []filingaudit.Document {
	reader.reads++
	parts := make([]filingaudit.Document, remaining+1)
	for i := range remaining {
		parts[i] = filingaudit.Document{AttachmentID: item.ID, Kind: "filing_form", Lines: []filingaudit.Line{{Text: "已核正文"}}}
	}
	parts[remaining].UnreadableReason = "归档成员超过本批读取数量或字节上限"
	return parts
}

// TestPlatformKeepsReadableParts 用途 超额未读成员不抹掉可核材料。
// 参数 t 为平台上传及受限解析测试上下文。
// 返回值 无，缺口丢失、整批失败或继续读取超额材料时失败。
func TestPlatformKeepsReadableParts(t *testing.T) {
	req := syntheticRequest(t, strings.Repeat("x", 32), "")
	req.Header.Set("Accept", v1.StreamType)
	req.Header.Set("X-Reviewer-Platform", "v1")
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	in, err := manifest(req)
	if err != nil {
		t.Fatal(err)
	}
	reader := &overrunReader{}
	docs, err := readFiles(t.Context(), req, in, reader, nil)
	if err != nil || reader.reads != 1 || len(docs) != maxFiles+1 || docs[maxFiles].UnreadableReason == "" || len(docs[maxFiles-1].Lines) != 1 {
		t.Fatalf("未保留 32 件已读材料和合并缺口 %d %d %v", reader.reads, len(docs), err)
	}
	out := audit(t.Context(), in, docs, nil, nil)
	if !slices.ContainsFunc(out.Coverage.Gaps, func(gap filingaudit.CoverageGap) bool {
		return strings.Contains(gap.Reason, "读取上限")
	}) {
		t.Fatal("终态漏掉未读范围")
	}
}

// TestPlatformWorkbookIsParsedLocally 用途 本地解析真实工作表行号并在无模型授权时保留异常已核结果。
// 参数 t 为本机合成工作簿、读取器及模型调用探针。
// 返回值 无，丢失行号、模型越权或异常回执包含额外用量时失败。
func TestPlatformWorkbookIsParsedLocally(t *testing.T) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("manifest", `{"attachments":[{"id":"sheet","kind":"filing_form"}]}`); err != nil {
		t.Fatal(err)
	}
	field, err := form.CreateFormFile("sheet", "备案表.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	book := zip.NewWriter(field)
	sheet, err := book.Create("xl/worksheets/sheet1.xml")
	if err != nil {
		t.Fatal(err)
	}
	const xml = `<worksheet><sheetData><row r="7"><c t="inlineStr"><is><t>合成备案表</t></is></c></row></sheetData></worksheet>`
	if _, err := io.WriteString(sheet, xml); err != nil {
		t.Fatal(err)
	}
	if err := book.Close(); err != nil {
		t.Fatal(err)
	}
	if err := form.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", v1.AuditPath, &body)
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("X-Reviewer-Platform", "v1")
	req.Header.Set("Accept", v1.StreamType)
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	in, err := manifest(req)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := material.New("")
	if err != nil {
		t.Fatal(err)
	}
	docs, err := readFiles(t.Context(), req, in, reader, nil)
	if err != nil || len(docs) != 1 || len(docs[0].Lines) != 1 || docs[0].Lines[0].Location != "工作表 1 第 7 行" || docs[0].Lines[0].Text != "合成备案表" {
		t.Fatalf("工作簿未保留原文和物理行 %v", err)
	}
	model := &wireModel{}
	out := audit(t.Context(), in, docs, model, nil)
	partial := salvageReviewAfterPanic(out).Retained
	if out.Mode != "local" || model.assess != 0 || partial == nil || partial.Mode != "partial" || partial.Calls != 0 ||
		len(partial.Usage) > 0 || partial.IndustryType != "" || partial.Coverage.Status != "partial" {
		t.Fatal("无权审核时发起模型调用或异常回执越界")
	}
}
