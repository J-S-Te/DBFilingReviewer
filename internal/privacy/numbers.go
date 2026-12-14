package privacy

import (
	"regexp"
	"strings"
)

const (
	identityDigit = `[0-9０-９]`
	identityGap   = `[\s\p{Zs}\x{200B}\x{FEFF}－‐‑–—-]*`
	identityUnit  = `(?:` + identityDigit + identityGap + `)`
	identityTail  = `[0-9０-９xXｘＸ]`
	identityYear  = `(?:[1１]` + identityGap + `[89８９]|[2２]` + identityGap + `[0０])`
	identityMonth = `(?:[0０]` + identityGap + `[1-9１-９]|[1１]` + identityGap + `[0-2０-２])`
	identityDay   = `(?:[0０]` + identityGap + `[1-9１-９]|[12１２]` + identityGap + identityDigit +
		`|[3３]` + identityGap + `[01０１])`
	identityMask = "【身份证号已脱敏】"
)

var identityWithLabel = regexp.MustCompile(`((?:公民身份号码|身份证(?:件)?(?:号码|编号|号)?)` +
	`[\s\p{Zs}:：为]*)(?:` + identityUnit + `{17}` + identityTail + `|` + identityUnit + `{14}` + identityDigit + `)`)

var unlabeledIdentity = regexp.MustCompile(identityUnit + `{6}` + identityYear + identityGap +
	identityUnit + `{9}` + identityTail + `|` + identityUnit + `{8}` + identityMonth + identityGap +
	identityDay + identityGap + identityUnit + `{2}` + identityDigit)

// MaskIdentityNumbers 用途 将文字中的身份证号码替换为固定标记并保留分行。
// 参数 text 为需脱敏的文字，可能包含全角数字、分隔符或跨行号码。
// 返回值 保留身份字段标签、原有分行及其他业务文字的脱敏片段。
func MaskIdentityNumbers(text string) string {
	text = identityWithLabel.ReplaceAllStringFunc(text, func(match string) string {
		valueStart := identityWithLabel.FindStringSubmatchIndex(match)[3]
		return match[:valueStart] + identityMask + strings.Repeat("\n", strings.Count(match[valueStart:], "\n"))
	})
	return unlabeledIdentity.ReplaceAllStringFunc(text, func(match string) string {
		return identityMask + strings.Repeat("\n", strings.Count(match, "\n"))
	})
}
