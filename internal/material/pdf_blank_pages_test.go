package material

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"dbfilingreviewer/internal/dbfpclient"
)

// TestSanitizeBlankPDFPages 用途 验证空白页上的少量幻觉文字、记录和页缺口会被隔离，
// 有表格结构或仍有其他页证据的记录不会被误删。
// 参数 t 为测试上下文。
// 返回值 无。
func TestSanitizeBlankPDFPages(t *testing.T) {
	read := func(block, quote string) dbfpclient.Reading {
		return dbfpclient.Reading{State: "OK", Raw: &quote,
			Evidence: []dbfpclient.Anchor{{Block: block, Origin: "PDF_TEXT", Quote: quote}}}
	}
	parsed := &dbfpclient.Document{
		Pages: []dbfpclient.Page{
			{Page: 1, Coverage: "CLOSED", Blocks: []string{"b1"}},
			{Page: 2, Coverage: "OPEN", Blocks: []string{"b2", "b3", "b4"}},
			{Page: 3, Coverage: "OPEN", Blocks: []string{"b5", "b6"}},
		},
		Blocks: []dbfpclient.Block{
			{ID: "b1", Type: "TITLE", Use: "CONTENT", Text: "真实标题"},
			{ID: "b2", Type: "TEXT", Use: "CONTENT", Text: "幻觉文字"},
			{ID: "b3", Type: "UNKNOWN", Use: "CONTENT", Text: "幻觉"},
			{ID: "b4", Type: "IMAGE", Use: "CONTENT"},
			{ID: "b5", Type: "CELL", Use: "CONTENT", Text: "真实表格"},
			{ID: "b6", Type: "TEXT", Use: "CONTENT", Text: "短"},
		},
		Records: []dbfpclient.Record{
			{ID: "r1", Group: "F1.01", Fields: []dbfpclient.Field{{Key: "name", Reading: read("b1", "真实标题")}}},
			{ID: "r2", Group: "F1.02", Fields: []dbfpclient.Field{{Key: "name", Reading: read("b2", "幻觉文字")}}},
			{ID: "r3", Group: "F1.03", Fields: []dbfpclient.Field{
				{Key: "name", Reading: read("b1", "真实标题")},
				{Key: "other", Reading: read("b2", "幻觉文字")},
			}},
		},
		Gaps: []dbfpclient.Gap{
			{Target: "page:2", Reason: "AMBIGUOUS", Detail: "空白页"},
			{Target: "b2", Reason: "UNBOUND", Detail: "幻觉"},
			{Target: "r2", Reason: "UNREADABLE", Detail: "幻觉"},
			{Target: "b1", Reason: "UNCOVERED", Detail: "保留"},
		},
	}
	sanitizeBlankPDFPages(parsed, func(page int) bool { return page == 2 || page == 3 })
	if parsed.Pages[1].Coverage != "CLOSED" || len(parsed.Pages[1].Blocks) != 0 {
		t.Fatalf("空白页未闭合或仍保留块: %+v", parsed.Pages[1])
	}
	if parsed.Pages[2].Coverage != "OPEN" || len(parsed.Pages[2].Blocks) != 2 {
		t.Fatalf("有表格结构的页面被误删: %+v", parsed.Pages[2])
	}
	ids := make(map[string]bool)
	for _, block := range parsed.Blocks {
		ids[block.ID] = true
	}
	if !ids["b1"] || ids["b2"] || ids["b3"] || ids["b4"] || !ids["b5"] || !ids["b6"] {
		t.Fatalf("块清理范围错误: %v", ids)
	}
	records := make(map[string]dbfpclient.Record)
	for _, record := range parsed.Records {
		records[record.ID] = record
	}
	if _, ok := records["r2"]; ok {
		t.Fatal("只引用幻觉块的记录未删除")
	}
	if record, ok := records["r3"]; !ok || len(record.Fields) != 1 || record.Fields[0].Key != "name" {
		t.Fatalf("跨页记录未保留真实字段: %+v", record)
	}
	for _, gap := range parsed.Gaps {
		if gap.Target == "page:2" || gap.Target == "b2" || gap.Target == "r2" {
			t.Fatalf("空白页相关缺口未清理: %+v", gap)
		}
	}
}

// TestPDFPageLooksBlank 用途 验证印章红像素不算正文墨迹，实际黑色正文不会被判空白。
// 参数 t 为测试上下文。
// 返回值 无。
func TestPDFPageLooksBlank(t *testing.T) {
	encode := func(paint func(*image.RGBA)) []byte {
		canvas := image.NewRGBA(image.Rect(0, 0, 200, 200))
		for y := 0; y < 200; y++ {
			for x := 0; x < 200; x++ {
				canvas.Set(x, y, color.White)
			}
		}
		paint(canvas)
		var out bytes.Buffer
		if err := jpeg.Encode(&out, canvas, nil); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	redOnly := encode(func(img *image.RGBA) {
		for y := 50; y < 150; y++ {
			for x := 50; x < 150; x++ {
				img.Set(x, y, color.RGBA{R: 255, A: 255})
			}
		}
	})
	if !pdfPageLooksBlank(redOnly) {
		t.Fatal("只有红章像素的页面应判为空白正文")
	}
	withText := encode(func(img *image.RGBA) {
		for y := 50; y < 70; y++ {
			for x := 50; x < 70; x++ {
				img.Set(x, y, color.Black)
			}
		}
	})
	if pdfPageLooksBlank(withText) {
		t.Fatal("存在正文墨迹的页面被判为空白")
	}
	if pdfPageLooksBlank([]byte("not an image")) {
		t.Fatal("无法解码的页图应保持保守，不判空白")
	}
}
