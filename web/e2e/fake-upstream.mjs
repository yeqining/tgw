// 端到端测试用的假上游：按 OpenAI Chat Completions 协议应答（流式与非流式），行为可以随时切换。
//
// 用法：node e2e/fake-upstream.mjs <端口>
//   POST /__control            {"mode":"ok|status500"}   切换行为
//   GET  /__stats              {"requests":<推理请求数>,"mode":"<当前行为>"}（也用作就绪探测）
//
// 行为与 Go 测试里的 tools/fakeupstream 对齐，但只保留冒烟测试用得到的两种。
import { createServer } from 'node:http';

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
    // 用量数据段：不带 choices。
    res.write(
      `data: ${JSON.stringify({ id: 'chatcmpl-fake', object: 'chat.completion.chunk', model, choices: [], usage: { prompt_tokens: 5, completion_tokens: 1, total_tokens: 6 } })}\n\n`,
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
  res.writeHead(404, { 'content-type': 'text/plain' });
  res.end('not found');
}).listen(port, '127.0.0.1', () => {
  console.log(`假上游监听 http://127.0.0.1:${port}`);
});
