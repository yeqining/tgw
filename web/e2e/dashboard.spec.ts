// 看板的端到端冒烟测试（tasks.md T070）：引导页、从零配置、实时刷新、无感切换、管理操作的访问保护。
//
// 对着真实的网关进程与假上游运行，数据目录每次都是空的，见 playwright.config.ts。

import { expect, test, type APIRequestContext, type Page } from '@playwright/test';

const FAKE_A = 'http://127.0.0.1:18901';
const FAKE_B = 'http://127.0.0.1:18902';
const UPSTREAM_MODEL = 'fake-model';
const GROUP = 'e2e-model';
const SECRET_A = 'sk-secret-fake-a';
const SECRET_B = 'sk-secret-fake-b';

// antd 会在两个汉字的按钮文字中间插一个空格（「保存」显示成「保 存」），且极快结束的 loading
// 图标偶尔在无障碍树里残留一个透明的 img[aria-label="loading"]；正则同时兼容这两种形态。
const named = (text: string) => new RegExp(`^\\s*(?:loading\\s+)?${[...text].join('\\s*')}\\s*$`);

/** 看板接口返回的调用记录里，这个测试只关心是否切换过。 */
interface CallItem {
  switched: boolean;
}

interface PageOf<T> {
  items: T[];
}

interface UpstreamItem {
  name: string;
  runtime?: { effectiveState: string };
}

async function setMode(request: APIRequestContext, baseUrl: string, mode: 'ok' | 'status500') {
  const res = await request.post(`${baseUrl}/__control`, { data: { mode } });
  expect(res.ok()).toBeTruthy();
}

