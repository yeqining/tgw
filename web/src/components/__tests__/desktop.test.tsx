import { fireEvent, screen, waitFor } from '@testing-library/react';
import { expect, it, vi } from 'vitest';
import { renderWith } from '../../test/render';
import { DesktopToolbar } from '../DesktopToolbar';
import { isDesktopShell } from '../../desktop';

const toolbar = (
  <DesktopToolbar
    destinations={[
      { key: '/', label: '总览', icon: null },
      { key: '/projects', label: '项目', icon: null },
      { key: '/tasks', label: '任务', icon: null },
    ]}
  />
);

it('普通浏览器没有桌面标记', () => {
  expect(isDesktopShell()).toBe(false);
  const meta = document.createElement('meta');
  meta.name = 'tgw-desktop';
  meta.content = '1';
  document.head.append(meta);
  try {
    expect(isDesktopShell()).toBe(true);
  } finally {
    meta.remove();
  }
});

it('快捷键聚焦搜索，按名称筛选后跳转，保留前进和后退记录', async () => {
  const scroll = vi.spyOn(window, 'scrollTo').mockImplementation(() => {});
  renderWith('/', toolbar);
  const search = screen.getByRole('combobox', { name: '快速跳转' });
  fireEvent.keyDown(window, { key: 'k', ctrlKey: true, metaKey: true });
  expect(search).toHaveFocus();
  fireEvent.change(search, { target: { value: '任务' } });
  await screen.findByText('任务');
  fireEvent.keyDown(search, { key: 'Enter', which: 13, keyCode: 13 });
  await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/tasks'));
  scroll.mockRestore();
  fireEvent.click(screen.getByRole('button', { name: '后退' }));
  expect(screen.getByTestId('location').textContent).toBe('/');
  fireEvent.click(screen.getByRole('button', { name: '前进' }));
  expect(screen.getByTestId('location')).toHaveTextContent('/tasks');
});

it('按实际服务地址复制，拒绝剪贴板时可手工复制', async () => {
  const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error('denied'));
  const prev = Object.getOwnPropertyDescriptor(navigator, 'clipboard');
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } });
  try {
    renderWith('/', toolbar);
    const copy = screen.getByRole('button', { name: '复制 API 地址' });
    fireEvent.click(copy);
    expect(writeText).toHaveBeenCalledWith(window.location.origin + '/v1');
    fireEvent.click(copy);
    const dialog = await screen.findByRole('dialog');
    expect(dialog).toHaveTextContent('请手动复制 OpenAI 兼容地址');
    expect(dialog).toHaveTextContent(window.location.origin + '/v1');
  } finally {
    if (prev) Object.defineProperty(navigator, 'clipboard', prev);
    else Reflect.deleteProperty(navigator, 'clipboard');
  }
});
