package material

import (
	"bytes"
	"context"
	"image/jpeg"
	"strconv"
	"strings"
	"unicode/utf8"

	"dbfilingreviewer/internal/dbfpclient"
	"dbfilingreviewer/internal/reportextract"
)

// trimBlankPDFPages 用途 在不改解析服务的前提下隔离空白页上的视觉幻觉字段。
// 参数 ctx 为审核任务上下文，pdf 为已授权原件，parsed 为已验源解析结果。
// 返回值 无；仅无结构、少量文字且渲染后几乎没有正文墨迹的 OPEN 页面会被清除。
func trimBlankPDFPages(ctx context.Context, pdf []byte, parsed *dbfpclient.Document) {
	if parsed == nil {
		return
	}
	sanitizeBlankPDFPages(parsed, func(page int) bool {
		picture, ok := reportextract.FilingPDFPageImage(ctx, bytes.NewReader(pdf), page)
		return ok && pdfPageLooksBlank(picture.Data)
	})
}

// sanitizeBlankPDFPages 用途 清除被判定为空白页的解析块、引用记录、页缺口并闭合该页。
// 参数 parsed 为解析文档，blank 返回该物理页是否只有印章或空白背景。
// 返回值 无。
func sanitizeBlankPDFPages(parsed *dbfpclient.Document, blank func(int) bool) {
	if parsed == nil || blank == nil {
		return
	}
	blocks := make(map[string]*dbfpclient.Block, len(parsed.Blocks))
	for i := range parsed.Blocks {
		blocks[parsed.Blocks[i].ID] = &parsed.Blocks[i]
	}
	removedBlocks := make(map[string]bool)
	removedRecords := make(map[string]bool)
	removedPages := make(map[int]bool)
	for i := range parsed.Pages {
		page := &parsed.Pages[i]
		if page.Coverage == "CLOSED" || len(page.Blocks) == 0 {
			continue
		}
		structural, texts, runes := false, 0, 0
		for _, id := range page.Blocks {
			block := blocks[id]
			if block == nil {
				continue
			}
			switch block.Type {
			case "TITLE", "HEADING", "CELL", "CAPTION":
				structural = true
			}
			if block.Type == "TEXT" || block.Type == "UNKNOWN" {
				if text := strings.TrimSpace(block.Text); text != "" {
					texts++
					runes += utf8.RuneCountInString(text)
				}
			}
		}
		if structural || texts == 0 || texts > 4 || runes > 80 || !blank(page.Page) {
			continue
		}
		removedPages[page.Page] = true
		for _, id := range page.Blocks {
			removedBlocks[id] = true
		}
		page.Blocks = nil
		page.Coverage = "CLOSED"
	}
	if len(removedPages) == 0 {
		return
	}
	remainingBlocks := make([]dbfpclient.Block, 0, len(parsed.Blocks))
	for _, block := range parsed.Blocks {
		if !removedBlocks[block.ID] {
			remainingBlocks = append(remainingBlocks, block)
		}
	}
	parsed.Blocks = remainingBlocks
	records := make([]dbfpclient.Record, 0, len(parsed.Records))
	for _, record := range parsed.Records {
		fields := make([]dbfpclient.Field, 0, len(record.Fields))
		for _, field := range record.Fields {
			if len(field.Reading.Evidence) == 0 {
				fields = append(fields, field)
				continue
			}
			kept := false
			for _, anchor := range field.Reading.Evidence {
				if !removedBlocks[anchor.Block] {
					kept = true
					break
				}
			}
			if kept {
				fields = append(fields, field)
			}
		}
		if len(fields) == 0 {
			removedRecords[record.ID] = true
			continue
		}
		record.Fields = fields
		records = append(records, record)
	}
	parsed.Records = records
	gaps := make([]dbfpclient.Gap, 0, len(parsed.Gaps))
	for _, gap := range parsed.Gaps {
		if removedBlocks[gap.Target] || removedRecords[gap.Target] {
			continue
		}
		if page, ok := strings.CutPrefix(gap.Target, "page:"); ok {
			if number, err := strconv.Atoi(page); err == nil && removedPages[number] {
				continue
			}
		}
		gaps = append(gaps, gap)
	}
	parsed.Gaps = gaps
}

// pdfPageLooksBlank 用途 以渲染图内非红色深色像素比例判断页面是否只有印章或空白背景。
// 参数 data 为有界 JPEG 页图。
// 返回值 页面可解码且深色正文像素不足万分之五时为真。
func pdfPageLooksBlank(data []byte) bool {
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return false
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width < 100 || height < 100 {
		return false
	}
	marginX, marginY := width/25, height/25
	total, ink := 0, 0
	for y := bounds.Min.Y + marginY; y < bounds.Max.Y-marginY; y++ {
		for x := bounds.Min.X + marginX; x < bounds.Max.X-marginX; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			red, green, blue := float64(r>>8), float64(g>>8), float64(b>>8)
			if red > 100 && red > 1.25*max(green, blue) && red-max(green, blue) > 40 {
				continue
			}
			luminance := 0.299*red + 0.587*green + 0.114*blue
			if luminance < 120 {
				ink++
			}
			total++
		}
	}
	return total > 0 && ink*2000 < total
}
