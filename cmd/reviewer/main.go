package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"dbfilingreviewer/internal/dbfpclient"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
	"dbfilingreviewer/internal/reportextract"
	"dbfilingreviewer/internal/review"
)

// main 用途 默认启动宿主审核接口，显式指定合成验收命令时仅检查模型并退出。
// 参数 无，配置来自进程环境。
// 返回值 无，配置或监听失败时非零退出。
func main() {
	if err := filingaudit.ApplyAuditPolicyFromEnv(); err != nil {
		log.Fatal(err)
	}
	if err := filingaudit.ApplyRulesDictFromEnv(); err != nil {
		log.Fatal(err)
	}
	var client *filingaudit.ModelClient
	var err error
	if name := os.Getenv("REVIEW_MODEL_CONFIG"); name != "" {
		client, err = filingaudit.LoadModel(name, os.Getenv("DEEPSEEK_API_KEY"))
		if err != nil {
			log.Fatal(err)
		}
		if client == nil {
			log.Fatal("未设置模型密钥")
		}
		client = client.WithDefaultCaseConcurrency(filingaudit.DefaultCaseModelConcurrency).
			WithDefaultSemanticBundles().WithImageRedaction(reportextract.RedactFilingImage)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if len(os.Args) == 2 {
		var probe func(context.Context) error
		switch os.Args[1] {
		case "filing-model-smoke":
			probe = client.VerifyFilingModelChannels
		case "filing-topology-vision-smoke":
			probe = client.VerifySyntheticTopologyVision
		}
		if probe != nil {
			if client == nil {
				log.Fatal("请为合成验收指定 REVIEW_MODEL_CONFIG 和模型凭据")
			}
			if err := probe(ctx); err != nil {
				log.Fatal(err)
			}
			log.Print("合成验收通过")
			return
		}
	}
	serve(ctx, client)
}

// serve 用途 启动独立审核服务并在收到退出信号后等待已有请求完成。
// 参数 ctx 控制服务生命周期，client 为可选的模型客户端。
// 返回值 无，配置或监听失败时非零退出。
func serve(ctx context.Context, client *filingaudit.ModelClient) {
	dir := os.Getenv("REVIEW_CACHE_DIR")
	reader, err := material.New(dir)
	if err != nil {
		log.Fatal(err)
	}
	parser, err := dbfpclient.FromEnv()
	if err != nil {
		log.Fatal(err)
	}
	reader.SetPDFParser(parser)
	handler, err := review.HandlerWithStorage(ctx, os.Getenv("REVIEW_SERVICE_TOKEN"), reader, client, dir)
	if err != nil {
		log.Fatal(err)
	}
	addr := os.Getenv("REVIEW_ADDR")
	if addr == "" {
		addr = "127.0.0.1:18446"
	}
	// 独立服务允许长时间流式审核，关停时给已受理任务完整的排空窗口。
	const drain = 32 * time.Minute
	server := &http.Server{
		Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 2 * time.Minute, WriteTimeout: drain, IdleTimeout: time.Minute,
	}
	go reader.RunFilingWordCacheCleanup(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		grace, stop := context.WithTimeout(context.Background(), drain)
		defer stop()
		if err := server.Shutdown(grace); err != nil {
			log.Print(err)
		}
	}()
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
	<-stopped
}
