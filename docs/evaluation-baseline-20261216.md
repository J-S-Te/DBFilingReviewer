# 备案审核效果基线（2026-12-16）

基线对象：DBFilingReviewer 本地 main `a2e6690`（其树与共同基线 `2b9fd6b` 相同；2026-12-16 01:29 +0800）。提交前已 rebase 到内网 main `c1d84f7`（v31），并在该基线上复验：离线结果逐项一致，模型复跑 4 通过 / 1 失败 / 0 未完成（case_02 的额外质量结论再次时有时无）、7/7 召回、1/1 建议关注、正样本误报 0、待核 22、平均 7.10 秒、60 次调用，待核分类仍为 technical 10 / material 7 / external 5。下表的“改待核前/后”对比取自在 `a2e6690` 树上的两次运行。
本文给的是**可复算的起点**，不是对真实业务准确率的宣称：本机没有找到脱敏真实备案样本，可用的只有主系统 `Ai_Agent/test` 的 5 个合成案（1 个正样本、4 个负样本，共 10 份 DOCX；5 案共用同一张合成拓扑图）。

## 口径

- 业务日期 `2026-12-10`，登记等级 2，沿用历史评测口径，便于与 12-10/12-14 的报告比较。
- **离线基线**：`scripts/benchmark` 的 `offline_production_local_rules`，只执行生产本地规则与发布链路，`model_status=not_run`。
- **模型基线**：`production_text_model`，DeepSeek-V4.1-Flash（兼容旧配置 `deepseek-flash` 经当前 `LoadModel` 要求改为全名），纯文本路径；语义 5 包 + 质量 7 窗，共 12 次/案、60 次/轮。用 `--allow-external` 显式授权，只发送五套合成 DOCX 的脱敏正文；未开图像/视觉。
- 评分：`expected.json` 的 `must_hit`（7 个明确缺陷 + 1 个建议关注）与 `expected_max_defects`；额外明确缺陷会判 failed 并计入结论级精确率的分母。
- **不包含**：平台排队、数据库落库、内网真实时延、人工复核采纳率。后两项当前数据不存在，不能填数。

复跑命令（从仓库根目录）：

```sh
go run ./scripts/benchmark --suite "$SYNTHETIC_SUITE" --as-of 2026-12-10 --filing-level 2
go run ./scripts/benchmark --suite "$SYNTHETIC_SUITE" --as-of 2026-12-10 --filing-level 2 \
  --model-config "$REVIEW_MODEL_CONFIG" --allow-external
```

`SYNTHETIC_SUITE` 在本次为 `/Users/yglf/GOPATH/src/Ai_Agent/test`；模型配置使用主系统本地配置中已有的密钥（未入库），临时配置仅将模型名改为 `DeepSeek-V4.1-Flash`。

## 结果

| 指标 | 离线本地规则 | 模型·改待核前（基线） | 模型·合并重复待核后 |
| --- | ---: | ---: | ---: |
| 通过/失败/未完成 | 4 / 0 / 1 | 4 / 1 / 0 | 5 / 0 / 0 |
| 明确缺陷召回 | 7/7 = 100% | 7/7 = 100% | 7/7 = 100% |
| 建议关注召回 | 1 项未评测（需模型） | 1/1 = 100% | 1/1 = 100% |
| 正样本明确缺陷误报 | 0/1 | 0/1 | 0/1 |
| 结论级精确率（命中 / 缺陷结论） | — | 7/8 = 87.5% | 7/7 = 100% |
| 待核卡 | 57 | 27（案均 5.4） | 22（案均 4.4） |
| 平均单案耗时 | 0.74 s（冷）/ 0.37 s（热） | 6.88 s | 6.95 s |
| 模型调用 / 成功 | 0 | 60 / 60 | 60 / 60 |
| Token（命中/未命中/输出） | — | 85,501 / 187,104 / 22,171 | 261,114 / 11,491 / 22,926 |
| 估算成本（高峰/空闲） | — | ¥0.555 / ¥0.278（¥0.111/案高峰） | ¥0.217 / ¥0.108 |

