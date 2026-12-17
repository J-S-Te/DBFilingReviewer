// Command platformsync 检查本仓库与主系统 grade-business 中共享辅助实现的一致性。
// 审核引擎与平台各自持有同名副本，本工具在平台工作区存在时阻止未声明的分叉。
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// strictPackages 中的文件在归一化模块路径后必须逐字节一致。
var strictPackages = []string{"wordtext", "creditcode", "geoarea", "localwork"}

// watchedPackages 允许按已登记基线不同，但新出现的分叉必须显式登记。
var watchedPackages = []string{"privacy", "filingpolicy", "reportextract"}

// allowedDrift 记录已经知情且被接受的共享文件差异，格式为 "包/文件"。
var allowedDrift = map[string]bool{
	"privacy/numbers.go":     true, // 平台增加了号码加密、迁移与写入适配。
	"filingpolicy/policy.go": true, // 平台增加数据库规则加载，审核侧只保留纯校验。
	"reportextract/pdf.go":   true, // 平台报告抽取路径带报告审核任务字段。
}

// normalize 用途 把本仓库的模块导入前缀归一成平台模块前缀，只比较共享实现本身。
// 参数 src 为文件原始字节，modulePrefix 为待替换的导入前缀。
// 返回值 归一化后的内容。
func normalize(src []byte, modulePrefix string) []byte {
	return bytes.ReplaceAll(src, []byte(modulePrefix), []byte("grade-business/"))
}

// productionFiles 用途 列出目录内参与共享比较的生产 Go 文件（不含测试）。
// 参数 dir 为包目录。
// 返回值 已排序的文件名列表或目录读取错误。
func productionFiles(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

// comparePackage 用途 比较一个共享包在两个仓库里的生产文件。
// 参数 platformRoot 为平台的 internal 目录，pkg 为包名，strict 为严格一致模式。
// 返回值 差异说明列表；空列表表示通过。
func comparePackage(moduleRoot, platformRoot, pkg string, strict bool) []string {
	moduleDir := filepath.Join(moduleRoot, pkg)
	platformDir := filepath.Join(platformRoot, pkg)
	moduleFiles, err := productionFiles(moduleDir)
	if err != nil {
		return []string{fmt.Sprintf("%s：读取本仓库目录失败：%v", pkg, err)}
	}
	platformFiles, err := productionFiles(platformDir)
	if err != nil {
		return []string{fmt.Sprintf("%s：读取平台目录失败：%v", pkg, err)}
	}
	platformSet := make(map[string]bool, len(platformFiles))
	for _, name := range platformFiles {
		platformSet[name] = true
	}
	moduleSet := make(map[string]bool, len(moduleFiles))
	for _, name := range moduleFiles {
		moduleSet[name] = true
	}
	var problems []string
	var bytesA, bytesB []byte
	for _, name := range moduleFiles {
		bytesA, err = os.ReadFile(filepath.Join(moduleDir, name))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s/%s：读取本仓库文件失败：%v", pkg, name, err))
			continue
		}
		if !platformSet[name] {
			if strict {
				problems = append(problems, fmt.Sprintf("%s/%s：平台缺少同名共享文件", pkg, name))
			}
			continue
		}
		bytesB, err = os.ReadFile(filepath.Join(platformDir, name))
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s/%s：读取平台文件失败：%v", pkg, name, err))
			continue
		}
		if !bytes.Equal(normalize(bytesA, "dbfilingreviewer/"), bytesB) {
			key := pkg + "/" + name
			if strict {
				problems = append(problems, fmt.Sprintf("%s：严格共享实现已分叉", key))
				fmt.Fprintf(os.Stderr, "提示：请把此改动同步到主系统，或先确认分叉是否应纳入基线：%s\n", key)
			} else if !allowedDrift[key] {
				problems = append(problems, fmt.Sprintf("%s：新增未登记分叉", key))
				fmt.Fprintf(os.Stderr, "提示：已知分叉之外的共享文件发生变化：%s\n", key)
			}
		}
	}
	if strict {
		for _, name := range platformFiles {
			if !moduleSet[name] {
				problems = append(problems, fmt.Sprintf("%s/%s：本仓库缺少平台共享文件", pkg, name))
			}
		}
	}
	return problems
}

// run 用途 对全部共享包运行一致性检查。
// 参数 platform 为主系统 grade-business 目录。
// 返回值 发现差异或读取失败时返回错误。
func run(platform string) error {
	return runRoots("internal", filepath.Join(platform, "internal"))
}

// runRoots 用途 比较两个仓库的 internal 根，供命令行和测试共用。
// 参数 moduleRoot 为本仓库实现根目录，platformRoot 为平台实现根目录。
// 返回值 发现差异或读取失败时返回错误。
func runRoots(moduleRoot, root string) error {
	if _, err := os.Stat(root); err != nil {
		return fmt.Errorf("平台 grade-business/internal 目录不可读：%w", err)
	}
	var problems []string
	for _, pkg := range strictPackages {
		problems = append(problems, comparePackage(moduleRoot, root, pkg, true)...)
	}
	for _, pkg := range watchedPackages {
		problems = append(problems, comparePackage(moduleRoot, root, pkg, false)...)
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return fmt.Errorf("发现 %d 处共享实现差异：\n%s", len(problems), strings.Join(problems, "\n"))
	}
	return nil
}

func main() {
	platform := flag.String("platform", os.Getenv("PLATFORM_DIR"),
		"主系统 grade-business 目录，例如 /Users/.../Ai_Agent/grade-business；默认取 PLATFORM_DIR")
	flag.Parse()
	target := strings.TrimSpace(*platform)
	if target == "" {
		target = filepath.Join("..", "Ai_Agent", "grade-business")
		fmt.Fprintf(os.Stderr, "未指定 -platform/PLATFORM_DIR，尝试同级的 ../Ai_Agent/grade-business\n")
	}
	if err := run(target); err != nil {
		fmt.Fprintf(os.Stderr, "平台共享实现一致性检查失败：%v\n", err)
		os.Exit(1)
	}
	fmt.Println("平台共享实现一致性检查通过：strict 包逐字节一致，watched 包无未登记分叉")
}
