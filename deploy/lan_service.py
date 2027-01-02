"""在受信 Ubuntu 发布机承接备案审核配置和切换 Compose。凭据不进入仓库、命令输出或常规日志。"""
import fcntl
import http.client
import json
import os
from pathlib import Path
import re
import secrets
import stat
import subprocess
import sys
import tempfile
import time

APP = Path("/opt/grade-business")
HOME = Path("/etc/dbfilingreviewer")
DEFINITION = Path(__file__).resolve().with_name("compose.lan.yaml")
RUNTIME_DBFP = Path(__file__).resolve().with_name(".dbfp-runtime.json")
DBFP_ENV = {"DBFP_ENABLED", "DBFP_ENDPOINT", "DBFP_TOKEN", "DBFP_TIMEOUT", "DBFP_MAX_CONCURRENCY"}
SERVER = "http://127.0.0.1:18446"
SINGLE = {"DEEPSEEK_API_KEY", "DEEPSEEK_VISION_MODEL", "DEEPSEEK_BASE_URL"}
ROUTED = {"REVIEW_TEXT_API_KEY", "REVIEW_VISION_API_KEY"}
CHANNELS = SINGLE | ROUTED
SYSTEM = {
    "FILING_AUDIT_POLICY_JSON",
    "REVIEW_SERVICE_TOKEN", "REVIEW_REVISION", "REVIEW_CONFIG_DIR", "REVIEW_AUDIT_CALL_CONTENT",
    "DBFP_ENABLED", "DBFP_ENDPOINT", "DBFP_TOKEN", "DBFP_TIMEOUT", "DBFP_MAX_CONCURRENCY",
}
CLEAN = {"PATH": "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"}


class Failure(Exception):
    """消息只包含操作类别，不输出外部命令、凭据、原始错误或业务配置。"""


def require(condition, message):
    """用途 仅在检查通过后继续发布。
    参数 condition 是核验结果，message 是可公开的失败阶段。
    返回值 无，条件不满足时中止。
    """
    if not condition:
        raise Failure(message)


def run(command, *, env=None, timeout=40):
    """用途 以白名单环境运行受控的本机命令，禁止向流水线转发配置或诊断原文。
    参数 command 是固定程序和非敏感参数，env 为 Compose 服务变量，timeout 为秒。
    返回值 成功返回仅供进程内解析的文本，超时或命令失败则中止。
    """
    try:
        return subprocess.check_output(command, env={**CLEAN, **(env or {})}, timeout=timeout,
                                       stdin=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                       text=True).strip()
    except (OSError, subprocess.SubprocessError) as error:
        raise Failure("本机命令失败，请在发布机核对 " + command[0]) from error


def read(path, *, private=True, owners=None):
    """用途 限制本机受管配置的来源、权限和体积。
    参数 path 为目标路径，private 指定是否只允许属主读取，owners 是受信属主集合。
    返回值 UTF-8 文件内容，路径或权限异常时拒绝读取。
    """
    require(path.resolve() == path, "拒绝重定向的配置路径")
    with os.fdopen(os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK), "rb") as stream:
        info = os.fstat(stream.fileno())
        require(stat.S_ISREG(info.st_mode) and info.st_uid in (owners or {os.geteuid()})
                and not info.st_mode & (0o077 if private else 0o022)
                and info.st_nlink == 1 and info.st_size <= 1024 * 1024, "配置归属或权限异常")
        return stream.read(1024 * 1024).decode()


def install(path, text, *, shared=False):
    """用途 同目录原子替换配置，模型文件仅允许审核容器的专用组读取。
    参数 path 为受管目标，text 是文本，shared 仅用于不含模型密钥的配置文件。
    返回值 无，持久化或权限设置失败时中止。
    """
    with tempfile.NamedTemporaryFile(dir=path.parent, mode="w", delete=False) as file:
        temp = Path(file.name)
        try:
            if shared:
                os.chown(temp, os.geteuid(), 65532)
                os.fchmod(file.fileno(), 0o640)
            file.write(text)
            file.flush()
            os.fsync(file.fileno())
            os.replace(temp, path)
        finally:
            temp.unlink(missing_ok=True)


