# 复杂度治理记录（2026-12-16）

## 一、提示词/规则文本抽离 Go 常量

**做什么**：把 29 个 ≥100 字符的提示词/规则文本常量（共 99,393 字节）从 Go 源码移到 `internal/filingaudit/prompts/*.txt`，源码原位改为 `//go:embed prompts/<name>.txt` + `var <name> string`，变量名和所在文件、先后次序不变（保证 `hostcontract` 的投影顺序不变）。较小（<100 字符）的常量是正则、表头短语等，不是提示词正文，本次不动。

抽出的包括：`classificationReportReviewPrompt`（2,485 字符）、`topologyVisionInstructions`（2,077）、`structuredFindingsPrompt`（1,559）、`relationPrompt`（1,452）、`qualitySemanticPrompt`（1,426）、`filingFormReviewPrompt`（923）、`auditSystemPrompt`（882）等 29 个。目录一览：

```sh
ls internal/filingaudit/prompts/   # 29 个 .txt，按原变量名的小写下划线命名
```

**连带改动**：原来用 `const A = ...` 把提示词串起来声明的 7 个复合常量改为 `var`：`documentReviewPrompt`、`summaryReviewPrompt`、`followupPrompt`、`correctiveVisualFollowupPrompt`、`qualityWindowPrompt`、`semanticBundlePrompt`、`semanticCompactPrompt`。行为不变，单测全绿；提示词文案的 diff 以后就是纯文本 diff。

**契约生成适配**：`scripts/hostcontract/main.go` 以前把 `classificationReportReviewPrompt` 当 `*types.Const` 取其 R01–R14 标题。现在：
- `classificationReportReviewPrompt` 通过新增的 `promptTextValue` 读内嵌文本，仍只投影 14 行章节标题（生成的平台文件不需要模型指令）；
- 其他被投影路径引用的内嵌提示词（当前是 `filingIndustrySelectionRule`）按文本恢复成原样的 `const` 字面量，避免把 `//go:embed` 带进平台生成文件。

验证：在本地 main `a2e6690` 树上重新生成，与主系统 `internal/filingcontract/view_gen.go` **逐字节一致**（3,572 行）。提交前 rebase 到内网 main `c1d84f7` 后，在 `c1d84f7` 基线与本分支分别生成 hostcontract，输出逐字节相同，说明抽离未改变契约；与本地主系统 `view_gen.go` 的差异只有内网 main 已带入的 v31 字段 `MaterialNotice`、`ResumeEligible` 两行，与本次改动无关。主系统同步生成文件即可。

## 二、跨仓重复实现的一致性检查

此前主系统 `grade-business/internal` 与本仓库同名共享辅助包存在复制：

| 包 | 归一化模块路径后的现状 | 是否严格检查 |
| --- | --- | --- |
| wordtext | 15 个生产文件逐字节一致（仅 import 前缀不同） | 严格：必须一致 |
| creditcode / geoarea / localwork | 1 / 1 / 2 个文件一致 | 严格：必须一致 |
| privacy | 共有 numbers.go 已分叉（平台多号码加密、迁移等） | watched：只允许已登记分叉 |
| filingpolicy | policy.go 已分叉（平台多数据库规则加载） | watched：只允许已登记分叉 |
| reportextract | pdf.go 已分叉；其余文件仅一侧存在 | watched：只允许已登记分叉 |

新增命令 `scripts/platformsync`（含测试）：

```sh
go run ./scripts/platformsync -platform /path/to/Ai_Agent/grade-business
# 也可只设置 PLATFORM_DIR；不传时默认尝试 ../Ai_Agent/grade-business
```

检查逻辑：
- 对严格包：两边生产 `.go` 文件集合必须一致；把本仓库里的 `dbfilingreviewer/` 前缀归一为 `grade-business/` 后逐字节比较。
- 对 watched 包：共有文件若不一致，必须在 `scripts/platformsync/main.go` 的 `allowedDrift` 中登记（当前 3 项：`privacy/numbers.go`、`filingpolicy/policy.go`、`reportextract/pdf.go`）；新出现的分叉直接失败；只在一侧存在的文件不比较。
- 当前本机对 `/Users/yglf/GOPATH/src/Ai_Agent/grade-business` 运行通过。
- 已把该检查加进 `.github/workflows/ci.yml` 的 verify 任务（浅克隆/稀疏检出公开主系统仓库后运行）；README 的“维护和回归”也补了命令与说明。

**已知边界**：`allowedDrift` 是按文件名登记，不是按内容哈希；这三个已登记文件以后继续变化不会触发失败（需 code review 关注）。本次没有直接合并两个仓库的同名包，以避免改动平台侧（不在本仓库工作区）和引入跨模块发布耦合。下一步若要把这 3 个分叉也收口，应把 privacy 的脱敏/加密拆成共享小模块，或把审核侧只需要的那部分函数收敛成真正的共享源。

## 三、验证与影响面

- `go build ./...`、`go vet ./...`、`go test ./...` 全部通过（含新增 4 个测试函数）。
- `gofmt -l` 干净。
- 重新生成平台 `filingcontract` 与现有 `view_gen.go` 完全一致；`scripts/platformsync` 本机通过；未改主系统仓库文件。
- 相对内网 main `c1d84f7` 的改动（含前两份报告）：57 个文件、+1211/−522 行（随后 docs 复验更新另计）；新增 `internal/filingaudit/prompts/`（29 个文件）、`conclusion_placeholder_pending*.go`、`scripts/platformsync/` 与 `docs/` 三份记录。已提交为分支 `codex/filing-audit-governance-1216` 上的 4 个 commit，rebase 后重新通过 build/vet/test、hostcontract 对比与 platformsync 检查。

## 后续建议（按收益/成本）

1. 把 `allowedDrift` 升级为双侧内容哈希基线，让 3 个已登记分叉也能被提醒。
2. 主系统若要在 CI 里直接跑本仓库检查，可像平台 CI 检查 reviewer 契约那样反向加一个 job；当前已从本仓库 CI 侧接上。
3. 将审核侧不再使用的 `reportextract` 平台侧复制路径逐步收口；短期以本检查守住新增分叉。
