package filingaudit

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"

	"dbfilingreviewer/internal/localwork"
)

const sealVisionPrompt = `你是备案材料审核的实体印章复核助手。只依据提供的页面图像判断是否盖有清晰的红色实体印章，并逐字抄录印章中的单位名称。不要根据文件名、常识或上下文推测印章内容；印章模糊、被裁切、不是红色实体章或无法确认印文时，readable 置为 false 且 seal_text 留空。只输出 JSON 对象，格式为：{"red_seal":true或false,"readable":true或false,"seal_text":"印文单位名称","reason":"不超过60字的依据"}。`

type sealVisionReceipt struct {
	RedSeal  bool   `json:"red_seal"`
	Readable bool   `json:"readable"`
	SealText string `json:"seal_text"`
	Reason   string `json:"reason"`
}

// sealVisionOutcome 保存已完成且通过格式校验的盖章识别结果，供重试和短期重复复核复用。
type sealVisionOutcome struct {
	receipt sealVisionReceipt
	digest  string
}

type sealVisionCache = localwork.Cache[string, sealVisionOutcome]

// newSealVisionCache 用途 为共享模型客户端建立有界的短期盖章回执缓存。
// 参数 无。
// 返回值 适用于同图跨请求复用的进程内缓存。
func newSealVisionCache() *sealVisionCache {
	return localwork.NewCache[string, sealVisionOutcome](64<<10, 64, 10*time.Minute)
}

// PlanVisionSealChecks 用途 对已获图像授权的 PDF 盖章页使用现有视觉通道做独立复核。
// 参数 ctx 为含图像授权的审核上下文，docs 为当前材料，client 为视觉模型，unit 为备案单位上下文。
// 返回值 仅在红章清晰且印文与备案单位一致时生成已核回执；模型不可用、模糊或分歧不生成回执。
func PlanVisionSealChecks(ctx context.Context, docs []Document, client *ModelClient, unit Unit) []AuditSubcheck {
	if client == nil || client.VisionDiagnostic() != "" || !TargetImagesAuthorized(ctx) || ctx.Err() != nil {
		return nil
	}
	expected := visionSealUnitName(docs, unit)
	if expected == "" {
		return nil
	}
	var checks []AuditSubcheck
	for _, doc := range docs {
		if doc.Kind != form && doc.Kind != report {
			continue
		}
		for _, image := range doc.SealImages {
			text, digest, ok := client.verifySealImage(ctx, image, expected)
			if !ok {
				continue
			}
			check := initialSealSubcheck(doc)
			if check.Status == "issue_found" {
				continue
			}
			ref := doc.evidenceAt(image.Location, text)
			ref.Kind = "image"
			ref.PDFAnchor = image.PDFAnchor
			ref.VisualRegionID = digest
			check.Status, check.Message = "checked", "已定位红色印章，印文与备案单位一致"
			check.target, check.Evidence = ref, []Evidence{ref}
			checks = append(checks, check)
			break
		}
	}
	return checks
}

// VisionSealChecks 用途 供审核管道通过可选视觉能力接口调用盖章复核，不扩大基础模型接口。
// 参数 ctx、docs、unit 与 PlanVisionSealChecks 相同。
// 返回值 通过独立视觉复核的盖章回执。
func (d *ModelClient) VisionSealChecks(ctx context.Context, docs []Document, unit Unit) []AuditSubcheck {
	return PlanVisionSealChecks(ctx, docs, d, unit)
}

// visionSealUnitName 用途 优先取备案表自称单位名称，没有表单时退回宿主提供的单位名称。
// 参数 docs 为材料，unit 为宿主提供的名录上下文。
// 返回值 用于比对印章印文的单位名称。
func visionSealUnitName(docs []Document, unit Unit) string {
	for _, doc := range docs {
		if doc.Kind != form {
			continue
		}
		for _, reading := range identityFieldReadings(doc, filingUnitNameSpec) {
			if name := strings.TrimSpace(reading.text); name != "" {
				return name
			}
		}
		for _, item := range collect([]Document{doc})[form]["unit"] {
			if name := strings.TrimSpace(item.text); name != "" {
				return name
			}
		}
	}
	return strings.TrimSpace(unit.Name)
}

// verifySealImage 用途 提交盖章页给现有视觉通道，并严格核对红章、可读性和印文单位。
// 参数 ctx 为审核上下文，image 为待核盖章页，expected 为备案单位名称。
// 返回值 匹配的印文、脱敏图像摘要及是否通过；任何失败都返回假并由原流程保持待核。
func (d *ModelClient) verifySealImage(ctx context.Context, image Image, expected string) (string, string, bool) {
	if d == nil || d.VisionDiagnostic() != "" || !TargetImagesAuthorized(ctx) || ctx.Err() != nil ||
		len(image.Data) == 0 || len(image.Data) > maxVisionImageBytes || strings.TrimSpace(expected) == "" {
		return "", "", false
	}
	load := func(ctx context.Context) (sealVisionOutcome, int, error) {
		redacted, err := d.sealVisualInput(ctx, image)
		if err != nil || len(redacted.Data) == 0 {
			return sealVisionOutcome{}, 0, modelUnavailable
		}
		parts := []visualContent{
			{Type: "text", Text: "请识别图像中的红色实体印章并逐字抄录印文单位名称。印章模糊、被裁切或不是红色实体章时 readable=false，seal_text 留空。"},
			{Type: "image_url", ImageURL: d.visualURL(redacted)},
		}
		wire, err := json.Marshal(completionInput{d.config.Model, d.reasoningForRules(ObservingImages, nil), d.config.MaxTokens,
			[]aiMessage{{"system", sealVisionPrompt}, {"user", parts}}, map[string]string{"type": "json_object"}})
		if err != nil {
			return sealVisionOutcome{}, 0, err
		}
		var receipt sealVisionReceipt
		callCtx := withUsageImage(withUsageStage(ctx, ObservingImages), image, "seal_vision")
		_, err = d.complete(callCtx, wire, func(raw []byte) (bool, error) {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.DisallowUnknownFields()
			var current sealVisionReceipt
			if err := decoder.Decode(&current); err != nil {
				return false, modelInvalid
			}
			if err := decoder.Decode(new(any)); err != io.EOF {
				return false, modelInvalid
			}
			receipt = current
			return false, nil
		})
		if err != nil {
			return sealVisionOutcome{}, 0, err
		}
		return sealVisionOutcome{receipt: receipt, digest: usageDigest(redacted.Data)}, 1, nil
	}
	key := strings.Join([]string{"seal-vision-v1", d.config.Model, d.config.VisionModel, d.endpoint, usageDigest(image.Data)}, "\x00")
	var outcome sealVisionOutcome
	var err error
	if d.sealReceipts != nil {
		outcome, err = d.sealReceipts.Compute(ctx, key, func() (sealVisionOutcome, int, error) {
			return load(ctx)
		})
	} else {
		outcome, _, err = load(ctx)
	}
	if err != nil {
		return "", "", false
	}
	text := strings.Join(strings.Fields(outcome.receipt.SealText), " ")
	if !outcome.receipt.RedSeal || !outcome.receipt.Readable || text == "" || comparable(text) != comparable(expected) {
		return "", "", false
	}
	return text, outcome.digest, true
}