def settings(path):
    """用途 严格解析发布账户专用的键值配置，不展开环境或执行脚本。
    参数 path 是平台或独立服务私有环境文件。
    返回值 非空变量映射，语法、重复或访问错误时拒绝。
    """
    entries = {}
    for row in read(path).splitlines():
        if not row or row.startswith("#"):
            continue
        key, eq, value = row.partition("=")
        require(eq and key not in entries and re.fullmatch("[A-Z_]+", key), "环境文件格式错误")
        entries[key] = value
    return {key: value for key, value in entries.items() if value}


def runtime_dbfp():
    """用途 读取本次发布随工作树提供的临时 PDF 解析配置，不落仓库和日志。
    参数 无。
    返回值 允许的 DBFP 变量；文件不存在时为空映射，权限或格式异常时中止。
    """
    path = RUNTIME_DBFP
    if not os.path.lexists(path):
        return {}
    owners = {os.geteuid(), path.parent.stat().st_uid}
    sudo_uid = os.environ.get("SUDO_UID", "")
    if re.fullmatch("[1-9][0-9]*", sudo_uid):
        owners.add(int(sudo_uid))
    try:
        data = json.loads(read(path, private=True, owners=owners))
    except ValueError as error:
        raise Failure("PDF 解析器发布配置格式错误") from error
    require(isinstance(data, dict) and data and set(data) <= DBFP_ENV
            and all(isinstance(value, str) and value for value in data.values()),
            "PDF 解析器发布配置不完整")
    return data


def check_policy(raw):
    """用途 只允许受管审核策略使用单行 JSON，拒绝插值和无效版本。
    参数 raw 为部署配置中的原始策略字符串。
    返回值 无，参数无效时阻止发布。
    """
    require(isinstance(raw, str) and re.fullmatch(r'[a-zA-Z0-9{}":,._ -]+', raw),
            "审核策略须为单行 JSON")
    try:
        policy = json.loads(raw)
    except ValueError:
        raise Failure("审核策略格式错误") from None
    require(isinstance(policy, dict) and isinstance(policy.get("version"), str)
            and policy["version"].strip() and all(isinstance(value, bool)
            for key, value in policy.items() if key != "version"), "请核对审核策略版本及开关")


def encode(values):
    """用途 保存受限服务变量，独立审核策略按单行 JSON 校验。
    参数 values 是经白名单筛选的变量。
    返回值 单行变量组成的文本，存在歧义字符时中止并要求本地配置。
    """
    for key, value in values.items():
        if key == "FILING_AUDIT_POLICY_JSON":
            check_policy(value)
        else:
            require(isinstance(value, str) and re.fullmatch(r"[a-zA-Z0-9:/._+=@~%-]+", value),
                    "不支持的配置字符，请在主机调整")
    return "".join(f"{key}={value}\n" for key, value in sorted(values.items()))


def platform_environment():
    """用途 校验旧平台 systemd 主进程身份，仅读取可迁移字段。
    参数 无。
    返回值 进程配置及本机身份，未运行时返回空映射，身份不符则拒绝。
    """
    pid = run(["systemctl", "show", "grade-business.service", "-p", "MainPID", "--value"])
    if pid == "0":
        return {}
    require(re.fullmatch("[1-9][0-9]*", pid), "平台进程未确认")
    proc = Path("/proc") / pid
    require((proc / "exe").samefile(APP / "grade-business"), "平台运行版本未确认")
    allowed = CHANNELS | {"GRADE_BUSINESS_FILING_AI_CONFIG", "REVIEW_SERVICE_URL",
                          "REVIEW_SERVICE_TOKEN", "FILING_REVIEWER_ROUTE"}
    info = {"cwd": (proc / "cwd").resolve(strict=True), "uid": proc.stat().st_uid}
    for item in (proc / "environ").read_bytes().split(b"\0"):
        name, _, value = item.partition(b"=")
        if os.fsdecode(name) in allowed and value:
            info[os.fsdecode(name)] = os.fsdecode(value)
    require((proc / "exe").samefile(APP / "grade-business"), "平台在配置读取期间已更换")
    return info


