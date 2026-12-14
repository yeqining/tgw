// 本地知识库（RAG）管理、FTS5 全文检索与语义混合检索展示（v0.3，FR-233 到 FR-248）。
// 复用于「项目详情 → 知识库」页签（传入 projectId）与「系统设置 → 全局知识库」（不传 projectId）。

import {
  Alert,
  App,
  Button,
  Card,
  Collapse,
  Form,
  Input,
  Modal,
  Popconfirm,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { type ReactNode, useRef, useState } from 'react';
import { api, errorMessage } from '../api';
import type { RAGDocument, RAGDocumentDetail, RAGSearchHit, RAGSearchResponse, RAGSearchResult } from '../api/types';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtBytes, fmtTime, truncate } from '../lib/format';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import { RagModelSettings } from './RagModelSettings';

/**
 * 安全渲染知识库命中片段（FR-234），全程用 React 节点拼接，不使用 dangerouslySetInnerHTML：
 * 1) 优先解析后端输出的 [命中词] 标记：仅当方括号内文本与查询词大小写不敏感一致时去掉标记括号并包 <mark>；
 *    原文自带的 Markdown 链接或清单方括号（如 [文档]、[x]）保持原样，不误高亮。
 * 2) 若片段不含标记，兜底按查询词做大小写不敏感子串高亮。
 */
export function renderHighlightedSnippet(snippet: string, query: string): ReactNode {
  const q = query.trim();
  if (!snippet || !q) return snippet;
  const qLower = q.toLowerCase();

  const bracketRe = /\[([^\]]+)\]/g;
  const bracketNodes: ReactNode[] = [];
  let lastIndex = 0;
  let matchedByBracket = false;
  let m: RegExpExecArray | null;
  while ((m = bracketRe.exec(snippet)) !== null) {
    const inner = m[1];
    if (inner.toLowerCase() !== qLower) continue;
    matchedByBracket = true;
    if (m.index > lastIndex) {
      bracketNodes.push(snippet.slice(lastIndex, m.index));
    }
    bracketNodes.push(
      <mark key={`b-${m.index}`} className="rag-hit-mark">
        {inner}
      </mark>,
    );
    lastIndex = m.index + m[0].length;
  }
  if (matchedByBracket) {
    if (lastIndex < snippet.length) {
      bracketNodes.push(snippet.slice(lastIndex));
    }
    return bracketNodes;
  }

  const nodes: ReactNode[] = [];
  const lower = snippet.toLowerCase();
  let pos = 0;
  while (pos < snippet.length) {
    const idx = lower.indexOf(qLower, pos);
    if (idx < 0) {
      nodes.push(snippet.slice(pos));
      break;
    }
    if (idx > pos) {
      nodes.push(snippet.slice(pos, idx));
    }
    nodes.push(
      <mark key={`p-${idx}`} className="rag-hit-mark">
        {snippet.slice(idx, idx + q.length)}
      </mark>,
    );
    pos = idx + q.length;
  }
  return nodes;
}

interface Props {
  /** 指定项目编号时管理该项目知识库；不传或 null 时管理全局知识库（.tgw/rag/global/）。 */
  projectId?: number | null;
  title?: string;
  hint?: string;
  /** 是否在知识库卡片顶部显示嵌入 / 重排模型配置与索引状态（系统设置页的全局知识库开启）。 */
  showModelSettings?: boolean;
}

interface CreateFormValues {
  title: string;
  fileName?: string;
  content: string;
}

/** 索引状态的展示映射（contracts/dashboard-api.md 6.1；未配置嵌入模型时后端恒返回 skipped）。 */
const INDEX_STATUS_META: Record<string, { color: string; label: string }> = {
  pending: { color: 'default', label: '待索引' },
  indexed: { color: 'green', label: '已索引' },
  failed: { color: 'red', label: '索引失败' },
  skipped: { color: 'default', label: '未启用' },
};

/** 渲染语义检索结果里的分数条：0 到 1 的小数，保留两位，颜色随分数由灰到绿。 */
function ScoreBar({ score }: { score: number }) {
  const pct = Math.max(0, Math.min(100, Math.round(score * 100)));
  return (
    <Tooltip title={`相关度 ${score.toFixed(2)}`}>
      <span style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
        <span style={{ width: 56, height: 6, background: '#f0f0f0', borderRadius: 3, overflow: 'hidden' }}>
          <span
            style={{
              display: 'block',
              height: '100%',
              width: `${pct}%`,
              background: score >= 0.6 ? '#52c41a' : score >= 0.3 ? '#faad14' : '#bfbfbf',
            }}
          />
        </span>
        <span className="mono" style={{ fontSize: 12, color: '#8c8c8c' }}>
          {score.toFixed(2)}
        </span>
      </span>
    </Tooltip>
  );
}

