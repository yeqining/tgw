# 可脚本化的假上游：按调用顺序返回预设的 Chat Completions 流式响应。
# 用途：验证 OpenWorker 引擎的工具往返、故障注入与重试计数。
import json
import os
import sys
import time
import threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

SCRIPT = {}
SCRIPT_PATH = ""
CALLS = []
LOCK = threading.Lock()


def load_script(path):
    global SCRIPT, SCRIPT_PATH
    SCRIPT_PATH = path
    with open(path, encoding="utf-8") as f:
        SCRIPT = {int(k): v for k, v in json.load(f).items()}


def sse(obj):
    return ("data: " + json.dumps(obj, ensure_ascii=False) + "\n\n").encode("utf-8")


def chunk_obj(cid, model, delta, finish=None):
    """一帧 chat.completion.chunk。"""
    return {
        "id": cid,
        "object": "chat.completion.chunk",
        "created": int(time.time()),
        "model": model,
        "choices": [{"index": 0, "delta": delta, "finish_reason": finish}],
    }


def text_frames(cid, model, text):
    """按 12 字分片输出一段文本，最后 finish_reason=stop。"""
    parts = [text[i:i + 12] for i in range(0, len(text), 12)] or [""]
    frames = [chunk_obj(cid, model, {"role": "assistant", "content": parts[0]})]
    for p in parts[1:]:
        frames.append(chunk_obj(cid, model, {"content": p}))
    frames.append(chunk_obj(cid, model, {}, "stop"))
    return frames


def tool_frames(cid, model, calls):
    """按 index 分片输出 tool_calls，最后 finish_reason=tool_calls。"""
    frames = [chunk_obj(cid, model, {"role": "assistant", "content": ""})]
    for i, c in enumerate(calls):
        frames.append(chunk_obj(cid, model, {
            "tool_calls": [{
                "index": i,
                "id": c["id"],
                "type": "function",
                "function": {"name": c["name"], "arguments": json.dumps(c["args"], ensure_ascii=False)},
            }]
        }))
    frames.append(chunk_obj(cid, model, {}, "tool_calls"))
    return frames


class H(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *a):
        pass

    def _send_json(self, code, obj):
        payload = json.dumps(obj, ensure_ascii=False).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    def do_POST(self):
        n = int(self.headers.get("Content-Length", "0"))
        body = json.loads(self.rfile.read(n) or b"{}")
        with LOCK:
            # 仅用本机合成请求。保留运行头是否存在，不存储任何认证信息。
            CALLS.append({"body": body, "has_run_header": "X-TGW-Task-Run" in self.headers})
            idx = len(CALLS)
            step = SCRIPT.get(idx)
        if step is None:
            self._send_json(500, {"error": {"message": "no script for call %d" % idx, "type": "server_error"}})
            return

        kind = step.get("kind", "text")
        if kind == "status":
            self._send_json(step["code"], {"error": {
                "message": step.get("message", "injected"),
                "type": step.get("etype", "server_error"),
                "code": step.get("ecode"),
            }})
            return

        # 流式响应
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-cache")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()

        def write(data):
            self.wfile.write(("%x\r\n" % len(data)).encode() + data + b"\r\n")
            self.wfile.flush()

        cid = "chatcmpl-fake-%d" % idx
        model = body.get("model", "fake")
        try:
            if kind == "tool":
                frames = tool_frames(cid, model, step["calls"])
            else:
                frames = text_frames(cid, model, step.get("text", ""))
            for f in frames:
                write(sse(f))
            if step.get("abort") == "before_usage":
                # 模拟流中断：发完内容后直接断开，不给 usage 与 [DONE]
                self.close_connection = True
                return
            usage = {
                "prompt_tokens": step.get("prompt_tokens", 100),
                "completion_tokens": step.get("completion_tokens", 20),
                "total_tokens": step.get("prompt_tokens", 100) + step.get("completion_tokens", 20),
            }
            write(sse({"id": cid, "object": "chat.completion.chunk", "created": int(time.time()),
                       "model": model, "choices": [], "usage": usage}))
            write(b"data: [DONE]\n\n")
            self.wfile.write(b"0\r\n\r\n")
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError, ConnectionAbortedError):
            pass

    def do_GET(self):
        if self.path == "/__info":
            # 只报自己的身份，不含任何请求内容：调用方用它核对「应答的是我刚启动的那个进程」。
            # 2026-12-21 的教训：旧进程没被停掉时，新进程起在同一端口上会绑定失败并退出，
            # 而调用方照样连得上旧进程，十一个场景全打到了第一个假上游上，脚本早已走完。
            with LOCK:
                info = {"script": os.path.basename(SCRIPT_PATH), "pid": os.getpid(), "calls": len(CALLS)}
            self._send_json(200, info)
            return
        if self.path == "/__calls":
            with LOCK:
                data = json.dumps(CALLS, ensure_ascii=False).encode("utf-8")
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return
        self.send_response(404)
        self.send_header("Content-Length", "0")
        self.end_headers()


if __name__ == "__main__":
    port = int(sys.argv[1])
    load_script(sys.argv[2])
    print("fake listening on", port, flush=True)
    ThreadingHTTPServer(("127.0.0.1", port), H).serve_forever()
