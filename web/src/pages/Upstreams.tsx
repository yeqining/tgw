// 上游：各厂家 token API 的登记、状态查看与手动干预（规格 FR-042、User Story 2 场景 4、User Story 4、User Story 8）。

import {
  App,
  Button,
  Checkbox,
  Descriptions,
  Divider,
  Empty,
  Form,
  Input,
  InputNumber,
  Modal,
  Select,
  Space,
  Table,
  Tag,
  Tooltip,
  Typography,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { api, errorMessage } from '../api';
import type { ProbeResult, QuotaRuleInput, Upstream, UpstreamInput, UpstreamProtocol } from '../api/types';
import { useCollection } from '../components/CollectionTools';
import { PageTitle } from '../components/PageTitle';
import { StateTag } from '../components/StateTag';
import { ThresholdBar } from '../components/ThresholdBar';
import { useConfirmDelete } from '../components/ConfirmDelete';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtDuration, fmtTime, fmtUntil } from '../lib/format';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import { ATTEMPT_COLOR, ATTEMPT_LABEL, PROTOCOL_LABEL, PROTOCOL_SHORT, STATE_LABEL } from '../lib/labels';

interface FormValues {
  name: string;
  baseUrl: string;
  protocol: UpstreamProtocol;
  credential?: string;
  isSubscription: boolean;
  models: string[];
  connectTimeoutMs?: number | null;
  responseTimeoutMs?: number | null;
  note?: string;
  quotaRules?: QuotaRuleInput[];
}

function toInput(v: FormValues, current: Upstream | null): UpstreamInput {
  // 修改时清空了原先设置的超时，用 0 表示「恢复默认」。
  const clearConnect = current?.connectTimeoutMs != null && !v.connectTimeoutMs;
  const clearResponse = current?.responseTimeoutMs != null && !v.responseTimeoutMs;
  return {
    name: v.name.trim(),
    baseUrl: v.baseUrl.trim(),
    protocol: v.protocol,
    credential: v.credential?.trim() || undefined,
    isSubscription: v.isSubscription,
    models: (v.models ?? []).map((m) => m.trim()).filter(Boolean),
    connectTimeoutMs: clearConnect ? 0 : (v.connectTimeoutMs ?? undefined),
    responseTimeoutMs: clearResponse ? 0 : (v.responseTimeoutMs ?? undefined),
    note: v.note ?? '',
    quotaRules: (v.quotaRules ?? []).map((r) => ({
      name: r.name ?? '',
      matchStatus: r.matchStatus ?? null,
      matchBodyKeyword: r.matchBodyKeyword ?? '',
      cooldownMs: r.cooldownMs ?? null,
      enabled: r.enabled,
    })),
  };
}

function initialValues(upstream: Upstream | null): Partial<FormValues> {
  if (!upstream) return { protocol: 'openai', isSubscription: false, models: [], quotaRules: [] };
  return {
    name: upstream.name,
    baseUrl: upstream.baseUrl,
    protocol: upstream.protocol,
    isSubscription: upstream.isSubscription,
    models: upstream.models,
    connectTimeoutMs: upstream.connectTimeoutMs,
    responseTimeoutMs: upstream.responseTimeoutMs,
    note: upstream.note,
    quotaRules: upstream.quotaRules.map((r) => ({
      name: r.name,
      matchStatus: r.matchStatus,
      matchBodyKeyword: r.matchBodyKeyword,
      cooldownMs: r.cooldownMs,
      enabled: r.enabled,
    })),
  };
}

interface FormModalProps {
  upstream: Upstream | null;
  onClose: () => void;
  onSaved: () => void;
}