export function RagManager({ projectId = null, title, hint, showModelSettings = false }: Props) {
  const { message } = App.useApp();
  const { run, busy } = useAction();
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const isProject = projectId !== null && projectId > 0;
  const docsRes = useResource(
    () => (isProject ? api.listRAGDocuments({ projectId }) : api.listRAGDocuments({ scope: 'global' })),
    [projectId],
    ['projects.changed', 'system.changed', 'rag.changed', 'reconnected'],
  );

  // 检索状态：res 为 null 表示未检索（展示文档列表）；否则展示 results（语义/混合）或回退 items（纯关键词）。
  const [keyword, setKeyword] = useState('');
  const [searchedKeyword, setSearchedKeyword] = useState('');
  const [includeGlobal, setIncludeGlobal] = useState(true);
  const [searching, setSearching] = useState(false);
  const [res, setRes] = useState<RAGSearchResponse | null>(null);
  const [searchErr, setSearchErr] = useState<string | null>(null);

  // 新建文档弹窗
  const [createOpen, setCreateOpen] = useState(false);
  const [createForm] = Form.useForm<CreateFormValues>();
  const [uploading, setUploading] = useState(false);

  // 查看全文弹窗
  const [viewing, setViewing] = useState<RAGDocumentDetail | null>(null);
  const [viewLoading, setViewLoading] = useState(false);

  const docs = docsRes.data?.items ?? [];

  const clearSearch = () => {
    setKeyword('');
    setSearchedKeyword('');
    setRes(null);
    setSearchErr(null);
  };

  const doSearch = async (kw = keyword) => {
    const trimmed = kw.trim();
    if (!trimmed) {
      clearSearch();
      return;
    }
    setSearching(true);
    setSearchErr(null);
    try {
      const out = await api.searchRAG({
        q: trimmed,
        projectId: isProject ? projectId : undefined,
        includeGlobal: isProject ? includeGlobal : undefined,
        limit: 20,
      });
      setSearchedKeyword(trimmed);
      setRes(out);
    } catch (err) {
      setSearchErr(errorMessage(err));
    } finally {
      setSearching(false);
    }
  };

  const handleCreate = async (values: CreateFormValues) => {
    await run(async () => {
      await api.createRAGDocument({
        projectId: isProject ? projectId : null,
        title: values.title.trim(),
        fileName: values.fileName?.trim() || undefined,
        content: values.content,
      });
      setCreateOpen(false);
      createForm.resetFields();
      docsRes.refresh();
    }, '知识库文档已保存并写入检索索引');
  };

  const handleUploadFile = async (file: File) => {
    setUploading(true);
    try {
      await api.uploadRAGDocument(file, { projectId: isProject ? projectId : null });
      message.success(`已导入「${file.name}」`);
      docsRes.refresh();
    } catch (err) {
      message.error(errorMessage(err));
    } finally {
      setUploading(false);
      if (fileInputRef.current) fileInputRef.current.value = '';
    }
  };

  const handleDelete = (doc: RAGDocument) =>
    run(async () => {
      await api.deleteRAGDocument(doc.id);
      docsRes.refresh();
      if (res) {
        setRes((prev) =>
          prev
            ? {
                ...prev,
                results: prev.results.filter((r) => r.docId !== doc.id),
                items: prev.items.filter((h) => h.doc.id !== doc.id),
              }
            : null,
        );
      }
    }, `已删除文档「${doc.title}」`);

  const handleReindexDoc = (doc: RAGDocument) =>
    run(async () => {
      const out = await api.reindexRAG(doc.id);
      docsRes.refresh();
      if (out.failed > 0) {
        const msg = out.errors?.[0]?.message || '未知错误';
        message.error(`重新索引「${doc.title}」失败：${msg}`);
      } else {
        message.success(`已重新索引「${doc.title}」`);
      }
    });

  const openView = async (docId: number) => {
    setViewLoading(true);
    try {
      const detail = await api.getRAGDocument(docId);
      setViewing(detail);
    } catch (err) {
      message.error(errorMessage(err));
    } finally {
      setViewLoading(false);
    }
  };

  const columns: ColumnsType<RAGDocument> = [
    {
      title: '标题',
      dataIndex: 'title',
      key: 'title',
      render: (text: string, record) => (
        <Space direction="vertical" size={2}>
          <Space size={6} wrap>
            <Button type="link" size="small" style={{ padding: 0, height: 'auto' }} onClick={() => openView(record.id)}>
              {text}
            </Button>
            <Tag color={record.scope === 'global' ? 'blue' : 'geekblue'}>
              {record.scope === 'global' ? '全局' : record.projectName || '项目'}
            </Tag>
          </Space>
          {record.preview && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              {truncate(record.preview, 90)}
            </Typography.Text>
          )}
        </Space>
      ),
    },
    {
      title: '文件名',
      dataIndex: 'fileName',
      key: 'fileName',
      width: 200,
      render: (name: string) => <span className="mono">{name}</span>,
    },
    {
      title: '大小',
      dataIndex: 'sizeBytes',
      key: 'sizeBytes',
      width: 100,
      render: (n: number) => fmtBytes(n),
    },
    {
      title: '索引状态',
      dataIndex: 'indexStatus',
      key: 'indexStatus',
      width: 150,
      render: (status: string | undefined, record) => {
        const meta = INDEX_STATUS_META[status ?? 'pending'] ?? INDEX_STATUS_META.pending;
        const tag = <Tag color={meta.color}>{meta.label}</Tag>;
        if (record.indexStatus === 'indexed' && record.chunkCount) {
          return (
            <Space size={4}>
              {tag}
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {record.chunkCount} 块
              </Typography.Text>
            </Space>
          );
        }
        if (record.indexStatus === 'failed' && record.indexError) {
          return <Tooltip title={record.indexError}>{tag}</Tooltip>;
        }
        return tag;
      },
    },
    {
      title: '更新时间',
      dataIndex: 'updatedAt',
      key: 'updatedAt',
      width: 170,
      render: (t: number) => fmtTime(t),
    },
    {
      title: '操作',
      key: 'actions',
      width: 170,
      render: (_, record) => (
        <Space size={4}>
          <Button type="link" size="small" style={{ padding: '0 4px' }} onClick={() => openView(record.id)}>
            查看
          </Button>
          {record.indexStatus && record.indexStatus !== 'skipped' && (
            <Button
              type="link"
              size="small"
              style={{ padding: '0 4px' }}
              disabled={busy}
              onClick={() => void handleReindexDoc(record)}
            >
              重索引
            </Button>
          )}
          <Popconfirm
            title={`删除文档「${record.title}」`}
            description="会同时删除磁盘上的原始文件并移除全文与向量检索索引。"
            okText="删除"
            okButtonProps={{ danger: true }}
            onConfirm={() => handleDelete(record)}
          >
            <Button type="link" size="small" danger style={{ padding: '0 4px' }} disabled={busy}>
              删除
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  /** 渲染一条语义 / 混合检索结果：来源标签 + 分数 + 命中子块 + 可展开的完整父块。 */
  const renderSemanticResult = (r: RAGSearchResult) => {
    const scopeTag =
      r.scope === 'global' ? <Tag color="blue">全局</Tag> : <Tag color="geekblue">{r.projectName || '项目'}</Tag>;
    const sources = r.sources ?? [];
    return (
      <Card key={`r-${r.docId}-${r.parent?.seq ?? 0}`} size="small" style={{ background: '#fafafa' }}>
        <Space size={8} wrap style={{ marginBottom: 4 }}>
          <Button
            type="link"
            size="small"
            style={{ padding: 0, height: 'auto', fontWeight: 600 }}
            onClick={() => void openView(r.docId)}
          >
            {r.title}
          </Button>
          {scopeTag}
          <Typography.Text type="secondary" className="mono" style={{ fontSize: 12 }}>
            {r.fileName}
          </Typography.Text>
        </Space>
        <Space size={8} wrap style={{ marginBottom: 6 }}>
          <ScoreBar score={r.score} />
          {sources.includes('semantic') && <Tag color="green">语义命中</Tag>}
          {sources.includes('keyword') && <Tag color="gold">关键词命中</Tag>}
        </Space>
        {r.chunk ? (
          <Typography.Paragraph style={{ marginBottom: r.parent ? 6 : 0, fontSize: 13, whiteSpace: 'pre-wrap' }}>
            <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block' }}>
              命中子块（第 {r.chunk.startRune + 1}–{r.chunk.endRune} 字）
            </Typography.Text>
            {renderHighlightedSnippet(r.chunk.content, searchedKeyword)}
          </Typography.Paragraph>
        ) : (
          r.snippet && (
            <Typography.Paragraph style={{ marginBottom: r.parent ? 6 : 0, fontSize: 13, whiteSpace: 'pre-wrap' }}>
              {renderHighlightedSnippet(r.snippet, searchedKeyword)}
            </Typography.Paragraph>
          )
        )}
        {r.parent && (
          <Collapse
            ghost
            size="small"
            items={[
              {
                key: 'parent',
                label: (
                  <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                    展开所属父块完整上下文（第 {r.parent.seq + 1} 段，共 {r.parent.content.length.toLocaleString()} 字）
                  </Typography.Text>
                ),
                children: (
                  <pre
                    className="mono"
                    style={{
                      maxHeight: 320,
                      overflow: 'auto',
                      background: '#fff',
                      border: '1px solid #f0f0f0',
                      borderRadius: 6,
                      padding: 10,
                      fontSize: 12,
                      whiteSpace: 'pre-wrap',
                      wordBreak: 'break-word',
                      margin: 0,
                    }}
                  >
                    {renderHighlightedSnippet(r.parent.content, searchedKeyword)}
                  </pre>
                ),
              },
            ]}
          />
        )}
      </Card>
    );
  };

  /** 渲染一条纯关键词（FTS5）检索结果，与 v0.3 行为一致。 */
  const renderKeywordResult = (h: RAGSearchHit) => (
    <Card key={`k-${h.doc.id}`} size="small" style={{ background: '#fafafa' }}>
      <Space size={8} wrap style={{ marginBottom: 4 }}>
        <Button
          type="link"
          size="small"
          style={{ padding: 0, height: 'auto', fontWeight: 600 }}
          onClick={() => void openView(h.doc.id)}
        >
          {h.doc.title}
        </Button>
        <Tag color={h.doc.scope === 'global' ? 'blue' : 'geekblue'}>
          {h.doc.scope === 'global' ? '全局' : h.projectName || '项目'}
        </Tag>
        <Typography.Text type="secondary" className="mono" style={{ fontSize: 12 }}>
          {h.doc.fileName}
        </Typography.Text>
      </Space>
      <Typography.Paragraph style={{ marginBottom: 0, fontSize: 13, whiteSpace: 'pre-wrap' }}>
        {renderHighlightedSnippet(h.snippet, searchedKeyword)}
      </Typography.Paragraph>
    </Card>
  );

  const searchMode = res?.mode ?? 'keyword';
  const semanticResults = res?.results ?? [];
  const keywordItems = res?.items ?? [];
  const hitTotal = searchMode === 'keyword' ? keywordItems.length : semanticResults.length;

  return (
    <Card
      size="small"
      title={title ?? (isProject ? '项目本地知识库（RAG）' : '全局知识库（.tgw/rag/global）')}
      extra={
        <Space size={8} wrap>
          <input
            ref={fileInputRef}
            type="file"
            accept=".md,.txt,.json,.yaml,.yml,.toml,.csv,.sql,.go,.ts,.tsx,.js,.py,text/*"
            style={{ display: 'none' }}
            aria-label="上传知识库文件"
            onChange={(e) => {
              const f = e.target.files?.[0];
              if (f) void handleUploadFile(f);
            }}
          />
          <Button size="small" loading={uploading} onClick={() => fileInputRef.current?.click()}>
            上传文件
          </Button>
          <Button size="small" type="primary" onClick={() => setCreateOpen(true)}>
            新建文档
          </Button>
        </Space>
      }
    >
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 12 }}>
        {hint ??
          '支持 Markdown 或纯文本（单文件最大 5MB），保存时自动脱敏网关 Key 并实时建入 SQLite FTS5 索引；配置嵌入模型后自动启用父子分块语义检索。'}
      </Typography.Paragraph>

      {showModelSettings && <RagModelSettings onChanged={docsRes.refresh} />}

      {/* 检索栏 */}
      <Space size={8} wrap style={{ marginBottom: 12, width: '100%' }}>
        <Input
          allowClear
          placeholder="输入关键词全文检索（支持中英文与语义搜索）"
          value={keyword}
          onChange={(e) => {
            setKeyword(e.target.value);
            if (e.target.value === '') {
              setRes(null);
              setSearchedKeyword('');
            }
          }}
          onPressEnter={() => void doSearch()}
          style={{ width: 300 }}
        />
        <Button type="primary" ghost loading={searching} onClick={() => void doSearch()}>
          搜索
        </Button>
        {isProject && (
          <Space size={6}>
            <Switch size="small" checked={includeGlobal} onChange={setIncludeGlobal} aria-label="包含全局知识库" />
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              同时检索全局知识库
            </Typography.Text>
          </Space>
        )}
        {res !== null && (
          <Button size="small" onClick={clearSearch}>
            返回文档列表
          </Button>
        )}
      </Space>

      {docsRes.error && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 12 }}
          message="读取知识库失败"
          description={docsRes.error}
        />
      )}
      {searchErr && (
        <Alert type="error" showIcon style={{ marginBottom: 12 }} message="检索失败" description={searchErr} />
      )}

      {res !== null ? (
        <div>
          <Space size={8} wrap style={{ marginBottom: 8 }}>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              检索到 {hitTotal} 条命中结果：
            </Typography.Text>
            {searchMode === 'keyword' ? (
              <Tag color="default">关键词检索</Tag>
            ) : (
              <>
                <Tag color="blue">混合检索（语义 + 关键词）</Tag>
                {res.reranked ? (
                  <Tag color="purple">已重排</Tag>
                ) : (
                  res.rerankConfigured && (
                    <Tooltip title="重排服务本次不可用或超时，已回退到融合排序">
                      <Tag color="orange">本次未重排（已回退）</Tag>
                    </Tooltip>
                  )
                )}
              </>
            )}
          </Space>
          {hitTotal === 0 ? (
            <Alert type="info" showIcon message="没有找到匹配的知识库片段" />
          ) : (
            <Space direction="vertical" size={8} style={{ width: '100%' }}>
              {searchMode === 'keyword'
                ? keywordItems.map((h) => renderKeywordResult(h))
                : semanticResults.map((r) => renderSemanticResult(r))}
            </Space>
          )}
        </div>
      ) : (
        <Table<RAGDocument>
          rowKey="id"
          size="small"
          loading={docsRes.loading}
          columns={columns}
          dataSource={docs}
          pagination={docs.length > 20 ? { pageSize: 20 } : false}
          locale={{ emptyText: '暂无知识库文档，可点击右上角「新建文档」或「上传文件」添加' }}
        />
      )}

      {/* 新建文档弹窗 */}
      <Modal
        {...FORM_MODAL_PROPS}
        open={createOpen}
        title={isProject ? '新建项目知识库文档' : '新建全局知识库文档'}
        okText="保存文档"
        cancelText="取消"
        confirmLoading={busy}
        onCancel={() => setCreateOpen(false)}
        onOk={() => createForm.submit()}
        width={640}
      >
        <Form<CreateFormValues> layout="vertical" form={createForm} onFinish={handleCreate}>
          <Form.Item
            name="title"
            label="文档标题"
            rules={[{ required: true, whitespace: true, message: '请填写文档标题' }]}
          >
            <Input placeholder="例如：部署手册 / 架构约定" autoComplete="off" />
          </Form.Item>
          <Form.Item
            name="fileName"
            label="文件名（可选）"
            extra="留空时自动根据标题生成 .md 文件；不允许包含路径分隔符。"
          >
            <Input placeholder="例如：deploy-guide.md" autoComplete="off" className="mono" />
          </Form.Item>
          <Form.Item
            name="content"
            label="正文内容（Markdown / 纯文本）"
            rules={[{ required: true, whitespace: true, message: '请填写正文内容' }]}
          >
            <Input.TextArea rows={10} placeholder="输入要归档与检索的知识文档内容" className="mono" />
          </Form.Item>
        </Form>
      </Modal>

      {/* 全文查看弹窗 */}
      <Modal
        open={viewing !== null}
        title={viewing ? `${viewing.title}（${viewing.fileName}）` : '查看文档'}
        footer={
          <Button type="primary" onClick={() => setViewing(null)}>
            关闭
          </Button>
        }
        onCancel={() => setViewing(null)}
        width={720}
        loading={viewLoading}
      >
        {viewing && (
          <div>
            <Space size={8} style={{ marginBottom: 10 }}>
              <Tag color={viewing.scope === 'global' ? 'blue' : 'geekblue'}>
                {viewing.scope === 'global' ? '全局' : viewing.projectName || '项目'}
              </Tag>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {fmtBytes(viewing.sizeBytes)} · 更新于 {fmtTime(viewing.updatedAt)}
              </Typography.Text>
            </Space>
            <pre
              className="mono"
              style={{
                maxHeight: 460,
                overflow: 'auto',
                background: '#fafafa',
                border: '1px solid #f0f0f0',
                borderRadius: 6,
                padding: 12,
                fontSize: 12,
                whiteSpace: 'pre-wrap',
                wordBreak: 'break-word',
                margin: 0,
              }}
            >
              {viewing.content}
            </pre>
          </div>
        )}
      </Modal>
    </Card>
  );
}