def legacy_config():
    """用途 仅在首次发布时从同机旧平台的受管配置读取备案模型。
    参数 无。
    返回值 旧模型策略和模型环境白名单，未运行、已迁移或未配置时失败。
    """
    source = platform_environment()
    require(source and "REVIEW_SERVICE_TOKEN" not in source, "无可直接承接的旧平台，请先准备私有配置")
    filename = source.get("GRADE_BUSINESS_FILING_AI_CONFIG", "config/filing-audit.deepseek.local.json")
    path = source["cwd"] / filename
    require(path.parent == APP / "config" and path.suffix == ".json", "旧配置不在平台受管目录")
    raw = read(path, private=False, owners={os.geteuid(), source["uid"]})
    model = json.loads(raw)
    require(isinstance(model, dict) and model, "旧配置不是有效的模型档案")
    if model.get("api_key"):
        require(not path.stat().st_mode & 0o077, "旧配置含内嵌凭据，需先在主机限制权限")
    return model, {key: source[key] for key in CHANNELS if key in source}


def validate(model, env, *, require_pdf=True):
    """用途 验证审核与解析配置、模型类型、视觉开关、服务身份及脱敏明细政策。
    参数 model 为无内嵌密钥的审核策略，env 是本机服务配置。
    返回值 无，缺凭据或混用了不同通道则中止。
    """
    require(isinstance(model, dict) and not model.get("api_key")
            and set(env) <= CHANNELS | SYSTEM and len(env.get("REVIEW_SERVICE_TOKEN", "")) >= 32
            and env.get("REVIEW_AUDIT_CALL_CONTENT", "false") in {"true", "false"},
            "审核服务配置不完整")
    if "FILING_AUDIT_POLICY_JSON" in env:
        check_policy(env["FILING_AUDIT_POLICY_JSON"])
    enabled = env.get("DBFP_ENABLED", "true")
    require(enabled in {"true", "false"}, "PDF 解析开关须为布尔值")
    if enabled == "true" and require_pdf:
        require(env.get("DBFP_TOKEN") and env.get("DBFP_ENDPOINT", "").startswith("https://")
                and re.fullmatch(r"[1-9][0-9]*", env.get("DBFP_MAX_CONCURRENCY", "2")),
                "请核对 PDF 解析端点、服务令牌和并发配置")
    if "text" in model or "vision" in model:
        require(model.get("text") and env.get("REVIEW_TEXT_API_KEY")
                and not SINGLE.intersection(env), "文本通道配置缺失或混用了旧模型")
        if model.get("include_images", True):
            require(model.get("vision") and env.get("REVIEW_VISION_API_KEY"), "视觉通道缺少独立配置")
    else:
        require(env.get("DEEPSEEK_API_KEY") and not ROUTED.intersection(env), "旧模型凭据缺失或混用")


def save_settings(folder, config, env):
    """用途 写入审核服务专用目录及只读的模型档案。
    参数 folder 是私有配置目录或本机回滚快照，config 为策略，env 为服务变量。
    返回值 无，写入或自检失败时停止。
    """
    body = encode(env)
    directory = folder / "lan"
    directory.mkdir(mode=0o700)
    os.chown(directory, os.geteuid(), 65532)
    directory.chmod(0o750)
    install(directory / "filing-audit.json", json.dumps(config, ensure_ascii=False), shared=True)
    install(folder / "reviewer.env", body)
    require(settings(folder / "reviewer.env") == env, "审核配置写入校验失败")


