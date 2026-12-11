import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { group, issuedKey } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Keys from '../Keys';

const PLAIN = 'sk-tgw-plain-0123456789abcdef';

// antd 会在两个汉字的按钮文字中间插一个空格（「复制」显示成「复 制」），所以按钮名用正则匹配。
const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('对外 Key 页', () => {
  beforeEach(() => {
    vi.spyOn(api, 'listKeys').mockResolvedValue([]);
    vi.spyOn(api, 'listGroups').mockResolvedValue([group()]);
  });

  it('列表只显示掩码，不显示明文', async () => {
    vi.spyOn(api, 'listKeys').mockResolvedValue([issuedKey()]);

    renderWith('/keys', <Keys />);

    expect(await screen.findByText('我的 Claude Code')).toBeInTheDocument();
    expect(screen.getByText('sk-tgw-…c21e')).toBeInTheDocument();
    expect(screen.getByText('不过期')).toBeInTheDocument();
    expect(screen.getByText('coding-standard')).toBeInTheDocument();
  });

  it('创建后只显示一次完整明文，并提供复制与接入示例（规格 FR-043、FR-055）', async () => {
    vi.spyOn(api, 'createKey').mockResolvedValue({ ...issuedKey(), key: PLAIN });
    const writeText = vi.fn().mockResolvedValue(undefined);
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });

    renderWith('/keys', <Keys />);
    fireEvent.click(await screen.findByRole('button', { name: '创建对外 Key' }));

    const dialog = await screen.findByRole('dialog');
    fireEvent.change(within(dialog).getByLabelText('名称'), { target: { value: '我的 Claude Code' } });
    fireEvent.mouseDown(within(dialog).getByLabelText('绑定的 Token组'));
    fireEvent.click(await screen.findByTitle('coding-standard'));
    fireEvent.click(within(dialog).getByRole('button', { name: named('创建') }));

    await waitFor(() =>
      expect(api.createKey).toHaveBeenCalledWith(
        expect.objectContaining({ name: '我的 Claude Code', expiresAt: null, groupIds: [7] }),
      ),
    );
    expect(await screen.findByText('Key 已创建')).toBeInTheDocument();
    expect(screen.getByText(/这是唯一一次显示完整 Key/)).toBeInTheDocument();
    expect(screen.getByDisplayValue(PLAIN)).toBeInTheDocument();
    // 常见 agent 的配置示例：地址指向网关，模型是 token group 的模型名。
    expect(screen.getByText(/ANTHROPIC_BASE_URL=http:\/\/127\.0\.0\.1:8787/)).toBeInTheDocument();
    expect(screen.getByText(/ANTHROPIC_MODEL=coding-standard/)).toBeInTheDocument();
    expect(screen.getByText(/OPENAI_BASE_URL=http:\/\/127\.0\.0\.1:8787\/v1/)).toBeInTheDocument();

    fireEvent.click(screen.getAllByRole('button', { name: named('复制') })[0]);
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(PLAIN));

    fireEvent.click(screen.getByRole('button', { name: '我已保存' }));
    await waitFor(() => expect(screen.queryByDisplayValue(PLAIN)).not.toBeInTheDocument());
    expect(screen.queryByText(/ANTHROPIC_AUTH_TOKEN=/)).not.toBeInTheDocument();
  });

  it('启用的 Key 可以停用', async () => {
    vi.spyOn(api, 'listKeys').mockResolvedValue([issuedKey()]);
    vi.spyOn(api, 'disableKey').mockResolvedValue(issuedKey({ status: 'disabled' }));

    renderWith('/keys', <Keys />);
    fireEvent.click(await screen.findByRole('button', { name: named('停用') }));

    await waitFor(() => expect(api.disableKey).toHaveBeenCalledWith(3));
  });

  it('停用的 Key 可以重新启用', async () => {
    vi.spyOn(api, 'listKeys').mockResolvedValue([issuedKey({ status: 'disabled' })]);
    vi.spyOn(api, 'enableKey').mockResolvedValue(issuedKey({ status: 'active' }));

    renderWith('/keys', <Keys />);
    expect(await screen.findByText('停用')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: named('启用') }));

    await waitFor(() => expect(api.enableKey).toHaveBeenCalledWith(3));
  });

  it('已吊销的 Key 不能再停用、启用或编辑', async () => {
    vi.spyOn(api, 'listKeys').mockResolvedValue([issuedKey({ status: 'revoked' })]);

    renderWith('/keys', <Keys />);

    expect(await screen.findByText('已吊销')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: named('启用') })).toBeDisabled();
    expect(screen.getByRole('button', { name: named('编辑') })).toBeDisabled();
  });
});
