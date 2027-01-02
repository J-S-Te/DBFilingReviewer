package filingaudit

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

// AuditPolicyVersion 是当前业务规则前提配置的版本。修改任何规则前提时必须递增版本，
// 并在回归测试中保留旧版本行为，避免静默改变审核口径。
const AuditPolicyVersion = "2027-01-02.5"

// AuditPolicy 保存可在进程启动时注入的业务规则前提；不是模型提示词。
// Word 与 PDF 共用一份策略。表内、关联、业务数据、业务合理性及定级论证核验默认开启，可分别显式关闭。
type AuditPolicy struct {
	Version string `json:"version"`
	// ResponsibilityNameMatchRequired 为真时，定级报告“直接负责的主管人员”姓名必须与
	// 备案表表一 06 单位负责人、08 网络安全责任部门联系人、10 数据安全管理部门联系人
	// 任一已填姓名相同；为假时不因姓名不同判缺陷。角色责任本身仍按其他规则核对。
	ResponsibilityNameMatchRequired bool `json:"responsibilityNameMatchRequired"`
	FilingValueChecks               bool `json:"filingValueChecks"`
	FilingRelationChecks            bool `json:"filingRelationChecks"`
	BusinessDataChecks              bool `json:"businessDataChecks"`
	BusinessContextChecks           bool `json:"businessContextChecks"`
	ImpactReasoningChecks           bool `json:"impactReasoningChecks"`
}

// DefaultAuditPolicy 用途 返回未配置时使用的业务规则前提。
// 参数 无。
// 返回值 默认启用主管姓名核对、表内实填核验、关联核验、业务数据、业务合理性及定级论证核验的策略。
func DefaultAuditPolicy() AuditPolicy {
	return AuditPolicy{
		Version:                         AuditPolicyVersion,
		ResponsibilityNameMatchRequired: true,
		FilingValueChecks:               true,
		FilingRelationChecks:            true,
		BusinessDataChecks:              true,
		BusinessContextChecks:           true,
		ImpactReasoningChecks:           true,
	}
}

var (
	auditPolicyMu sync.RWMutex
	auditPolicy   = DefaultAuditPolicy()
)

// ActiveAuditPolicy 用途 读取本进程当前生效的业务规则策略快照。
// 参数 无。
// 返回值 策略副本，调用方不能影响全局状态。
func ActiveAuditPolicy() AuditPolicy {
	auditPolicyMu.RLock()
	defer auditPolicyMu.RUnlock()
	return auditPolicy
}

// SetAuditPolicy 用途 校验并设置业务规则策略；仅供进程启动配置和测试使用。
// 参数 policy 为带明确版本及布尔前提的配置。
// 返回值 版本为空时错误；成功时同时覆盖进程内默认值。
func SetAuditPolicy(policy AuditPolicy) error {
	policy.Version = strings.TrimSpace(policy.Version)
	if policy.Version == "" {
		return fmt.Errorf("审核业务策略缺少 version")
	}
	auditPolicyMu.Lock()
	auditPolicy = policy
	auditPolicyMu.Unlock()
	return nil
}

// LoadAuditPolicyJSON 用途 按版本加载策略，未指定的扩展检查继承服务默认值。
// 参数 raw 为一份带版本的 JSON，不允许未知字段或尾随内容。
// 返回值 校验后的策略；空文本返回默认策略。
func LoadAuditPolicyJSON(raw string) (AuditPolicy, error) {
	if strings.TrimSpace(raw) == "" {
		return DefaultAuditPolicy(), nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return AuditPolicy{}, fmt.Errorf("解析审核业务策略失败: %w", err)
	}
	policy := DefaultAuditPolicy()
	// 用户配置必须自带版本。仅含旧字段的配置保留原主管姓名匹配的缺省行为。
	policy.Version = ""
	policy.ResponsibilityNameMatchRequired = false
	for key, value := range fields {
		if string(value) == "null" {
			return AuditPolicy{}, fmt.Errorf("审核策略字段不可为 null")
		}
		if strings.EqualFold(key, "filingRelationChecks") || strings.EqualFold(key, "filingValueChecks") ||
			strings.EqualFold(key, "businessDataChecks") || strings.EqualFold(key, "businessContextChecks") ||
			strings.EqualFold(key, "impactReasoningChecks") {
			policy.ResponsibilityNameMatchRequired = DefaultAuditPolicy().ResponsibilityNameMatchRequired
		}
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policy); err != nil {
		return AuditPolicy{}, fmt.Errorf("解析审核业务策略失败: %w", err)
	}
	if strings.TrimSpace(policy.Version) == "" {
		return AuditPolicy{}, fmt.Errorf("审核业务策略缺少 version")
	}
	return policy, nil
}

// ApplyAuditPolicyFromEnv 用途 在服务启动时读取 FILING_AUDIT_POLICY_JSON 并应用。
// 参数 无，环境变量为空时保留默认策略。
// 返回值 配置无效时返回错误，让进程启动失败而不是静默使用错误口径。
func ApplyAuditPolicyFromEnv() error {
	raw := os.Getenv("FILING_AUDIT_POLICY_JSON")
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	policy, err := LoadAuditPolicyJSON(raw)
	if err != nil {
		return err
	}
	return SetAuditPolicy(policy)
}
