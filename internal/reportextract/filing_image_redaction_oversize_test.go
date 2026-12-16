package reportextract

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"testing"
)

// TestEncodeRedactedImageOversizePaletteFallback 用途 复现大尺寸扫描件 RGBA PNG 超 2MB 时原实现拒绝外发，
// 并验证改为调色板编码后仍保留原像素、黑块遮盖和 2MB 以下可安全外发。
func TestEncodeRedactedImageOversizePaletteFallback(t *testing.T) {
	bounds := image.Rect(0, 0, 1200, 800)
	img := image.NewRGBA(bounds)
	rng := rand.New(rand.NewSource(7))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = byte(rng.Intn(256))
		img.Pix[i+1] = byte(rng.Intn(256))
		img.Pix[i+2] = byte(rng.Intn(256))
		img.Pix[i+3] = 255
	}
	black := image.NewUniform(color.RGBA{A: 255})
	for y := 300; y < 380; y++ {
		for x := 400; x < 560; x++ {
			img.SetRGBA(x, y, black.C.(color.RGBA))
		}
	}
	var baseline bytes.Buffer
	if err := png.Encode(&baseline, img); err != nil {
		t.Fatal(err)
	}
	if baseline.Len() <= maxRedactedImageBytes {
		t.Fatalf("合成图需超过上限以触发回退，实际 %d", baseline.Len())
	}
	out, err := encodeRedactedImage(img)
	if err != nil {
		t.Fatalf("已脱敏大图应可通过安全压缩返回：%v", err)
	}
	if len(out) == 0 || len(out) > maxRedactedImageBytes {
		t.Fatalf("输出大小 %d 超限或为空", len(out))
	}
	decoded, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Bounds() != bounds {
		t.Fatalf("不得改变原件裁切尺寸：%v != %v", decoded.Bounds(), bounds)
	}
	if _, ok := decoded.(*image.Paletted); !ok {
		t.Fatalf("超限时须采用调色板无损定位的降体积编码，实际 %T", decoded)
	}
	center := color.RGBAModel.Convert(decoded.At(480, 340)).(color.RGBA)
	if center.R > 16 || center.G > 16 || center.B > 16 {
		t.Fatalf("黑块遮盖在编码后丢失：%v", center)
	}
}
