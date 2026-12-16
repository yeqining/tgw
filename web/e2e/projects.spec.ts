// 项目工作台、Spec Kit 闭环、记忆脱敏、本地知识库 RAG 与系统设置页的端到端冒烟测试（tasks.md T222、T229）。
// 对着真实打包的 tgw.exe 运行（看板已嵌入），验证：
//   1. 新建项目 + 本地目录探测（AGENTS.md / .specify / specs）
//   2. 导入规范 → 确认规范 → 生成待调度草稿队列 → 上传附件到 .tmp → 调序
//   3. 长期记忆 MEMORY.md 编辑保存与敏感 Key 自动脱敏
//   4. 项目知识库新建与 FTS5 全文检索
//   5. 系统设置页下半部分（原系统配置）：目录总览、按项目清理 .tmp 缓存与全局知识库检索；旧地址 /system 重定向
//   6. 清理 .tmp 后验证 .tgw/memory 文本记忆不受影响

import { expect, test } from '@playwright/test';

// antd 会在两字按钮间插空格（「搜索」→「搜 索」），且极快完成的 loading 图标偶尔在无障碍树里
// 残留一个透明的 img[aria-label="loading"]（rc-motion 没收到 transitionend）；允许该前缀避免假超时。
const named = (text: string) => new RegExp(`^\\s*(?:loading\\s+)?${[...text].join('\\s*')}\\s*$`);
const FAKE_SECRET_KEY = 'sk-tgw-0123456789abcdef0123456789abcdef01239876';