def provision(revision):
    """用途 首次发布在原服务器本地生成独立凭据，不覆盖平台已有配置。
    参数 revision 为候选审核版本。
    返回值 可供发布的审核策略及变量，已有配置不完整或冲突时失败。
    """
    gateway = APP / "reviewer.env"
    server = HOME / "reviewer.env"
    model_path = HOME / "lan/filing-audit.json"
    override = runtime_dbfp()
    if not os.path.lexists(server):
        require(not os.path.lexists(gateway) and not os.path.lexists(model_path.parent),
                "已有部分配置，拒绝自动接管")
        model, env = legacy_config()
        embedded = model.pop("api_key", "")
        if embedded:
            env.setdefault("DEEPSEEK_API_KEY", embedded)
        env.update(REVIEW_SERVICE_TOKEN=secrets.token_hex(32), REVIEW_AUDIT_CALL_CONTENT="false",
                   REVIEW_REVISION=revision, REVIEW_CONFIG_DIR=str(model_path.parent))
        env.update(override)
        validate(model, env)
        save_settings(HOME, model, env)
    env = settings(server)
    require(env.get("REVIEW_CONFIG_DIR") == str(model_path.parent), "仅允许受管模型目录")
    config = json.loads(read(model_path, private=False))
    if override:
        env = {**env, **override}
        validate(config, env)
        install(server, encode(env))
    validate(config, env)
    # 仅补齐候选快照，旧策略和已有回滚快照均保持原样。
    config.setdefault("semantic_quality", True)
    require(isinstance(config["semantic_quality"], bool), "文字质量审核开关须为布尔值")
    client = {"REVIEW_SERVICE_TOKEN": env["REVIEW_SERVICE_TOKEN"], "REVIEW_SERVICE_URL": SERVER}
    if not os.path.lexists(gateway):
        install(gateway, encode(client))
    require(settings(gateway) == client, "平台与服务的连接配置不一致，请在本机协调")
    return config, {**env, "REVIEW_REVISION": revision}


def probe(revision, token):
    """用途 仅在回环地址检查版本、健康、受保护接口及模型能力，不发起推理。
    参数 revision 为已核对的构建版本，token 为服务令牌。
    返回值 无，不接受重定向或缺失的文本通道。
    """
    conn = http.client.HTTPConnection("127.0.0.1", 18446, timeout=5)
    try:
        for path in ("/readyz", "/version", "/v1/profile"):
            headers = {"Authorization": "Bearer " + token} if path == "/v1/profile" else {}
            conn.request("GET", path, headers=headers)
            reply = conn.getresponse()
            require(reply.status == 200, "独立审核探针失败")
            data = json.loads(reply.read(16384))
            if path == "/readyz":
                require(data.get("status") == "ready", "审核进程未就绪")
            elif path == "/version":
                require(data.get("revision") == revision and data.get("apiVersion") == "v1"
                        and data.get("service") == "DBFilingReviewer", "审核服务身份不符")
            else:
                require(data.get("revision") == revision and data.get("profile")
                        and data.get("textEnabled") is True, "审核能力未就绪")
    finally:
        conn.close()


def image_id(revision):
    """用途 确保当前标签仍指向受信审核镜像。
    参数 revision 为候选或回退版本。
    返回值 通过 OCI 构建标签校验的镜像 ID。
    """
    require(re.fullmatch("[a-f0-9]{40}", revision), "非法镜像版本")
    label = '{{index .Config.Labels "org.opencontainers.image.revision"}} {{.Id}}'
    result = run(["docker", "image", "inspect", "--format", label, "dbfilingreviewer:" + revision])
    require(re.fullmatch(revision + " sha256:[0-9a-f]{64}", result), "审核镜像标识不符")
    return result.split()[1]


def snapshot(revision, model, env):
    """用途 在切换之前固化受信镜像、Compose 文件与服务器私有配置。
    参数 revision 为预审版本，model 为模型策略，env 为已核验服务配置。
    返回值 仅包含版本、不可变镜像 ID 和本地快照名的发布记录。
    """
    identity = image_id(revision)
    folder = Path(tempfile.mkdtemp(prefix="release-", dir=HOME))
    save_settings(folder, model, env)
    install(folder / "compose.lan.yaml", DEFINITION.read_text())
    return {"sha": revision, "image": identity, "folder": folder.name}


