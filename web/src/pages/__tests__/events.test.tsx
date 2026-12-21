import { screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { event } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Events from '../Events';

const HOUR = 3_600_000;
const page = (items: ReturnType<typeof event>[]) => ({ items, total: items.length, page: 1, pageSize: 30 });

describe('事件视图', () => {
  it('展示上下架、阈值触发与配置变更，带对象、原因与来源（规格 FR-046、FR-050）', async () => {
    vi.spyOn(api, 'listEvents').mockResolvedValue(
      page([
        event(),
        event({ id: 2, type: 'upstream_relisted', reason: '试探成功' }),
        event({
          id: 3,
          type: 'threshold_enforced',
          objectType: 'issued_key',
          objectId: 3,
          objectName: '每天 50 次',
          reason: '达到上限',
          detail: '{"limit":50,"used":50}',
        }),
        event({
          id: 4,
          type: 'config_changed',
          objectType: 'key',
          objectId: 3,
          objectName: '我的 Claude Code',
          reason: 'created',
          source: 'user',
        }),
        event({ id: 5, type: 'probe_finished', reason: 'rate_limited', detail: '{"status":429,"ok":false}' }),
      ]),
    );

    renderWith('/events', <Events />);

    expect(await screen.findByText('上游下架')).toBeInTheDocument();
    expect(screen.getByText('配额耗尽')).toBeInTheDocument();
    expect(screen.getByText('上游上架')).toBeInTheDocument();
    expect(screen.getByText('试探成功')).toBeInTheDocument();
    expect(screen.getByText('阈值达到上限')).toBeInTheDocument();
    expect(screen.getByText('达到上限')).toBeInTheDocument();
    expect(screen.getByText('配置变更')).toBeInTheDocument();
    expect(screen.getByText('创建')).toBeInTheDocument();
    expect(screen.getByText('人工')).toBeInTheDocument();
    expect(screen.getAllByText('自动').length).toBeGreaterThan(0);
    expect(screen.getAllByText('智谱主号')).toHaveLength(3);
    expect(screen.getByText('每天 50 次')).toBeInTheDocument();
    // 详情排版成便于阅读的 JSON。
    expect(screen.getByText(/"used": 50/)).toBeInTheDocument();
    expect(screen.getByText('瞬时限流')).toBeInTheDocument();
  });

  it('针对单个模型的事件在对象后面写明是哪个模型（健康判定按「上游 + 模型」进行）', async () => {
    vi.spyOn(api, 'listEvents').mockResolvedValue(
      page([
        event({ id: 1, reason: 'quota_exhausted', detail: '{"model":"glm-5.4"}' }),
        event({
          id: 2,
          type: 'probe_finished',
          reason: 'success',
          detail: '{"model":"glm-5.4","status":200,"ok":true}',
        }),
      ]),
    );

    renderWith('/events', <Events />);

    const cells = await screen.findAllByText('智谱主号');
    expect(cells).toHaveLength(2);
    for (const cell of cells) {
      expect(cell.closest('span')).toHaveTextContent(/智谱主号\s*· glm-5\.4/);
    }
  });

  it('按对象与时间筛选（规格 FR-046）', async () => {
    vi.spyOn(api, 'listEvents').mockResolvedValue(page([]));

    const before = Date.now();
    renderWith('/events?objectType=upstream&objectId=1&range=1h&type=upstream_ejected', <Events />);

    await waitFor(() =>
      expect(api.listEvents).toHaveBeenCalledWith(
        expect.objectContaining({
          objectType: 'upstream',
          objectId: 1,
          type: 'upstream_ejected',
          page: 1,
          pageSize: 30,
        }),
      ),
    );
    const from = vi.mocked(api.listEvents).mock.calls[0][0]?.from ?? 0;
    expect(from).toBeGreaterThanOrEqual(before - HOUR);
    expect(from).toBeLessThanOrEqual(Date.now() - HOUR);
  });

  it('读取失败时说明原因', async () => {
    vi.spyOn(api, 'listEvents').mockRejectedValue(new Error('无法连接网关，请确认 TGW 正在运行'));

    renderWith('/events', <Events />);

    expect(await screen.findByText('无法读取事件：无法连接网关，请确认 TGW 正在运行')).toBeInTheDocument();
  });
});
