import { fireEvent, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { renderWith } from '../../test/render';
import { AcceptanceSettings } from '../AcceptanceSettings';

// 008 T738：任务详情里的验收面板随旧任务页删除；项目验收设置仍保留并在这里回归。
describe('项目验收设置', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
  });

  it('项目默认方案可以同时要求预设检查和人工验收', async () => {
    const config = {
      defaultPlan: null,
      presets: [{ id: 'unit', name: '组件测试', program: 'node', args: ['verify.mjs'], timeoutSec: 120 }],
      version: 1,
    };
    vi.spyOn(api, 'getProjectAcceptance').mockResolvedValue(config);
    const save = vi.spyOn(api, 'putProjectAcceptance').mockResolvedValue(config);
    renderWith('/projects/2?tab=settings', <AcceptanceSettings projectId={2} />);
    fireEvent.click(await screen.findByRole('radio', { name: '自动检查＋人工确认' }));
    fireEvent.click(screen.getByRole('checkbox', { name: '组件测试' }));
    fireEvent.change(screen.getByLabelText('人工验收标准'), { target: { value: '甲\n乙' } });
    fireEvent.click(screen.getByRole('button', { name: '保存验收设置' }));
    await waitFor(() =>
      expect(save).toHaveBeenCalledWith(2, {
        ...config,
        defaultPlan: { mode: 'both', checkIds: ['unit'], criteria: ['甲', '乙'] },
      }),
    );
  });
});
