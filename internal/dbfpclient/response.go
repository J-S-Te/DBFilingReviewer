package dbfpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"
)

type rejection struct {
	Contract    string `json:"contract"`
	Status      string `json:"status"`
	Code        string `json:"code"`
	Message     string `json:"message"`
	Source      Source `json:"source"`
	Page        int    `json:"page"`
	Origin      string `json:"origin"`
	Quote       string `json:"quote"`
	AssetSHA256 string `json:"assetSha256,omitempty"`
	OCR         *Task  `json:"ocr,omitempty"`
}

// 用途 只向主审交付身份、授权、版本和取证链均已核对的文档或驳回回执。
// 参数 ctx 为办件上下文，in 为请求，digest 为原件摘要，job 为作业号，status 为状态码，raw 为正文。
// 返回值 通过验源的结果，异常时返回空结果及校验或上下文错误。
func (c Client) decode(
	ctx context.Context, in Input, digest, job string, status int, raw []byte,
) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !jobID.MatchString(job) || !in.valid() || !digestPattern.MatchString(digest) {
		return Result{}, errInvalid
	}
	if status == http.StatusUnprocessableEntity {
		var r rejection
		valid := decodeExact(ctx, raw, &r) && r.valid(in, digest)
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if !valid {
			return Result{}, errInvalid
		}
		return Result{Job: job, Rejected: true, Page: r.Page, Quote: r.Quote, Raw: raw}, nil
	}

	var d Document
	ok := status == http.StatusOK && decodeExact(ctx, raw, &d) &&
		d.Contract == "dbfp-document-v1" &&
		slices.Contains([]string{"1.0.0", "1.1.0", "1.2.0"}, d.Version) &&
		d.Source.matches(in, digest, false) && d.validEnvelope(in)
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{}, errInvalid
	}
	return Result{Job: job, Version: d.Version, Coverage: d.Coverage, Document: &d, Raw: raw}, nil
}

// 用途 防止其他附件、归档成员或原件的响应进入本次审核。
// 参数 in 为请求来源，digest 为请求摘要，rejected 表示是否按驳回契约校验空成员。
// 返回值 附件、成员、摘要及页数符合约定时为真。
func (s Source) matches(in Input, digest string, rejected bool) bool {
	if s.AttachmentID != in.AttachmentID || s.SHA256 != digest || s.PageCount < 1 {
		return false
	}
	if in.MemberID == "" && !rejected {
		return s.MemberID == nil
	}
	return s.MemberID != nil && *s.MemberID == in.MemberID
}

// 用途 只有明确的复选框异常、原句和来源均可信时才允许提示重新导出。
// 参数 in 为请求来源和授权，digest 为原件摘要。
// 返回值 回执满足特殊驳回条件时为真。
func (r rejection) valid(in Input, digest string) bool {
	if r.Contract != "dbfp-rejection-v1" || r.Status != "REJECTED" || r.Code != "ZERO_CHECKBOX" ||
		!r.Source.matches(in, digest, true) || r.Page < 1 || r.Page > r.Source.PageCount ||
		strings.TrimSpace(r.Quote) == "" || strings.TrimSpace(r.Message) == "" ||
		r.AssetSHA256 != "" && !digestPattern.MatchString(r.AssetSHA256) {
		return false
	}
	if r.OCR != nil {
		task, ok := r.OCR.index(in, r.Source.PageCount)
		if !ok || task.kind != "OCR" {
			return false
		}
		if r.Origin == "OCR" && (task.state != "SUCCEEDED" || !task.pages[r.Page]) {
			return false
		}
	}
	return r.Origin == "PDF_TEXT" || r.Origin == "OCR" && in.AllowOCR
}

// 用途 补齐标准库 JSON 解码对重复键、大小写别名、必填空值和缺失字段的宽松处理。
// 参数 ctx 为办件上下文，raw 为原始回包，dst 为带有协议 JSON 标签的结构体指针。
// 返回值 正文可解码且与类型定义精确匹配时为真。
func decodeExact(ctx context.Context, raw []byte, dst any) bool {
	if !utf8.Valid(raw) || json.Unmarshal(raw, dst) != nil {
		return false
	}
	return exactValue(ctx, json.NewDecoder(bytes.NewReader(raw)), reflect.ValueOf(dst))
}

// 用途 以已解码结构的标签为准逐层核对输入，避免维护第二份字段清单。
// 参数 ctx 为办件上下文，dec 遍历原始 JSON，v 为对应的已解码值。
// 返回值 本层键集、空值与所有子层均符合字段声明时为真。
func exactValue(ctx context.Context, dec *json.Decoder, v reflect.Value) bool {
	if !v.IsValid() || ctx.Err() != nil {
		return false
	}
	token, err := dec.Token()
	if err != nil || token == nil {
		// 非可选的空指针只有来源 memberId 和范围 objectId，其他 null 均不合法。
		return err == nil && v.Kind() == reflect.Pointer && v.IsNil()
	}
	if v.Kind() == reflect.Pointer {
		v = v.Elem()
	}
	var closeToken json.Delim
	switch token {
	case json.Delim('{'):
		closeToken = '}'
		expected := jsonFields(v)
		for dec.More() {
			key, err := dec.Token()
			name, ok := key.(string)
			if err != nil || !ok || !exactValue(ctx, dec, expected[name]) {
				return false
			}
			delete(expected, name)
		}
		if len(expected) != 0 {
			return false
		}
	case json.Delim('['):
		closeToken = ']'
		for i := 0; i < v.Len(); i++ {
			if !dec.More() || !exactValue(ctx, dec, v.Index(i)) {
				return false
			}
		}
	default:
		return true
	}
	token, err = dec.Token()
	return err == nil && token == closeToken
}

// 用途 枚举当前对象应当实际出现的键，省略未提供的可选字段。
// 参数 v 为协议结构体或原件文字转录映射。
// 返回值 准确区分大小写的键与已解码值。
func jsonFields(v reflect.Value) map[string]reflect.Value {
	fields := make(map[string]reflect.Value)
	if v.Kind() == reflect.Map {
		iter := v.MapRange()
		for iter.Next() {
			fields[iter.Key().String()] = iter.Value()
		}
		return fields
	}
	for i := 0; i < v.NumField(); i++ {
		name, opts, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		if opts != "omitempty" || !v.Field(i).IsZero() {
			fields[name] = v.Field(i)
		}
	}
	return fields
}
