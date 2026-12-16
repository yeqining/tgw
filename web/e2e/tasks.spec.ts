// 任务看板与 agent 配置页的端到端冒烟测试（tasks.md T156；对应 spec SC-106）：
//   1. agent 页点「扫描本机」→ 找到假 Claude Code → 登记 → 启用（选主配置组 + 确认风险 + 明文仅显一次）
//   2. 任务看板提交任务 → 卡片出现 → 5 秒内自动变为「执行中」（SC-106）
//   3. 点「暂停」→ 状态变为「已暂停」→ 点「继续」→ 续接会话并最终到达「已完成」
//   4. 打开详情抽屉核对执行记录、完整提示词与输出，确认页面不泄露 Key 明文
//   5. 整页重新打开 /tasks/<编号>（命令行提交后打印的「查看详情」地址）能直达这个任务的详情

import { expect, test, type Page } from '@playwright/test';

const FAKE_UPSTREAM = 'http://127.0.0.1:18902';
const UPSTREAM_NAME = 'Fake Task Upstream';
const UPSTREAM_MODEL = 'fake-task-model';
const GROUP_NAME = 'e2e-task-model';
const SECRET = 'sk-secret-e2e-task';

// antd 会在两个汉字的按钮文字中间插一个空格（「保存」显示成「保 存」），且极快结束的 loading
// 图标偶尔在无障碍树里残留一个透明的 img[aria-label="loading"]；正则同时兼容这两种形态。
const named = (text: string) => new RegExp(`^\\s*(?:loading\\s+)?${[...text].join('\\s*')}\\s*$`);

async function ensureUpstreamAndGroup(page: Page) {
  // 创建专用的上游，不与 dashboard.spec.ts 的名称冲突。
  await page.getByRole('menuitem', { name: '上游', exact: true }).click();
  await page.getByRole('button', { name: '新增上游' }).click();
  const upDialog = page.getByRole('dialog');
  await upDialog.getByLabel('名称', { exact: true }).fill(UPSTREAM_NAME);
  await upDialog.getByLabel('接口地址', { exact: true }).fill(FAKE_UPSTREAM);
  await upDialog.getByLabel('凭据（API Key）', { exact: true }).fill(SECRET);
  // 先读取模型列表，确认下拉里是假上游给出的模型；再用到的型号不在列表里，直接手输。
  await upDialog.getByRole('button', { name: named('读取模型') }).click();
  await expect(upDialog.getByText('已读取到 2 个模型')).toBeVisible({ timeout: 10_000 });
  await upDialog.getByLabel('能提供的模型', { exact: true }).click();
  // 下拉面板里的项带 title（role=option 另有一份 0×0 的无障碍隐藏列表，不能用它判断可见）。
  await expect(page.getByTitle('fake-model', { exact: true })).toBeVisible();
  await page.keyboard.press('Escape'); // 只收起下拉：表单弹窗不响应 Esc，不会关闭
  await expect(upDialog).toBeVisible();
  const models = upDialog.getByLabel('能提供的模型', { exact: true });
  await models.fill(UPSTREAM_MODEL);
  await models.press('Enter');
  await upDialog.getByRole('button', { name: named('保存') }).click();
  await expect(upDialog).toBeHidden();
  await expect(page.getByText(UPSTREAM_NAME).first()).toBeVisible();

  // 创建专用的 Token组。
  await page.getByRole('menuitem', { name: 'Token组', exact: true }).click();
  await page.getByRole('button', { name: '创建 Token组' }).click();
  const groupDrawer = page.getByRole('dialog');
  await groupDrawer.getByLabel('模型名', { exact: true }).fill(GROUP_NAME);
  await groupDrawer.getByLabel('上游', { exact: true }).first().click();
  await page
    .locator(`.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option[title="${UPSTREAM_NAME}"]`)
    .click();
  await groupDrawer.getByLabel('该上游用哪个模型', { exact: true }).first().click();
  await page
    .locator(`.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option[title="${UPSTREAM_MODEL}"]`)
    .click();
  await groupDrawer.getByRole('button', { name: named('保存') }).click();
  await expect(groupDrawer).toBeHidden();
  await expect(page.getByRole('link', { name: GROUP_NAME })).toBeVisible();
}

