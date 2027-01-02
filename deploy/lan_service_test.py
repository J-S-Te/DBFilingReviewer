"""内网独立审核发布的离线验证，不读取宿主进程、真实凭据或 Docker。"""
import fcntl
import json
from pathlib import Path
import stat
import tempfile
import unittest
from unittest import mock

import lan_service as service


class SharedReleaseLock(unittest.TestCase):
    def test_retry_then_hold_exclusive(self):
        """用途 验证其他仓库释放发布锁后本仓再独占，不能越过正在执行的事务。
        参数 self 为临时文件上的互斥用例。
        返回值 无，提前进入或未取得独占锁时测试失败。
        """
        with tempfile.NamedTemporaryFile() as platform, open(platform.name, "rb") as reviewer:
            fcntl.flock(platform, fcntl.LOCK_EX)
            with mock.patch("time.sleep", side_effect=lambda _: fcntl.flock(platform, fcntl.LOCK_UN)):
                service.wait_release_lock(reviewer.fileno())
            with self.assertRaises(BlockingIOError):
                fcntl.flock(platform, fcntl.LOCK_EX | fcntl.LOCK_NB)

    def test_timeout_keeps_owner(self):
        """用途 验证长时间竞争必须停止，不能破坏持锁者或继续发布。
        参数 self 为临时文件上的超时用例。
        返回值 无，超时未明确失败或占用者丢锁时测试失败。
        """
        with tempfile.NamedTemporaryFile() as platform, open(platform.name, "rb") as reviewer:
            fcntl.flock(platform, fcntl.LOCK_EX)
            with self.assertRaisesRegex(service.Failure, "发布锁"):
                service.wait_release_lock(reviewer.fileno(), timeout=0.01)
            with self.assertRaises(BlockingIOError):
                fcntl.flock(reviewer, fcntl.LOCK_EX | fcntl.LOCK_NB)


