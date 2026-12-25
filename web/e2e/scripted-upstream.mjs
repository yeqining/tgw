// 浏览器端到端测试用的可脚本化假上游（与 tests/drill/owfake_test.go 同一套脚本语义）：
// 按调用顺序返回预设的 Chat Completions 流式响应，供真实宿主与 runner 在受管任务演练里调用。
//
// 脚本与控制接口：
//   POST /__script  {"steps": {"1": {"kind":"text","text":"..."}, "2": {"kind":"tool","calls":[...]}}}
//   GET  /__calls   已收到的推理请求要点（不含认证信息与正文全文）
//   POST /__hold    {"n": 2}  让第 n 次调用卡住，直到 /__release
//   POST /__release {"n": 2}
//   GET  /__stats   就绪探针
// 只监听本机回环地址，不连接外部网络。

import { createServer } from 'node:http';

const port = Number(process.argv[2] ?? '18903');

let steps = {};
let calls = [];
/** @type {Map<number, {promise: Promise<void>, resolve: () => void}>} */
const holds = new Map();

function hold(n) {
  if (!holds.has(n)) {
    let resolve;
    const promise = new Promise((r) => {
      resolve = r;
    });
    holds.set(n, { promise, resolve });
  }
}

function release(n) {
  const h = holds.get(n);
  if (h) {
    holds.delete(n);
    h.resolve();
  }
}

function readBody(req, limit = 8 << 20) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    let size = 0;
    req.on('data', (chunk) => {
      size += chunk.length;
      if (size > limit) {
        reject(new Error('body too large'));
        req.destroy();
        return;
      }
      chunks.push(chunk);
    });
    req.on('end', () => resolve(Buffer.concat(chunks).toString('utf8')));
    req.on('error', reject);
  });
}

function clip(text, n = 200) {
  const chars = [...text];
  return chars.length > n ? chars.slice(0, n).join('') + '…' : text;
}

function summarize(n, body, headers) {
  const messages = Array.isArray(body.messages) ? body.messages : [];
  const tools = Array.isArray(body.tools)
    ? body.tools.filter((t) => t?.type === 'function').map((t) => t.function?.name ?? '')
    : [];
  const roles = [];
  let toolCalls = 0;
  let lastRole = '';
  let lastToolID = '';
  let lastContent = '';
  // T511：最后一条消息的完整文本（不截断），供 e2e 核对工具结果里带到了所选附件与授权文档的标记。
  let lastFull = '';
  for (const m of messages) {
    if (!m || typeof m !== 'object') continue;
    const role = typeof m.role === 'string' ? m.role : '';
    roles.push(role);
    lastRole = role;
    if (role === 'tool') {
      toolCalls += 1;
      lastToolID = typeof m.tool_call_id === 'string' ? m.tool_call_id : '';
    }
    if (typeof m.content === 'string') {
      lastContent = clip(m.content);
      lastFull = m.content;
    } else if (Array.isArray(m.content)) {
      const text = m.content
        .filter((p) => p?.type === 'text' && typeof p.text === 'string')
        .map((p) => p.text)
        .join('');
      lastContent = clip(text);
      lastFull = text;
    }
  }
  return {
    n,
    model: body.model ?? '',
    messages: messages.length,
    toolCalls,
    tools,
    hasRunHeader: Boolean(headers['x-tgw-task-run']),
    lastRole,
    lastToolID,
    stream: Boolean(body.stream),
    roles,
    lastContent,
    lastFull,
  };
}

function errorJSON(res, status, etype, ecode, message) {
  const body = JSON.stringify({ error: { message, type: etype, code: ecode, param: null } });
  res.writeHead(status, { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(body) });
  res.end(body);
}