test('项目工作台三步闭环、记忆脱敏、知识库检索与系统设置清理 .tmp（T222、T229）', async ({ page }, testInfo) => {
  const sep = testInfo.config.rootDir.includes('\\') ? '\\' : '/';
  const e2eDataDir = `${testInfo.config.rootDir.replace(/[/\\]e2e[/\\]?$/, '')}${sep}.e2e-data`;
  const projectDir = `${e2eDataDir}${sep}project-demo`;
  const sampleAttachment = `${e2eDataDir}${sep}wireframe.png`;

  await page.goto('/');

  await test.step('新建项目并探测本地工程目录', async () => {
    await page.getByRole('menuitem', { name: '项目', exact: true }).click();
    await page.getByRole('button', { name: '新建项目' }).click();

    const drawer = page.getByRole('dialog');
    await drawer.getByLabel('本地工程目录').fill(projectDir);
    await drawer.getByRole('button', { name: '探测目录' }).click();

    await expect(drawer.getByText('已检测到 AGENTS.md')).toBeVisible({ timeout: 10_000 });
    await expect(drawer.getByText('已检测到 Spec Kit (.specify)')).toBeVisible();
    await expect(drawer.getByText('已有规范：1 份')).toBeVisible();

    const desktop = page.viewportSize()!;
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(drawer.getByLabel('项目名称')).toBeVisible();
    expect(await drawer.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1);
    await page.setViewportSize(desktop);
    await drawer.getByLabel('项目名称').fill('E2E 演示项目');
    await drawer.getByRole('button', { name: '创建项目' }).click();
    await expect(drawer).toBeHidden();

    await expect(page.getByRole('link', { name: 'E2E 演示项目' })).toBeVisible();
    await page.getByRole('link', { name: 'E2E 演示项目' }).click();
    await expect(page).toHaveURL(/\/projects\/\d+$/);
  });

  await test.step('导入已有规范 → 确认规范 → 生成待调度草稿队列 → 附件入 .tmp 与调序', async () => {
    await page.getByRole('button', { name: '导入已有' }).click();
    const modal = page.getByRole('dialog');
    await modal.getByRole('button', { name: '001-e2e-proj' }).click();
    await modal.getByRole('button', { name: '导入规范' }).click();
    await expect(modal).toBeHidden();

    // 确认前「生成待调度队列」禁用
    await expect(page.getByText('FR-1 支持双活灰度')).toBeVisible();
    await expect(page.getByRole('button', { name: '生成待调度队列' })).toBeDisabled();

    // 确认规范并生成待调度草稿队列
    await page.getByRole('button', { name: '确认规范' }).click();
    const genBtn = page.getByRole('button', { name: '生成待调度队列' });
    await expect(genBtn).toBeEnabled({ timeout: 10_000 });
    await genBtn.click();

    await expect(page.getByText('Phase 1: 数据模型')).toBeVisible({ timeout: 10_000 });
    await expect(page.getByText('Phase 2: 业务接口')).toBeVisible();

    // 给第一条草稿上传附件（存入 .tmp）
    const firstDraft = page.locator('[data-draft-id]').first();
    const [fileChooser] = await Promise.all([
      page.waitForEvent('filechooser'),
      firstDraft.getByRole('button', { name: '上传附件' }).click(),
    ]);
    await fileChooser.setFiles(sampleAttachment);
    await expect(firstDraft.getByText(/wireframe\.png/)).toBeVisible({ timeout: 10_000 });

    // 调整第二条草稿顺序（上移）
    const secondDraft = page.locator('[data-draft-id]').nth(1);
    await secondDraft.getByRole('button', { name: named('上移') }).click();
    await expect(page.locator('[data-draft-id]').first()).toContainText('Phase 2: 业务接口', { timeout: 10_000 });

    // 再通过原生 HTML5 拖拽把第二条（Phase 1）拖回首位（FR-215）
    await page.locator('[data-draft-id]').nth(1).dragTo(page.locator('[data-draft-id]').first());
    await expect(page.locator('[data-draft-id]').first()).toContainText('Phase 1: 数据模型', { timeout: 10_000 });
  });

  await test.step('保存项目默认验收标准，刷新后保留页签，并在调度前预览方案', async () => {
    await page.getByRole('tab', { name: '项目设置' }).click();
    await expect(page).toHaveURL(/tab=settings/);
    await page.getByRole('radio', { name: '人工确认', exact: true }).check();
    await page.getByLabel('人工验收标准').fill('核对工作台交付成果');
    await page.getByRole('button', { name: '保存验收设置' }).click();
    await expect(page.getByText('验收设置已保存')).toBeVisible();
    await page.reload();
    await expect(page.getByLabel('人工验收标准')).toHaveValue('核对工作台交付成果');
    await page.getByRole('tab', { name: /规范与队列/ }).click();
    await page.getByRole('button', { name: '开始调度全部' }).click();
    const modal = page.getByRole('dialog');
    await expect(modal.getByText(/核对工作台交付成果/)).toBeVisible();
    await modal.getByRole('button', { name: named('取消') }).click();
  });

  await test.step('记忆页签保存 MEMORY.md 并自动脱敏敏感 Key', async () => {
    await page.getByRole('tab', { name: /记忆/ }).click();
    const editor = page.getByLabel('MEMORY.md 内容');
    await expect(editor).toBeVisible();
    await editor.fill(`# E2E 记忆\n误粘贴凭据：${FAKE_SECRET_KEY}\n架构结论：使用双活路由`);
    await page.getByRole('button', { name: '保存 MEMORY.md' }).click();

    // 回显中明文 Key 必须消失，保留掩码与正常文本
    await expect(editor).toHaveValue(/使用双活路由/, { timeout: 10_000 });
    await expect(editor).not.toHaveValue(new RegExp(FAKE_SECRET_KEY));
    await expect(editor).toHaveValue(/sk-tgw-.*9876/);
  });

  await test.step('项目知识库新建文档并全文检索命中', async () => {
    await page.getByRole('tab', { name: /知识库/ }).click();
    await page.getByRole('button', { name: '新建文档' }).click();

    const modal = page.getByRole('dialog');
    await modal.getByLabel('文档标题').fill('蓝绿发布规范');
    await modal.getByLabel(/正文内容/).fill('# 蓝绿发布\n先切 10% 灰度观察错误率，异常秒级回滚。');
    await modal.getByRole('button', { name: '保存文档' }).click();
    await expect(modal).toBeHidden();

    await page.getByPlaceholder(/输入关键词全文检索/).fill('蓝绿发布');
    await page.getByRole('button', { name: named('搜索') }).click();
    await expect(page.getByText(/检索到 1 条命中结果/)).toBeVisible({ timeout: 10_000 });
    await expect(page.locator('mark.rag-hit-mark')).toHaveText('蓝绿发布');
  });

  await test.step('系统设置页下半部分：目录总览、清理项目 .tmp 缓存并管理全局知识库（FR-237）', async () => {
    await page.getByRole('menuitem', { name: '系统设置', exact: true }).click();
    await expect(page).toHaveURL(/\/settings$/);
    // 原系统配置的四块内容追加在设置表单下方：目录总览排在「保存设置」之后。
    // 按文档顺序比较：靠前的元素 compareDocumentPosition(靠后的) 结果带「后面」这一位（Node.DOCUMENT_POSITION_FOLLOWING，值为 4）。
    const overview = page.getByText('本地数据库与密钥（db）');
    await expect(overview).toBeVisible({ timeout: 10_000 });
    const following = await page.evaluate(
      ([a, b]) => (a.compareDocumentPosition(b) & 4) !== 0,
      [await page.getByRole('button', { name: '保存设置' }).elementHandle(), await overview.elementHandle()],
    );
    expect(following).toBe(true);

    // 旧地址不失效：/system 重定向到 /settings。
    await page.goto('/system');
    await expect(page).toHaveURL(/\/settings$/);

    await expect(page.getByText('项目会话记忆（memory）')).toBeVisible();
    await expect(page.getByRole('link', { name: 'E2E 演示项目' })).toBeVisible();

    // 清理该项目的 .tmp 缓存（刚才上传的 2KB 附件会被清理）
    const projRow = page.locator('tr.ant-table-row', { hasText: 'E2E 演示项目' });
    await projRow.getByRole('button', { name: '清理缓存' }).click();
    await page
      .locator('.ant-popover:visible')
      .getByRole('button', { name: named('清理') })
      .click();
    await expect(page.getByText(/完成：删除 \d+ 个文件，释放/)).toBeVisible({ timeout: 10_000 });

    // 全局知识库新建与检索
    await page.getByRole('button', { name: '新建文档' }).click();
    const modal = page.getByRole('dialog');
    await modal.getByLabel('文档标题').fill('全局安全基线');
    await modal.getByLabel(/正文内容/).fill('所有对外接口均需校验会话令牌。');
    await modal.getByRole('button', { name: '保存文档' }).click();
    await expect(modal).toBeHidden();

    await page.getByPlaceholder(/输入关键词全文检索/).fill('会话令牌');
    await page.getByRole('button', { name: named('搜索') }).click();
    await expect(page.getByText(/检索到 1 条命中结果/)).toBeVisible({ timeout: 10_000 });
    await expect(page.locator('mark.rag-hit-mark')).toHaveText('会话令牌');
    await page.getByRole('button', { name: '返回文档列表' }).click();
  });

  await test.step('系统设置页配置嵌入与重排模型、重新索引并验证混合检索与父块展开（T234 / T235）', async () => {
    // 1. 配置嵌入模型：先测试连接再保存，确认只展示掩码 Key
    await page.getByRole('button', { name: '配置嵌入模型' }).click();
    const embDialog = page.getByRole('dialog');
    await embDialog.getByLabel('服务地址（Base URL）').fill('http://127.0.0.1:18901/v1');
    await embDialog.getByLabel('模型名称').fill('e2e-embed');
    await embDialog.getByLabel(/API Key/).fill('sk-e2e-embed-1234');
    await embDialog.getByRole('button', { name: '测试连接' }).click();
    await expect(embDialog.getByText(/连接成功：向量维度 8/)).toBeVisible({ timeout: 10_000 });
    await embDialog.getByRole('button', { name: '保存配置' }).click();
    await expect(embDialog).toBeHidden();
    await expect(page.getByText('e2e-embed')).toBeVisible({ timeout: 10_000 });
    await expect(page.getByText('Key …1234')).toBeVisible();
    await expect(page.getByText('sk-e2e-embed-1234')).toHaveCount(0);

    // 2. 配置重排模型：测试连接并保存
    await page.getByRole('button', { name: '配置重排模型' }).click();
    const rrDialog = page.getByRole('dialog');
    await rrDialog.getByLabel('服务地址（Base URL）').fill('http://127.0.0.1:18902/v1');
    await rrDialog.getByLabel('模型名称').fill('e2e-rerank');
    await rrDialog.getByLabel(/API Key/).fill('sk-e2e-rerank-5678');
    await rrDialog.getByRole('button', { name: '测试连接' }).click();
    await expect(rrDialog.getByText(/连接成功：耗时/)).toBeVisible({ timeout: 10_000 });
    await rrDialog.getByRole('button', { name: '保存配置' }).click();
    await expect(rrDialog).toBeHidden();
    await expect(page.getByText('e2e-rerank')).toBeVisible({ timeout: 10_000 });
    await expect(page.getByText('Key …5678')).toBeVisible();

    // 3. 重新索引全部文档 → 索引就绪
    await page.getByRole('button', { name: '重新索引全部文档' }).click();
    await expect(page.getByText('向量索引就绪')).toBeVisible({ timeout: 15_000 });
    await expect(page.getByText('已索引', { exact: true }).first()).toBeVisible();

    // 4. 用无共同关键词的改述查询（「访问控制」）命中「全局安全基线」，展示已重排与可展开父块
    await page.getByPlaceholder(/输入关键词全文检索/).fill('访问控制');
    await page.getByRole('button', { name: named('搜索') }).click();
    await expect(page.getByText('混合检索（语义 + 关键词）')).toBeVisible({ timeout: 10_000 });
    await expect(page.getByText('已重排')).toBeVisible();
    await expect(page.getByRole('button', { name: '全局安全基线' })).toBeVisible();
    await page
      .getByText(/展开所属父块完整上下文/)
      .first()
      .click();
    await expect(page.locator('pre', { hasText: '所有对外接口均需校验会话令牌。' })).toBeVisible();
  });

  await test.step('清理 .tmp 后返回项目工作台验证 .tgw/memory 文本记忆完好', async () => {
    await page.getByRole('menuitem', { name: '项目', exact: true }).click();
    await page.getByRole('link', { name: 'E2E 演示项目' }).click();
    await page.getByRole('tab', { name: /记忆/ }).click();
    const editor = page.getByLabel('MEMORY.md 内容');
    await expect(editor).toHaveValue(/使用双活路由/, { timeout: 10_000 });
    await expect(editor).not.toHaveValue(new RegExp(FAKE_SECRET_KEY));
  });
});