class LocalRelease(unittest.TestCase):
    # 用途 以临时配置和模拟运行记录隔离服务发布。
    # 参数 self 是当前用例。
    # 返回值 无，清理时还原所有模拟对象和临时目录。
    def setUp(self):
        scratch = tempfile.TemporaryDirectory()
        self.addCleanup(scratch.cleanup)
        root = Path(scratch.name).resolve()
        self.root = root
        self.app, self.home = root / "platform", root / "reviewer"
        self.app.mkdir()
        self.home.mkdir(mode=0o700)
        definition = root / "compose.lan.yaml"
        definition.write_text("name: dbfilingreviewer-lan\n")
        self.env = {"DEEPSEEK_API_KEY": "isolated-fixture-only",
                    "DBFP_ENDPOINT": "https://127.0.0.1:18449/v1/parse",
                    "DBFP_TOKEN": "isolated-fixture-only"}
        self.legacy = {"observe_source_reads": True, "include_images": False}
        self.created = False
        self.live = ""
        self.history = []
        self.fail_revision = ""
        self.a, self.b = "a" * 40, "b" * 40

        # 用途 模拟镜像查询和 Compose 生命周期，防止测试访问服务器。
        # 参数 command 为构造的本机命令，kwargs 为测试专用环境和超时。
        # 返回值 可供验证发布路径的合成结果。
        def run(command, **kwargs):
            if command[:3] == ["docker", "image", "inspect"]:
                return command[-1].split(":")[-1] + " sha256:" + command[-1][-1] * 64
            if command[:2] != ["docker", "compose"]:
                raise AssertionError("不应访问其他命令")
            env = kwargs["env"]
            if "ps" in command:
                return "fake" if self.created else ""
            if "up" in command:
                self.created = True
                self.live = env["REVIEW_REVISION"]
                self.history.append(self.live)
            if "rm" in command:
                self.created = False
                self.live = ""
            if "stop" in command:
                self.live = ""
            return ""

        # 用途 注入预定的候选服务故障并核对当前生效版本。
        # 参数 revision 为合成版本，token 是测试专用随机值。
        # 返回值 无，版本不一致或命中故障时失败。
        def check(revision, token):
            self.assertEqual(self.live, revision)
            if self.live == self.fail_revision:
                raise service.Failure("探针拒绝")
            self.assertGreaterEqual(len(token), 32)

        self.platform_env = {}
        self.read_legacy = service.legacy_config
        patch = mock.patch.multiple(
            service, HOME=self.home, APP=self.app, DEFINITION=definition,
            RUNTIME_DBFP=root / ".dbfp-runtime.json",
            run=run, probe=check, legacy_config=lambda: (self.legacy.copy(), self.env.copy()),
            platform_environment=lambda: self.platform_env.copy(),
        )
        patch.start()
        self.addCleanup(patch.stop)
        fake = mock.patch.object(service.os, "chown")
        fake.start()
        self.addCleanup(fake.stop)

    # 用途 验证首次改造只在宿主生成平台令牌并保留原审核策略。
    # 参数 self 提供合成旧配置与无数据库的模拟服务。
    # 返回值 无，模型密钥进入平台、审核开关丢失或同版重复重启时失败。
    def test_first_release_and_replay(self):
        service.release("deploy", self.a, "")
        model = json.loads((self.home / "lan/filing-audit.json").read_text())
        self.assertTrue(model["observe_source_reads"])
        self.assertFalse(model["include_images"])
        gateway = self.app / "reviewer.env"
        self.assertEqual(stat.S_IMODE(gateway.stat().st_mode), 0o600)
        client = service.settings(gateway)
        server = service.settings(self.home / "reviewer.env")
        self.assertEqual(set(client), {"REVIEW_SERVICE_URL", "REVIEW_SERVICE_TOKEN"})
        self.assertEqual(client["REVIEW_SERVICE_TOKEN"], server["REVIEW_SERVICE_TOKEN"])
        self.assertNotIn(self.env["DEEPSEEK_API_KEY"], gateway.read_text())
        self.env.clear()
        service.release("deploy", self.a, "")
        self.assertEqual(self.history, [self.a])

    # 用途 检查存量配置默认开启质量审核，显式关闭仍保持。
    # 参数 self 提供独立的模拟发布目录。
    # 返回值 无，发布修改旧档或错误执行计费探针时失败。
    def test_quality_and_explicit_model_probe(self):
        service.release("deploy", self.a, "")
        self.assertTrue(service.provision(self.a)[0]["semantic_quality"])
        config = self.home / "lan/filing-audit.json"
        config.write_text(json.dumps({**self.legacy, "semantic_quality": False}))
        self.assertFalse(service.provision(self.a)[0]["semantic_quality"])
        with mock.patch.object(service, "compose") as execute:
            service.release("verify", self.a, self.a)
            with self.assertRaises(service.Failure):
                service.release("model-check", self.a, self.b)
            execute.assert_not_called()
            service.release("model-check", self.a, self.a)
            self.assertEqual(execute.call_args.args[1:], (
                "exec", "-T", "reviewer", "/usr/local/bin/reviewer", "filing-model-smoke"))

    def test_optional_filing_policy(self):
        """用途 验证本机环境可以按版本传递审核规则开关。
        参数 self 为隔离的服务环境。
        返回值 无，允许字段无法保存或透传时失败。
        """
        raw = '{"version":"fixture","filingValueChecks":true,"filingRelationChecks":false}'
        env = dict(self.env, REVIEW_SERVICE_TOKEN="a" * 32, FILING_AUDIT_POLICY_JSON=raw)
        service.validate(self.legacy, env)
        self.assertIn("FILING_AUDIT_POLICY_JSON=" + raw, service.encode(env))
        for invalid in ('{"version":"bad","filingValueChecks":"false"}', '{"version":""}',
                        '{"version":"${PATH}"}', raw + "\nEXTRA=value", "not-json"):
            env["FILING_AUDIT_POLICY_JSON"] = invalid
            with self.assertRaises(service.Failure):
                service.validate(self.legacy, env)
        with self.assertRaises(service.Failure):
            service.encode({"REVIEW_SERVICE_TOKEN": raw})

    # 用途 检查解析默认开启且必须配齐 HTTPS 端点与独立服务令牌，显式 false 才可停用。
    # 参数 self 为本机隔离的配置环境。
    # 返回值 无，配置启用不完整或停用时依赖解析器会失败。
    def test_pdf_settings(self):
        env = dict(self.env, REVIEW_SERVICE_TOKEN="a" * 32)
        env.pop("DBFP_ENDPOINT", None)
        env.pop("DBFP_TOKEN", None)
        env.pop("DBFP_ENABLED", None)
        service.validate(self.legacy, env, require_pdf=False)
        with self.assertRaises(service.Failure):
            service.validate(self.legacy, env)
        env["DBFP_ENABLED"] = "false"
        service.validate(self.legacy, env)
        env.update(DBFP_ENABLED="true", DBFP_TIMEOUT="5m", DBFP_MAX_CONCURRENCY="2")
        with self.assertRaises(service.Failure):
            service.validate(self.legacy, env)
        env.update(DBFP_ENDPOINT="https://127.0.0.1:18449/v1/parse", DBFP_TOKEN="fixture")
        service.validate(self.legacy, env)
        env["DBFP_ENDPOINT"] = "http://invalid.example/v1/parse"
        with self.assertRaises(service.Failure):
            service.validate(self.legacy, env)

    # 用途 验证发布工作树提供的临时 PDF 配置补入私有 reviewer.env，拒绝非受控键与宽权限。
    # 参数 self 提供隔离的发布树和模拟服务。
    # 返回值 无，配置未持久化、越权覆盖或权限异常仍被接受时失败。
    def test_pdf_runtime_configuration(self):
        runtime = self.root / ".dbfp-runtime.json"
        self.env.pop("DBFP_ENDPOINT", None)
        self.env.pop("DBFP_TOKEN", None)
        with self.assertRaises(service.Failure):
            service.release("deploy", self.a, "")
        self.assertFalse((self.home / "reviewer.env").exists())
        payload = {"DBFP_ENDPOINT": "https://127.0.0.1:18449/v1/parse",
                   "DBFP_TOKEN": "isolated-fixture-only"}
        runtime.write_text(json.dumps(payload))
        runtime.chmod(0o600)
        service.release("deploy", self.a, "")
        server = service.settings(self.home / "reviewer.env")
        self.assertEqual((server["DBFP_ENDPOINT"], server["DBFP_TOKEN"]),
                         (payload["DBFP_ENDPOINT"], payload["DBFP_TOKEN"]))
        record = json.loads((self.home / "release.json").read_text())
        snapshot = service.settings(self.home / record["current"]["folder"] / "reviewer.env")
        self.assertEqual((snapshot["DBFP_ENDPOINT"], snapshot["DBFP_TOKEN"]),
                         (payload["DBFP_ENDPOINT"], payload["DBFP_TOKEN"]))
        runtime.write_text(json.dumps({**payload, "REVIEW_SERVICE_TOKEN": "bad"}))
        with self.assertRaises(service.Failure):
            service.release("deploy", self.b, "")
        runtime.write_text(json.dumps(payload))
        runtime.chmod(0o644)
        with self.assertRaises(service.Failure):
            service.release("deploy", self.b, "")

    # 用途 验证旧版本快照没有 DBFP 配置时仍可核对 Compose，缺失解析配置的新发布继续被拒绝。
    # 参数 self 提供已发布版本快照和模拟服务。
    # 返回值 无，旧快照被误拦、越权放宽或新发布放松校验时失败。
    def test_legacy_snapshot_without_pdf_config(self):
        service.release("deploy", self.a, "")
        record = json.loads((self.home / "release.json").read_text())["current"]
        folder = self.home / record["folder"]
        snapshot = service.settings(folder / "reviewer.env")
        for key in ("DBFP_ENDPOINT", "DBFP_TOKEN", "DBFP_ENABLED"):
            snapshot.pop(key, None)
        (folder / "reviewer.env").write_text(service.encode(snapshot))
        service.compose(record, "config", "--quiet")
        server = service.settings(self.home / "reviewer.env")
        server.pop("DBFP_ENDPOINT", None)
        server.pop("DBFP_TOKEN", None)
        (self.home / "reviewer.env").write_text(service.encode(server))
        with self.assertRaises(service.Failure):
            service.provision(self.b)

    # 用途 检查旧单通道文件内凭据迁出以及双通道缺少密钥时中止。
    # 参数 self 提供合成通道配置。
    # 返回值 无，混用通道、丢失原开关或缺少授权仍发布时失败。
    def test_model_configuration(self):
        self.env.clear()
        with self.assertRaises(service.Failure):
            service.release("deploy", self.a, "")
        self.legacy.update(text={"model": "synthetic"}, include_images=True)
        self.env["REVIEW_TEXT_API_KEY"] = "fixture"
        with self.assertRaises(service.Failure):
            service.release("deploy", self.a, "")
        self.assertFalse((self.app / "reviewer.env").exists())
        self.assertFalse(self.history)
        self.legacy = {"api_key": "synthetic-model-key"}
        self.env.clear()
        self.env.update({"DBFP_ENDPOINT": "https://127.0.0.1:18449/v1/parse", "DBFP_TOKEN": "isolated-fixture-only"})
        service.release("deploy", self.a, "")
        self.assertNotIn("api_key", (self.home / "lan/filing-audit.json").read_text())
        self.assertEqual(service.settings(self.home / "reviewer.env")["DEEPSEEK_API_KEY"],
                         "synthetic-model-key")

    # 用途 验证首次探针失败只移除本次容器且允许重试，已有未知容器不能接管。
    # 参数 self 提供合成服务生命周期。
    # 返回值 无，失败后遗留服务、拒绝安全重试或接管旧容器时失败。
    def test_first_failure(self):
        self.created = True
        with self.assertRaises(service.Failure):
            service.release("deploy", self.a, "")
        self.assertTrue(self.created)
        self.created = False
        self.fail_revision = self.a
        with self.assertRaises(service.Failure):
            service.release("deploy", self.a, "")
        self.assertFalse(self.created)
        self.fail_revision = ""
        service.release("deploy", self.a, "")
        self.assertEqual(self.live, self.a)

    # 用途 验证发布探针失败恢复上一版本，人工回退拒绝错误的在线版本。
    # 参数 self 使用模拟部署命令和指定失败版本。
    # 返回值 无，回滚遗漏、错误路由或错误版本被接受时失败。
    def test_rollback(self):
        service.release("deploy", self.a, "")
        self.fail_revision = self.b
        with self.assertRaises(service.Failure):
            service.release("deploy", self.b, "")
        self.assertEqual(self.history, [self.a, self.b, self.a])
        self.fail_revision = ""
        service.release("deploy", self.b, "")
        with self.assertRaises(service.Failure):
            service.release("rollback", self.b, self.a)
        service.release("rollback", self.b, self.b)
        self.assertEqual(self.live, self.a)

    # 用途 强制停用前核查平台未绑定服务，防止后续推送越过停用状态。
    # 参数 self 提供隔离模拟的运行环境。
    # 返回值 无，误停、擅自拉起或恢复失败时测试失败。
    def test_operator_disable(self):
        service.release("deploy", self.a, "")
        self.platform_env = service.settings(self.app / "reviewer.env")
        with self.assertRaises(service.Failure):
            service.release("disable", self.a, self.a)
        self.assertEqual(self.live, self.a)
        self.platform_env.clear()
        service.release("disable", self.a, self.a)
        self.assertFalse(self.live)
        with self.assertRaises(service.Failure):
            service.release("deploy", self.b, "")
        self.assertFalse(self.live)
        service.release("enable", self.b, self.a)
        self.assertEqual(self.live, self.b)

    # 用途 验证不可接管非本服务的配置，服务密钥轮换须协调双端。
    # 参数 self 是私有配置文件和模拟部署上下文。
    # 返回值 无，文件被覆盖或配错时仍切换即失败。
    def test_refuse_untrusted_settings(self):
        gateway = self.app / "reviewer.env"
        gateway.symlink_to(self.app / "missing")
        with self.assertRaises((OSError, service.Failure)):
            service.release("deploy", self.a, "")
        self.assertTrue(gateway.is_symlink())
        gateway.unlink()
        service.release("deploy", self.a, "")
        gateway.write_text("REVIEW_SERVICE_TOKEN=" + "x" * 40 + "\n")
        with self.assertRaises(service.Failure):
            service.release("deploy", self.b, "")
        self.assertEqual(self.history, [self.a])

    # 用途 验证现有模型路径的承接只读取模型参数，拒绝跳出平台配置目录。
    # 参数 self 提供旧版 JSON 及模拟进程环境。
    # 返回值 无，越权读取或带回非模型数据即失败。
    def test_legacy_boundary(self):
        config = self.app / "config/filing-audit.deepseek.local.json"
        config.parent.mkdir()
        config.write_text(json.dumps(self.legacy))
        self.platform_env = dict(cwd=self.app, uid=service.os.geteuid(), **self.env,
                                 GRADE_BUSINESS_DSN="no-database-access")
        model, values = self.read_legacy()
        self.assertEqual((model, values), (self.legacy, {
            key: value for key, value in self.env.items() if key in service.CHANNELS}))
        self.platform_env["GRADE_BUSINESS_FILING_AI_CONFIG"] = "/tmp/unrelated.json"
        with self.assertRaises(service.Failure):
            self.read_legacy()

    # 用途 检查同版服务显式切换脱敏明细开关时重载配置，并可回退原配置。
    # 参数 self 为同一构建版本的两套本机配置。
    # 返回值 无，只有版本相同且配置未变才应省略启动。
    def test_same_revision_settings(self):
        service.release("deploy", self.a, "")
        path = self.home / "reviewer.env"
        path.write_text(path.read_text().replace("CALL_CONTENT=false", "CALL_CONTENT=true"))
        service.release("deploy", self.a, "")
        self.assertEqual(self.history, [self.a, self.a])
        service.release("rollback", self.a, self.a)
        active = json.loads((self.home / "release.json").read_text())["current"]
        settings = service.settings(self.home / active["folder"] / "reviewer.env")
        self.assertEqual(settings["REVIEW_AUDIT_CALL_CONTENT"], "false")

    # 用途 验证切换中断或正在使用的镜像发生漂移时仍保护运行环境。
    # 参数 self 为隔离的发布快照及模拟镜像标识。
    # 返回值 无，盲目重发、切换或忽略快照冲突时失败。
    def test_unfinished_and_drift(self):
        service.release("deploy", self.a, "")
        pending = self.home / "pending.json"
        pending.write_text("{}")
        with self.assertRaises(service.Failure):
            service.release("deploy", self.a, "")
        pending.unlink()
        with mock.patch.object(service, "image_id", return_value="unexpected"):
            with self.assertRaises(service.Failure):
                service.release("deploy", self.b, "")
        self.assertEqual(self.history, [self.a])


if __name__ == "__main__":
    unittest.main()