function streamChat(res, model, step) {
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    Connection: 'keep-alive',
  });
  const cid = `chatcmpl-script-${Date.now()}`;
  const now = Math.floor(Date.now() / 1000);
  const chunk = (delta, finish) => ({
    id: cid,
    object: 'chat.completion.chunk',
    created: now,
    model,
    choices: [{ index: 0, delta, finish_reason: finish }],
  });
  const frames = [];
  if (step.kind === 'tool') {
    frames.push(chunk({ role: 'assistant', content: '' }, null));
    (step.calls ?? []).forEach((c, i) => {
      frames.push(
        chunk(
          {
            tool_calls: [
              {
                index: i,
                id: c.id,
                type: 'function',
                function: { name: c.name, arguments: JSON.stringify(c.args ?? {}) },
              },
            ],
          },
          null,
        ),
      );
    });
    frames.push(chunk({}, 'tool_calls'));
  } else {
    const text = step.text ?? '';
    const parts = [];
    for (let i = 0; i < text.length; i += 12) parts.push(text.slice(i, i + 12));
    if (parts.length === 0) parts.push('');
    frames.push(chunk({ role: 'assistant', content: parts[0] }, null));
    for (const part of parts.slice(1)) frames.push(chunk({ content: part }, null));
    frames.push(chunk({}, 'stop'));
  }
  for (const frame of frames) {
    res.write(`data: ${JSON.stringify(frame)}\n\n`);
  }
  if (step.abort === 'before_usage') {
    // 流中断：发完内容就断开，不给 usage 与 [DONE]。
    res.destroy();
    return;
  }
  res.write(
    `data: ${JSON.stringify({
      id: cid,
      object: 'chat.completion.chunk',
      created: now,
      model,
      choices: [],
      usage: { prompt_tokens: 100, completion_tokens: 20, total_tokens: 120 },
    })}\n\n`,
  );
  res.write('data: [DONE]\n\n');
  res.end();
}

const server = createServer(async (req, res) => {
  try {
    const url = new URL(req.url ?? '/', `http://127.0.0.1:${port}`);
    if (req.method === 'GET' && url.pathname === '/__stats') {
      const body = JSON.stringify({ ready: true, calls: calls.length });
      res.writeHead(200, { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(body) });
      res.end(body);
      return;
    }
    if (req.method === 'GET' && url.pathname === '/__calls') {
      const body = JSON.stringify(calls);
      res.writeHead(200, { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(body) });
      res.end(body);
      return;
    }
    if (req.method === 'POST' && url.pathname === '/__script') {
      const raw = await readBody(req);
      const parsed = raw ? JSON.parse(raw) : {};
      steps = parsed.steps ?? parsed ?? {};
      calls = [];
      for (const h of holds.values()) h.resolve();
      holds.clear();
      res.writeHead(204);
      res.end();
      return;
    }
    if (req.method === 'POST' && url.pathname === '/__hold') {
      const parsed = JSON.parse((await readBody(req)) || '{}');
      hold(Number(parsed.n));
      res.writeHead(204);
      res.end();
      return;
    }
    if (req.method === 'POST' && url.pathname === '/__release') {
      const parsed = JSON.parse((await readBody(req)) || '{}');
      release(Number(parsed.n));
      res.writeHead(204);
      res.end();
      return;
    }
    if (req.method !== 'POST' || url.pathname !== '/v1/chat/completions') {
      res.writeHead(404);
      res.end();
      return;
    }
    const raw = await readBody(req);
    let body = {};
    try {
      body = JSON.parse(raw || '{}');
    } catch {
      body = {};
    }
    const n = calls.length + 1;
    calls.push(summarize(n, body, req.headers));
    const step = steps[String(n)];
    const pending = holds.get(n);
    if (pending) await pending.promise;
    if (!step) {
      errorJSON(res, 500, 'server_error', '', `no script for call ${n}`);
      return;
    }
    if (step.kind === 'status') {
      errorJSON(res, Number(step.code ?? 500), 'rate_limit_error', step.ecode ?? '', 'injected');
      return;
    }
    streamChat(res, String(body.model ?? ''), step);
  } catch (err) {
    if (!res.headersSent) errorJSON(res, 500, 'server_error', '', String(err?.message ?? err));
    else res.destroy();
  }
});

server.listen(port, '127.0.0.1');