/** 通过看板页面新增一个上游：模型列表点「读取模型」从假上游读取，再从下拉里选。 */
async function createUpstream(page: Page, name: string, baseUrl: string, secret: string) {
  await page.getByRole('button', { name: '新增上游' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('名称', { exact: true }).fill(name);
  await dialog.getByLabel('接口地址', { exact: true }).fill(baseUrl);
  await dialog.getByLabel('凭据（API Key）', { exact: true }).fill(secret);

  // 读取模型：假上游返回乱序且带重复项的列表，这里核对看板展示的是去重、排序后的结果。
  await dialog.getByRole('button', { name: named('读取模型') }).click();
  await expect(dialog.getByText('已读取到 2 个模型')).toBeVisible({ timeout: 10_000 });
  await dialog.getByLabel('能提供的模型', { exact: true }).click();
  const options = page.getByRole('option');
  await expect(options).toHaveText(['fake-model', 'fake-model-v2']);
  await page.getByTitle(UPSTREAM_MODEL, { exact: true }).click();
  await page.keyboard.press('Escape'); // 只收起下拉：表单弹窗不响应 Esc，不会关闭
  await expect(dialog).toBeVisible();
  // 已选中的模型以标签形式留在输入框里。antd 另有一个供读屏软件播报的同名节点（0×0，不可见），
  // 所以认可见的标签元素本身，而不是按文本取第一个。
  await expect(dialog.locator('.ant-select-selection-item', { hasText: UPSTREAM_MODEL })).toBeVisible();

  await dialog.getByRole('button', { name: named('保存') }).click();
  await expect(dialog).toBeHidden();
  await expect(page.getByText(name).first()).toBeVisible();
}

/** 通过看板页面创建一个 token group，成员是指定的两个上游。 */
async function createGroup(page: Page, first: string, second: string) {
  await page.getByRole('menuitem', { name: 'Token组', exact: true }).click();
  await page.getByRole('button', { name: '创建 Token组' }).click();
  const drawer = page.getByRole('dialog');
  await drawer.getByLabel('模型名', { exact: true }).fill(GROUP);
  for (const [index, name] of [first, second].entries()) {
    if (index > 0) await drawer.getByRole('button', { name: '添加成员' }).click();
    await drawer.getByLabel('上游', { exact: true }).nth(index).click();
    // 下拉关掉后选项仍留在页面里（只是隐藏），所以要点当前展开的那一个。
    await page
      .locator(`.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option[title="${name}"]`)
      .click();
    await drawer.getByLabel('该上游用哪个模型', { exact: true }).nth(index).click();
    await page
      .locator(
        `.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option[title="${UPSTREAM_MODEL}"]`,
      )
      .click();
  }
  await drawer.getByRole('button', { name: named('保存') }).click();
  await expect(drawer).toBeHidden();
  await expect(page.getByRole('link', { name: GROUP })).toBeVisible();
}

/** 通过看板页面创建一个对外 Key，返回只在创建时显示一次的明文。 */
async function createKey(page: Page): Promise<string> {
  await page.getByRole('menuitem', { name: '对外 Key', exact: true }).click();
  await page.getByRole('button', { name: '创建对外 Key' }).click();
  const drawer = page.getByRole('dialog');
  await drawer.getByLabel('名称', { exact: true }).fill('e2e agent');
  await drawer.getByLabel('绑定的 Token组', { exact: true }).click();
  await page
    .locator(`.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option[title="${GROUP}"]`)
    .click();
  await drawer.getByRole('button', { name: named('创建') }).click();

  const modal = page.getByRole('dialog');
  await expect(modal.getByText('Key 已创建')).toBeVisible();
  // 明文在只读输入框里；同时给出常见 agent 的配置示例。
  const key = await modal.locator('input[readonly]').first().inputValue();
  expect(key).toMatch(/^sk-tgw-/);
  await expect(modal.getByText(/ANTHROPIC_BASE_URL=/)).toBeVisible();
  await modal.getByRole('button', { name: '我已保存' }).click();
  await expect(modal).toBeHidden();
  return key;
}

async function chat(request: APIRequestContext, key: string, stream = false) {
  return request.post('/v1/chat/completions', {
    headers: { Authorization: `Bearer ${key}` },
    data: { model: GROUP, stream, max_tokens: 16, messages: [{ role: 'user', content: 'hi' }] },
  });
}

test('从零配置到无感切换：引导页 → 上游 → Token组 → 对外 Key → 调用 → 实时刷新', async ({ page, request }) => {
  await page.goto('/');

  await test.step('没有任何配置时显示引导页', async () => {
    await expect(page.getByText('开始使用：接入 agent 之前要完成的步骤')).toBeVisible();
    await expect(page.getByRole('link', { name: '新增上游' })).toBeVisible();
    await expect(page.getByRole('link', { name: '把 agent 指向网关' })).toBeVisible();
  });

  await test.step('通过页面登记两个上游', async () => {
    await page.getByRole('menuitem', { name: '上游', exact: true }).click();

    // 表单弹窗不会因为误点遮罩而关闭：填了一半的内容必须还在（组件测试用的 jsdom 查不出真实的遮罩点击）。
    await test.step('点遮罩不会关掉表单', async () => {
      await page.getByRole('button', { name: '新增上游' }).click();
      const dialog = page.getByRole('dialog');
      await dialog.getByLabel('名称', { exact: true }).fill('填了一半的名字');
      // 遮罩铺满视口；点弹窗下方、按钮够不着的位置。
      await page.mouse.click(5, 5);
      await expect(dialog).toBeVisible();
      await expect(dialog.getByLabel('名称', { exact: true })).toHaveValue('填了一半的名字');
      // 只能通过「取消」关掉。
      await dialog.getByRole('button', { name: named('取消') }).click();
      await expect(dialog).toBeHidden();
    });

    await createUpstream(page, 'Fake A', FAKE_A, SECRET_A);
    await createUpstream(page, 'Fake B', FAKE_B, SECRET_B);
    // 保存之后页面上只有掩码，不再出现凭据明文。
    await expect(page.locator('body')).not.toContainText(SECRET_A);
    await expect(page.locator('body')).not.toContainText(SECRET_B);
    const listed = await (await request.get('/api/upstreams')).text();
    expect(listed).not.toContain(SECRET_A);
    expect(listed).not.toContain(SECRET_B);
  });

  await test.step('创建 Token组并加入两个成员', async () => {
    await createGroup(page, 'Fake A', 'Fake B');
  });

  let key = '';
  await test.step('创建对外 Key，明文只显示一次', async () => {
    key = await createKey(page);
    await expect(page.locator('body')).not.toContainText(key);
  });

  await test.step('agent 用这个 Key 调用：非流式与流式都成功', async () => {
    const plain = await chat(request, key);
    expect(plain.status()).toBe(200);
    expect(await plain.text()).toContain('pong');

    const streamed = await chat(request, key, true);
    expect(streamed.status()).toBe(200);
    const body = await streamed.text();
    expect(body).toContain('data: ');
    expect(body).toContain('data: [DONE]');
    // 网关自己注入的用量数据段不透传给调用方，响应里的模型名是 token group 的模型名。
    expect(body).not.toContain('"choices":[]');
    expect(body).toContain(`"model":"${GROUP}"`);
  });

  await test.step('调用情况 5 秒内出现在看板上，不需要手动刷新', async () => {
    await page.getByRole('menuitem', { name: '调用日志', exact: true }).click();
    await expect(page.getByRole('heading', { name: '调用日志' })).toBeVisible();
    const rows = page.locator('tr.ant-table-row');
    await expect(rows).toHaveCount(2);
    const before = await rows.count();
    const res = await chat(request, key);
    expect(res.status()).toBe(200);
    await expect(rows).toHaveCount(before + 1, { timeout: 5_000 });
    // 每条记录直接显示每次尝试的成员与结果。选哪个成员是随机的（两个成员各有可能），
    // 所以只断言出现的是组内成员之一，不假定一定是 Fake A——那会让这条用例偶尔失败。
    // 成员名是「每次尝试」单元格里夹在结果标签与耗时之间的裸文本，整格文本包含它即可。
    const firstRow = rows.first();
    await expect(firstRow.locator('td', { hasText: /Fake [AB]/ })).toBeVisible();
    await expect(firstRow.getByText('成功').first()).toBeVisible();
  });

  await test.step('一个上游故障时调用方无感知：改投另一个成员，故障的上游被下架并说明原因', async () => {
    await setMode(request, FAKE_A, 'status500');
    let sawSwitch = false;
    let ejected = false;
    // 每次调用选哪个成员是随机的：A 被选中并失败后会改投 B，调用方仍然拿到 200。
    for (let i = 0; i < 40 && !ejected; i++) {
      const res = await chat(request, key);
      expect(res.status()).toBe(200);
      const calls = ((await (await request.get('/api/calls?pageSize=100')).json()) as PageOf<CallItem>).items;
      sawSwitch = sawSwitch || calls.some((c) => c.switched);
      const upstreams = (await (await request.get('/api/upstreams')).json()) as UpstreamItem[];
      ejected = upstreams.some((u) => u.name === 'Fake A' && u.runtime?.effectiveState === 'ejected');
    }
    expect(sawSwitch).toBeTruthy();
    expect(ejected).toBeTruthy();

    await page.getByRole('menuitem', { name: '上游', exact: true }).click();
    await expect(page.getByText('下架 · 上游故障')).toBeVisible();
    await expect(page.getByText('需人工处理')).toHaveCount(0);

    await page.getByRole('menuitem', { name: '事件', exact: true }).click();
    await expect(page.getByText('上游下架').first()).toBeVisible();

    await page.getByRole('menuitem', { name: '调用日志', exact: true }).click();
    await expect(page.getByText('切换过').first()).toBeVisible();
    await expect(page.getByText('Fake A').first()).toBeVisible();
  });

  await test.step('上游恢复后重新上架', async () => {
    await setMode(request, FAKE_A, 'ok');
    // 冷却结束后网关会试探一次；也可以在上游页点「立即检测」。
    await page.getByRole('menuitem', { name: '上游', exact: true }).click();
    const row = page.locator('tr.ant-table-row', { hasText: 'Fake A' });
    await row.getByRole('button', { name: '立即检测' }).click();
    await expect(page.getByText('检测 Fake A')).toBeVisible();
    await expect(page.getByRole('dialog').getByText('成功')).toBeVisible();
    // 这个弹窗没有底部按钮，只能点右上角的关闭图标。
    await page.locator('.ant-modal-close').first().click();
    await expect(page.getByText('检测 Fake A')).toBeHidden();
    await expect(row.getByText('在架', { exact: false }).first()).toBeVisible({ timeout: 10_000 });
  });

  await test.step('总览页按 Token组 与按上游的调用统计正常展示，模型列表请求不出现空白行', async () => {
    const modelsRes = await request.get('/v1/models', {
      headers: { Authorization: `Bearer ${key}` },
    });
    expect(modelsRes.status()).toBe(200);

    await page.getByRole('menuitem', { name: '总览', exact: true }).click();
    await expect(page.getByText('按 Token组 的调用情况')).toBeVisible();
    await expect(page.getByText('(模型列表)')).toBeVisible();
    await expect(page.getByText('按上游的调用情况')).toBeVisible();

    const upstreamCard = page.locator('.ant-card', { hasText: '按上游的调用情况' });
    await expect(upstreamCard.getByRole('link', { name: 'Fake A' })).toBeVisible();
    await expect(upstreamCard.getByRole('link', { name: 'Fake B' })).toBeVisible();
    await upstreamCard.getByRole('link', { name: 'Fake A' }).click();
    await expect(page).toHaveURL(/\/calls\?upstreamId=\d+/);
  });
});

test('看板的管理操作只接受看板页面自己的请求（规格 FR-058）', async ({ request }) => {
  const payload = {
    name: 'evil',
    baseUrl: 'http://127.0.0.1:1',
    protocol: 'openai',
    credential: 'sk-evil',
    models: ['x'],
  };

  // 其他网页发起的跨站请求：带跨站的 Origin，或声明自己来自别的站点。
  const crossOrigin = await request.post('/api/upstreams', {
    headers: { Origin: 'http://evil.example' },
    data: payload,
  });
  expect(crossOrigin.status()).toBe(403);
  const crossSite = await request.post('/api/upstreams', {
    headers: { 'Sec-Fetch-Site': 'cross-site' },
    data: payload,
  });
  expect(crossSite.status()).toBe(403);

  // 没有会话令牌的写请求：其他网页可以直接向 localhost 发请求，但读不到令牌。
  const noToken = await request.post('/api/upstreams', { data: payload });
  expect(noToken.status()).toBe(401);

  // 域名形式的 Host（DNS 重绑定）一律拒绝。
  const rebound = await request.get('/api/session', { headers: { Host: 'attacker.example:8787' } });
  expect(rebound.status()).toBe(403);

  // 任何响应都不带 CORS 头：其他网页无法读取响应内容。
  for (const res of [crossOrigin, crossSite, noToken, rebound, await request.get('/api/upstreams')]) {
    for (const name of Object.keys(res.headers())) {
      expect(name.toLowerCase()).not.toMatch(/^access-control-allow/);
    }
  }

  // 这些请求都没有生效。
  const names = ((await (await request.get('/api/upstreams')).json()) as UpstreamItem[]).map((u) => u.name);
  expect(names).not.toContain('evil');
});
