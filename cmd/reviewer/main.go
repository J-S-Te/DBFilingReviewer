package main

import (
	"context"
	"dbfilingreviewer/internal/filingaudit"
	"dbfilingreviewer/internal/material"
	"dbfilingreviewer/internal/reportextract"
	"dbfilingreviewer/internal/review"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

// main 用途 启动面向宿主服务的审核接口并在退出时停止接收请求。
// 参数 无，配置来自进程环境。
// 返回值 无，配置或监听失败时非零退出。
func main() {
	reader, err := material.New(os.Getenv("REVIEW_CACHE_DIR"))
	if err != nil {
		log.Fatal(err)
	}
	var client *filingaudit.ModelClient
	if name := os.Getenv("REVIEW_MODEL_CONFIG"); name != "" {
		client, err = filingaudit.LoadModel(name, os.Getenv("DEEPSEEK_API_KEY"))
		if err != nil {
			log.Fatal(err)
		}
		if client == nil {
			log.Fatal("未设置模型密钥")
		}
		client = client.WithDefaultCaseConcurrency(filingaudit.DefaultCaseModelConcurrency).WithDefaultSemanticBundles().WithImageRedaction(reportextract.RedactFilingImage)
	}
	handler, err := review.Handler(os.Getenv("REVIEW_SERVICE_TOKEN"), reader, client)
	if err != nil {
		log.Fatal(err)
	}
	addr := os.Getenv("REVIEW_ADDR")
	if addr == "" {
		addr = "127.0.0.1:18446"
	}
	server := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 12 * time.Minute, IdleTimeout: time.Minute}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	go reader.RunFilingWordCacheCleanup(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		grace, stop := context.WithTimeout(context.Background(), 10*time.Minute)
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
