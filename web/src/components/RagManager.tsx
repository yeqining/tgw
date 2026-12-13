// 本地知识库（RAG）管理与 FTS5 全文检索组件（v0.3，FR-233 到 FR-235）。
// 复用于「项目详情 → 知识库」页签（传入 projectId）与「系统配置 → 全局知识库」（不传 projectId）。

import { Alert, App, Button, Card, Form, Input, Modal, Popconfirm, Space, Switch, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { type ReactNode, useRef, useState } from 'react';
import { api, errorMessage } from '../api';
import type { RAGDocument, RAGDocumentDetail, RAGSearchHit } from '../api/types';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtBytes, fmtTime, truncate } from '../lib/format';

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
}

interface CreateFormValues {
  title: string;
  fileName?: string;
  content: string;
}

export function RagManager({ projectId = null, title, hint }: Props) {
  const { message } = App.useApp();
  const { run, busy } = useAction();
  const fileInputRef = useRef<HTMLInputElement | null>(null);

  const isProject = projectId !== null && projectId > 0;
  const docsRes = useResource(
    () => (isProject ? api.listRAGDocuments({ projectId }) : api.listRAGDocuments({ scope: 'global' })),
    [projectId],
    ['projects.changed', 'system.changed', 'reconnected'],
  );

  // 搜索状态
  const [keyword, setKeyword] = useState('');
  const [searchedKeyword, setSearchedKeyword] = useState('');
  const [includeGlobal, setIncludeGlobal] = useState(true);
  const [searching, setSearching] = useState(false);
  const [hits, setHits] = useState<RAGSearchHit[] | null>(null);
  const [searchErr, setSearchErr] = useState<string | null>(null);

  // 新建文档弹窗
  const [createOpen, setCreateOpen] = useState(false);
  const [createForm] = Form.useForm<CreateFormValues>();
  const [uploading, setUploading] = useState(false);

  // 查看全文弹窗
  const [viewing, setViewing] = useState<RAGDocumentDetail | null>(null);
  const [viewLoading, setViewLoading] = useState(false);

  const docs = docsRes.data?.items ?? [];

  const doSearch = async (kw = keyword) => {
    const trimmed = kw.trim();
    if (!trimmed) {
      setHits(null);
      setSearchedKeyword('');
      setSearchErr(null);
      return;
    }
    setSearching(true);
    setSearchErr(null);
    try {
      const res = await api.searchRAG({
        q: trimmed,
        projectId: isProject ? projectId : undefined,
        includeGlobal: isProject ? includeGlobal : undefined,
        limit: 20,
      });
      setSearchedKeyword(trimmed);
      setHits(res.items ?? []);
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
      if (hits) {
        setHits((prev) => (prev ? prev.filter((h) => h.doc.id !== doc.id) : null));
      }
    }, `已删除文档「${doc.title}」`);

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
      title: '更新时间',
      dataIndex: 'updatedAt',
      key: 'updatedAt',
      width: 170,
      render: (t: number) => fmtTime(t),
    },
    {
      title: '操作',
      key: 'actions',
      width: 120,
      render: (_, record) => (
        <Space size={4}>
          <Button type="link" size="small" style={{ padding: '0 4px' }} onClick={() => openView(record.id)}>
            查看
          </Button>
          <Popconfirm
            title={`删除文档「${record.title}」`}
            description="会同时删除磁盘上的原始文件并移除全文检索索引。"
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
          '支持 Markdown 或纯文本（单文件最大 5MB），保存时自动脱敏网关 Key 并实时建入 SQLite FTS5 索引，供中英文全文检索。'}
      </Typography.Paragraph>

      {/* 全文检索栏 */}
      <Space size={8} wrap style={{ marginBottom: 12, width: '100%' }}>
        <Input
          allowClear
          placeholder="输入关键词全文检索（支持中英文）"
          value={keyword}
          onChange={(e) => {
            setKeyword(e.target.value);
            if (e.target.value === '') {
              setHits(null);
              setSearchedKeyword('');
            }
          }}
          onPressEnter={() => void doSearch()}
          style={{ width: 280 }}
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
        {hits !== null && (
          <Button
            size="small"
            onClick={() => {
              setKeyword('');
              setSearchedKeyword('');
              setHits(null);
              setSearchErr(null);
            }}
          >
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

      {hits !== null ? (
        <div>
          <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 8 }}>
            检索到 {hits.length} 条命中结果：
          </Typography.Text>
          {hits.length === 0 ? (
            <Alert type="info" showIcon message="没有找到匹配的知识库片段" />
          ) : (
            <Space direction="vertical" size={8} style={{ width: '100%' }}>
              {hits.map((h) => (
                <Card key={h.doc.id} size="small" style={{ background: '#fafafa' }}>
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
              ))}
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
        open={createOpen}
        title={isProject ? '新建项目知识库文档' : '新建全局知识库文档'}
        okText="保存文档"
        cancelText="取消"
        confirmLoading={busy}
        onCancel={() => setCreateOpen(false)}
        onOk={() => createForm.submit()}
        width={640}
        destroyOnHidden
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
