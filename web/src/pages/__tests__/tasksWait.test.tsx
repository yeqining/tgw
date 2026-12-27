import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { agent, settings, task } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Tasks from '../Tasks';

describe('任务列表的待办筛选（T510 契约第 3 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'list').mockResolvedValue([agent()]);
    vi.spyOn(api, 'listProjects').mockResolvedValue({ items: [] });
    vi.spyOn(api, 'getSettings').mockResolvedValue(settings());
    vi.spyOn(api, 'listTaskCwds').mockResolvedValue({ items: [] });
  });

  it('needsAction 与 waitReason 在数据库分页前过滤；卡片写明细因并禁用普通继续', async () => {
    const waiting = task({
      id: 5,
      title: '等待批准的受管任务',
      state: 'paused',
      needsAction: true,
      waitReason: 'approval',
    });
    const list = vi.spyOn(api, 'listTasks').mockResolvedValue({ items: [waiting], total: 1, page: 2, pageSize: 50 });
    renderWith('/tasks?waitReason=approval&page=2', <Tasks />);
    await screen.findByText(/等待批准的受管任务/);
    expect(list).toHaveBeenCalledWith(
      expect.objectContaining({ needsAction: true, waitReason: ['approval'], page: 2, pageSize: 50 }),
    );
    const card = document.querySelector<HTMLElement>('[data-task-id="5"]')!;
    expect(within(card).getByText('待批准')).toBeInTheDocument();
    expect(within(card).getByRole('button', { name: '继续' })).toBeDisabled();
    expect(within(card).getByRole('button', { name: '取消' })).toBeInTheDocument();
  });

  it('选择待核对时把 reconcile、safety、budget 三因并集写入地址栏；清除筛选恢复全部', async () => {
    const list = vi.spyOn(api, 'listTasks').mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 50 });
    renderWith('/tasks', <Tasks />);
    await waitFor(() => expect(list).toHaveBeenCalled());
    fireEvent.mouseDown(screen.getByRole('combobox', { name: '按待办筛选' }));
    fireEvent.click(await screen.findByTitle('待核对（含预算、安全）'));
    await waitFor(() =>
      expect(screen.getByTestId('location')).toHaveTextContent(
        '/tasks?waitReason=reconcile&waitReason=safety&waitReason=budget',
      ),
    );
    expect(list).toHaveBeenLastCalledWith(
      expect.objectContaining({ needsAction: true, waitReason: ['reconcile', 'safety', 'budget'] }),
    );

    fireEvent.click(screen.getByRole('button', { name: '清除筛选' }));
    await waitFor(() => expect(screen.getByTestId('location').textContent).toBe('/tasks'));

    fireEvent.mouseDown(screen.getByRole('combobox', { name: '按待办筛选' }));
    fireEvent.click(await screen.findByTitle('待我处理'));
    await waitFor(() => expect(screen.getByTestId('location')).toHaveTextContent('/tasks?needsAction=1'));
    expect(list).toHaveBeenLastCalledWith(expect.objectContaining({ needsAction: true, waitReason: undefined }));
  });
});
