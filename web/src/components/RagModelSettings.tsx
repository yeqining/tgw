// 知识库嵌入与重排模型配置面板（v0.3，FR-238、FR-243、FR-244、FR-246）。
// 嵌入到「系统设置」的全局知识库卡片中：全局只配置一份，对项目知识库与全局知识库同时生效。

import { Alert, App, Button, Form, Input, Modal, Popconfirm, Space, Tag, Typography } from 'antd';
import { useState } from 'react';
import { api, errorMessage } from '../api';
import type { RAGIndexState, RAGModelConfigView, RAGModelKind, RAGModelTestResult } from '../api/types';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtBytes } from '../lib/format';
import { FORM_MODAL_PROPS } from '../lib/formModal';

interface ModelFormValues {
  baseUrl: string;
  model: string;
  apiKey?: string;
}

const MODEL_META: Record<
  RAGModelKind,
  { label: string; buttonLabel: string; desc: string; urlPlaceholder: string; modelPlaceholder: string }
> = {
  embedding: {
    label: '嵌入向量模型',
    buttonLabel: '配置嵌入模型',
    desc: '按父子分块（父块 2000 字原样存，子块 300 字做嵌入）建向量索引；支持任意 OpenAI 兼容 /v1/embeddings 接口（如 OpenAI、硅基流动、Ollama 等）。',
    urlPlaceholder: '例如：https://api.openai.com/v1 或 http://127.0.0.1:11434/v1',
    modelPlaceholder: '例如：text-embedding-3-small / BAAI/bge-m3',
  },
  rerank: {
    label: '重排（Rerank）模型',
    buttonLabel: '配置重排模型',
    desc: '可选。对语义与关键词召回的子块候选做二次排序，提升前 5 条命中精度；未配置或服务不可用时自动沿用融合排序。',
    urlPlaceholder: '例如：https://api.siliconflow.cn/v1 或本地重排服务地址',
    modelPlaceholder: '例如：BAAI/bge-reranker-v2-m3',
  },
};

const INDEX_STATE_META: Record<RAGIndexState['state'], { color: string; label: string }> = {
  unconfigured: { color: 'default', label: '未配置嵌入模型（纯关键词检索）' },
  ready: { color: 'green', label: '向量索引就绪' },
  stale: { color: 'warning', label: '向量索引待重建' },
  building: { color: 'processing', label: '正在重建索引' },
};

function formatTestFailure(res: RAGModelTestResult): string {
  const detail = res.message ? `：${res.message}` : '';
  switch (res.reason) {
    case 'auth':
      return `鉴权失败${detail}`;
    case 'not_found':
      return `模型或接口不存在${detail}`;
    case 'network':
      return `网络不可达或超时${detail}`;
    case 'bad_response':
      return `服务返回格式异常${detail}`;
    default:
      return `连接测试失败${detail}`;
  }
}

interface Props {
  /** 模型或全量重索引变更后的回调，供外层刷新文档列表。 */
  onChanged?: () => void;
}

