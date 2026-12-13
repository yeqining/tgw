// 看板端到端测试用的假 Claude Code：供 agent 扫描发现与任务调度冒烟使用（不消耗真实额度）。
//
// 行为：
//   - 参数含 --version：打印 "9.9.9-e2e" 并退出 0（通过扫描的最小调用验证）；
//   - 首次执行（不含 --resume）：输出 system/init（记会话标识），向 TGW 发一次 /v1/messages，
//     然后保持运行 30 秒等待测试点击「暂停」终止进程；
//   - 续接执行（含 --resume）：再向 TGW 发一次 /v1/messages，输出 resumed 与 result(is_error=false)，
//     以退出码 0 正常结束。
import { argv, env, exit, stdout } from 'node:process';

const args = argv.slice(2);
if (args.includes('--version') || args.includes('-v')) {
  console.log('9.9.9-e2e');
  exit(0);
}

const resumeIdx = args.indexOf('--resume');
const resumed = resumeIdx >= 0 ? args[resumeIdx + 1] || 'sess-e2e-1' : '';
const sessionId = resumed || 'sess-e2e-1';

const emit = (obj) => {
  stdout.write(`${JSON.stringify(obj)}\n`);
};

async function callGateway() {
  const baseUrl = (env.ANTHROPIC_BASE_URL || '').replace(/\/+$/, '');
  const token = env.ANTHROPIC_AUTH_TOKEN || '';
  const model = env.ANTHROPIC_MODEL || 'e2e-task-model';
  if (!baseUrl) return;
  const headers = {
    'content-type': 'application/json',
    'anthropic-version': '2023-06-01',
    'x-api-key': token,
  };
  const custom = env.ANTHROPIC_CUSTOM_HEADERS || '';
  const colon = custom.indexOf(':');
  if (colon > 0) {
    headers[custom.slice(0, colon).trim()] = custom.slice(colon + 1).trim();
  }
  const res = await fetch(`${baseUrl}/v1/messages`, {
    method: 'POST',
    headers,
    body: JSON.stringify({
      model,
      max_tokens: 16,
      messages: [{ role: 'user', content: resumed ? 'continue' : 'start' }],
    }),
  });
  if (!res.ok) {
    const body = await res.text().catch(() => '');
    throw new Error(`gateway HTTP ${res.status}: ${body}`);
  }
  await res.text();
}

async function main() {
  emit({ type: 'system', subtype: 'init', session_id: sessionId });
  await callGateway();
  if (!resumed) {
    stdout.write('e2e fake agent running, waiting for pause...\n');
    await new Promise((resolve) => setTimeout(resolve, 30_000));
    emit({ type: 'result', subtype: 'success', is_error: false, result: 'timeout-done' });
    exit(0);
  }
  stdout.write(`resumed ${sessionId}\n`);
  emit({ type: 'result', subtype: 'success', is_error: false, result: 'done' });
  exit(0);
}

main().catch((err) => {
  stdout.write(`error: ${err?.message ?? String(err)}\n`);
  emit({ type: 'result', subtype: 'error', is_error: true, result: String(err) });
  exit(1);
});
