#!/usr/bin/env bash
# 只接受当前工作树的受信提交。验证过程无业务数据库、原件、模型配置或服务凭据。
set -euo pipefail
action=$1
[[ "$action" =~ ^(test|deploy|enable)$ ]]
[[ "$GITHUB_SHA" =~ ^[a-f0-9]{40}$ && "$(git rev-parse HEAD)" == "$GITHUB_SHA" ]]
if [[ "$action" != test ]]; then [[ "$GITHUB_REF" == refs/heads/main ]]; fi
unset REVIEW_SERVICE_TOKEN REVIEW_MODEL_CONFIG REVIEW_CACHE_DIR REVIEW_AUDIT_CALL_CONTENT REVIEW_MAX_CONCURRENCY REVIEW_REDIS_URL REVIEW_RULES_DICT_PATH
unset REVIEW_TEXT_API_KEY REVIEW_VISION_API_KEY DEEPSEEK_API_KEY DEEPSEEK_VISION_MODEL DEEPSEEK_BASE_URL
unset REVIEWER_CI_TOKEN REVIEWER_CI_PORT
unset FILING_AUDIT_POLICY_JSON
unset DBFP_ENABLED DBFP_ENDPOINT DBFP_TOKEN DBFP_TIMEOUT DBFP_MAX_CONCURRENCY
export PYTHONDONTWRITEBYTECODE=1
go mod verify
go build ./...
go vet ./...
python3 -m unittest discover -s tests -p 'test_filing_audit*.py'
python3 deploy/lan_service_test.py

# 验证只使用合成凭据，不读取宿主配置。PR 不使用 sudo 或生产服务。
work=$(mktemp -d)
umask 077
pid=
container=
engine=(docker)
# 用途 清理本次验证创建的进程、匿名卷与临时文件，不接触线上服务或持久卷。
# 参数 无，仅读取当前脚本创建的资源标识。
# 返回值 清理失败或原验证失败时返回非零。
cleanup() {
  local status=$?
  if [[ -n "$pid" ]] && kill -0 "$pid" 2>/dev/null; then
    kill "$pid" || status=1
    wait "$pid" || status=1
  fi
  if [[ -n "$container" ]]; then
    "${engine[@]}" rm -fv "$container" >/dev/null || status=1
  fi
  rm -rf -- "$work" || status=1
  return "$status"
}
trap cleanup EXIT
# 内网最小化运行机可能没有 C 编译器。用与发布构建一致的 Go 镜像离线跑竞态。
# 容器只接收已提交代码和校验过的依赖，不挂宿主目录、凭据或 Docker 套接字。
if command -v "${CC:-$(go env CC)}" >/dev/null 2>&1; then
  CGO_ENABLED=1 go test -race -count=1 -timeout 15m ./...
else
  echo '本机缺少 C 编译器，使用独立 Go 构建容器执行全量竞态检查'
  mkdir "$work/source"
  git archive "$GITHUB_SHA" | tar -xf - -C "$work/source"
  go mod vendor -o "$work/source/vendor"
  toolchain=$(awk 'NR == 1 && $1 == "FROM" {print $2}' Dockerfile)
  [[ "$toolchain" =~ ^golang:[0-9]+[.][0-9]+-bookworm$ ]]
  tar -C "$work/source" -cf - . | docker run --rm -i --network none \
    --user 65532:65532 --cap-drop ALL --security-opt no-new-privileges \
    -e HOME=/tmp -e GOTELEMETRY=off -e GOPROXY=off -e GOTOOLCHAIN=local \
    -e CGO_ENABLED=1 -w /tmp "$toolchain" bash -euc '
      mkdir src
      cd src
      tar -xf - --no-same-owner
      go test -mod=vendor -race -count=1 -timeout 15m ./...
    '
fi
REVIEWER_CI_TOKEN=$(openssl rand -hex 32)
export REVIEWER_CI_TOKEN
if [[ "$action" == test ]]; then
  go build -trimpath -buildvcs=false -ldflags="-X dbfilingreviewer/internal/review.revision=$GITHUB_SHA" \
    -o "$work/reviewer" ./cmd/reviewer
  port=$(python3 -I -c 'import socket
with socket.socket() as handle:
    handle.bind(("127.0.0.1", 0))
    print(handle.getsockname()[1])')
  address=127.0.0.1:$port
  mkdir -m 0700 "$work/cache"
  env -i PATH="$PATH" HOME="$work" REVIEW_ADDR="$address" REVIEW_CACHE_DIR="$work/cache" \
    REVIEW_SERVICE_TOKEN="$REVIEWER_CI_TOKEN" DBFP_ENABLED=false "$work/reviewer" &
  pid=$!
else
  if (( EUID != 0 )); then engine=(sudo -n docker); fi
  image=dbfilingreviewer:$GITHUB_SHA
  if ! "${engine[@]}" image inspect "$image" >/dev/null 2>&1; then
    "${engine[@]}" build --build-arg REVISION="$GITHUB_SHA" -t "$image" .
  fi
  printf 'REVIEW_SERVICE_TOKEN=%s\n' "$REVIEWER_CI_TOKEN" > "$work/test.env"
  container=$("${engine[@]}" run --env-file "$work/test.env" -d --read-only --tmpfs /tmp:mode=1777 \
    --mount type=volume,dst=/var/lib/reviewer --cap-drop ALL \
    -p 127.0.0.1::18446 -e REVIEW_CACHE_DIR=/var/lib/reviewer/cache -e DBFP_ENABLED=false "$image")
  address=$("${engine[@]}" port "$container" 18446/tcp)
fi
[[ "$address" =~ ^127\.0\.0\.1:([0-9]+)$ ]]
export REVIEWER_CI_PORT="${BASH_REMATCH[1]}"
curl --noproxy '*' --retry-all-errors --retry-delay 1 --retry 8 --max-time 3 -fsS \
  "http://$address/readyz" >/dev/null
if [[ -n "$pid" ]]; then kill -0 "$pid"; fi
go test -count=1 -timeout 90s -run '^TestReviewerLoopback$' ./scripts
