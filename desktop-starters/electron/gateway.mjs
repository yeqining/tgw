import { spawn } from 'node:child_process';
import { isAbsolute } from 'node:path';

const unavailable = '网关未就绪，请检查工作区写入权限和 TGW 日志。';

export function startup(line) {
  const match = /^TGW_DESKTOP_READY (http:\/\/127\.0\.0\.1:([1-9]\d{0,4}))$/.exec(line);
  if (match && Number(match[2]) <= 65535) return new URL(match[1]).origin;
  const port = /^TGW_DESKTOP_ERROR port (\d{1,5})$/.exec(line)?.[1];
  if (port) throw new Error('本机端口 ' + port + ' 不可用。请关闭占用该端口的程序，或设置 TGW_DESKTOP_PORT 后重试。');
  if (line === 'TGW_DESKTOP_ERROR busy') throw new Error('工作区正在使用，请切回已有的 TGW 桌面窗口。');
  if (line === 'TGW_DESKTOP_ERROR settings')
    throw new Error('请将 TGW_DESKTOP_HOME 设为绝对路径，端口设为 1 至 65535。');
  throw new Error(unavailable);
}

export function allowed(origin, value) {
  try {
    const url = new URL(value);
    return url.protocol === 'http:' && url.origin === origin && !url.username && !url.password;
  } catch {
    return false;
  }
}

// 只在网络请求过滤器里允许同一网关的两种 WS。窗口跳转与权限检查仍使用 allowed。
export function allowedRequest(origin, value, resourceType) {
  if (resourceType !== 'webSocket') return allowed(origin, value);
  try {
    const url = new URL(value);
    const base = new URL(origin);
    return url.protocol === 'ws:' && url.host === base.host && !url.username && !url.password &&
      /^\/workbench\/ws\/(?:events|session\/[A-Za-z0-9][A-Za-z0-9_.-]{0,127})$/.test(url.pathname);
  } catch {
    return false;
  }
}

// 就绪前不打开窗口，也不探测或接管已有服务。父进程退出时标准输入管道会自动关闭。
export function startGateway(executable, onLost) {
  if (!isAbsolute(executable)) throw new Error('请检查随包网关的安装位置。');
  const child = spawn(executable, ['--desktop'], { windowsHide: true, stdio: ['pipe', 'pipe', 'ignore'] });
  let ready = false;
  let closing = false;
  const closed = new Promise((resolve) =>
    child.once('close', () => {
      resolve();
      if (ready && !closing) onLost();
    }),
  );
  child.stdin.on('error', () => {}); // 子进程先退出时管道可能已关闭，统一由 close 处理。
  const origin = new Promise((resolve, reject) => {
    const timer = setTimeout(() => fail('网关启动超时，请核对工作区和端口。'), 60_000);
    const fail = (message) => {
      clearTimeout(timer);
      reject(new Error(message));
    };
    child.once('error', () => fail('无法启动随包网关，请检查应用文件是否完整。'));
    child.once('close', () => fail(unavailable));
    child.stdout.once('error', () => fail(unavailable));
    let data = '';
    child.stdout.setEncoding('utf8');
    child.stdout.on('data', function read(chunk) {
      const end = chunk.indexOf('\n');
      data += end === -1 ? chunk : chunk.slice(0, end);
      if (data.length <= 256 && end === -1) return;
      child.stdout.off('data', read);
      clearTimeout(timer);
      try {
        const url = startup(data.replace(/\r$/, ''));
        ready = true;
        resolve(url);
      } catch (error) {
        reject(error);
      }
    });
  });
  async function stop() {
    closing = true;
    child.stdin.end();
    const timer = setTimeout(() => child.kill(), 15_000);
    try {
      await closed;
    } finally {
      clearTimeout(timer);
    }
  }
  return { origin, stop };
}
