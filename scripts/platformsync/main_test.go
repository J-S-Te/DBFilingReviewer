package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRunClean 用途 验证模块路径归一后相同的严格共享包通过检查。
func TestRunClean(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "platform", "internal", "wordtext", "a.go"), "package wordtext\nimport \"grade-business/internal/localwork\"\n")
	writeFile(t, filepath.Join(root, "internal", "wordtext", "a.go"), "package wordtext\nimport \"dbfilingreviewer/internal/localwork\"\n")
	for _, pkg := range strictPackages {
		if pkg == "wordtext" {
			continue
		}
		writeFile(t, filepath.Join(root, "platform", "internal", pkg, "a.go"), "package "+pkg+"\n")
		writeFile(t, filepath.Join(root, "internal", pkg, "a.go"), "package "+pkg+"\n")
	}
	// run 会要求 watched 包目录存在。
	for _, pkg := range watchedPackages {
		writeFile(t, filepath.Join(root, "platform", "internal", pkg, "a.go"), "package "+pkg+"\n")
		writeFile(t, filepath.Join(root, "internal", pkg, "a.go"), "package "+pkg+"\n")
	}
	if err := runRoots(filepath.Join(root, "internal"), filepath.Join(root, "platform", "internal")); err != nil {
		t.Fatalf("相同共享实现不应失败：%v", err)
	}
}

// TestRunStrictDriftFails 用途 验证严格共享包出现差异时报告文件并失败。
func TestRunStrictDriftFails(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "platform", "internal", "wordtext", "a.go"), "package wordtext\n// platform changed\n")
	writeFile(t, filepath.Join(root, "internal", "wordtext", "a.go"), "package wordtext\n")
	for _, pkg := range watchedPackages {
		writeFile(t, filepath.Join(root, "platform", "internal", pkg, "a.go"), "package "+pkg+"\n")
		writeFile(t, filepath.Join(root, "internal", pkg, "a.go"), "package "+pkg+"\n")
	}
	err := runRoots(filepath.Join(root, "internal"), filepath.Join(root, "platform", "internal"))
	if err == nil || !strings.Contains(err.Error(), "wordtext/a.go") {
		t.Fatalf("应指出 wordtext/a.go 分叉，得到 %v", err)
	}
}

// TestRunAllowedAndNewWatchedDrift 用途 验证已登记分叉放行、未登记分叉被拦截。
func TestRunAllowedAndNewWatchedDrift(t *testing.T) {
	root := t.TempDir()
	for _, pkg := range strictPackages {
		writeFile(t, filepath.Join(root, "platform", "internal", pkg, "a.go"), "package "+pkg+"\n")
		writeFile(t, filepath.Join(root, "internal", pkg, "a.go"), "package "+pkg+"\n")
	}
	writeFile(t, filepath.Join(root, "platform", "internal", "privacy", "numbers.go"), "package privacy\n// platform only\n")
	writeFile(t, filepath.Join(root, "internal", "privacy", "numbers.go"), "package privacy\n")
	writeFile(t, filepath.Join(root, "platform", "internal", "filingpolicy", "a.go"), "package filingpolicy\n")
	writeFile(t, filepath.Join(root, "internal", "filingpolicy", "a.go"), "package filingpolicy\n")
	writeFile(t, filepath.Join(root, "platform", "internal", "reportextract", "a.go"), "package reportextract\n")
	writeFile(t, filepath.Join(root, "internal", "reportextract", "a.go"), "package reportextract\n")
	if err := runRoots(filepath.Join(root, "internal"), filepath.Join(root, "platform", "internal")); err != nil {
		t.Fatalf("已登记分叉应放行：%v", err)
	}
	writeFile(t, filepath.Join(root, "platform", "internal", "privacy", "extra.go"), "package privacy\n// new divergence\n")
	writeFile(t, filepath.Join(root, "internal", "privacy", "extra.go"), "package privacy\n")
	if err := runRoots(filepath.Join(root, "internal"), filepath.Join(root, "platform", "internal")); err == nil || !strings.Contains(err.Error(), "privacy/extra.go") {
		t.Fatalf("新增未登记分叉应失败，得到 %v", err)
	}
}
