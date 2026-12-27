import { app, BrowserWindow, dialog, Menu, screen, session } from 'electron';
import windowStateKeeper from 'electron-window-state';
import { join, resolve } from 'node:path';
import { allowed, allowedRequest, startGateway } from './gateway.mjs';

app.setName('TGW Desktop');
if (process.platform === 'win32') app.setAppUserModelId('dev.tgw.desktop');
let main;
let gateway;
let closing = false;
let asking = false;

function focus() {
  if (!main || main.isDestroyed() || closing) return;
  if (main.isMinimized()) main.restore();
  main.show();
  main.focus();
}

async function finish(error) {
  if (closing) return;
  closing = true;
  // 关闭 WebContents，先断开看板长连接，再让 Go 等待其余请求正常结束。
  if (main && !main.isDestroyed()) main.close();
  await gateway?.stop();
  if (error) dialog.showErrorBox('TGW Desktop', error);
  app.quit();
}

async function confirmClose(event) {
  if (closing) return;
  event.preventDefault();
  if (asking) return;
  if (!main) return finish();
  asking = true;
  const { response } = await dialog.showMessageBox(main, {
    type: 'question',
    title: '关闭 TGW Desktop',
    message: '要让本机网关和任务继续运行吗？',
    detail: '最小化可在后台继续运行。退出会停止网关，运行中的任务将在下次启动时按恢复规则处理。',
    buttons: ['最小化', '退出网关', '取消'],
    defaultId: 0,
    cancelId: 2,
    noLink: true,
  });
  asking = false;
  if (closing) return;
  if (response === 0) main.minimize();
  if (response === 1) await finish();
}

async function openDashboard(origin) {
  const browsing = session.defaultSession;
  // 只给当前看板复制纯文本的权限。保留浏览器对用户手势的检查，禁止读取剪贴板。
  const canCopy = (contents, permission, source) =>
    permission === 'clipboard-sanitized-write' && contents === main?.webContents && allowed(origin, source);
  browsing.setPermissionCheckHandler(canCopy);
  browsing.setPermissionRequestHandler((contents, permission, reply, details) => {
    reply(details.isMainFrame && canCopy(contents, permission, details.requestingUrl));
  });
  browsing.webRequest.onBeforeRequest(({ url, resourceType }, reply) =>
    reply({ cancel: !allowedRequest(origin, url, resourceType) }),
  );
  const { workAreaSize } = screen.getPrimaryDisplay();
  const bounds = windowStateKeeper({
    defaultWidth: Math.min(1280, workAreaSize.width),
    defaultHeight: Math.min(840, workAreaSize.height),
    fullScreen: false,
  });
  main = new BrowserWindow({
    x: bounds.x,
    y: bounds.y,
    width: bounds.width,
    height: bounds.height,
    minWidth: 720,
    minHeight: 520,
    title: app.name,
    icon: app.isPackaged
      ? join(process.resourcesPath, 'tgw.png')
      : resolve(import.meta.dirname, '../src-tauri/icons/icon.png'),
    show: false,
    backgroundColor: '#f3f6fa',
    autoHideMenuBar: true,
    webPreferences: { sandbox: true, contextIsolation: true, nodeIntegration: false, webviewTag: false },
  });
  // Windows 分数缩放下，创建窗口时系统会再次调整外框。按显示后的实际边界恢复，
  // 避免每次启动累计多出数个像素。
  if (process.platform === 'win32' && bounds.x !== undefined && !bounds.isMaximized) {
    const { x, y, width, height } = bounds;
    main.once('show', () => {
      main.setBounds({ x, y, width, height });
      const actual = main.getBounds();
      const dw = width - actual.width;
      const dh = height - actual.height;
      if ((dw || dh) && Math.abs(dw) <= 2 && Math.abs(dh) <= 2) {
        main.setBounds({ x, y, width: width + dw, height: height + dh });
      }
    });
  }
  bounds.manage(main);
  const view = main.webContents;
  for (const event of ['will-navigate', 'will-redirect']) {
    view.on(event, (e, url) => {
      if (!allowed(origin, url)) e.preventDefault();
    });
  }
  view.setWindowOpenHandler(({ url }) => {
    if (allowed(origin, url)) void view.loadURL(url).catch(() => {});
    return { action: 'deny' };
  });
  view.on('render-process-gone', () => finish('看板进程已停止，请重新打开 TGW。'));
  main.on('close', confirmClose);
  await main.loadURL(origin);
  focus();
}

async function start() {
  const mac = process.platform === 'darwin';
  Menu.setApplicationMenu(
    Menu.buildFromTemplate([
      ...(mac ? [{ role: 'appMenu' }] : []),
      {
        label: '编辑',
        submenu: [
          { role: 'undo' },
          { role: 'redo' },
          { type: 'separator' },
          { role: 'cut' },
          { role: 'copy' },
          { role: 'paste' },
          { role: 'selectAll' },
        ],
      },
      {
        label: '视图',
        submenu: [
          { role: 'reload' },
          { role: 'resetZoom' },
          { role: 'zoomIn' },
          { role: 'zoomOut' },
          { role: 'togglefullscreen' },
        ],
      },
      { label: '窗口', submenu: [{ role: 'minimize' }, { role: 'close' }] },
    ]),
  );
  const dir = app.isPackaged ? join(process.resourcesPath, 'gateway') : resolve(import.meta.dirname, '../runtime');
  const executable = join(dir, process.platform === 'win32' ? 'tgw.exe' : 'tgw');
  gateway = startGateway(executable, () => finish('本机网关已停止。请重新打开 TGW，任务将按恢复规则处理。'));
  let origin;
  try {
    origin = await gateway.origin;
  } catch (error) {
    return finish(error.message);
  }
  if (!closing) await openDashboard(origin);
}

if (!app.requestSingleInstanceLock()) {
  app.quit();
} else {
  app.on('second-instance', focus);
  app.on('activate', focus);
  app.on('before-quit', confirmClose);
  app.on('window-all-closed', () => {}); // 等 finish 收到网关退出信号再结束主进程。
  app
    .whenReady()
    .then(start)
    .catch(() => finish('看板加载失败，请检查随包网关和工作区。'));
}
