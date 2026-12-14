// Command host 演示宿主后端的单次本地审核，默认不开启任何模型外发。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"

	v1 "dbfilingreviewer/api/v1"
	"dbfilingreviewer/client"
)

// main 用途 从受信后端配置读取服务地址和凭据，执行一次接口调用。
// 参数 无，命令行传入备案表、定级报告和实际登记等级。
// 返回值 无，成功时仅向标准输出写入完整快照，失败返回非零退出码。
func main() {
	level := flag.Int("level", 0, "备案登记等级，未知为 0")
	flag.Parse()
	if flag.NArg() != 2 {
		fmt.Fprintln(os.Stderr, "请依次传入备案表和定级报告")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, *level, flag.Arg(0), flag.Arg(1))
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 用途 演示如何在宿主任务内绑定两份附件并保留服务端的完整结果。
// 参数 ctx 为任务上下文，level 为登记等级，form 和 report 为宿主已授权读取的文件。
// 返回值 接入、原件读取、审核或输出错误。
func run(ctx context.Context, level int, form, report string) error {
	api, err := client.New(os.Getenv("REVIEW_URL"), os.Getenv("REVIEW_SERVICE_TOKEN"))
	if err != nil {
		return err
	}
	if err = api.Ready(ctx); err != nil {
		return err
	}
	req := v1.Request{Level: level, ReviewProfile: v1.Comprehensive}
	for _, src := range []struct{ id, kind, path string }{
		{"form", "filing_form", form},
		{"report", "classification_report", report},
	} {
		file, err := os.Open(src.path)
		if err != nil {
			return errors.New("无法读取宿主附件")
		}
		defer file.Close()
		req.Attachments = append(req.Attachments, v1.Attachment{ID: src.id, Kind: src.kind, Filename: filepath.Base(src.path), Body: file})
	}
	snapshot, err := api.Audit(ctx, req)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(snapshot.RawJSON)
}
