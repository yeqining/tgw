import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import dayjs from 'dayjs';
import { api } from '../../api';
import { T0, issuedKey, settings, threshold, upstream } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Thresholds from '../Thresholds';

const HOUR = 3_600_000;
const DAY = 86_400_000;

// antd 会在两个汉字的按钮文字中间插一个空格（「保存」显示成「保 存」），所以按钮名用正则匹配。
const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('阈值页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'listUpstreams').mockResolvedValue([upstream()]);
    vi.spyOn(api, 'listKeys').mockResolvedValue([issuedKey()]);
    vi.spyOn(api, 'getSettings').mockResolvedValue(settings());
  });

  it('列出作用对象、窗口语义、窗口长度、上限、已用量与下次重置时间', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([threshold()]);

    renderWith('/', <Thresholds />);

    expect(await screen.findByText('每 5 小时 100 次')).toBeInTheDocument();
    expect(screen.getByText('首次调用起算 · 5 小时')).toBeInTheDocument();
    expect(screen.getByText('100 次')).toBeInTheDocument();
    expect(screen.getByText('40 / 100 次')).toBeInTheDocument();
    expect(screen.getAllByText('智谱主号').length).toBeGreaterThan(0);
    expect(screen.getByText(dayjs(T0 + 5 * HOUR).format('YYYY-MM-DD HH:mm:ss'))).toBeInTheDocument();
  });

  it('从上游页带条件进来时按这个对象筛选，并打开预填好的新增表单', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([
      threshold(),
      threshold({ id: 2, ownerType: 'issued_key', ownerId: 3, ownerName: '我的 Claude Code', name: '每天 50 次' }),
    ]);
    vi.spyOn(api, 'createThreshold').mockResolvedValue(threshold());

    renderWith('/thresholds?ownerType=upstream&ownerId=1&new=1', <Thresholds />);

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByText('新增阈值')).toBeInTheDocument();
    // 只显示挂在这个上游上的阈值。
    expect(screen.queryByText('每天 50 次')).not.toBeInTheDocument();
    expect(within(dialog).getByRole('radio', { name: '上游' })).toBeChecked();

    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '  每天 100 次 ' } });
    fireEvent.click(within(dialog).getByRole('radio', { name: '日历对齐' }));
    fireEvent.click(within(dialog).getByRole('button', { name: named('每天') }));
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.createThreshold).toHaveBeenCalledWith(
        expect.objectContaining({
          ownerType: 'upstream',
          ownerId: 1,
          name: '每天 100 次',
          windowKind: 'calendar',
          windowSizeMs: DAY,
          timezone: 'Asia/Shanghai',
          limitCount: 100,
          mode: 'enforce',
        }),
      ),
    );
  });

  it('日历对齐的窗口长度必须能整除 24 小时，否则不提交', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([]);
    vi.spyOn(api, 'createThreshold').mockResolvedValue(threshold());

    // 新建时默认 5 小时；5 不能整除 24。
    renderWith('/thresholds?ownerType=issued_key&ownerId=3&new=1', <Thresholds />);

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '每 5 小时' } });
    fireEvent.click(within(dialog).getByRole('radio', { name: '日历对齐' }));
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    expect(await within(dialog).findByText('日历对齐的窗口长度必须能整除 24 小时，且不超过一天')).toBeInTheDocument();
    expect(api.createThreshold).not.toHaveBeenCalled();
  });

  it('选择流量计量单位时，上限按 token 记账并随表单提交', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([]);
    vi.spyOn(api, 'createThreshold').mockResolvedValue(threshold());

    renderWith('/thresholds?ownerType=upstream&ownerId=1&new=1', <Thresholds />);

    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('radio', { name: '流量（token）' }));
    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '每天 500M token' } });
    fireEvent.click(within(dialog).getByRole('radio', { name: '日历对齐' }));
    fireEvent.click(within(dialog).getByRole('button', { name: named('每天') }));
    fireEvent.change(within(dialog).getByLabelText('上限（token）'), { target: { value: '500000000' } });
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.createThreshold).toHaveBeenCalledWith(
        expect.objectContaining({
          unit: 'tokens',
          windowKind: 'calendar',
          windowSizeMs: DAY,
          limitCount: 500000000,
        }),
      ),
    );
  });

  it('次数语义下上限的单位固定显示「次」，没有单位下拉', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([]);
    vi.spyOn(api, 'createThreshold').mockResolvedValue(threshold());

    renderWith('/thresholds?ownerType=upstream&ownerId=1&new=1', <Thresholds />);

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByLabelText('上限（调用次数）')).toHaveValue('100');
    // 「次」是只读的展示，没有可选的单位下拉。
    expect(within(dialog).queryByRole('combobox', { name: '上限的单位' })).not.toBeInTheDocument();
    expect(within(dialog).getByText('即 100 次')).toBeInTheDocument();

    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '每 5 小时 300 次' } });
    fireEvent.change(within(dialog).getByLabelText('上限（调用次数）'), { target: { value: '300' } });
    expect(within(dialog).getByText('即 300 次')).toBeInTheDocument();
    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.createThreshold).toHaveBeenCalledWith(expect.objectContaining({ unit: 'requests', limitCount: 300 })),
    );
  });

  it('流量语义下上限带数量级，选 M token 填 500 提交 5 亿个 token，并实时显示换算结果', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([]);
    vi.spyOn(api, 'createThreshold').mockResolvedValue(threshold());

    renderWith('/thresholds?ownerType=upstream&ownerId=1&new=1', <Thresholds />);

    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('radio', { name: '流量（token）' }));

    // 默认数量级是 token：100 就是 100 个 token，输入框旁如实写明。
    expect(within(dialog).getByText('即 100 个 token')).toBeInTheDocument();

    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '每 5 小时 500M token' } });
    fireEvent.change(within(dialog).getByLabelText('上限（token）'), { target: { value: '500' } });
    expect(within(dialog).getByText('即 500 个 token')).toBeInTheDocument();

    // 单位下拉有四个数量级，按从小到大排列。
    // antd 把 aria-label 同时写在容器和内部 combobox 上，按角色定位到真正的输入框。
    fireEvent.mouseDown(within(dialog).getByRole('combobox', { name: '上限的单位' }));
    const listbox = await screen.findByRole('listbox');
    expect(
      within(listbox)
        .getAllByRole('option')
        .map((o) => o.textContent),
    ).toEqual(['token', 'K token', 'M token', 'B token']);
    fireEvent.click(within(listbox).getByText('M token'));

    // 换单位不偷偷改数字框，只更新换算结果。
    expect(within(dialog).getByLabelText('上限（token）')).toHaveValue('500');
    expect(within(dialog).getByText('即 500,000,000 个 token')).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.createThreshold).toHaveBeenCalledWith(
        expect.objectContaining({ unit: 'tokens', limitCount: 500_000_000 }),
      ),
    );
  });

  it('修改已有的流量阈值时，按数值回填数量级，不改上限也能原样保存', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([
      threshold({
        unit: 'tokens',
        name: '每天 500M token',
        windowKind: 'calendar',
        windowSizeMs: DAY,
        limitCount: 500_000_000,
      }),
    ]);
    vi.spyOn(api, 'patchThreshold').mockResolvedValue(threshold());

    renderWith('/thresholds', <Thresholds />);
    expect(await screen.findByText('500.00M')).toBeInTheDocument();
    expect(screen.getByText('40 / 500.00M Token')).toBeInTheDocument();
    fireEvent.click(await screen.findByRole('button', { name: '编辑' }));

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByLabelText('上限（token）')).toHaveValue('500');
    expect(within(dialog).getByText('M token')).toBeInTheDocument();
    expect(within(dialog).getByText('即 500,000,000 个 token')).toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.patchThreshold).toHaveBeenCalledWith(
        1,
        expect.objectContaining({ unit: 'tokens', limitCount: 500_000_000 }),
      ),
    );
  });

  it('上限不是整千整百万时回填成 token 单位，保存后数值不变', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([threshold({ unit: 'tokens', limitCount: 1_234_567 })]);
    vi.spyOn(api, 'patchThreshold').mockResolvedValue(threshold());

    renderWith('/thresholds', <Thresholds />);
    fireEvent.click(await screen.findByRole('button', { name: '编辑' }));

    const dialog = await screen.findByRole('dialog');
    expect(within(dialog).getByLabelText('上限（token）')).toHaveValue('1234567');
    expect(within(dialog).queryByText('M token')).not.toBeInTheDocument();

    fireEvent.click(within(dialog).getByRole('button', { name: named('保存') }));

    await waitFor(() =>
      expect(api.patchThreshold).toHaveBeenCalledWith(1, expect.objectContaining({ limitCount: 1_234_567 })),
    );
  });

  it('关闭表单后地址栏里的 new=1 被清掉，筛选条件保留', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([]);

    renderWith('/thresholds?ownerType=upstream&ownerId=1&new=1', <Thresholds />);

    const dialog = await screen.findByRole('dialog');
    fireEvent.click(within(dialog).getByRole('button', { name: named('取消') }));
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());

    // 下次用同一个地址进入（或刷新页面）时，不会再直接打开表单。
    expect(screen.getByTestId('location')).toHaveTextContent('/thresholds?ownerType=upstream&ownerId=1');
  });

  it('删除需要确认，确认后才调用接口', async () => {
    vi.spyOn(api, 'listThresholds').mockResolvedValue([threshold()]);
    vi.spyOn(api, 'deleteThreshold').mockResolvedValue({ status: 'deleted' });

    renderWith('/thresholds', <Thresholds />);
    const buttons = await screen.findAllByRole('button', { name: named('删除') });
    fireEvent.click(buttons[0]);

    expect(await screen.findByText('删除这条阈值')).toBeInTheDocument();
    expect(api.deleteThreshold).not.toHaveBeenCalled();
    const popover = document.querySelector('.ant-popover') as HTMLElement;
    fireEvent.click(within(popover).getByRole('button', { name: named('删除') }));

    await waitFor(() => expect(api.deleteThreshold).toHaveBeenCalledWith(1));
  });
});
