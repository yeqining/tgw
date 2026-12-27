// 端到端测试用的假上游：按 OpenAI Chat Completions 协议应答（流式与非流式），
// 同时提供确定性的 /v1/embeddings 与 /v1/rerank 端点供知识库语义检索端到端验证，
// 以及 GET /v1/models 供看板「读取模型」验证。
//
// 用法：node e2e/fake-upstream.mjs <端口>
//   POST /__control            {"mode":"ok|status500"}   切换行为
//   GET  /__stats              {"requests":<推理请求数>,"mode":"<当前行为>"}（也用作就绪探测）
//
// 行为与 Go 测试里的 tools/fakeupstream 对齐，但只保留冒烟测试用得到的两种。
import { createServer } from 'node:http';

const EMBED_DIM = 8;
const SEMANTIC_AXES = [
  ['会话令牌', '访问控制', '签名校验', '安全基线'],
  ['蓝绿发布', '灰度', '回滚', '逆向撤销'],
];

function deterministicEmbedding(text) {
  const vec = new Array(EMBED_DIM).fill(0);
  const chars = [...String(text ?? '')];
  for (let i = 0; i < chars.length; i += 1) {
    vec[(chars[i].codePointAt(0) + i) % EMBED_DIM] += 0.01;
  }
  for (let axis = 0; axis < SEMANTIC_AXES.length; axis += 1) {
    if (SEMANTIC_AXES[axis].some((kw) => text.includes(kw))) {
      vec[axis] += 4.0;
    }
  }
  const norm = Math.hypot(...vec) || 1;
  return vec.map((v) => v / norm);
}

const port = Number(process.argv[2]);
if (!Number.isInteger(port) || port <= 0) {
  console.error('用法：node e2e/fake-upstream.mjs <端口>');
  process.exit(1);
}

let mode = 'ok';
let requests = 0;

const readBody = (req) =>
  new Promise((resolve) => {
    let text = '';
    req.on('data', (chunk) => {
      text += chunk;
    });
    req.on('end', () => resolve(text));
  });

const reply = (req, res) => {
  const { model, stream } = JSON.parse(req.body);
  if (mode === 'status500') {
    res.writeHead(500, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ error: { message: 'fake upstream is down', type: 'server_error' } }));
    return;
  }
  if (stream) {
    res.writeHead(200, { 'content-type': 'text/event-stream', 'cache-control': 'no-cache' });
    const chunk = (delta, finish) =>
      `data: ${JSON.stringify({
        id: 'chatcmpl-fake',
        object: 'chat.completion.chunk',
        model,
        choices: [{ index: 0, delta, finish_reason: finish }],
      })}\n\n`;
    res.write(chunk({ role: 'assistant', content: '' }, null));
    res.write(chunk({ content: 'pong' }, null));
    res.write(chunk({}, 'stop'));
    // 流式用量带百万级读取量，未报告写入。非流式保持小样本且不报告读写，核对混合覆盖。
    const usage = {
      prompt_tokens: 2_500_000,
      prompt_tokens_details: { cached_tokens: 2_000_000 },
      completion_tokens: 1,
      total_tokens: 2_500_001,
    };
    res.write(
      `data: ${JSON.stringify({ id: 'chatcmpl-fake', object: 'chat.completion.chunk', model, choices: [], usage })}\n\n`,
    );
    res.write('data: [DONE]\n\n');
    res.end();
    return;
  }
  res.writeHead(200, { 'content-type': 'application/json' });
  res.end(
    JSON.stringify({
      id: 'chatcmpl-fake',
      object: 'chat.completion',
      model,
      choices: [{ index: 0, message: { role: 'assistant', content: 'pong' }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 5, completion_tokens: 1, total_tokens: 6 },
    }),
  );
};

createServer(async (req, res) => {
  if (req.method === 'POST' && req.url === '/__control') {
    const body = JSON.parse((await readBody(req)) || '{}');
    if (typeof body.mode === 'string') mode = body.mode;
    res.writeHead(200, { 'content-type': 'text/plain' });
    res.end('ok');
    return;
  }
  if (req.method === 'GET' && req.url === '/__stats') {
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ requests, mode }));
    return;
  }
  if (req.method === 'POST' && req.url === '/v1/chat/completions') {
    requests += 1;
    req.body = await readBody(req);
    reply(req, res);
    return;
  }
  if (req.method === 'GET' && req.url === '/v1/models') {
    // 模型列表。必须带凭据：看板「读取模型」把 Authorization 头原样转给上游，这里顺带验证它确实转发了。
    if (!req.headers.authorization) {
      res.writeHead(401, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ error: { message: 'missing api key', type: 'authentication_error' } }));
      return;
    }
    // 故意乱序并带一个重复项：看板展示的列表应去重并按字母顺序排列。
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(
      JSON.stringify({
        object: 'list',
        data: [{ id: 'fake-model-v2' }, { id: 'fake-model' }, { id: 'fake-model' }],
      }),
    );
    return;
  }
  if (req.method === 'POST' && req.url === '/v1/embeddings') {
    if (mode === 'status500') {
      res.writeHead(500, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ error: { message: 'fake embedding is down' } }));
      return;
    }
    const body = JSON.parse((await readBody(req)) || '{}');
    const inputs = Array.isArray(body.input) ? body.input : [String(body.input ?? '')];
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(
      JSON.stringify({
        data: inputs.map((text, index) => ({ index, embedding: deterministicEmbedding(text) })),
      }),
    );
    return;
  }
  if (req.method === 'POST' && req.url === '/v1/rerank') {
    if (mode === 'status500') {
      res.writeHead(500, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ error: { message: 'fake rerank is down' } }));
      return;
    }
    const body = JSON.parse((await readBody(req)) || '{}');
    const docs = Array.isArray(body.documents) ? body.documents : [];
    const results = docs.map((doc, index) => ({
      index,
      relevance_score: String(doc).includes('会话令牌') ? 0.96 : Math.max(0.1, 0.5 - index * 0.05),
    }));
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ results }));
    return;
  }
  res.writeHead(404, { 'content-type': 'text/plain' });
  res.end('not found');
}).listen(port, '127.0.0.1', () => {
  console.log(`假上游监听 http://127.0.0.1:${port}`);
});
