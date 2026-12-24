import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { group, overview, upstream } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Groups from '../Groups';
import { GroupDetail } from '../GroupDetail';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

/** 取下拉里的选项条目：已选中项的展示元素与选项带着同样的 title，要排除掉。 */
async function optionOf(label: string): Promise<HTMLElement> {
  const hits = await screen.findAllByTitle(label);
  const option = hits.find((el) => el.classList.contains('ant-select-item-option'));
  if (!option) throw new Error(`下拉里没有选项「${label}」`);
  return option as HTMLElement;
}

/** 弹窗里从末尾数第 offset 个下拉（offset 为 0 是最后一个）。 */
function comboboxFromEnd(drawer: HTMLElement, offset: number): HTMLElement {
  const boxes = within(drawer).getAllByRole('combobox');
  const box = boxes[boxes.length - 1 - offset];
  if (!box) throw new Error(`弹窗里没有倒数第 ${offset + 1} 个下拉`);
  return box;
}

describe('Token组页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
  });

  it('全部上游都已加入后仍可继续添加：同一个上游用另一个模型再加入一次并保存', async () => {
    const ups = Array.from({ length: 6 }, (_, i) =>
      upstream({
        id: i + 1,
        name: `上游-${i + 1}`,
        // 上游-1 有两个模型，第二次加入时用另一个。
        models: i === 0 ? ['model-1', 'model-1-pro'] : [`model-${i + 1}`],
      }),
    );
    const target = group({
      id: 7,
      modelName: 'premium-model',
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

    expect(await screen.findByRole('link', { name: 'premium-model' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: named('编辑') }));

    const drawer = await screen.findByRole('dialog');
    fireEvent.mouseDown(within(drawer).getByRole('combobox', { name: '调度策略' }));
    fireEvent.click(await optionOf('缓存优先'));
    expect(await within(drawer).findByText(/新会话优先匹配/)).toBeInTheDocument();
    // 6 个上游都已列出，「添加成员」仍可点，也没有「全部上游均已列出」的提示（规格 FR-002）。
    expect(within(drawer).getByRole('button', { name: '添加成员' })).toBeEnabled();
    expect(within(drawer).queryByText(/当前已登记的全部/)).not.toBeInTheDocument();

    // 再添加一行，选已经被第一行选用的「上游-1」。
    fireEvent.click(within(drawer).getByRole('button', { name: '添加成员' }));
    // 每一行依次是「上游」「模型」两个下拉，所以新添加这一行的上游下拉是倒数第二个。
    fireEvent.mouseDown(comboboxFromEnd(drawer, 1));
    const taken = await optionOf('上游-1');
    // 选项所在的条目没有被禁用，也没有「（已加入）」的标注。
    expect(taken).not.toHaveClass('ant-select-item-option-disabled');
    expect(taken).not.toHaveTextContent('已加入');
    fireEvent.click(taken);

    // 这一行还没选模型就保存：按「每行都要填完」提示，不会误报成员重复。
    fireEvent.click(within(drawer).getByRole('button', { name: named('保存') }));
    expect(await screen.findByText('无法保存：选择模型')).toBeInTheDocument();
    expect(within(drawer).queryByText('同一个上游的同一个模型只能出现一次')).not.toBeInTheDocument();
    expect(patch).not.toHaveBeenCalled();

    // 选上游-1 的另一个模型后保存。
    fireEvent.mouseDown(comboboxFromEnd(drawer, 0));
    fireEvent.click(await optionOf('model-1-pro'));
    fireEvent.click(within(drawer).getByRole('button', { name: named('保存') }));

    await waitFor(() => {
      expect(patch).toHaveBeenCalledTimes(1);
    });
    expect(patch).toHaveBeenCalledWith(7, {
      routingStrategy: 'cache',
      modelName: 'premium-model',
      note: '',
      members: [
        ...ups.map((u, idx) => ({
          upstreamId: u.id,
          upstreamModel: u.models[0],
          weight: idx === 0 ? 2000 : 100,
        })),
        { upstreamId: 1, upstreamModel: 'model-1-pro', weight: 1 },
      ],
    });
  });

  it('同一个上游用两个不同的模型加入同一 Token组时可以保存', async () => {
    const ups = [
      upstream({ id: 1, name: 'upstream-a', models: ['glm-5.4', 'qwen4-max'] }),
      upstream({ id: 2, name: 'upstream-b', models: ['glm-5.4'] }),
    ];
    const target = group({
      id: 9,
      modelName: 'budget-model',
      members: [
        {
          upstreamId: 1,
          upstreamName: 'upstream-a',
          upstreamModel: 'glm-5.4',
          weight: 1000,
          effectiveState: 'serving',
          reason: '',
        },
        {
          upstreamId: 1,
          upstreamName: 'upstream-a',
          upstreamModel: 'qwen4-max',
          weight: 500,
          effectiveState: 'serving',
          reason: '',
        },
      ],
    });
    vi.spyOn(api, 'listUpstreams').mockResolvedValue(ups);
    vi.spyOn(api, 'listGroups').mockResolvedValue([target]);
    const patch = vi.spyOn(api, 'patchGroup').mockResolvedValue(target);

    renderWith('/groups', <Groups />);

    expect(await screen.findByRole('link', { name: 'budget-model' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: named('编辑') }));

    const drawer = await screen.findByRole('dialog');
    // 表单里两条成员都列出来，各带自己的模型。
    expect(within(drawer).getAllByText('upstream-a')).toHaveLength(2);
    expect(within(drawer).getByText('glm-5.4')).toBeInTheDocument();
    expect(within(drawer).getByText('qwen4-max')).toBeInTheDocument();

    fireEvent.click(within(drawer).getByRole('button', { name: named('保存') }));

    await waitFor(() => {
      expect(patch).toHaveBeenCalledTimes(1);
    });
    expect(patch).toHaveBeenCalledWith(9, {
      routingStrategy: 'legacy',
      modelName: 'budget-model',
      note: '',
      members: [
        { upstreamId: 1, upstreamModel: 'glm-5.4', weight: 1000 },
        { upstreamId: 1, upstreamModel: 'qwen4-max', weight: 500 },
      ],
    });
  });

  it('两条成员的上游与模型都相同时，点击保存会给出明确提示而非毫无反应', async () => {
    const ups = [
      upstream({ id: 1, name: 'upstream-a', models: ['glm-5.4', 'qwen4-max'] }),
      upstream({ id: 2, name: 'upstream-b', models: ['glm-5.4'] }),
    ];
    // 构造一个带重复成员的历史数据场景，验证 Form.List 的错误会被显式渲染与提示。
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
          upstreamModel: 'glm-5.4',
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

    expect(await within(drawer).findByText('同一个上游的同一个模型只能出现一次')).toBeInTheDocument();
    expect(await screen.findByText('无法保存：同一个上游的同一个模型只能出现一次')).toBeInTheDocument();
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
    // 两行均未选上游时，不应误报成员重复。
    expect(within(drawer).queryByText('同一个上游的同一个模型只能出现一次')).not.toBeInTheDocument();
    expect(create).not.toHaveBeenCalled();
  });
});

