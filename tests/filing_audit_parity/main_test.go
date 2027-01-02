package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOfflineCommand 用途 验证命令真实读取回执、拒绝串件和错误标注，且不输出材料内容。
// 参数 t 为隔离目录测试环境。
// 返回值 无，错误放行、退出码错误、泄露原文或混入重复来源时失败。
func TestOfflineCommand(t *testing.T) {
	dir := t.TempDir()
	word, pdf, p := examplePair()
	paths := []string{filepath.Join(dir, "w"), filepath.Join(dir, "p"), filepath.Join(dir, "map")}
	write := func(i int, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(paths[i], b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(0, word)
	write(1, pdf)
	write(2, p)
	check := func(code int, status string) {
		t.Helper()
		var out, diag bytes.Buffer
		got := run(paths, &out, &diag)
		if got != code || strings.Contains(out.String()+diag.String(), "测试甲") {
			t.Fatalf("退出码 %d，预期 %d 或输出未脱敏", got, code)
		}
		if code == 2 {
			if diag.Len() == 0 || out.Len() != 0 {
				t.Error("缺少可定位的错误提示")
			}
			return
		}
		var r report
		if json.Unmarshal(out.Bytes(), &r) != nil || r.Status != status {
			t.Errorf("报告状态 %q", r.Status)
		}
	}
	check(0, "consistent")
	pdf.Coverage.Conclusions[0].Conclusion = "pending"
	write(1, pdf)
	check(1, "different")
	write(2, map[string]any{"documents": p.Documents, "keyz": []string{"unknown"}})
	check(2, "")
	write(2, p)
	write(1, map[string]string{"ignored": "测试甲"})
	check(2, "")
	if err := os.WriteFile(paths[1], []byte("测试甲"), 0600); err != nil {
		t.Fatal(err)
	}
	check(2, "")
}