def compose(record, *arguments):
    """用途 避免主机无关环境覆盖配置，从本地受管快照调用固定项目的 Compose。
    参数 record 是本次操作的发布记录，arguments 是受控的子命令。
    返回值 仅供内部判断的短输出，错误时不输出完整日志。
    """
    require(re.fullmatch("release-[a-zA-Z0-9_-]+", record["folder"]), "发布快照位置异常")
    folder = HOME / record["folder"]
    env = settings(folder / "reviewer.env")
    config = json.loads(read(folder / "lan/filing-audit.json", private=False))
    # 旧版本快照可能先于 PDF 解析默认开启生成，不能因其没有解析配置而阻止切版或回退。
    validate(config, env, require_pdf=False)
    require(env["REVIEW_REVISION"] == record["sha"], "发布快照与版本不符")
    env["REVIEW_CONFIG_DIR"] = str(folder / "lan")
    return run(["docker", "compose", "--env-file", "/dev/null", "-p", "dbfilingreviewer-lan",
                "-f", str(folder / "compose.lan.yaml"), *arguments], env=env, timeout=2220)


def verify(record):
    """用途 发布、回退及同版复核均确认部署身份和平台令牌实际可用。
    参数 record 是要核对的已发布审核服务。
    返回值 无，容器未就绪、版本不符或认证失败时中止。
    """
    require(image_id(record["sha"]) == record["image"], "审核镜像摘要已改变")
    client = settings(APP / "reviewer.env")
    require(client.get("REVIEW_SERVICE_URL") == SERVER, "平台连接未指向本机审核服务")
    probe(record["sha"], client["REVIEW_SERVICE_TOKEN"])


def start(record):
    """用途 只启动本机已验证镜像，不拉取、不重建，也不移除数据卷。
    参数 record 是候选或回退版本。
    返回值 无，启动或探针失败时交由事务回滚。
    """
    require(image_id(record["sha"]) == record["image"], "备份的审核镜像已变化")
    compose(record, "up", "-d", "--no-build", "--pull", "never", "--wait",
            "--wait-timeout", "120", "reviewer")
    verify(record)


def release(action, revision, expected):
    """用途 在发布锁内接管首发、检查版本、停用、恢复和回退独立审核服务。
    参数 action 为操作名，revision 为受信主线版本，expected 为人工确认的在用版本。
    返回值 无，失败时尽力恢复原版本并保留本机快照。
    """
    transaction = HOME / "pending.json"
    require(not os.path.lexists(transaction), "上次切换中断，请先核对本机发布快照")
    state = HOME / "release.json"
    old = json.loads(read(state)) if os.path.lexists(state) else {}
    current = old.get("current")
    disabled = old.get("disabled", False)
    if action != "deploy":
        require(current and current["sha"] == expected, "当前版本与人工确认的版本不同")
    if action in ("verify", "model-check"):
        require(not disabled, "独立审核服务已经停用")
        verify(current)
        if action == "model-check":
            require(revision == expected, "仅允许对当前主线运行合成验收")
            compose(current, "exec", "-T", "reviewer", "/usr/local/bin/reviewer", "filing-model-smoke")
            print("合成验收通过，文本计算与视觉读图均返回有效完整答案")
        return
    if action == "disable":
        platform = platform_environment()
        require(not any(key in platform for key in ("REVIEW_SERVICE_URL", "REVIEW_SERVICE_TOKEN",
                                                    "FILING_REVIEWER_ROUTE")),
                "平台仍绑定独立审核服务，请先完成平台停用或回退")
        install(state, json.dumps({**old, "disabled": True}))
        compose(current, "stop", "reviewer")
        return
    require(action in ("deploy", "enable", "rollback") and (action == "enable") == disabled,
            "操作与已记录的停用状态不相符")
    if current:
        require(image_id(current["sha"]) == current["image"], "缺少受信回退镜像")
        compose(current, "config", "--quiet")
        if not disabled:
            token = settings(HOME / current["folder"] / "reviewer.env")["REVIEW_SERVICE_TOKEN"]
            require(settings(APP / "reviewer.env").get("REVIEW_SERVICE_TOKEN") == token,
                    "请先停用平台接入并排空任务，再同时轮换平台与服务凭据")
    if action == "rollback":
        candidate = old.get("previous")
        require(candidate, "没有上一版审核服务")
    else:
        model, env = provision(revision)
        if current and not disabled and current["sha"] == revision:
            folder = HOME / current["folder"]
            previous_env = settings(folder / "reviewer.env")
            previous_config = json.loads(read(folder / "lan/filing-audit.json", private=False))
            if previous_env == env and previous_config == model:
                verify(current)
                return
        candidate = snapshot(revision, model, env)
    compose(candidate, "config", "--quiet")
    if not current:
        require(not compose(candidate, "ps", "--all", "-q", "reviewer"), "拒绝接管无记录的既有容器")
    install(transaction, json.dumps({"candidate": candidate, "before": old}))
    try:
        start(candidate)
        install(state, json.dumps({"current": candidate, "previous": current, "disabled": False}))
    except Exception:
        try:
            if current and not disabled:
                start(current)
            elif current:
                compose(candidate, "stop", "reviewer")
            else:
                # 首发前已确认同项目没有既有容器，只移除本次失败的候选，不动持久卷。
                compose(candidate, "rm", "--stop", "--force", "reviewer")
        except Exception as error:
            raise Failure("恢复失败，请核对服务器 pending.json 与保留的发布快照") from error
        transaction.unlink()
        raise Failure("审核版本未通过验证，已恢复至切换前状态") from None
    transaction.unlink()


