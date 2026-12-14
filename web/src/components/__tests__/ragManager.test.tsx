import { fireEvent, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api';
import { ragDocument, ragIndexState, ragModelConfig } from '../../test/fixtures';
import { renderWith } from '../../test/render';
import { RagManager } from '../RagManager';

const named = (text: string) => new RegExp(`^\\s*${[...text].join('\\s*')}\\s*$`);

describe('知识库嵌入/重排模型配置与语义检索展示（T234 / T235）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    vi.spyOn(api, 'listRAGDocuments').mockResolvedValue({
      items: [
        ragDocument({
          id: 501,
          projectId: null,
          scope: 'global',
          projectName: '',
          title: '迁移回滚规范',
          fileName: 'migration.md',
          indexStatus: 'indexed',
          chunkCount: 12,
        }),
        ragDocument({
          id: 502,
          projectId: null,
          scope: 'global',
          projectName: '',
          title: '失败样本',
          fileName: 'broken.md',
          indexStatus: 'failed',
          indexError: '嵌入服务超时',
          chunkCount: 0,
        }),
      ],
    });
    vi.spyOn(api, 'getRAGModel').mockImplementation(async (kind) =>
      kind === 'embedding'
        ? ragModelConfig({
            baseUrl: 'https://api.example.com/v1',
            model: 'BAAI/bge-m3',
            keySet: true,
            keyHint: '…1234',
            configured: true,
          })
        : ragModelConfig(),
    );
    vi.spyOn(api, 'getRAGIndexState').mockResolvedValue(
      ragIndexState({
        state: 'stale',
        model: 'BAAI/bge-m3',
        dim: 1024,
        documents: 2,
        indexed: 1,
        failed: 1,
        pending: 0,
        chunks: 12,
        vectorFile: { bytes: 49152, ok: true },
      }),
    );
  });

  it('展示嵌入/重排模型入口、索引待重建提示、文档索引状态，并支持全量与单篇重新索引（FR-238、FR-242、FR-243）', async () => {
    const reindexSpy = vi.spyOn(api, 'reindexRAG').mockResolvedValue({ indexed: 2, failed: 0, errors: [] });

    renderWith('/settings', <RagManager projectId={null} showModelSettings />);

    // 模型入口与掩码 Key
    expect(await screen.findByText('BAAI/bge-m3')).toBeInTheDocument();
    expect(screen.getByText('Key …1234')).toBeInTheDocument();
    expect(screen.getByText('向量索引待重建')).toBeInTheDocument();
    expect(screen.getByText('当前向量索引需要重建')).toBeInTheDocument();
    expect(screen.getByText(/子块向量：12 条（1024 维）/)).toBeInTheDocument();

    // 文档列表里的索引状态与子块数
    expect(screen.getByText('已索引')).toBeInTheDocument();
    expect(screen.getByText('12 块')).toBeInTheDocument();
    expect(screen.getByText('索引失败')).toBeInTheDocument();

    // 一键重新索引全部文档
    fireEvent.click(screen.getByRole('button', { name: '重新索引全部文档' }));
    await waitFor(() => expect(reindexSpy).toHaveBeenCalledWith());

    // 单篇文档重新索引
    const singleBtns = screen.getAllByRole('button', { name: '重索引' });
    fireEvent.click(singleBtns[0]);
    await waitFor(() => expect(reindexSpy).toHaveBeenCalledWith(501));
  });

  it('支持在保存前测试嵌入与重排模型连接，并提示更换模型后需重新索引（FR-244、FR-246）', async () => {
    const testSpy = vi
      .spyOn(api, 'testRAGModel')
      .mockResolvedValueOnce({ ok: false, reason: 'auth', message: '无效 API Key' })
      .mockResolvedValueOnce({ ok: true, dim: 1536, latencyMs: 85 });
    const putSpy = vi.spyOn(api, 'putRAGModel').mockResolvedValue({
      baseUrl: 'https://api.example.com/v1',
      model: 'text-embedding-3-small',
      keySet: true,
      keyHint: '…5678',
      configured: true,
      vectorsInvalidated: true,
    });

    renderWith('/settings', <RagManager projectId={null} showModelSettings />);
    fireEvent.click(await screen.findByRole('button', { name: '修改嵌入模型' }));

    const dialog = await screen.findByRole('dialog');
    const modelInput = dialog.querySelector<HTMLInputElement>('input[placeholder*="bge-m3"]')!;
    fireEvent.change(modelInput, { target: { value: 'text-embedding-3-small' } });

    // 第一次连接测试失败：展示可读的鉴权原因
    fireEvent.click(screen.getByRole('button', { name: '测试连接' }));
    await waitFor(() => expect(testSpy).toHaveBeenCalledTimes(1));
    expect(await screen.findByText(/鉴权失败：无效 API Key/)).toBeInTheDocument();

    // 第二次连接测试成功：展示维度与耗时
    fireEvent.click(screen.getByRole('button', { name: '测试连接' }));
    await waitFor(() => expect(testSpy).toHaveBeenCalledTimes(2));
    expect(await screen.findByText(/连接成功：向量维度 1536，耗时 85 ms/)).toBeInTheDocument();

    // 保存后触发 vectorsInvalidated 警告
    fireEvent.click(screen.getByRole('button', { name: '保存配置' }));
    await waitFor(() =>
      expect(putSpy).toHaveBeenCalledWith(
        'embedding',
        expect.objectContaining({ baseUrl: 'https://api.example.com/v1', model: 'text-embedding-3-small' }),
      ),
    );
    expect(await screen.findByText(/旧向量已作废/)).toBeInTheDocument();

    // 同时验证重排模型配置入口可打开
    fireEvent.click(await screen.findByRole('button', { name: '配置重排模型' }));
    expect(await screen.findByText('配置重排（Rerank）模型')).toBeInTheDocument();
  });

  it('混合检索结果标明来源、是否重排，支持查看子块并展开所属父块完整上下文（FR-241、FR-247、FR-248）', async () => {
    const searchSpy = vi
      .spyOn(api, 'searchRAG')
      .mockResolvedValueOnce({
        query: '怎么撤销已执行的迁移',
        mode: 'hybrid+rerank',
        reranked: true,
        rerankConfigured: true,
        results: [
          {
            docId: 501,
            title: '迁移回滚规范',
            fileName: 'migration.md',
            projectId: null,
            projectName: '',
            scope: 'global',
            score: 0.92,
            sources: ['semantic', 'keyword'],
            chunk: {
              content: '执行逆向撤销脚本前必须先停止写入事务并校验快照。',
              startRune: 400,
              endRune: 425,
            },
            parent: {
              content:
                '## 第 4 节 迁移回滚完整上下文\n\n前置检查：确认备份快照就绪。\n执行逆向撤销脚本前必须先停止写入事务并校验快照。',
              seq: 3,
              startRune: 200,
              endRune: 800,
            },
            snippet: '执行逆向撤销脚本前必须先停止写入事务',
          },
        ],
        items: [],
      })
      .mockResolvedValueOnce({
        query: '怎么撤销已执行的迁移',
        mode: 'hybrid',
        reranked: false,
        rerankConfigured: true,
        results: [
          {
            docId: 501,
            title: '迁移回滚规范',
            fileName: 'migration.md',
            projectId: null,
            projectName: '',
            scope: 'global',
            score: 0.71,
            sources: ['semantic'],
            chunk: {
              content: '执行逆向撤销脚本前必须先停止写入事务并校验快照。',
              startRune: 400,
              endRune: 425,
            },
            parent: null,
          },
        ],
        items: [],
      });

    renderWith('/settings', <RagManager projectId={null} showModelSettings />);
    const input = await screen.findByPlaceholderText(/输入关键词全文检索/);
    fireEvent.change(input, { target: { value: '怎么撤销已执行的迁移' } });
    fireEvent.click(screen.getByRole('button', { name: named('搜索') }));

    await waitFor(() => expect(searchSpy).toHaveBeenCalledTimes(1));
    expect(await screen.findByText('混合检索（语义 + 关键词）')).toBeInTheDocument();
    expect(screen.getByText('已重排')).toBeInTheDocument();
    expect(screen.getByText('语义命中')).toBeInTheDocument();
    expect(screen.getByText('关键词命中')).toBeInTheDocument();
    expect(screen.getByText(/执行逆向撤销脚本前必须先停止写入事务/)).toBeInTheDocument();

    // 展开所属父块完整上下文（存小查大）
    fireEvent.click(screen.getByText(/展开所属父块完整上下文（第 4 段/));
    expect(await screen.findByText(/前置检查：确认备份快照就绪/)).toBeInTheDocument();

    // 重排不可用回退时展示「本次未重排（已回退）」
    fireEvent.click(screen.getByRole('button', { name: named('搜索') }));
    await waitFor(() => expect(searchSpy).toHaveBeenCalledTimes(2));
    expect(await screen.findByText('本次未重排（已回退）')).toBeInTheDocument();
  });
});
