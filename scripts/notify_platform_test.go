package scripts

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestPlatformNotification 用途 用替身执行工作流里真实的通知步骤，验证只发送主线版本。
// 参数 t 为 Go 测试上下文。
// 返回值 无，错误由测试框架报告。
func TestPlatformNotification(t *testing.T) {
	data, err := os.ReadFile("../.github/workflows/notify-platform.yml")
	if err != nil {
		t.Fatal(err)
	}
	var workflow struct {
		Jobs map[string]struct {
			Steps []struct{ Run string }
		}
	}
	if err := yaml.Unmarshal(data, &workflow); err != nil {
		t.Fatal(err)
	}
	steps := workflow.Jobs["notify"].Steps
	if len(steps) != 1 || steps[0].Run == "" {
		t.Fatal("通知作业应直接调用平台，避免检出来源代码")
	}
	sha := strings.Repeat("a", 40)
	for _, tc := range []struct {
		name, revision, token, failure string
		wantErr, wantSent              bool
	}{
		{"当前提交", sha, "platform", "", false, true},
		{"过期提交", strings.Repeat("b", 40), "platform", "", false, false},
		{"非法提交", "main", "platform", "", true, false},
		{"没有凭据", sha, "", "", true, false},
		{"查询失败", sha, "platform", "lookup", true, false},
		{"平台拒绝", sha, "platform", "dispatch", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent, err := runNotification(t, steps[0].Run, sha, tc.revision, tc.token, tc.failure)
			if (err != nil) != tc.wantErr || sent != tc.wantSent {
				t.Fatalf("通知尝试=%v，执行错误=%v", sent, err)
			}
		})
	}
}

// runNotification 用途 隔离运行 Bash，校验目标、凭据用途和传递的提交，禁止访问真实 GitHub。
// 参数 t 为测试上下文，script 为通知步骤，head 为主线版本，sha 为事件版本，
// token 为测试用通知凭据，failure 指定失败阶段。
// 返回值 是否向指定平台发起通知，以及脚本执行错误。
func runNotification(t *testing.T, script, head, sha, token, failure string) (bool, error) {
	t.Helper()
	dir := t.TempDir()
	const fake = `#!/bin/bash
set -eu
case "$1" in
    api)
        [[ "$GH_TOKEN" == reviewer && "$FAIL" != lookup ]] || exit 2
        [[ "$*" == 'api repos/J-S-Te/DBFilingReviewer/commits/main --jq .sha' ]] || exit 2
        echo "$HEAD_SHA" ;;
    workflow)
        [[ "$GH_TOKEN" == platform ]] || exit 2
        [[ "$*" == "workflow run filing-reviewer-cd.yml -R J-S-Te/DBReviewerWeb --ref main -f reviewer_sha=$HEAD_SHA" ]] || exit 2
        echo sent > sent
        [[ "$FAIL" != dispatch ]] ;;
    *) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-eo", "pipefail", "-c", script)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + dir, "GH_TOKEN=reviewer", "PLATFORM_CD_TOKEN=" + token, "FAIL=" + failure,
		"HEAD_SHA=" + head, "REVIEW_SHA=" + sha, "GITHUB_STEP_SUMMARY=summary",
	}
	err := cmd.Run()
	_, statErr := os.Stat(filepath.Join(dir, "sent"))
	return statErr == nil, err
}
