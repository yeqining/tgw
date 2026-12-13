import { fireEvent, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { ragDocument, ragDocumentDetail, systemStorage } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import SystemConfig from '../SystemConfig';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('系统配置页（T221 / T222）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'listRAGDocuments').mockResolvedValue({
      items: [ragDocument({ id: 401, projectId: null, scope: 'global', projectName: '', title: '全局研发规范' })],
    });
  });

  it('展示 .tgw/.tmp 隐藏属性、子目录占用、旧数据迁移提示与运行中任务自动跳过提示', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(
      systemStorage({
        migratedFrom: 'D:\\tgw\\data',
      }),
    );

    renderWith('/system', <SystemConfig />);

    expect(await screen.findByText('已自动完成旧数据目录迁移')).toBeInTheDocument();
    expect(screen.getByText(/D:\\tgw\\data/)).toBeInTheDocument();
    expect(screen.getByText('本地数据库与密钥（db）')).toBeInTheDocument();
    expect(screen.getByText('项目会话记忆（memory）')).toBeInTheDocument();
    expect(screen.getByText('1 个运行中（自动跳过）')).toBeInTheDocument();
    expect(screen.getAllByText('已隐藏').length).toBeGreaterThan(0);
    expect(screen.getByText('全局研发规范')).toBeInTheDocument();
  });

  it('保存自定义目录路径后，.tgw 修改提示需重启，.tmp 立即生效', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(systemStorage());
    const putSpy = vi.spyOn(api, 'putSystemStorage').mockResolvedValue(
      systemStorage({
        tmpDir: 'E:\\tgw-cache',
        pendingTgwDir: 'E:\\tgw-data',
        restartRequired: true,
        restartReasons: ['数据目录（.tgw）已修改为 E:\\tgw-data，重启 TGW 后生效'],
      }),
    );

    renderWith('/system', <SystemConfig />);

    const tgwInput = await screen.findByLabelText(/数据目录（\.tgw/);
    const tmpInput = screen.getByLabelText(/缓存目录（\.tmp/);
    fireEvent.change(tgwInput, { target: { value: 'E:\\tgw-data' } });
    fireEvent.change(tmpInput, { target: { value: 'E:\\tgw-cache' } });
    fireEvent.click(screen.getByRole('button', { name: '保存目录路径' }));

    await waitFor(() => expect(putSpy).toHaveBeenCalledWith({ tgwDir: 'E:\\tgw-data', tmpDir: 'E:\\tgw-cache' }));
    expect(await screen.findByText(/存在需要重启 TGW 后生效的变更/)).toBeInTheDocument();
  });

  it('启动参数覆盖目录时，路径输入框与保存按钮处于禁用状态', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(systemStorage({ dataDirOverridden: true }));

    renderWith('/system', <SystemConfig />);

    expect(await screen.findByText('目录路径当前由启动参数接管')).toBeInTheDocument();
    expect(screen.getByLabelText(/数据目录（\.tgw/)).toBeDisabled();
    expect(screen.getByLabelText(/缓存目录（\.tmp/)).toBeDisabled();
    expect(screen.getByRole('button', { name: '保存目录路径' })).toBeDisabled();
  });

  it('支持按项目清理 .tmp 缓存与一键清理全部缓存', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(systemStorage());
    const cleanSpy = vi.spyOn(api, 'cleanSystemCache').mockResolvedValue({
      freedBytes: 6144,
      deletedFiles: 2,
      skippedActive: 1,
    });

    renderWith('/system', <SystemConfig />);
    expect(await screen.findByText('订单中心')).toBeInTheDocument();

    // 单项目清理
    const cleanBtns = screen.getAllByRole('button', { name: '清理缓存' });
    fireEvent.click(cleanBtns[0]);
    fireEvent.click(await screen.findByRole('button', { name: named('清理') }));
    await waitFor(() => expect(cleanSpy).toHaveBeenCalledWith({ projectId: 1 }));

    // 一键清理全部
    fireEvent.click(screen.getByRole('button', { name: '一键清理全部缓存' }));
    fireEvent.click(await screen.findByRole('button', { name: '确认清理' }));
    await waitFor(() => expect(cleanSpy).toHaveBeenCalledWith({ all: true }));
  });

  it('全局知识库支持新建文档并全文检索', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(systemStorage());
    const createRagSpy = vi
      .spyOn(api, 'createRAGDocument')
      .mockResolvedValue(ragDocumentDetail({ id: 402, projectId: null, scope: 'global', title: '安全规范' }));
    const searchRagSpy = vi.spyOn(api, 'searchRAG').mockResolvedValue({
      items: [
        {
          doc: ragDocument({ id: 402, projectId: null, scope: 'global', title: '安全规范' }),
          snippet: '禁止提交明文密钥',
          rank: 1,
          projectName: '',
        },
      ],
    });

    renderWith('/system', <SystemConfig />);
    expect(await screen.findByText('全局研发规范')).toBeInTheDocument();

    // 新建全局知识库文档
    fireEvent.click(screen.getByRole('button', { name: '新建文档' }));
    const modal = await screen.findByRole('dialog');
    fireEvent.change(modal.querySelector('input[placeholder*="部署手册"]')!, { target: { value: '安全规范' } });
    fireEvent.change(modal.querySelector('textarea')!, { target: { value: '禁止提交明文密钥' } });
    fireEvent.click(screen.getByRole('button', { name: '保存文档' }));
    await waitFor(() =>
      expect(createRagSpy).toHaveBeenCalledWith(
        expect.objectContaining({ projectId: null, title: '安全规范', content: '禁止提交明文密钥' }),
      ),
    );

    // 检索全局知识库
    fireEvent.change(screen.getByPlaceholderText(/输入关键词全文检索/), { target: { value: '密钥' } });
    fireEvent.click(screen.getByRole('button', { name: named('搜索') }));
    await waitFor(() => expect(searchRagSpy).toHaveBeenCalledWith(expect.objectContaining({ q: '密钥' })));
    expect(await screen.findByText(/检索到 1 条命中结果/)).toBeInTheDocument();
  });
});