说明：

- 耗时是 `scripts/benchmark` 的本地单案墙钟时间，含解析、审核和发布，不含平台排队与落库；模型轮次里已包含真实 HTTP 调用。
- 成本按 DeepSeek 官方命中输入/未命中输入/输出 0.04/2/8 元每百万 Token（高峰）与 0.02/1/4（空闲）估算，未取得账单，不能当结算金额。两次量级的成本差异来自供应商提示缓存命中比例不同（命中 8.6 万 → 26.1 万 Token），**不是** 代码改得更快或省了一半。
- “改待核前”的额外明确缺陷是 case_02 的语义质量结论“定级准确性”：预约办理记录定为重要数据，但业务信息等级为第二级，与重要数据至少第三级不符。它是模型质量阶段在两次运行间**时有时无**的输出（后一次运行没有出现）；本次没有改缺陷判定逻辑，不应把 4/5→5/5 归因于待核合并。结论级精确率因此只能视作小样本算法占位。
- 本轮未测视觉：模型基线用纯文本路径，`topology_asset_count` 等图像项会保留待核；上线服务若授权图像会另计调用与成本。
- 提交前 rebase 到内网 main `c1d84f7`（v31）后的复验：离线逐项一致；模型复跑 4/1/0，召回、建议关注与待核数不变，平均 7.10 秒、60 次调用。可重复的结论是召回 7/7 与待核 27→22；5/5 还是 4/5 取决于 case_02 那条时有时无的语义质量结论。

## 待核基线（改前 27 条）

| 类别 | checkKey | 条数 | reviewKind |
| --- | --- | ---: | --- |
| 通用占位重复（每案 2 张同检查点卡中的 1 张） | filing_interconnection_consistency | 5 | technical |
| 互联口径具体待核 | filing_interconnection_consistency | 5 | technical |
| 模型提示：物理部署/网络管理责任 | report_physical_environment | 5 | material |
| 模型提示：影响客体 | business_impact_subject / service_impact_subject | 1 + 1 | material |
| 文本基线未带视觉 | topology_asset_count | 5 | technical |
| 评测未绑定单位名录 | filing_unit_name | 5 | external |

改后 22 条：technical 10、material 7、external 5。

## 限制（必须先说清）

1. **样本不是真实业务**。5 案全为合成材料、共用一张拓扑图，不能外推真实备案的准确率/召回率；“含正常卷”在当前数据里只有 1 个合成正样本。
2. **没有人工复核数据**，所以人工采纳率、自动结论被推翻比例无法计算。
3. **单次运行、模型有随机性**：case_02 的额外质量结论在两次运行间不同；建议报告未来固定模型版本、seed/参数与运行次数（如 3 次取区间），不能拿单次 100% 召回当 SLA。
4. **无准入/时延基线**：未跑真实平台队列、数据库和历史台账数据，也没有并发下的 p95。
5. 要建立“真实效果基线”，需要业务方按 `tests/FILING_AUDIT_EVALUATION.md` 导出脱敏真实样本 + 冻结标注（含正常卷），并至少在绑定单位名录的前提下运行。

## 私有产物

原始 JSON（含合成原文证据，按仓库约定不入 Git，位于被忽略的 workdir）：

- `scripts/benchmark/workdir/20261216-baseline/offline-before.json`
- `scripts/benchmark/workdir/20261216-baseline/model-before.json`
- `scripts/benchmark/workdir/20261216-baseline/model-after-noise.json`
- `scripts/benchmark/workdir/20261216-baseline/offline-after.json`

本机全量测试：`go test ./...` 通过（含新增测试）；语句覆盖率（改动前测）：filingaudit 89.4%、review 83.2%、material 63.1%、reportextract 69.4%、wordtext 75.3%、client 38.4%、api/v1 与 creditcode/geoarea/privacy 0%。
