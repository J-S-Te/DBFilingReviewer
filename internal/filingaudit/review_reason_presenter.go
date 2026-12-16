package filingaudit

import "strings"

// internalModelHintPrefix 是模型回执内部的待核标记，只用于路由与聚合，不应原样进入审核问题正文。
// 该前缀在最终结论发布边界统一去除；各检查点不再自行清理文案。
const internalModelHintPrefix = "模型提示（待人工核对）："

// presentReviewReason 用途 在唯一发布出口生成面向审核人员的待核原因文本。
// 参数 reason 为已通过内部语义处理的原因。
// 返回值 去除内部模型提示前缀、统一首尾空白后的可读理由。
func presentReviewReason(reason string) string {
	return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(reason), internalModelHintPrefix))
}