describe('Token组详情', () => {
  beforeEach(() => {
    vi.spyOn(api, 'overview').mockResolvedValue(overview());
  });

  it('同一个上游有两个模型时，成员表显示两行、事件只按上游读取一次', async () => {
    const target = group({
      id: 11,
      modelName: 'budget-model',
      members: [
        {
          upstreamId: 1,
          upstreamName: 'upstream-a',
          upstreamModel: 'glm-5.4',
          weight: 1000,
          effectiveState: 'serving',
          reason: '',
        },
        {
          upstreamId: 1,
          upstreamName: 'upstream-a',
          upstreamModel: 'qwen4-max',
          weight: 500,
          effectiveState: 'serving',
          reason: '',
        },
        {
          upstreamId: 2,
          upstreamName: 'upstream-b',
          upstreamModel: 'glm-5.4',
          weight: 1,
          effectiveState: 'serving',
          reason: '',
        },
      ],
    });
    const listEvents = vi
      .spyOn(api, 'listEvents')
      .mockResolvedValue({ items: [], total: 0, page: 1, pageSize: 8 } as never);
    vi.spyOn(api, 'series').mockResolvedValue([]);

    renderWith('/groups', <GroupDetail group={target} onEdit={() => {}} onDelete={async () => {}} />);

    // 成员表里三条成员各占一行，每行写明「上游 / 模型」（模型名前的间距由样式留出）；同一个上游的两个模型不会因为 key 相同而互相覆盖。
    await waitFor(() => expect(screen.getAllByText('upstream-a')).toHaveLength(2));
    const memberRows = screen
      .getAllByText(/\/ (glm-5\.4|qwen4-max)/)
      .map((cell) => (cell.parentElement?.textContent ?? '').replace(/\s+/g, ' ').trim());
    expect(memberRows).toEqual(['upstream-a/ glm-5.4', 'upstream-a/ qwen4-max', 'upstream-b/ glm-5.4']);
    // 三条成员、两个上游：事件按上游只读取两次。
    await waitFor(() => expect(listEvents).toHaveBeenCalledTimes(2));
    const asked = listEvents.mock.calls.flatMap(([query]) => (query ? [query.objectId] : []));
    expect(new Set(asked)).toEqual(new Set([1, 2]));
  });
});
