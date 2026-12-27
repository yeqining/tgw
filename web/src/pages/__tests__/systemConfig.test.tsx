import { fireEvent, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import {
  ragDocument,
  ragDocumentDetail,
  ragIndexState,
  ragModelConfig,
  settings,
  systemStorage,
} from '../../test/fixtures';
import { renderWith } from '../../test/render';
import Settings from '../Settings';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

// FR-237 起系统配置并入「系统设置」页。这些用例验证的是并入后那几块内容的行为，
// 所以渲染整页 Settings 并在 /settings 路由下断言。
describe('系统设置页里的系统配置部分（T221 / T222 / T229）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'getSettings').mockResolvedValue(settings());
    vi.spyOn(api, 'putSettings').mockResolvedValue(settings());
    vi.spyOn(api, 'listRAGDocuments').mockResolvedValue({
      items: [ragDocument({ id: 401, projectId: null, scope: 'global', projectName: '', title: '全局研发规范' })],
    });
    vi.spyOn(api, 'getRAGModel').mockResolvedValue(ragModelConfig());
    vi.spyOn(api, 'getRAGIndexState').mockResolvedValue(ragIndexState());
  });

  it('展示 .tgw/.tmp 隐藏属性、子目录占用、旧数据迁移提示与运行中任务自动跳过提示', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(
      systemStorage({
        migratedFrom: 'D:\\tgw\\data',
      }),
    );

    renderWith('/settings', <Settings />);

    expect(await screen.findByText('已自动完成旧数据目录迁移')).toBeInTheDocument();
    expect(screen.getByText(/D:\\tgw\\data/)).toBeInTheDocument();
    expect(screen.getByText('本地数据库与密钥（db）')).toBeInTheDocument();
    expect(screen.getByText('项目会话记忆（memory）')).toBeInTheDocument();
    expect(screen.getByText('1 个运行中（自动跳过）')).toBeInTheDocument();
    expect(screen.getAllByText('已隐藏').length).toBeGreaterThan(0);
    // 知识库列表来自另一个接口（listRAGDocuments），与上面的目录布局（getSystemStorage）谁先返回不确定：
    // 用 findBy 等它渲染，不能用同步的 getBy——并行跑时两者顺序一变就偶发失败（本文件第 144 行同样等的是它）。
    expect(await screen.findByText('全局研发规范')).toBeInTheDocument();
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

    renderWith('/settings', <Settings />);

    // 路径表单按需挂载：先点「修改目录路径」才出现输入框。
    fireEvent.click(await screen.findByRole('button', { name: '修改目录路径' }));
    const tgwInput = await screen.findByLabelText(/数据目录（\.tgw/);
    const tmpInput = screen.getByLabelText(/缓存目录（\.tmp/);
    fireEvent.change(tgwInput, { target: { value: 'E:\\tgw-data' } });
    fireEvent.change(tmpInput, { target: { value: 'E:\\tgw-cache' } });
    fireEvent.click(screen.getByRole('button', { name: '保存目录路径' }));

    await waitFor(() => expect(putSpy).toHaveBeenCalledWith({ tgwDir: 'E:\\tgw-data', tmpDir: 'E:\\tgw-cache' }));
    expect(await screen.findByText(/存在需要重启 TGW 后生效的变更/)).toBeInTheDocument();
    // 保存成功后退出编辑态：路径输入框消失。.tgw 的修改要重启才生效，所以它出现在「待切换的数据目录」里。
    await waitFor(() => expect(screen.queryByLabelText(/数据目录（\.tgw/)).not.toBeInTheDocument());
    expect(screen.getByText(/E:\\tgw-data（重启后生效）/)).toBeInTheDocument();
    // .tmp 立即生效：目录总览与路径卡片都显示新路径，所以用 getAllByText。
    expect(screen.getAllByText('E:\\tgw-cache').length).toBeGreaterThan(0);
  });

  it('启动参数覆盖目录时，路径无法修改，「修改目录路径」按钮禁用', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(systemStorage({ dataDirOverridden: true }));

    renderWith('/settings', <Settings />);

    expect(await screen.findByText('目录路径当前由启动参数接管')).toBeInTheDocument();
    expect(await screen.findByRole('button', { name: '修改目录路径' })).toBeDisabled();
    // 表单没有挂载，页面上不存在路径输入框。
    expect(screen.queryByLabelText(/数据目录（\.tgw/)).not.toBeInTheDocument();
  });

  it('支持按项目清理 .tmp 缓存与一键清理全部缓存', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(systemStorage());
    const cleanSpy = vi.spyOn(api, 'cleanSystemCache').mockResolvedValue({
      freedBytes: 6144,
      deletedFiles: 2,
      skippedActive: 1,
      skippedAttachments: 2,
    });

    renderWith('/settings', <Settings />);
    expect(await screen.findByText('订单中心')).toBeInTheDocument();

    // 单项目清理
    const cleanBtns = screen.getAllByRole('button', { name: '清理缓存' });
    fireEvent.click(cleanBtns[0]);
    // 确认按钮的文字是「清理」，antd 会在两个汉字之间插一个空格，所以用忽略空格的正则匹配。
    fireEvent.click(await screen.findByRole('button', { name: named('清理') }));
    await waitFor(() => expect(cleanSpy).toHaveBeenCalledWith({ projectId: 1 }));
    // 清理进行中按钮处于忙碌态：行内按钮被禁用，「一键清理」带着加载图标（按原名称查不到）。
    // 等请求结束、行内按钮重新可用后，再做全量清理。
    await waitFor(() => {
      for (const btn of screen.getAllByRole('button', { name: '清理缓存' })) expect(btn).toBeEnabled();
    });

    // 一键清理全部
    fireEvent.click(screen.getByRole('button', { name: '一键清理全部缓存' }));
    fireEvent.click(await screen.findByRole('button', { name: '确认清理' }));
    await waitFor(() => expect(cleanSpy).toHaveBeenCalledWith({ all: true }));
    expect(
      await screen.findByText(
        /一键清理全部缓存完成：删除 2 个文件，释放 [\d.]+ KB，已自动跳过 1 个运行中任务目录，保留 2 个受保护附件（仍被资料授权或任务使用，不随缓存清理删除）/,
      ),
    ).toBeInTheDocument();
  });

  it('全局知识库支持新建文档并全文检索', async () => {
    vi.spyOn(api, 'getSystemStorage').mockResolvedValue(systemStorage());
    const createRagSpy = vi
      .spyOn(api, 'createRAGDocument')
      .mockResolvedValue(ragDocumentDetail({ id: 402, projectId: null, scope: 'global', title: '安全规范' }));
    const searchRagSpy = vi.spyOn(api, 'searchRAG').mockResolvedValue({
      query: '密钥',
      mode: 'keyword',
      reranked: false,
      rerankConfigured: false,
      results: [],
      items: [
        {
          doc: ragDocument({ id: 402, projectId: null, scope: 'global', title: '安全规范' }),
          snippet: '禁止提交明文密钥',
          rank: 1,
          projectName: '',
        },
      ],
    });

    renderWith('/settings', <Settings />);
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
