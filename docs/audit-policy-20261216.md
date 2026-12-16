# 审核业务策略版本与 R05-02 姓名前提（2026-12-16）

## 问题

R05-02 的本地比对（responsibility_contact_name）此前默认把“定级报告直接负责的主管人员姓名”必须等于备案表表一 06 单位负责人、08 网络安全责任部门联系人、10 数据安全管理部门联系人任一已填姓名，作为固定业务口径写在代码路径里。业务口径未确认时，即使角色本就允许不同人，也会被判缺陷。

## 本轮实现

- 新增 AuditPolicy（internal/filingaudit/audit_policy.go），当前版本 AuditPolicyVersion = 2026-12-16.1：
  - ResponsibilityNameMatchRequired：是否启用上述姓名匹配前提；
  - 默认 true，保留既有口径；修改业务前提必须关联配置版本并保留回归测试。
- 服务启动时可设置环境变量 FILING_AUDIT_POLICY_JSON（`{"version":"...","responsibilityNameMatchRequired":false}`）注入策略；空环境变量使用默认策略；未知字段或缺 version 启动失败，避免拼写错误静默改变口径。
- evaluateResponsibilityContact 在进入姓名比对前读取策略：关闭时不再产生该姓名不一致缺陷/待核，并在 Notes 写明所依据策略版本，供追溯；角色存在、任命句提取等其它检查不受影响。
- 新增 audit_policy_test.go：锁定默认严格行为、关闭策略不判缺陷且记录版本、JSON 校验拒绝缺版本及未知字段。

## 仍需业务确认

请确认是否确实要求“直接负责的主管人员”必须与表一 06/08/10 任一姓名一致。若真实口径不要求，只需在部署配置设 responsibilityNameMatchRequired=false，不需改审核代码。本次不静默把默认值改为 false。