function UpstreamFormModal({ upstream, onClose, onSaved }: FormModalProps) {
  const { run, busy } = useAction();
  const [form] = Form.useForm<FormValues>();
  const editing = upstream !== null;
  const label = (timeout: number | null | undefined) => (timeout == null ? '使用全局默认' : `${timeout} 毫秒`);

  // 从上游读取到的模型列表。编辑时已保存的模型名先作为选项，读取成功后合并，
  // 这样新增的模型不会因为不在上游列表里而从表单里消失。
  const [options, setOptions] = useState<string[]>(upstream?.models ?? []);
  const [loadingModels, setLoadingModels] = useState(false);
  const [modelsNote, setModelsNote] = useState<string | null>(null);

  // 读取模型列表用的是表单当前的接口地址、协议与凭据，所以不必先保存。
  // 编辑时凭据留空：后端会用已保存的凭据；填了则用新填的。
  const loadModels = async () => {
    const baseUrl = (form.getFieldValue('baseUrl') ?? '').trim();
    const protocol = form.getFieldValue('protocol') as UpstreamProtocol | undefined;
    const credential = (form.getFieldValue('credential') ?? '').trim();
    if (!baseUrl || !protocol) {
      setModelsNote('请先填写接口地址与协议');
      return;
    }
    if (!editing && !credential) {
      setModelsNote('请先填写上游的 API Key');
      return;
    }
    setLoadingModels(true);
    setModelsNote(null);
    try {
      const res = await api.fetchUpstreamModels({
        ...(editing ? { upstreamId: upstream.id } : {}),
        baseUrl,
        protocol,
        ...(credential ? { credential } : {}),
      });
      setOptions((prev) => Array.from(new Set([...res.models, ...prev])).sort());
      setModelsNote(`已读取到 ${res.models.length} 个模型`);
    } catch (err) {
      setModelsNote(errorMessage(err));
    } finally {
      setLoadingModels(false);
    }
  };

  return (
    <Modal
      {...FORM_MODAL_PROPS}
      open
      width={640}
      title={editing ? `编辑上游 ${upstream.name}` : '新增上游'}
      onCancel={onClose}
      footer={
        <Space>
          <Button onClick={onClose}>取消</Button>
          <Button type="primary" htmlType="submit" form="upstream-form" loading={busy}>
            保存
          </Button>
        </Space>
      }
    >
      <Form<FormValues>
        id="upstream-form"
        form={form}
        layout="vertical"
        initialValues={initialValues(upstream)}
        onFinish={async (values) => {
          const input = toInput(values, upstream);
          const ok = await run(
            () => (editing ? api.patchUpstream(upstream.id, input) : api.createUpstream(input)),
            editing ? '已保存，新的调用立即按新配置执行' : '上游已创建',
          );
          if (ok) {
            onSaved();
            onClose();
          }
        }}
      >
        <Form.Item name="name" label="名称" rules={[{ required: true, message: '请填写名称' }]}>
          <Input placeholder="例如 智谱 Coding Plan" maxLength={64} />
        </Form.Item>
        <Form.Item
          name="baseUrl"
          label="接口地址"
          extra="厂商的 API 根地址，不带查询串。以版本号结尾的照原样填（例如 https://open.bigmodel.cn/api/paas/v4）；不带版本号的会自动补上 /v1（例如 https://api.anthropic.com）。"
          rules={[{ required: true, message: '请填写接口地址' }]}
        >
          <Input placeholder="https://…" />
        </Form.Item>
        <Form.Item name="protocol" label="协议" rules={[{ required: true }]}>
          <Select
            options={(Object.keys(PROTOCOL_LABEL) as UpstreamProtocol[]).map((value) => ({
              value,
              label: PROTOCOL_LABEL[value],
            }))}
          />
        </Form.Item>
        <Form.Item
          name="credential"
          label="凭据（API Key）"
          extra={
            editing
              ? `当前保存的是 ${upstream.credentialHint}。保存后不再显示明文；留空表示不修改。`
              : '保存后不再显示明文，只能重新填写覆盖。'
          }
          rules={editing ? [] : [{ required: true, message: '请填写上游的 API Key' }]}
        >
          <Input.Password autoComplete="new-password" placeholder={editing ? '留空表示不修改' : 'sk-…'} />
        </Form.Item>
        <Form.Item
          label="能提供的模型"
          htmlFor="upstream-models"
          required
          extra="点「读取模型」从上游读取可选的模型；列表里没有的也可以直接输入模型名后回车。创建 Token组时从这里选。"
        >
          <Space.Compact style={{ width: '100%' }}>
            <Form.Item
              name="models"
              noStyle
              rules={[{ required: true, type: 'array', min: 1, message: '至少选一个模型' }]}
            >
              <Select
                id="upstream-models"
                mode="tags"
                placeholder="读取模型后从下拉里选，或直接输入模型名后回车"
                tokenSeparators={[',', ' ', '\n']}
                loading={loadingModels}
                options={options.map((m) => ({ value: m, label: m }))}
                style={{ flex: 1 }}
                filterOption={(input, option) =>
                  String(option?.value ?? '')
                    .toLowerCase()
                    .includes(input.toLowerCase())
                }
                data-testid="upstream-models"
              />
            </Form.Item>
            <Button loading={loadingModels} onClick={() => void loadModels()}>
              读取模型
            </Button>
          </Space.Compact>
          {modelsNote && (
            <div style={{ marginTop: 6 }}>
              <Typography.Text type={loadingModels ? 'secondary' : 'warning'} style={{ fontSize: 12 }}>
                {modelsNote}
              </Typography.Text>
            </div>
          )}
        </Form.Item>
        <Form.Item name="isSubscription" valuePropName="checked">
          <Checkbox>这是订阅制的 Key（Token Plan / Coding Plan）</Checkbox>
        </Form.Item>
        <Form.Item noStyle shouldUpdate={(prev, cur) => prev.isSubscription !== cur.isSubscription}>
          {({ getFieldValue }) =>
            getFieldValue('isSubscription') ? (
              <Typography.Paragraph type="warning" style={{ fontSize: 12 }}>
                订阅制 Key 的条款通常只允许指定的工具使用，可能禁止共享或中转。请自行确认厂商条款。
              </Typography.Paragraph>
            ) : null
          }
        </Form.Item>
        <Space size="large" style={{ display: 'flex' }}>
          <Form.Item name="connectTimeoutMs" label="连接超时" extra={label(upstream?.connectTimeoutMs ?? null)}>
            <InputNumber min={1000} step={1000} style={{ width: 160 }} placeholder="默认" />
          </Form.Item>
          <Form.Item name="responseTimeoutMs" label="响应超时" extra={label(upstream?.responseTimeoutMs ?? null)}>
            <InputNumber min={1000} step={1000} style={{ width: 160 }} placeholder="默认" />
          </Form.Item>
        </Space>
        <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginTop: -16 }}>
          响应超时：流式请求是首字节与空闲超时，非流式请求是总时长。
        </Typography.Text>
        <Form.Item name="note" label="备注">
          <Input.TextArea rows={2} maxLength={500} />
        </Form.Item>
        <Divider orientation="left" plain>
          自定义配额耗尽规则
        </Divider>
        <Typography.Text type="secondary" style={{ fontSize: 12, display: 'block', marginBottom: 8 }}>
          上游返回匹配的状态码与响应内容时，按「配额耗尽」处理：下架到上游给出的重置时间；上游没给时用这里填的下架时长。
          网关已内置 MiniMax、智谱、阿里云百炼、OpenAI 的识别规则，这里只用于其他厂商。
        </Typography.Text>
        <Form.List name="quotaRules">
          {(fields, { add, remove }) => (
            <>
              {fields.map((field) => (
                <Space key={field.key} align="baseline" wrap>
                  <Form.Item name={[field.name, 'name']} label="名称">
                    <Input style={{ width: 140 }} maxLength={64} />
                  </Form.Item>
                  <Form.Item name={[field.name, 'matchStatus']} label="状态码">
                    <InputNumber min={100} max={599} style={{ width: 90 }} placeholder="如 403" />
                  </Form.Item>
                  <Form.Item name={[field.name, 'matchBodyKeyword']} label="响应内容关键字">
                    <Input style={{ width: 200 }} maxLength={200} />
                  </Form.Item>
                  <Form.Item name={[field.name, 'cooldownMs']} label="下架时长（毫秒）">
                    <InputNumber min={1000} step={60000} style={{ width: 140 }} placeholder="默认" />
                  </Form.Item>
                  <Form.Item name={[field.name, 'enabled']} valuePropName="checked">
                    <Checkbox>启用</Checkbox>
                  </Form.Item>
                  <Button type="link" danger onClick={() => remove(field.name)}>
                    删除
                  </Button>
                </Space>
              ))}
              <Button type="dashed" onClick={() => add({ enabled: true })} block>
                添加规则
              </Button>
            </>
          )}
        </Form.List>
      </Form>
    </Modal>
  );
}

