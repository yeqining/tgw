import { expect, test } from '@playwright/test';

// 直接进入各看板地址。宽表格和任务列可以局部滚动，不能撑开整个浏览器窗口。
test('看板各入口在桌面与窄屏均可访问，窄屏可从顶栏切换页面', async ({ page }, info) => {
  const errors: string[] = [];
  page.on('pageerror', (err) => errors.push(err.message));
  const paths = [
    '/',
    '/workbench',
    '/tasks',
    '/projects',
    '/agents',
    '/upstreams',
    '/groups',
    '/keys',
    '/thresholds',
    '/calls',
    '/events',
    '/settings',
  ];
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 940 });
    for (const path of paths) {
      await page.goto(path);
      await expect(page.locator('.page-title h4')).toBeVisible();
      await expect(page.locator('.stream-open')).toBeVisible();
      await expect(page.locator('.ant-spin-spinning')).toHaveCount(0);
      await page.screenshot({
        path: info.outputPath((path.slice(1) || 'overview') + '-' + width + '.png'),
        animations: 'disabled',
      });
      const overflow = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
      expect.soft(overflow, path + ' @ ' + width).toBeLessThanOrEqual(1);
    }
  }
  // 顶栏是网关管理与任务工作台的共用外壳：窄屏下也能直接点「任务工作台」进入看板的入口页。
  const topbar = page.getByTestId('tgw-topbar');
  await expect(topbar.getByRole('link', { name: '网关管理' })).toHaveAttribute('aria-current', 'page');
  await topbar.getByRole('link', { name: '任务工作台' }).click();
  await expect(page).toHaveURL(/\/workbench$/);
  await expect(page.getByRole('heading', { name: /任务工作台/ })).toBeVisible();
  await expect(topbar.getByRole('link', { name: '任务工作台' })).toHaveAttribute('aria-current', 'page');
  await page.reload();
  await expect(page).toHaveURL(/\/workbench$/);
  await expect(page.getByRole('heading', { name: /任务工作台/ })).toBeVisible();
  // 窄屏的抽屉导航里只有网关管理的页面，不再列任务工作台。
  await page.getByRole('button', { name: '打开导航' }).click();
  const nav = page.getByRole('navigation', { name: '主导航' });
  await expect(nav.getByRole('menuitem', { name: '总览' })).toBeVisible();
  await expect(nav.getByRole('menuitem', { name: '任务工作台' })).toHaveCount(0);
  expect(errors).toEqual([]);
});
