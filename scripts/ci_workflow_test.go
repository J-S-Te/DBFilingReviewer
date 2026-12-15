package scripts

import (
	"os"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestReviewerCITriggers 用途 验证分支推送均执行检查，平台发布通知仅接受同仓主线的成功构建。
// 参数 t 为只读本地工作流测试上下文。
// 返回值 无，触发条件缺失或通知放宽时失败。
func TestReviewerCITriggers(t *testing.T) {
	ci, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	var verify struct {
		Name string
		On   map[string]any `yaml:"on"`
	}
	if err = yaml.Unmarshal(ci, &verify); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"push", "pull_request"} {
		if options, ok := verify.On[event]; !ok || options != nil {
			t.Errorf("%s 不应有分支或路径过滤", event)
		}
	}
	data, err := os.ReadFile("../.github/workflows/notify-platform.yml")
	if err != nil {
		t.Fatal(err)
	}
	var notify struct {
		On struct {
			Run struct{ Workflows, Branches, Types []string } `yaml:"workflow_run"`
		} `yaml:"on"`
		Jobs map[string]struct{ If string }
	}
	if err = yaml.Unmarshal(data, &notify); err != nil {
		t.Fatal(err)
	}
	trigger := notify.On.Run
	if !slices.Equal(trigger.Workflows, []string{verify.Name}) ||
		!slices.Equal(trigger.Branches, []string{"main"}) ||
		!slices.Equal(trigger.Types, []string{"completed"}) {
		t.Fatal("发布通知应仅订阅主线审核 CI 完成事件")
	}
	guards := strings.Split(notify.Jobs["notify"].If, "&&")
	for i := range guards {
		guards[i] = strings.TrimSpace(guards[i])
	}
	for _, guard := range []string{
		"github.repository == 'J-S-Te/DBFilingReviewer'",
		"github.event.workflow_run.head_repository.full_name == github.repository",
		"github.event.workflow_run.path == '.github/workflows/ci.yml'",
		"github.event.workflow_run.event == 'push'",
		"github.event.workflow_run.head_branch == 'main'",
		"github.event.workflow_run.conclusion == 'success'",
	} {
		if !slices.Contains(guards, guard) {
			t.Errorf("缺少发布门禁 %s", guard)
		}
	}
}