def wait_release_lock(lock, timeout=120):
    """用途 与其他仓库串行切换服务，等待期间不读取主线和运行版本。
    参数 lock 为平台发布锁描述符，timeout 为允许等待的秒数。
    返回值 无，成功后调用方持锁，超时拒绝发布，系统错误向上抛出。
    """
    deadline = time.monotonic() + timeout
    while True:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
            return
        except BlockingIOError:
            remaining = deadline - time.monotonic()
            require(remaining > 0, "等待平台发布锁超时，请确认其他仓库发布状态")
            time.sleep(min(0.25, remaining))


def main():
    """用途 与平台发布共用独占锁，在 root 发布账户下核实内网主线。
    参数 无，接收离线脚本的操作、候选版本、确认版本和公开仓库地址。
    返回值 无，过期、越权、配置失败或验收失败时由入口返回非零状态。
    """
    action, revision, expected, repo = sys.argv[1:]
    require(os.geteuid() == 0 and re.fullmatch("[0-9a-f]{40}", revision), "发布版本或账户不符")
    require(re.fullmatch(r"https?://[a-z0-9.-]+(:[0-9]+)?/admin/dbfilingreviewer\.git", repo.lower()),
            "内网仓库不符")
    require(APP.is_dir() and APP.resolve() == APP and APP.stat().st_uid == 0
            and not APP.stat().st_mode & 0o022, "未找到受管平台目录")
    HOME.mkdir(mode=0o700, exist_ok=True)
    require(HOME.resolve() == HOME and HOME.stat().st_uid == 0
            and stat.S_IMODE(HOME.stat().st_mode) == 0o700, "审核配置目录不受保护")
    lock = os.open(APP / ".deploy.lock", os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    try:
        wait_release_lock(lock)
        latest = run(["git", "ls-remote", "--exit-code", repo, "refs/heads/main"])
        require(latest == revision + "\trefs/heads/main", "内网主线已更新，拒绝过期操作")
        release(action, revision, expected)
        print(f"审核服务 {action} 验证完成，主线 {revision}")
    finally:
        os.close(lock)


if __name__ == "__main__":
    try:
        main()
    except Failure as error:
        sys.exit(str(error))
    except Exception:
        sys.exit("审核发布失败，请核对本机配置、发布锁、镜像及受管目录")