export function RagModelSettings({ onChanged }: Props) {
  const { message } = App.useApp();
  const { run, busy } = useAction();

  const embRes = useResource(() => api.getRAGModel('embedding'), [], ['rag.changed', 'system.changed', 'reconnected']);
  const rrRes = useResource(() => api.getRAGModel('rerank'), [], ['rag.changed', 'system.changed', 'reconnected']);
  const idxRes = useResource(() => api.getRAGIndexState(), [], ['rag.changed', 'system.changed', 'reconnected']);

  // 配置弹窗按需挂载，避免在「系统设置」页常驻额外 Form 实例。
  const [modalKind, setModalKind] = useState<RAGModelKind | null>(null);
  const [form] = Form.useForm<ModelFormValues>();
  const [testing, setTesting] = useState(false);
  const [testRes, setTestRes] = useState<RAGModelTestResult | null>(null);
  const [saveErr, setSaveErr] = useState<string | null>(null);

  const emb = embRes.data;
  const rr = rrRes.data;
  const idx = idxRes.data;

  const refreshAll = () => {
    embRes.refresh();
    rrRes.refresh();
    idxRes.refresh();
    onChanged?.();
  };

  const currentView = (kind: RAGModelKind): RAGModelConfigView | null => (kind === 'embedding' ? emb : rr);

  const openModal = (kind: RAGModelKind) => {
    setTestRes(null);
    setSaveErr(null);
    setModalKind(kind);
  };

  const closeModal = () => {
    setModalKind(null);
    setTestRes(null);
    setSaveErr(null);
  };

  const handleTest = async () => {
    if (!modalKind) return;
    let values: ModelFormValues;
    try {
      values = await form.validateFields();
    } catch {
      return;
    }
    setTesting(true);
    setTestRes(null);
    setSaveErr(null);
    try {
      const res = await api.testRAGModel(modalKind, {
        baseUrl: values.baseUrl.trim(),
        model: values.model.trim(),
        apiKey: values.apiKey?.trim() || '',
      });
      setTestRes(res);
    } catch (err) {
      setSaveErr(errorMessage(err));
    } finally {
      setTesting(false);
    }
  };

  const handleSave = async (values: ModelFormValues) => {
    if (!modalKind) return;
    setSaveErr(null);
    const kind = modalKind;
    try {
      const saved = await api.putRAGModel(kind, {
        baseUrl: values.baseUrl.trim(),
        model: values.model.trim(),
        apiKey: values.apiKey?.trim() || '',
      });
      closeModal();
      refreshAll();
      if (saved.vectorsInvalidated) {
        message.warning('嵌入模型已切换，旧向量已作废，请点击「重新索引全部文档」重建向量索引');
      } else {
        message.success(`${MODEL_META[kind].label}配置已保存`);
      }
    } catch (err) {
      setSaveErr(errorMessage(err));
    }
  };

  const handleClear = (kind: RAGModelKind) =>
    void run(async () => {
      await api.putRAGModel(kind, { clear: true });
      refreshAll();
    }, `已清除${MODEL_META[kind].label}配置`);

  const handleReindexAll = () =>
    void run(async () => {
      const res = await api.reindexRAG();
      refreshAll();
      if (res.failed > 0) {
        message.warning(`重新索引完成：成功 ${res.indexed} 篇，失败 ${res.failed} 篇`);
      } else {
        message.success(`重新索引完成：已索引 ${res.indexed} 篇文档`);
      }
    });

  const renderModelRow = (kind: RAGModelKind, view: RAGModelConfigView | null) => {
    const meta = MODEL_META[kind];
    return (
      <div
        key={kind}
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 12,
          flexWrap: 'wrap',
          padding: '6px 0',
        }}
      >
        <Space size={8} wrap>
          <Tag color={kind === 'embedding' ? 'geekblue' : 'purple'}>{meta.label}</Tag>
          {view?.configured ? (
            <>
              <Typography.Text strong className="mono" style={{ fontSize: 12 }}>
                {view.model}
              </Typography.Text>
              <Typography.Text type="secondary" className="mono" style={{ fontSize: 12 }}>
                {view.baseUrl}
              </Typography.Text>
              {view.keySet && (
                <Tag color="default" className="mono">
                  Key {view.keyHint || '已设置'}
                </Tag>
              )}
            </>
          ) : (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              未配置
            </Typography.Text>
          )}
        </Space>
        <Space size={6}>
          <Button size="small" onClick={() => openModal(kind)}>
            {view?.configured ? `修改${kind === 'embedding' ? '嵌入' : '重排'}模型` : meta.buttonLabel}
          </Button>
          {view?.configured && (
            <Popconfirm
              title={`清除${meta.label}配置`}
              description={
                kind === 'embedding'
                  ? '清除后将退回纯关键词（FTS5）检索，并清理当前向量索引。'
                  : '清除后混合检索将不再做重排，退回向量与关键词融合排序。'
              }
              okText="清除"
              okButtonProps={{ danger: true }}
              onConfirm={() => handleClear(kind)}
            >
              <Button size="small" danger disabled={busy}>
                清除
              </Button>
            </Popconfirm>
          )}
        </Space>
      </div>
    );
  };

  const stateMeta = idx ? INDEX_STATE_META[idx.state] : null;
  const activeView = modalKind ? currentView(modalKind) : null;
  const activeMeta = modalKind ? MODEL_META[modalKind] : null;

  return (
    <div
      style={{
        background: '#fafafa',
        border: '1px solid #f0f0f0',
        borderRadius: 6,
        padding: '10px 12px',
        marginBottom: 12,
      }}
    >
      <div style={{ marginBottom: 6 }}>
        <Space size={8} wrap style={{ justifyContent: 'space-between', width: '100%' }}>
          <Space size={8} wrap>
            <Typography.Text strong style={{ fontSize: 13 }}>
              语义检索模型配置（父子分块 · 存小查大）
            </Typography.Text>
            {stateMeta && <Tag color={stateMeta.color}>{stateMeta.label}</Tag>}
          </Space>
          {emb?.configured && (
            <Button size="small" loading={busy} onClick={handleReindexAll}>
              重新索引全部文档
            </Button>
          )}
        </Space>
      </div>

      {renderModelRow('embedding', emb)}
      {renderModelRow('rerank', rr)}

      {idx && idx.state !== 'unconfigured' && (
        <div style={{ marginTop: 6, paddingTop: 6, borderTop: '1px dashed #e8e8e8' }}>
          <Space size={12} wrap>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              文档：已索引 {idx.indexed} / {idx.documents}
              {idx.pending > 0 ? `（待索引 ${idx.pending}）` : ''}
              {idx.failed > 0 ? `（失败 ${idx.failed}）` : ''}
            </Typography.Text>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              子块向量：{idx.chunks} 条{idx.dim > 0 ? `（${idx.dim} 维）` : ''}
            </Typography.Text>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              向量文件：{fmtBytes(idx.vectorFile.bytes)}
              {!idx.vectorFile.ok && '（待自动重建）'}
            </Typography.Text>
          </Space>
        </div>
      )}

      {idx?.state === 'stale' && (
        <Alert
          type="warning"
          showIcon
          style={{ marginTop: 8 }}
          message="当前向量索引需要重建"
          description={
            !idx.vectorFile.ok
              ? '检测到向量文件缺失或长度不符，下次检索前会自动重建，也可点击上方「重新索引全部文档」立即重建。'
              : '嵌入模型已更换或存在未索引/失败文档，请点击「重新索引全部文档」使全部文档参与语义检索。'
          }
        />
      )}

      <Modal
        {...FORM_MODAL_PROPS}
        open={modalKind !== null}
        title={activeMeta ? `配置${activeMeta.label}` : '配置模型'}
        onCancel={closeModal}
        width={560}
        footer={
          <Space>
            <Button onClick={closeModal}>取消</Button>
            <Button loading={testing} onClick={() => void handleTest()}>
              测试连接
            </Button>
            <Button type="primary" loading={busy} onClick={() => form.submit()}>
              保存配置
            </Button>
          </Space>
        }
      >
        {modalKind && activeMeta && (
          <>
            <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 12 }}>
              {activeMeta.desc}
            </Typography.Paragraph>

            {saveErr && (
              <Alert type="error" showIcon style={{ marginBottom: 12 }} message="操作失败" description={saveErr} />
            )}

            {testRes && (
              <Alert
                type={testRes.ok ? 'success' : 'error'}
                showIcon
                style={{ marginBottom: 12 }}
                message={
                  testRes.ok
                    ? modalKind === 'embedding'
                      ? `连接成功：向量维度 ${testRes.dim ?? '-'}，耗时 ${testRes.latencyMs ?? '-'} ms`
                      : `连接成功：耗时 ${testRes.latencyMs ?? '-'} ms`
                    : formatTestFailure(testRes)
                }
              />
            )}

            <Form<ModelFormValues>
              key={`${modalKind}-${activeView?.baseUrl ?? ''}-${activeView?.model ?? ''}`}
              layout="vertical"
              form={form}
              preserve={false}
              initialValues={{
                baseUrl: activeView?.baseUrl ?? '',
                model: activeView?.model ?? '',
                apiKey: '',
              }}
              onFinish={(vals) => void handleSave(vals)}
            >
              <Form.Item
                name="baseUrl"
                label="服务地址（Base URL）"
                rules={[{ required: true, whitespace: true, message: '请填写服务地址' }]}
              >
                <Input className="mono" autoComplete="off" placeholder={activeMeta.urlPlaceholder} />
              </Form.Item>
              <Form.Item
                name="model"
                label="模型名称"
                rules={[{ required: true, whitespace: true, message: '请填写模型名称' }]}
              >
                <Input className="mono" autoComplete="off" placeholder={activeMeta.modelPlaceholder} />
              </Form.Item>
              <Form.Item
                name="apiKey"
                label="API Key（可选，本地服务可留空）"
                extra={
                  activeView?.keySet
                    ? `已保存密钥（${activeView.keyHint}），留空表示保持原值不变；密钥以 AES-256-GCM 加密存储，不会明文回显。`
                    : '密钥以 AES-256-GCM 加密存储在本机数据库，不会明文回显或写入日志。'
                }
              >
                <Input.Password
                  autoComplete="new-password"
                  placeholder={activeView?.keySet ? '留空保持已保存的密钥不变' : 'sk-...（本机免鉴权服务可留空）'}
                />
              </Form.Item>
            </Form>
          </>
        )}
      </Modal>
    </div>
  );
}
