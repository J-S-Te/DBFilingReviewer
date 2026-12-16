# P3 真实批次脱敏 golden replay（2026-12-16）

## 已落地

- 新增 internal/filingaudit/testdata/golden_batch_04874ec7.json：
  - 来源为 2026-12-16 18:00 左右批次 04874ec7-fc94-4ed9-ae91-ee2952f488f9 的结构化脱敏摘要，只保留最终卡片类型、标题、检查点、原因摘要和计数；
  - 不包含当事人、证件号、原件引文、附件流和访问凭据。
  - 预期：16 张结论、明确缺陷 2、建议关注 3、待核实 11；其中 material 9、external 2、technical 0；质量意见 3 条。
- 新增 internal/filingaudit/golden_batch_replay_test.go（TestGoldenBatch04874Replay）：
  - 回放 golden fixture，调用 ValidateReviewIssueLedger 检查无残留可归纳重复、质量卡与质量意见一致、technical 不能无 gap；
  - 校验缺陷/关注/待核及 pending 去向计数；
  - 验证 P2 的 form_report_classification_date 在前一批为“技术未完成”后，当前口径已归为 material。
- 新增 internal/filingaudit/testdata/golden_batch_a8772fdd.json（2026-12-16 17:41 批次的结构化脱敏摘要，记录是源级质量归并前有 4 条质量意见），新增 TestGoldenBatchA8772fddReplay：验证 mergeQualityFindings 将 4 条归并为 3 条且保留两处证据，同时回放 16 张结论和相同状态计数。
- go test -run TestGoldenBatch -v ./internal/filingaudit 两个批次回放均通过；完整 test/race 仍通过。

## 当前边界与下一步

本次 golden 是真实批次的**结构化脱敏决策快照**，不是完整模型原始回包回放：不调用模型，也不保存原文。它能防止已发现的状态/去重/计数回归，不能单独度量误报率、漏报率或模型随机性。下一步需要：

1. 再加入至少两个历史批次脱敏快照（可包括 a8772fdd 等），覆盖质量合并前后的口径；
2. 将 golden 回放纳入 CI 固定 job，失败即阻断 PR；
3. 用需求方确认后的标注样本建立误报/漏报清单，统计并要求指标；
4. 任何新增检查点先登记预期状态及原因码，再纳入对应 golden 或测试。
## 增补：2dd855d4 成功批次完整结论快照（2026-12-16 22:28）

- 新增 golden_batch_2dd855d4.json（来自后台权限回归修复后实际完成的批次 2dd855d4-bbc9-465e-892c-3754eed64d1d）：保留 16 个完整结论对象（姓名替换为甲乙丙）和 3 条质量意见，覆盖 reviewKind、scopeKey、证据和规则编号。
- TestGoldenBatch2dd855d4Replay 断言：defect 2、attention 3、pending 11（material 9、external 2、technical 0）、质量意见 3，且 ValidateReviewIssueLedger 无违反。
- 这个基线同时锁定：不再把“表与报告的定级时间”误报 technical；标题改为 canonical checkpoint 标题；无重复主管人员缺陷。
- 三个 golden 已覆盖质量归并前、归并后、后台权限回归修复后三个关键状态。完整前端/后端测试见相应 PR。
