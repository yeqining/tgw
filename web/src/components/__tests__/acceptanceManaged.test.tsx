import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { renderWith } from '../../test/render';
import { AcceptanceSettings } from '../AcceptanceSettings';

// 008 T738：受管任务详情与待办组件随旧任务页删除；验收设置（固定/可变路径）继续回归。
describe('项目验收设置（T510 契约第 2、3 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('预设可编辑固定与可变路径，并明确项目代码以本机用户权限运行、副本无操作系统级隔离', async () => {
    const config = {
      defaultPlan: null,
      presets: [{ id: 'unit', name: '组件测试', program: 'node', args: ['verify.mjs'], timeoutSec: 120 }],
      version: 1,
    };
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue(config);
    const save = vi.spyOn(api, 'putProjectAcceptance').mockResolvedValue(config);
    renderWith('/projects/2?tab=settings', <AcceptanceSettings projectId={2} />);
    expect(await screen.findByText('组件测试')).toBeInTheDocument();
    expect(screen.getByText(/项目代码会以本机用户权限运行/)).toBeInTheDocument();
    expect(screen.getByText(/副本没有操作系统级隔离/)).toBeInTheDocument();
    expect(screen.getByText(/固定输入（受保护路径）：未声明/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '编辑预设' }));
    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText(/项目代码会以本机用户权限运行/)).toBeInTheDocument();
    fireEvent.change(within(dialog).getByLabelText('固定输入路径（受保护）'), {
      target: { value: 'package-lock.json\nconfig/test.json' },
    });
    fireEvent.change(within(dialog).getByLabelText('可变输入路径（项目代码）'), {
      target: { value: 'src\nscripts' },
    });
    fireEvent.click(within(dialog).getByRole('button', { name: '暂存预设' }));
    expect(
      await screen.findByText(/固定输入（受保护路径）：package-lock\.json、config\/test\.json/),
    ).toBeInTheDocument();
    expect(screen.getByText(/可变输入（项目代码）：src、scripts/)).toBeInTheDocument();
    expect(screen.getByText(/程序与参数：node verify\.mjs · 超时 120 秒/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '保存验收设置' }));
    await waitFor(() =>
      expect(save).toHaveBeenCalledWith(2, {
        version: 1,
        defaultPlan: null,
        presets: [
          {
            id: 'unit',
            name: '组件测试',
            program: 'node',
            args: ['verify.mjs'],
            timeoutSec: 120,
            report: undefined,
            disabled: false,
            protectedPaths: ['package-lock.json', 'config/test.json'],
            mutablePaths: ['src', 'scripts'],
          },
        ],
      }),
    );
  });
});
