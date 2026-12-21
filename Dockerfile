FROM golang:1.26-bookworm AS build
WORKDIR /src
# 内网运行机到默认 proxy.golang.org 会超时；与发布检查脚本一致使用 goproxy.cn，可构建时覆盖。
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY}
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY api/ api/
COPY cmd/reviewer/ cmd/reviewer/
COPY internal/ internal/
ARG REVISION
RUN echo "$REVISION" | grep -Eq '^[a-f0-9]{40}$' && \
    CGO_ENABLED=0 go build -trimpath -buildvcs=false \
    -ldflags="-s -w -X dbfilingreviewer/internal/review.revision=$REVISION" \
    -o /reviewer ./cmd/reviewer

# 固定已验证的运行时基底，避免每次构建重新解析浮动标签。更新时复验文档转换和 OCR。
FROM debian:bookworm-slim@sha256:8fc23199a66929a35c183c2592c022cd5a99f07fd512fc0e1b9cee4b7329fe2c
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates curl fonts-noto-cjk libreoffice-writer poppler-utils poppler-data \
    tesseract-ocr tesseract-ocr-chi-sim tesseract-ocr-eng && \
    rm -rf /var/lib/apt/lists/* && \
    install -d -o 65532 -g 65532 -m 0700 /var/lib/reviewer/cache
COPY --from=build /reviewer /usr/local/bin/reviewer
COPY config/filing-audit.deepseek.example.json /etc/reviewer/deepseek.json
ARG REVISION
LABEL org.opencontainers.image.revision=$REVISION
USER 65532:65532
ENV HOME=/tmp REVIEW_ADDR=0.0.0.0:18446
EXPOSE 18446
ENTRYPOINT ["/usr/local/bin/reviewer"]
