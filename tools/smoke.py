"""FreeToken Router 端到端冒烟：起本地 mock OpenAI 上游，直接驱动 dist/FreeTokenRouter.exe，
验证三种路由模式的选型、连接失败降级、key 透传与流式转发。

用法（标准库即可，无需 pip 安装）：
    python tools/smoke.py

全部通过则打印 ALL PASS 并 exit 0；任一断言失败则 exit 1。
"""
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
EXE = os.path.join(ROOT, "dist", "FreeTokenRouter.exe")

GOOD_KEY = "good-key"
_seen = []            # mock 上游实际收到的 model 名
_lock = threading.Lock()


def free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


class MockUpstream(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):  # 静默
        pass

    # 模拟真实速度差：强模型慢、快模型快，否则本地响应快到分不出档位
    DELAYS = {"strong-m": 0.25, "fast-m": 0.02}

    def _reply_error(self, status: int, msg: str) -> None:
        body = json.dumps({"error": {"message": msg}}).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_POST(self):  # noqa: N802
        if not self.path.endswith("/chat/completions"):
            self._reply_error(404, "not found")
            return

        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b"{}"
        try:
            payload = json.loads(raw or b"{}")
        except json.JSONDecodeError:
            self._reply_error(400, "bad json")
            return

        if self.headers.get("Authorization") != f"Bearer {GOOD_KEY}":
            self._reply_error(401, "invalid api key")
            return

        model = payload.get("model")
        with _lock:
            _seen.append(model)

        time.sleep(self.DELAYS.get(model, 0.05))

        body = json.dumps(payload).encode()
        if payload.get("stream"):
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Connection", "close")
            self.end_headers()
            chunk = {"choices": [{"delta": {"content": "hi"}}], "usage": {"completion_tokens": 3}}
            self.wfile.write(("data: " + json.dumps(chunk) + "\n\n").encode())
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
            self.close_connection = True
        else:
            out = {
                "id": "chatcmpl-smoke",
                "object": "chat.completion",
                "model": model,
                "choices": [{"index": 0, "message": {"role": "assistant", "content": "hi"}, "finish_reason": "stop"}],
                "usage": {"completion_tokens": 3},
            }
            data = json.dumps(out).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)

    def do_GET(self):  # noqa: N802
        if self.path == "/seen":
            with _lock:
                data = json.dumps(_seen).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(data)))
            self.end_headers()
            self.wfile.write(data)
            return
        self._reply_error(404, "not found")


class QuietServer(ThreadingHTTPServer):
    """网关读完响应就关连接，mock 侧的下一次读取会收到 RST，属正常现象，别刷栈。"""

    def handle_error(self, request, client_address):
        pass


def start_upstream() -> tuple[ThreadingHTTPServer, int]:
    port = free_port()
    server = QuietServer(("127.0.0.1", port), MockUpstream)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server, port


def http_post(url: str, payload: dict) -> tuple[int, str]:
    data = json.dumps(payload).encode()
    req = urllib.request.Request(url, data=data, headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            return resp.status, resp.read().decode()
    except urllib.error.HTTPError as err:
        return err.code, err.read().decode()


def wait_port(port: int, timeout_s: float) -> None:
    deadline = time.time() + timeout_s
    while time.time() < deadline:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=0.2):
                return
        except OSError:
            time.sleep(0.05)
    raise RuntimeError(f"port {port} not ready in {timeout_s}s")


def build_config(api_port: int, up_port: int) -> dict:
    return {
        "listen": "127.0.0.1",
        "port": api_port,
        "open_browser": False,
        "channels": [
            {
                "name": "dead",
                "base_url": "http://127.0.0.1:1",
                "api_keys": ["nope"],
                "models": ["strong-m"],
                "enabled": True,
            },
            {
                "name": "up",
                "base_url": f"http://127.0.0.1:{up_port}",
                "api_keys": [GOOD_KEY],
                "models": ["fast-m", "strong-m"],
                "enabled": True,
            },
        ],
        "profiles": {
            "strong-m": {"capability": 90, "speed_tier": "medium"},
            "fast-m": {"capability": 60, "speed_tier": "ultra"},
        },
    }


