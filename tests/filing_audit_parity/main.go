// Command filing_audit_parity 只读比较同源 Word 和 PDF 的终态审核 JSON。
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"dbfilingreviewer/internal/review"
)

// main 用途 将命令行输入交给离线评测并向调用方返回验收状态。
// 参数 无，通过命令行读取两个回执和一份标注路径。
// 返回值 无，进程退出码分别表示一致、需复核或输入输出错误。
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run 用途 读取同源输入，向标准输出写入不含原文的对照报告。
// 参数 args 为 Word、PDF 和标注文件路径，out、diagnostic 分别接收报告和错误说明。
// 返回值 0 为一致，1 为存在差异或未完成，2 为读取或输出失败。
func run(args []string, out, diagnostic io.Writer) int {
	if len(args) != 3 {
		fmt.Fprintln(diagnostic, "用法  filing_audit_parity word.json pdf.json mapping.json")
		return 2
	}
	var word, pdf review.Output
	var p plan
	for i, target := range []any{&word, &pdf, &p} {
		if !readInput(args[i], target) {
			fmt.Fprintf(diagnostic, "无法读取第 %d 个文件，请检查路径、单份 JSON 结构和字段类型。\n", i+1)
			return 2
		}
	}
	result, err := compare(word, pdf, p)
	if err != nil {
		fmt.Fprintln(diagnostic, err)
		return 2
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	if encoder.Encode(result) != nil {
		fmt.Fprintln(diagnostic, "写入对照报告失败")
		return 2
	}
	if result.Status != "consistent" {
		return 1
	}
	return 0
}

// readInput 用途 拒绝把进度流、拼接快照或有未知字段的人工标注当成单份有效输入。
// 参数 path 为本地路径，dest 为快照或标注接收方。
// 返回值 有且只有一份符合要求的 JSON 时为真。
func readInput(path string, dest any) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	if _, ok := dest.(*plan); ok {
		dec.DisallowUnknownFields()
	}
	return dec.Decode(dest) == nil && dec.Decode(new(any)) == io.EOF
}
