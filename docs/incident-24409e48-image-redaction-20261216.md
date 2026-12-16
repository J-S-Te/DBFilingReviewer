# 24409e48 批次部分核验未完成处理记录（2026-12-16）

## 现象与时间线

- 档案预审 0eb9857b / 24409e48：页面提示“部分核验未完成，已保留有效结论”，终审 9 明确缺陷、5 建议关注、17 材料待核、2 外部待查、**1 技术未完成**，跨章复核一致7/存疑3/未完成0。
- 第一次根因（图像脱敏）：备案表表四云证明图为 3437×2409 JPEG，原图 560,980 B；本机 Tesseract OCR 成功（mask=0），但遮盖后 RGBA→PNG 4,310,806 B，超视觉 2MiB 上限，被 reportextract 以 errDocument 拒绝；未发送视觉模型，cloud_certificate_content 为技术待核，并新增 image_extraction gap。
- 修复（PR #16 / a9d891f）：encodeRedactedImage 默认 RGBA PNG；超限改用 256 色调色板 PNG（Plan9 + Floyd–Steinberg），仍超限转灰度，仍超限继续拒绝外发，绝不回退未脱敏原图。该图实测 1,003,349 B，遮挡和裁切尺寸不变。新增 oversize 测试，日志补 err。
- 修复后重跑 1a71982f：cloud_certificate_content 已 checked（平台名称、保护等级、备案编号与表四一致），image_extraction gap 消失；该次模型还留下 4 条跨章复核限制。
- **从头重新预审**（160b6a39，22:33 左右）：4 条跨章限制均消失（跨章复核 10 组：一致7、存疑3、未完成0），也不再出现 image_extraction gap。剩余仅 1 条技术缺口：旧版 Word 第 10 段的旧段号图片审批。

## 第二次根因（旧段号审批）

- 部署方模型配置有旧版 DOC 的 vision_region：原件 SHA-256 d986…、rule_id assets、doc_paragraph=10、image 739×850、question 为资产识别。
- 该报告上传原件为旧版 DOC，预审时会转换为 DOCX。转换后的 report.docx 中 word/media/image1.png 仍为 739×850，SHA-256 3a03c93f…（同一张图）。旧配置缺 word_image 与 word_image_sha256，转换后按规则报“旧段号审批待人工复核”。
- 先尝试重绑：把相同图片的批准位置从旧段号改为转换后的 DOCX 图片（word_image=image1.png、word_image_sha256=3a03c93f…，删 doc_paragraph），发布后从头重审 d0ff1a31。cloud_certificate_content 已 checked；但该静态批准区域走观察路径后未形成可复核结论，产生“该处批准的图像区域缺少可复核的结论”。
- 随后撤销这条已失效的旧 DOC 批准（原配置备份 /etc/dbfilingreviewer/lan/filing-audit.json.bak-24409e48）。160b6a39 已证明同一拓扑图的动态图像路径（用户授权、脱敏后外发）确实有效：deepseek_vision 核验 2 张图像，topology_asset_identity 等逐设备对照生成 checked/待核结论。因此不再需要旧段号静态批准。
- 该配置由部署文件持久化；发布后生效。下一步为发布后从头重新预审一个批次，确认“本批审核范围不完整/技术未完成”消失，页面显示完整结果。

## 验证

- 24409e48 → 1a71982f → 160b6a39 均可在平台材料审阅中查看。
- 160b6a39 机器结果：19 待核实（17 材料、2 外部）、9 明确缺陷、5 建议关注；质量意见 5，无 image_extraction gap，跨章未完成 0。
- 剩余唯一技术缺口即旧段号审批；按上节重绑后由新的从头预审批次验证。