def run() -> bool:
    if not os.path.exists(EXE):
        print(f"[FAIL] 未找到 {EXE}，请先运行 build.bat")
        return False

    server, up_port = start_upstream()
    api_port = free_port()
    tmp = tempfile.mkdtemp(prefix="freetoken-router-smoke-")
    shutil.copy(EXE, os.path.join(tmp, "FreeTokenRouter.exe"))
    with open(os.path.join(tmp, "config.json"), "w", encoding="utf-8") as fh:
        json.dump(build_config(api_port, up_port), fh, ensure_ascii=False, indent=2)

    proc = subprocess.Popen([os.path.join(tmp, "FreeTokenRouter.exe")], cwd=tmp,
                            stdout=subprocess.DEVNULL, stderr=subprocess.STDOUT)
    ok = True
    try:
        wait_port(api_port, 8)
        url = f"http://127.0.0.1:{api_port}/v1/chat/completions"

        def chat(model: str, text: str, stream: bool = False):
            with _lock:
                _seen.clear()
            start = time.time()
            code, body = http_post(url, {
                "model": model,
                "messages": [{"role": "user", "content": text}],
                "stream": stream,
            })
            elapsed = (time.time() - start) * 1000
            with _lock:
                hits = list(_seen)
            return code, body, hits, elapsed

        cases = []

        # 1) auto-smart：dead 渠道连接失败，应降级到 up 渠道的强模型
        code, body, hits, ms = chat("auto-smart", "随便聊聊")
        ok &= code == 200 and hits == ["strong-m"]
        cases.append(("auto-smart 能力优先 + 连接失败降级", code == 200 and hits == ["strong-m"], code, hits, ms))

        # 2) auto-fast：速度优先应选 fast-m
        code, body, hits, ms = chat("auto-fast", "随便聊聊")
        ok &= code == 200 and hits == ["fast-m"]
        cases.append(("auto-fast 速度优先选快模型", code == 200 and hits == ["fast-m"], code, hits, ms))

        # 3) auto-balance 简单请求 → 快模型
        code, body, hits, ms = chat("auto-balance", "帮我翻译一下这句话")
        ok &= code == 200 and hits == ["fast-m"]
        cases.append(("auto-balance 简单请求走快模型", code == 200 and hits == ["fast-m"], code, hits, ms))

        # 4) auto-balance 复杂请求 → 强模型（含 dead 渠道降级）
        code, body, hits, ms = chat(
            "auto-balance",
            "请设计一个分布式架构，分析并发下的性能瓶颈，并给出实现方案与复杂度对比",
        )
        ok &= code == 200 and hits == ["strong-m"]
        cases.append(("auto-balance 复杂请求走强模型", code == 200 and hits == ["strong-m"], code, hits, ms))

        # 5) 流式：应返回 200 且 body 含 SSE 内容
        code, body, hits, ms = chat("auto-fast", "流式一下", stream=True)
        ok &= code == 200 and "hi" in body and "data:" in body
        cases.append(("流式 SSE 转发", code == 200 and "hi" in body and "data:" in body, code, hits, ms))

        # 6) 具体模型名：直接命中 up:fast-m
        code, body, hits, ms = chat("fast-m", "直连模型")
        ok &= code == 200 and hits == ["fast-m"]
        cases.append(("指定模型名直连", code == 200 and hits == ["fast-m"], code, hits, ms))

        # 7) model=auto：按设置里的默认路由模式（默认 auto-smart）
        code, body, hits, ms = chat("auto", "默认模式")
        ok &= code == 200 and hits == ["strong-m"]
        cases.append(("model=auto 走默认路由模式", code == 200 and hits == ["strong-m"], code, hits, ms))

        print("\n=== FreeToken Router 端到端冒烟 ===")
        for name, passed, code, hits, ms in cases:
            mark = "PASS" if passed else "FAIL"
            print(f"  [{mark}] {name}  (HTTP {code}, 选择 {hits or ['—']}, {ms:.0f} ms)")

        stats_path = os.path.join(tmp, "stats.json")
        # 统计是 3 秒 debounce 落盘，轮询等待而不是立刻检查
        stats_ok = False
        deadline = time.time() + 6
        while time.time() < deadline:
            if os.path.exists(stats_path):
                stats_ok = True
                break
            time.sleep(0.2)
        if stats_ok:
            with open(stats_path, encoding="utf-8") as fh:
                st = json.load(fh)
            models = st.get("models", {})
            keys = st.get("keys", {})
            print(f"  [INFO] stats.json 已生成：{len(models)} 个模型 / {len(keys)} 把 key")
        else:
            print("  [FAIL] stats.json 未生成")
            ok = False

        print("=== ALL PASS ===" if ok else "=== FAILURES ===")
        return ok
    finally:
        proc.kill()
        proc.wait(timeout=5)
        shutil.rmtree(tmp, ignore_errors=True)
        server.shutdown()
        server.server_close()


if __name__ == "__main__":
    if hasattr(sys.stdout, "reconfigure"):
        sys.stdout.reconfigure(encoding="utf-8")
    sys.exit(0 if run() else 1)