export default function Upstreams() {
  const { run } = useAction();
  const { message } = App.useApp();
  const { contextHolder, confirmDelete } = useConfirmDelete();
  const upstreams = useResource(() => api.listUpstreams());
  const [editing, setEditing] = useState<Upstream | null | undefined>(undefined);
  const [probe, setProbe] = useState<{ name: string; result: ProbeResult } | null>(null);
  // 正在检测的上游 id：检测是一次真实请求，按钮要显示进行中。
  const [probing, setProbing] = useState<number | null>(null);

  const openCreate = () => setEditing(null);

  const filtered = useCollection(upstreams.data ?? [], '搜索上游、模型、组名或状态', (u) => [
    u.name,
    u.note,
    STATE_LABEL[u.runtime.effectiveState],
    u.runtime.needsManual ? '需人工处理' : '',
    ...u.models,
    ...u.groups.map((g) => g.modelName),
  ]);
  const columns: ColumnsType<Upstream> = [
    {
      title: '名称',
      dataIndex: 'name',
      key: 'name',
      render: (_, row) => (
        <div>
          <Space size={6} wrap>
            <Typography.Text strong>{row.name}</Typography.Text>
            <Tooltip title={PROTOCOL_LABEL[row.protocol]}>
              <Tag style={{ marginInlineEnd: 0 }}>{PROTOCOL_SHORT[row.protocol]}</Tag>
            </Tooltip>
            {row.isSubscription && (
              <Tooltip title="订阅制 Key：厂商条款可能禁止共享或中转">
                <Tag color="purple" style={{ marginInlineEnd: 0 }}>
                  订阅制
                </Tag>
              </Tooltip>
            )}
          </Space>
          {row.note && (
            <div>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {row.note}
              </Typography.Text>
            </div>
          )}
          <div>
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              所属 Token组：
              {row.groups.length === 0 ? (
                '未加入任何 Token组'
              ) : (
                <Space size={4} wrap>
                  {row.groups.map((g) => (
                    <Link key={g.id} to={`/groups/${g.id}`}>
                      <Tag style={{ marginInlineEnd: 0 }}>{g.modelName}</Tag>
                    </Link>
                  ))}
                </Space>
              )}
            </Typography.Text>
          </div>
          {row.thresholds.length > 0 && (
            <Space direction="vertical" size={0} style={{ marginTop: 4 }}>
              {row.thresholds.map((t) => (
                <ThresholdBar key={t.id} threshold={t} />
              ))}
            </Space>
          )}
        </div>
      ),
    },
    {
      title: '状态',
      key: 'state',
      width: 150,
      render: (_, row) => (
        <Space direction="vertical" size={0}>
          <StateTag
            state={row.runtime.effectiveState}
            reason={row.runtime.reason}
            inRecovery={row.runtime.inRecovery}
          />
          {row.runtime.needsManual && (
            <Typography.Text type="danger" style={{ fontSize: 12 }}>
              需人工处理
            </Typography.Text>
          )}
        </Space>
      ),
    },
    {
      title: '原因与恢复',
      key: 'reason',
      width: 250,
      render: (_, row) => {
        const rt = row.runtime;
        if (rt.effectiveState === 'pinned_off') return '人工下架';
        if (rt.effectiveState === 'serving' && !rt.backoffUntil) return '—';
        const until = rt.effectiveState === 'serving' ? rt.backoffUntil : rt.recoverAt;
        return (
          <div>
            <div>
              {rt.effectiveState === 'serving' ? '限流退避中' : `自 ${fmtTime(rt.since)}`}
              {until && until > Date.now() ? `，${fmtUntil(until)}恢复（${fmtTime(until)}）` : '，等待试探'}
            </div>
            {rt.lastErrorHint && (
              <Typography.Text
                type="secondary"
                className="ellipsis"
                style={{ maxWidth: 250, display: 'inline-block', fontSize: 12 }}
              >
                {rt.lastErrorHint}
              </Typography.Text>
            )}
          </div>
        );
      },
    },
    {
      title: '连续失败',
      dataIndex: ['runtime', 'consecutiveFailures'],
      key: 'failures',
      width: 90,
      align: 'right',
    },
    {
      title: '最近请求',
      key: 'last-request',
      width: 170,
      render: (_, row) =>
        row.runtime.lastRequestAt ? (
          <div>
            <Tag
              color={ATTEMPT_COLOR[row.runtime.lastRequestOutcome ?? ''] ?? 'default'}
              style={{ marginInlineEnd: 0 }}
            >
              {ATTEMPT_LABEL[row.runtime.lastRequestOutcome ?? ''] ?? row.runtime.lastRequestOutcome}
            </Tag>
            <div>
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                {fmtTime(row.runtime.lastRequestAt)}
              </Typography.Text>
            </div>
          </div>
        ) : (
          '—'
        ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 250,
      render: (_, row) => {
        const rt = row.runtime;
        return (
          <Space direction="vertical" size={2}>
            <Space size={0} wrap>
              <Button
                type="link"
                size="small"
                loading={probing === row.id}
                onClick={async () => {
                  setProbing(row.id);
                  try {
                    const result = await api.probeUpstream(row.id);
                    setProbe({ name: row.name, result });
                  } catch (err) {
                    message.error(err instanceof Error ? err.message : String(err));
                  } finally {
                    setProbing(null);
                  }
                }}
              >
                立即检测
              </Button>
              <Button
                type="link"
                size="small"
                onClick={() =>
                  run(() => (rt.effectiveState === 'pinned_off' ? api.unpinUpstream(row.id) : api.pinUpstream(row.id)))
                }
              >
                {rt.effectiveState === 'pinned_off' ? '上架' : '下架'}
              </Button>
              {rt.needsManual && (
                <Button
                  type="link"
                  size="small"
                  onClick={() => run(() => api.relistUpstream(row.id), '已解除标记并上架')}
                >
                  解除标记
                </Button>
              )}
              <Button type="link" size="small" onClick={() => setEditing(row)}>
                编辑
              </Button>
              <Button
                type="link"
                size="small"
                danger
                onClick={() =>
                  confirmDelete({
                    title: '删除上游',
                    what: <b>{row.name}</b>,
                    impact: () => api.upstreamDeleteImpact(row.id),
                    onConfirm: () => api.deleteUpstream(row.id),
                    onDone: upstreams.refresh,
                  })
                }
              >
                删除
              </Button>
            </Space>
            <Space size={10} wrap>
              <Link to={`/calls?upstreamId=${row.id}`}>调用日志</Link>
              <Link to={`/events?objectType=upstream&objectId=${row.id}`}>事件</Link>
              <Link to={`/thresholds?ownerType=upstream&ownerId=${row.id}&new=1`}>添加阈值</Link>
            </Space>
          </Space>
        );
      },
    },
  ];

  return (
    <div>
      {contextHolder}
      <PageTitle
        title="上游"
        hint="各家厂商的 token API。上游失效时网关会自动下架并切换，恢复后自动上架；这里可以查看原因并手动干预。"
        extra={
          <Button type="primary" onClick={openCreate}>
            新增上游
          </Button>
        }
      />
      {upstreams.error && <Typography.Text type="danger">无法读取上游：{upstreams.error}</Typography.Text>}
      {filtered.tools}
      <Table<Upstream>
        scroll={{ x: 1080 }}
        rowKey="id"
        columns={columns}
        dataSource={filtered.matches}
        loading={upstreams.loading}
        pagination={false}
        locale={{ emptyText: filtered.empty ?? <Empty description="还没有上游。点击「新增上游」开始。" /> }}
      />
      {editing !== undefined && (
        <UpstreamFormModal upstream={editing} onClose={() => setEditing(undefined)} onSaved={upstreams.refresh} />
      )}
      <Modal open={probe !== null} title={`检测 ${probe?.name ?? ''}`} footer={null} onCancel={() => setProbe(null)}>
        {probe && (
          <>
            <Descriptions size="small" column={1}>
              <Descriptions.Item label="结果">
                <Tag color={probe.result.ok ? 'green' : 'red'}>{probe.result.ok ? '成功' : '失败'}</Tag>
              </Descriptions.Item>
              <Descriptions.Item label="状态码">{probe.result.status || '—'}</Descriptions.Item>
              <Descriptions.Item label="耗时">{fmtDuration(probe.result.durationMs)}</Descriptions.Item>
              <Descriptions.Item label="消耗 token">
                {probe.result.inputTokens ?? '—'} 输入 / {probe.result.outputTokens ?? '—'} 输出
              </Descriptions.Item>
              {probe.result.errorHint && (
                <Descriptions.Item label="错误摘要">{probe.result.errorHint}</Descriptions.Item>
              )}
            </Descriptions>
            {probe.result.status === 429 && probe.result.errorHint.includes('阈值') && (
              <Typography.Text type="secondary">这次检测没有真正发出：上游的阈值已达到上限。</Typography.Text>
            )}
          </>
        )}
      </Modal>
      <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 12 }}>
        状态含义：{Object.values(STATE_LABEL).join('、')}。「最近请求」是最近一次发往该上游并得到结果的请求，
        真实调用与立即检测都算，随流量实时更新。立即检测是一次真实的请求，会消耗少量上游额度。
      </Typography.Paragraph>
    </div>
  );
}
