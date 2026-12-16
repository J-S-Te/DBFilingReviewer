# 待核噪音分类与收敛（2026-12-16）

对象：本地 main `a2e6690` 树上，5 案模型基线的 27 条 pending 结论（`reviewKind` 取结论字段）。提交前已 rebase 到内网 main `c1d84f7`（v31）复验：改后待核仍为 22（technical 10 / material 7 / external 5），模型轮次 4 通过 / 1 失败 / 0 未完成（case_02 的额外质量结论时有时无，与本次改动无关）。
上一轮 12-14 的 `保留待核.csv` 有 35 条，来自旧提交 `1b7d530` 的另一条平台调用链；本文件以当前 HEAD 重新跑出的 27 条为准。旧 35 条全部是 7 个外部资料类检查点 × 5 案（历史台账、区划、隶属、主管部门、单位类型、行业、拓扑数量），没有重复/占位类噪音；本轮重新分类发现了一类真正的重复占位（如下）。

## 分类结果（改前 27 条）

| 类型 | checkKey / 规则 | 条数 | 判断 | 处理 |
| --- | --- | ---: | --- | --- |
| 通用占位重复：同一规则+检查点既有“请核对原件是否明确记载本检查项所需内容。”的通用占位，又有具体待核 | filing_interconnection_consistency（business_description） | 5 → 0 | 真噪音：一句话看不出要查什么，且与具体卡重复 | **已合并**：证据并入具体卡，占位删除 |
| 互联口径具体待核：表二勾选互联、报告仅“访问跳转、不交换数据” | filing_interconnection_consistency | 5 | 证据不足（需人确认互联定义与对端） | 保留，不放松 |
| 模型提示：报告未写负责网络管理的单位/部门（R02） | report_physical_environment（assets） | 5 | 材料待核：模型认为缺项；需核对模板与原件 | 保留 |
| 模型提示：R08/R11 影响客体描述不充分 | business_impact_subject、service_impact_subject（protection_level） | 2（仅 case_01） | 模型保守提示，非明确缺陷 | 保留 |
| 文本基线不开视觉，无法核对设备数量 | topology_asset_count（assets） | 5 | 评测口径：纯文本模型基线不带图像 | 保留；需要另跑视觉基线 |
| 评测未绑定单位名录 | filing_unit_name（unit_information） | 5 | 外部待查：`DirectoryUnbound=true` 的合成评测 | 保留；生产绑定名录后再测 |

改前 reviewKind：technical 15 / material 7 / external 5；改后（22 条）：technical 10 / material 7 / external 5。
改后案均待核 4.4 条（5.4 → 4.4），没有删除任何一条需要材料或外部数据的待核。

## 代码改动

- 新增 `internal/filingaudit/conclusion_placeholder_pending.go`：`consolidatePlaceholderPending`。
  触发条件全部满足才合并：两条都是 pending、同 ruleId、同 checkKey；被合并的是四条“无具体事实”的通用回执占位原因之一（如“请核对原件是否明确记载本检查项所需内容。”）；同对象 owner 不冲突；该检查点只有一个非通用候选；没有事实类型冲突（`differentConclusionCardFacts`）。合并时把占位的证据与来源并入具体卡，随后删除占位。
- 在 `buildAuditConclusions` 的 `deduplicateConclusionsByCheckKey` 之后调用；不碰 defect/attention/pass、不改覆盖状态、不放宽证据门。
- 新增 `internal/filingaudit/conclusion_placeholder_pending_test.go`：合并保留双证据、单独占位不删、不同规则不合并、多个候选不擅自选一。
- 全量 `go test ./...` 通过。

## 前后对比（当前 HEAD，同一 5 案、同一模型参数、纯文本）

| 指标 | 改前 | 改后 |
| --- | ---: | ---: |
| 通过/失败/未完成 | 4 / 1 / 0 | 5 / 0 / 0 |
| 明确缺陷召回 | 7/7 | 7/7 |
| 建议关注召回 | 1/1 | 1/1 |
| 正样本明确缺陷误报 | 0 | 0 |
| pending 总数 | 27 | 22（−5，−18.5%） |
| 案均 pending | 5.4 | 4.4 |
| 结论级精确率 | 7/8（1 个额外质量缺陷） | 7/7 |
| 模型调用 | 60 | 60 |

注意：改前那 1 个 failed 来自 case_02 的语义质量额外缺陷；改后重跑时该条模型输出没有出现，属于模型随机性，**不是**本次占位合并导致的（合并只删 pending，不会把 defect 变没）。rebase 到内网 main `c1d84f7` 后再跑，该额外结论又出现（4/1/0），进一步说明它是模型波动。正式效果评测应多跑几次取区间/共识。

## 剩余 22 条怎么继续收敛

1. **外部数据**：生产接入时必须带上`unit`/名录（信用代码、区划、隶属、上级主管部门、历史对象、`historyComplete`）；本次评测没有这些数据，`filing_unit_name` 等 5 条是评测口径不是系统缺陷。
2. **视觉基线**：为 `topology_asset_count` 等 5 条补一轮带图像的授权模型评测；这是模型能力不是文本规则能收敛的。
3. **模板口径**：`report_physical_environment` 5 条与 case_01 的两条影响客体待核，需要审核规则负责人对照模板/原件确认是“真缺项”还是“模型偏保守”；在没有确认前不应删。
4. 改前 27 条里除已合并的 5 条外，未见可安全自动消除的重复；不建议用放宽引文校验或直接隐藏 pending 的方式追求数字。
