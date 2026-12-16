# 跨章复核响应无法解析与格式补审（2026-12-16）

## 现场

批次 `473a9e32-cad7-4166-a1f5-7fff8107aea4`（备案 `8655ab5c-ae50-43aa-8a88-3e916127a03f`）：

- 状态 succeeded，但 completedWithGaps=true，32 张终审卡片：明确缺陷 2、建议关注 4、待核实 26（材料待核 23、外部待查 2、技术未完成 1）。
- 上一轮的语义包 D 格式错误已恢复：A–E 五包 validation 全部 valid，protection_level checked；fallbackReason 为“自动补审后仍有技术缺项，已保留有效结论。”，resumeEligible=true，resumeWaitDurationMs=47,940。
- 查看原因只剩：`业务信息等级与最终结论、系统服务等级与最终结论 · 跨章复核响应无法解析。`
- `relationTotal=10 / relationChecked=6 / relationPending=2`，另有 2 组未完成（business_grade R09→R14、service_grade R13→R14）；`relationRetryable=true`。
- stage-detail：4 次 comprehensive 请求（首次 3619/1323，后续 3 次均 1895/240），outcome=success 但 validation 为空（complete 时未传 validate）。调用正文未留存，无法确认原始坏点。
- 根因：`comprehensive_relations.go` 的 `relationWindow.verify` 直接 `json.Unmarshal(raw, &reply)`，不清洗代码围栏/裸引号，也不把解析失败登记为可补审的 failure；错误只写成一句限制。平台只能整轮自动重试，重复得到同样结果。

## 修复

1. 新增 `decodeRelationReply`：先 `compactReplyJSON`（去 BOM、Markdown 围栏），语法错误时 `repairCompactStrings` 修复字符串内裸引号/控制字符，再尝试从正文首个 `{` 起用 `json.Decoder` 取对象。`relationWindow.verify` 改用该解码器。
2. 解析失败写出脱敏分类（JSON 语法错误 / 字段 xxx 类型不符 / 不是可用的 JSON 回执），并把该窗口全部关系登记为格式 failure；`retryCitations` 在同轮预算内按现有机制最多补审一次。
3. `requestRelationWindow` 给 `d.complete` 传验证回调，解析失败时 `usage.Validation=invalid`、`Usage.Trace.ValidationReason` 记录固定分类（如“JSON 语法错误”），不再显示为 success 且 validation 为空。
4. 重试提示补充“只返回可解析 JSON 对象，顶层仅含 reviews 数组，不要代码围栏或解释文字”。

## 验证

- `TestComprehensiveRelations/fenced`：Markdown 围栏 JSON 能正常验收。
- `TestRelationMalformedReplyRetriedOnce`：非 JSON 回包同轮只补审一次（2 次请求），保留 relationRetryable 与限制，不把缺口当通过，并记录 invalid / “JSON 语法错误”。
- `TestDecodeRelationReplyFenced`：围栏空回执可解码，reviews 类型不符会报错。
- go build/vet/test 全量通过；hostcontract 输出不变；platformsync 通过。

注：本批仍需要对新版本再发起一次预审验证；新版本会清洗关系回包，若模型仍输出无法解析的 JSON，会在同轮纠正一次并把脱敏原因显示在限制里。
