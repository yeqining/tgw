import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { group, overview, upstream } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Groups from '../Groups';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('Token组页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
  });

  it('编辑多成员 Token组（超过 5 个成员且含大权重）可正常点击保存', async () => {
    const ups = Array.from({ length: 6 }, (_, i) =>
      upstream({ id: i + 1, name: `上游-${i + 1}`, models: [`model-${i + 1}`] }),
    );
    const target = group({
      id: 7,
      modelName: 'HIGH_M',
      members: ups.map((u, idx) => ({
        upstreamId: u.id,
        upstreamName: u.name,
        upstreamModel: u.models[0],
        weight: idx === 0 ? 2000 : 100,
        effectiveState: 'serving',
        reason: '',
      })),
    });
    vi.spyOn(api, 'listUpstreams').mockResolvedValue(ups);
    vi.spyOn(api, 'listGroups').mockResolvedValue([target]);
    const patch = vi.spyOn(api, 'patchGroup').mockResolvedValue(target);

    renderWith('/groups', <Groups />);

    expect(await screen.findByRole('link', { name: 'HIGH_M' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: named('编辑') }));

    const drawer = await screen.findByRole('dialog');
    // 已添加全部 6 个上游，提示同一上游只能出现一次并禁用继续添加。
    expect(within(drawer).getByText(/当前已登记的全部 6 个上游均已列出/)).toBeInTheDocument();
    expect(within(drawer).getByRole('button', { name: '添加成员' })).toBeDisabled();

    fireEvent.click(within(drawer).getByRole('button', { name: named('保存') }));

    await waitFor(() => {
      expect(patch).toHaveBeenCalledTimes(1);
    });
    expect(patch).toHaveBeenCalledWith(7, {
      modelName: 'HIGH_M',
      note: '',
      members: ups.map((u, idx) => ({
        upstreamId: u.id,
        upstreamModel: u.models[0],
        weight: idx === 0 ? 2000 : 100,
      })),
    });
  });

  it('存在重复上游或未填完的成员时，点击保存会给出明确提示而非毫无反应', async () => {
    const ups = [
      upstream({ id: 1, name: 'upstream-a', models: ['glm-5.4', 'qwen4-max'] }),
      upstream({ id: 2, name: 'upstream-b', models: ['glm-5.4'] }),
    ];
    // 构造一个带重复上游的历史数据场景，验证 Form.List 的错误会被显式渲染与提示。
    const duplicated = group({
      id: 9,
      modelName: 'DUP_GROUP',
      members: [
        {
          upstreamId: 1,
          upstreamName: 'upstream-a',
          upstreamModel: 'glm-5.4',
          weight: 10,
          effectiveState: 'serving',
          reason: '',
        },
        {
          upstreamId: 1,
          upstreamName: 'upstream-a',
          upstreamModel: 'qwen4-max',
          weight: 5,
          effectiveState: 'serving',
          reason: '',
        },
      ],
    });
    vi.spyOn(api, 'listUpstreams').mockResolvedValue(ups);
    vi.spyOn(api, 'listGroups').mockResolvedValue([duplicated]);
    const patch = vi.spyOn(api, 'patchGroup').mockResolvedValue(duplicated);

    renderWith('/groups', <Groups />);

    expect(await screen.findByRole('link', { name: 'DUP_GROUP' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: named('编辑') }));

    const drawer = await screen.findByRole('dialog');
    fireEvent.click(within(drawer).getByRole('button', { name: named('保存') }));

    expect(await within(drawer).findByText('同一个上游只能出现一次')).toBeInTheDocument();
    expect(await screen.findByText('无法保存：同一个上游只能出现一次')).toBeInTheDocument();
    expect(patch).not.toHaveBeenCalled();
  });

  it('新建 Token组未填写模型名或成员时点击保存会给出校验提示', async () => {
    const ups = [
      upstream({ id: 1, name: 'upstream-a', models: ['glm-5.4'] }),
      upstream({ id: 2, name: 'upstream-b', models: ['glm-5.4'] }),
    ];
    vi.spyOn(api, 'listUpstreams').mockResolvedValue(ups);
    vi.spyOn(api, 'listGroups').mockResolvedValue([]);
    const create = vi.spyOn(api, 'createGroup');

    renderWith('/groups', <Groups />);

    const createBtn = await screen.findByRole('button', { name: '创建 Token组' });
    await waitFor(() => expect(createBtn).not.toBeDisabled());
    fireEvent.click(createBtn);

    const drawer = await screen.findByRole('dialog');
    fireEvent.click(within(drawer).getByRole('button', { name: '添加成员' }));
    fireEvent.click(within(drawer).getByRole('button', { name: named('保存') }));

    expect(await within(drawer).findByText('请填写模型名')).toBeInTheDocument();
    expect(await screen.findByText('无法保存：请填写模型名')).toBeInTheDocument();
    // 两行均未选上游时，不应误报「同一个上游只能出现一次」。
    expect(within(drawer).queryByText('同一个上游只能出现一次')).not.toBeInTheDocument();
    expect(create).not.toHaveBeenCalled();
  });
});