test('agent 扫描并启用 + 任务看板：提交 → 5 秒内执行中 → 暂停 → 继续 → 完成（T156）', async ({ page }, testInfo) => {
  // 使用独立空目录，在页面上创建规范。
  const sep = testInfo.config.rootDir.includes('\\') ? '\\' : '/';
  const workdir = `${testInfo.config.rootDir.replace(/[/\\]e2e[/\\]?$/, '')}${sep}.e2e-data${sep}spec-assist`;
  let keyPlaintext = '';

  await page.goto('/');

  await test.step('准备上游与 Token组', async () => {
    await ensureUpstreamAndGroup(page);
  });

  await test.step('agent 页点扫描本机、登记并启用假 Claude Code', async () => {
    await page.getByRole('menuitem', { name: 'agent', exact: true }).click();
    await page.getByRole('button', { name: '扫描本机' }).click();

    // 扫描结果里列出 PATH 最前面的假 Claude Code（版本 9.9.9-e2e）。
    const row = page.locator('tr.ant-table-row', { hasText: '9.9.9-e2e' });
    await expect(row).toBeVisible({ timeout: 15_000 });
    await row.getByRole('button', { name: named('登记') }).click();

    // 登记后的卡片出现，点击「启用」。
    const card = page.locator('.ant-card', { hasText: 'v9.9.9-e2e' });
    await expect(card).toBeVisible();
    await card.getByRole('button', { name: named('启用') }).click();

    const modal = page.getByRole('dialog');
    await expect(modal.getByText('启用 claude-code')).toBeVisible();
    await modal.getByLabel('主配置的 Token组', { exact: true }).click();
    await page
      .locator(`.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option[title="${GROUP_NAME}"]`)
      .click();
    await modal.getByRole('checkbox', { name: /我已了解上述风险/ }).check();
    await modal.getByRole('button', { name: '确认启用' }).click();

    // 启用成功弹出一次性 Key 明文对话框。
    await expect(modal.getByText('agent 已启用')).toBeVisible();
    keyPlaintext = await modal.locator('input[readonly]').first().inputValue();
    expect(keyPlaintext).toMatch(/^sk-tgw-/);
    await modal.getByRole('button', { name: '我已保存' }).click();
    await expect(modal).toBeHidden();

    // 明文离开页面，卡片显示「已启用」。
    await expect(page.locator('body')).not.toContainText(keyPlaintext);
    await expect(card.getByText('已启用')).toBeVisible();
  });

  const taskTitle = 'e2e 看板冒烟任务';
  let taskIdUrl = '';

  await test.step('在任务看板提交任务，5 秒内自动变为执行中（SC-106）', async () => {
    await page.getByRole('menuitem', { name: '任务', exact: true }).click();
    await page.getByRole('button', { name: '提交任务' }).click();

    const submitDrawer = page.getByRole('dialog');
    await submitDrawer.getByLabel('工作目录').fill(workdir);
    await submitDrawer.getByLabel('任务描述').fill(taskTitle);
    await submitDrawer.getByRole('radio', { name: '人工确认', exact: true }).check();
    await submitDrawer.getByLabel('人工验收标准').fill('已验证暂停与继续');
    await submitDrawer.getByRole('button', { name: '提交任务' }).click();
    await submitDrawer.getByRole('button', { name: '新建 SPEC' }).click();
    const editor = page.getByRole('dialog', { name: '辅助编写 SPEC' });
    await expect(editor.getByLabel('需求描述')).toHaveValue(taskTitle);
    await expect(editor.getByLabel('规格验收标准')).toHaveValue('已验证暂停与继续');
    await editor.getByLabel('Token 组', { exact: true }).click();
    await page.locator('.ant-select-dropdown:not(.ant-select-dropdown-hidden)').getByTitle(GROUP_NAME).click();
    await editor.getByLabel('范围与约束').fill('仅测试临时目录');
    await editor.getByRole('button', { name: /生成草稿/ }).click();
    const content = editor.getByLabel(/SPEC 正文/);
    await expect(content).toHaveValue('pong');
    await editor.getByLabel('规范目录标题').fill('example');
    await content.fill('# 测试规范\n\n## 验收标准\n验证暂停与继续');
    const viewport = page.viewportSize()!;
    await page.setViewportSize({ width: 1440, height: 920 });
    await editor.screenshot({ path: testInfo.outputPath('spec-editor.png') });
    await page.setViewportSize({ width: 390, height: 844 });
    expect(await editor.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
    await expect(editor.getByRole('button', { name: '保存并使用规范' })).toBeInViewport();
    await page.setViewportSize(viewport);
    await expect(editor.getByRole('button', { name: '保存并使用规范' })).toBeInViewport();
    await editor.getByRole('button', { name: '保存并使用规范' }).click();
    await expect(editor).toBeHidden();
    await expect(submitDrawer.getByLabel('规格文档路径')).toHaveValue('specs/001-example/spec.md');
    await submitDrawer.getByRole('button', { name: '提交任务' }).click();

    // 提交成功后自动打开详情抽屉（任务编号此时已写进地址栏）；关闭抽屉回到看板观察列变化。
    const detailDrawer = page.getByRole('dialog', { name: /任务 #/ });
    await expect(detailDrawer.getByText(taskTitle).first()).toBeVisible({ timeout: 10_000 });
    // 详情打开时地址是 /tasks/<编号>：命令行提交后打印的「查看详情」就是这个地址（contracts/cli.md 4.1）
    await expect(page).toHaveURL(/\/tasks\/\d+$/);
    taskIdUrl = page.url();
    await detailDrawer.getByRole('button', { name: '关闭' }).click();
    await expect(detailDrawer).toBeHidden();
    await expect(page).toHaveURL(/\/tasks$/);

    const runningCol = page.getByRole('region', { name: '执行中' });
    await expect(runningCol.getByText(taskTitle)).toBeVisible({ timeout: 5_000 });
  });

  await test.step('暂停 → 已暂停 → 继续 → 完成', async () => {
    const runningCol = page.getByRole('region', { name: '执行中' });
    // 执行中表示进程已启动。等假 agent 报出会话再暂停，才能验证真正的会话续接。
    await expect
      .poll(async () => {
        const response = await page.request.get('/api' + new URL(taskIdUrl).pathname);
        return (await response.json()).sessionId;
      })
      .toBe('sess-e2e-1');
    const runningCard = runningCol.locator('.kanban-card', { hasText: taskTitle });
    await runningCard.getByRole('button', { name: named('暂停') }).click();

    const pausedCol = page.getByRole('region', { name: '已暂停' });
    await expect(pausedCol.getByText(taskTitle)).toBeVisible({ timeout: 5_000 });

    const pausedCard = pausedCol.locator('.kanban-card', { hasText: taskTitle });
    await pausedCard.getByRole('button', { name: named('继续') }).click();

    const doneCol = page.getByRole('region', { name: '执行结束' });
    await expect(doneCol.getByText(taskTitle)).toBeVisible({ timeout: 15_000 });
  });

  await test.step('任务详情包含两次执行、无人值守提示词与续接输出，且无 Key 明文', async () => {
    const doneCol = page.getByRole('region', { name: '执行结束' });
    await doneCol.getByRole('button', { name: new RegExp(taskTitle) }).click();

    const detailDrawer = page.getByRole('dialog');
    await expect(detailDrawer.getByText('被暂停')).toBeVisible({ timeout: 5_000 });
    await expect(detailDrawer.getByText('续接会话')).toBeVisible();
    await expect(detailDrawer.getByText(/【无人值守说明】/)).toBeVisible();
    await expect(detailDrawer.getByText(/resumed sess-e2e-1/)).toBeVisible();
    const output = detailDrawer.getByRole('region', { name: '最近一次执行的输出' });
    await expect(output.getByText('done', { exact: true })).toBeVisible();
    await output.screenshot({ path: testInfo.outputPath('task-output.png') });
    await expect(output).not.toContainText('is_error');
    await output.getByText('原始输出').click();
    await expect(output).toContainText('is_error');
    await output.getByText('可读输出').click();
    const approve = detailDrawer.getByRole('button', { name: '确认通过' });
    await expect(approve).toBeDisabled();
    const criterion = detailDrawer.getByRole('checkbox', { name: '已验证暂停与继续' });
    await criterion.click();
    await expect(criterion).toBeChecked();
    await expect(approve).toBeEnabled();
    await approve.click();
    await expect(detailDrawer.getByText('验收通过', { exact: true }).first()).toBeVisible();
    await expect(page.locator('body')).not.toContainText(keyPlaintext);
  });

  await test.step('直接打开 /tasks/<编号>（命令行打印的链接）能直达这个任务的详情', async () => {
    // 整页重新加载，不经过看板上的任何点击：地址本身就是打开详情的充分条件
    await page.goto(taskIdUrl);
    const detailDrawer = page.getByRole('dialog', { name: /任务 #/ });
    await expect(detailDrawer.getByText(taskTitle).first()).toBeVisible({ timeout: 10_000 });
    await expect(detailDrawer.getByText('续接会话')).toBeVisible();
    await expect(page.locator('body')).not.toContainText(keyPlaintext);
  });

  await test.step('用 Claude 错误事件验证刷新后能直接看见 502 和原因', async () => {
    const outputTail = [
      JSON.stringify({ type: 'assistant', message: { content: [{ type: 'text', text: '正在核对工作表中的数据。' }] } }),
      JSON.stringify({
        type: 'result',
        subtype: 'success',
        is_error: true,
        api_error_status: 502,
        num_turns: 21,
        duration_ms: 483944,
        modelUsage: { inputTokens: 640050 },
        result: 'API Error: 502 尝试过的上游都失败了，请稍后重试。',
      }),
    ].join('\n');
    await page.route('**/api' + new URL(taskIdUrl).pathname + '?*', async (route) => {
      const response = await route.fetch();
      await route.fulfill({ response, json: { ...(await response.json()), outputTail } });
    });
    const output = page.getByRole('region', { name: '最近一次执行的输出' });
    await output.getByRole('button', { name: '刷新输出' }).click();
    await expect(output.getByText(/错误信息 · HTTP 502/)).toBeVisible();
    await expect(output.getByText(/尝试过的上游都失败了/)).toBeVisible();
    await expect(output).not.toContainText('modelUsage');
    await output.screenshot({ path: testInfo.outputPath('task-error.png') });
  });
});
