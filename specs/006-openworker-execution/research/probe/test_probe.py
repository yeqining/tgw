"""仅使用临时合成数据，测试核对器会拒绝哪些输入、会输出哪些信息。"""
from contextlib import redirect_stdout
from http.server import ThreadingHTTPServer
from importlib.util import module_from_spec, spec_from_file_location
from io import StringIO
import json
from pathlib import Path
import sqlite3
from tempfile import TemporaryDirectory
from threading import Thread
import unittest
from urllib.request import build_opener, ProxyHandler


def load(name):
    source = Path(__file__).parent / (name + ".py")
    spec = spec_from_file_location(source.stem, source)
    module = module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class ProbeTest(unittest.TestCase):
    def setUp(self):
        tmp = TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.check = load("check-secrets")
        self.check.ROOT = self.root
        (self.root / "out").mkdir()
        self.path = self.root / "out/bridge-sample.stdout.ndjson"

    def test_empty_bad_encoding_non_json_and_duplicate_keys(self):
        self.assertFalse(self.check.scan("sample")[1])
        for data in (b"", b"\n", b"not-json\n", b'{"type":"x"}\nlog\n', b"[]", b"{}",
                     b'{"type":"a","type":"b"}', b'{"type":"\xff"}', b'{"type":"x","n":NaN}'):
            with self.subTest(data=data):
                self.path.write_bytes(data)
                self.assertFalse(self.check.scan("sample")[1])

    def test_nested_and_escaped_fields(self):
        for field in ("messages", "Tools", "raw", "request", "response", "body"):
            frame = {"type": "progress", "items": [{"nested": {field: []}}]}
            self.path.write_text(json.dumps(frame), encoding="utf-8")
            self.assertFalse(self.check.scan("sample")[1])
        self.path.write_bytes(br'{"type":"x","text":"\u0041uthorization"}')
        self.assertFalse(self.check.scan("sample")[1])

    def test_failures_do_not_echo_secrets(self):
        marker = "probe-sentinel"
        self.path.write_text(json.dumps({"type": "text", "text": "Bearer " + marker}), encoding="utf-8")
        message, valid = self.check.scan("sample")
        self.assertFalse(valid)
        self.assertNotIn(marker, message)

    def test_v1_and_historical_frames(self):
        self.path.write_bytes(b'{"type":"session","sessionId":"s"}\n')
        self.assertTrue(self.check.scan("sample")[1])
        obj = {"type": "start", "runId": "r", "generation": 1, "v": 1, "seq": 1,
               "body": {"tools": ["project__read"]}}
        self.path.write_text(json.dumps(obj), encoding="utf-8")
        self.assertTrue(self.check.scan("sample")[1])
        obj["body"]["tools"] = [{"name": "read", "parameters": {}}]
        self.path.write_text(json.dumps(obj), encoding="utf-8")
        self.assertFalse(self.check.scan("sample")[1])

    def test_corr_prefix_and_missing_file(self):
        # T503 的控制通道叫 corr-<标签>；两种前缀都没有时按缺失处理，不算通过。
        self.assertFalse(self.check.scan("sample")[1])
        corr = self.root / "out" / "corr-sample.stdout.ndjson"
        corr.write_bytes(b'{"type":"session","sessionId":"s"}\n')
        msg, passed = self.check.scan("sample")
        self.assertTrue(passed, msg)
        corr.write_bytes(b'{"type":"x","text":"Bearer probe-sentinel"}\n')
        self.assertFalse(self.check.scan("sample")[1])

    def test_evidence_only_prints_counts_and_hashes(self):
        evidence = load("evidence")
        evidence.ROOT = self.root
        marker = "probe-sentinel"
        state = self.root / "state-sample"
        state.mkdir()
        db = sqlite3.connect(state / "runtime.sqlite3")
        try:
            db.executescript("CREATE TABLE events(kind TEXT,data TEXT); CREATE TABLE attempts(id TEXT);")
            db.execute("INSERT INTO events VALUES('tool_finished',?)",
                       (json.dumps({"result": {"isError": True, "text": marker}}),))
            db.commit()
        finally:
            db.close()
        work = self.root / "workdir-sample"
        work.mkdir()
        (work / "summary.md").write_text(marker, encoding="utf-8")
        calls = [{"headers": {"Authorization": marker}, "body": {"messages": [{"role": "tool", "content": marker}]}}]
        (self.root / "out/bridge-sample.calls.json").write_text(json.dumps(calls), encoding="utf-8")
        self.path.write_text(json.dumps({"type": "end", "finalOutput": marker}), encoding="utf-8")
        output = StringIO()
        with redirect_stdout(output):
            evidence.summarize("sample")
        self.assertNotIn(marker, output.getvalue())
        self.assertIn("SHA-256", output.getvalue())
        self.assertIn("isError 的工具结果数 1", output.getvalue())

    def test_fake_does_not_store_auth_headers(self):
        fake = load("fake/server")
        fake.SCRIPT[1] = {"kind": "text", "text": "OK"}
        with ThreadingHTTPServer(("127.0.0.1", 0), fake.H) as server:
            thread = Thread(target=server.serve_forever, daemon=True)
            thread.start()
            try:
                base = f"http://127.0.0.1:{server.server_port}"
                client = build_opener(ProxyHandler({}))
                client.addheaders = [("Authorization", "probe-sentinel"), ("X-TGW-Task-Run", "r")]
                with client.open(base + "/v1/chat/completions", data=b'{"messages":[]}', timeout=5) as response:
                    self.assertIn(b"[DONE]", response.read())
                with client.open(base + "/__calls", timeout=5) as response:
                    calls = json.load(response)
                self.assertEqual(calls, [{"body": {"messages": []}, "has_run_header": True}])
                with client.open(base + "/__info", timeout=5) as response:
                    info = json.load(response)
                # 身份端点只报脚本名、进程号与调用数，不带任何请求内容。
                self.assertEqual(sorted(info), ["calls", "pid", "script"])
                self.assertEqual((info["script"], info["calls"]), ("", 1))
            finally:
                server.shutdown()
                thread.join(timeout=5)


if __name__ == "__main__":
    unittest.main()
