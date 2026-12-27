// 受管任务的待办决定、收紧权限与私有会话清除（006 契约 t510.md 第 3、5 节）。
//
// - 待办只提供当前 pending[].actions 与 resolutions 允许的决定；批准必须展示可审阅的脱敏差异，
//   无法安全审阅时禁止批准（服务端也会拒绝盲批）。
// - 每次明确决定生成一个请求号；响应丢失只能同号同内容重试；409 撤销旧入口并刷新，不自动重放。
// - 有等待时禁用普通「继续」，但「取消」仍保留（由任务详情的操作区提供）。

import { Alert, App, Button, Checkbox, Descriptions, Input, Modal, Radio, Space, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useCallback, useState } from 'react';
import { api } from '../api';
import { ApiError, errorMessage } from '../api/client';
import type {
  ExecutionDecision,
  ExecutionPending,
  ExecutionPolicy,
  ExecutionPolicyInput,
  ExecutionRestrictInput,
  ExecutionSession,
  ExecutionSnapshot,
  ReconcileItem,
} from '../api/types';
import { fmtBytes, fmtTime } from '../lib/format';
import {
  BUDGET_EXTEND,
  cleanExecutionPolicy,
  contextSummary,
  executionLabel,
  parseReviewDiff,
  policySummary,
  restrictPolicyProblem,
  sessionText,
  waitReasonLabel,
} from '../lib/execution';
import { acceptanceId } from './AcceptanceFields';
import { ExecutionPolicyFields } from './ExecutionPolicyFields';

type ProblemType = 'conflict' | 'invalid' | 'gone' | 'unavailable' | 'lost' | 'error';

interface Problem {
  type: ProblemType;
  message: string;
}

interface DecideProps {
  taskId: number;
  round: number;
  version: number;
  pending: ExecutionPending;
  execution: ExecutionSnapshot;
  online: boolean;
  onSnapshot: (snap: ExecutionSnapshot) => void;
  onStale: () => void;
}

export function ExecutionPendingSection({
  taskId,
  execution,
  online,
  onSnapshot,
  onStale,
}: {
  taskId: number;
  execution: ExecutionSnapshot;
  online: boolean;
  onSnapshot: (snap: ExecutionSnapshot) => void;
  onStale: () => void;
}) {
  const pending = execution.pending ?? [];
  if (!pending.length) {
    return (
      <Alert
        type="info"
        showIcon
        message={execution.waitReason ? `正在等待：${waitReasonLabel(execution.waitReason)}` : '当前没有待处理事项'}
        description={
          execution.waitReason
            ? '任务处于等待状态，暂时没有可直接提交的待办；刷新详情或等待引擎继续后会出现。'
            : '任务继续执行时如果遇到需要你决定的操作、预算不足或现场不明，会在这里出现待办。'
        }
      />
    );
  }
  return (
    <Space direction="vertical" size={12} style={{ width: '100%' }}>
      {!online && <Alert type="warning" showIcon message="当前离线：恢复连接并刷新核对版本后才能提交决定" />}
      {pending.map((p) => (
        <PendingCard
          key={`${p.kind}:${p.interactionId}:${execution.round}:${execution.version}`}
          taskId={taskId}
          round={execution.round}
          version={execution.version}
          pending={p}
          execution={execution}
          online={online}
          onSnapshot={onSnapshot}
          onStale={onStale}
        />
      ))}
    </Space>
  );
}

function PendingCard({ taskId, round, version, pending: p, execution, online, onSnapshot, onStale }: DecideProps) {
  const { message } = App.useApp();
  const [sending, setSending] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);
  const [lost, setLost] = useState<ExecutionDecision | null>(null);
  const [stale, setStale] = useState(false);
  const [answer, setAnswer] = useState('');
  const [resolution, setResolution] = useState('');
  const [goal, setGoal] = useState('');
  const [confirmLower, setConfirmLower] = useState(false);

  const send = useCallback(
    async (decision: ExecutionDecision) => {
      if (sending || stale) return;
      if (!online) {
        setProblem({ type: 'error', message: '当前离线：恢复连接并刷新核对版本后才能提交决定' });
        return;
      }
      setSending(true);
      setProblem(null);
      try {
        const snap = await api.decideExecution(taskId, p.interactionId, decision);
        setLost(null);
        message.success('已受理，等待引擎继续');
        onSnapshot(snap);
      } catch (err) {
        if (err instanceof ApiError) {
          if (err.status === 409) {
            setStale(true);
            setLost(null);
            setProblem({ type: 'conflict', message: `冲突（409）：${err.message}` });
            onStale();
          } else if (err.status === 404) {
            setStale(true);
            setLost(null);
            setProblem({ type: 'gone', message: `待办已不存在或已处理（404）：${err.message}` });
            onStale();
          } else if (err.status === 422) {
            setLost(null);
            setProblem({ type: 'invalid', message: err.message });
          } else if (err.status === 503 || err.status === 0) {
            setLost(decision);
            setProblem({
              type: err.status === 0 ? 'lost' : 'unavailable',
              message:
                err.status === 0
                  ? `响应丢失：${err.message}。请求可能已经送达，只能以同一请求号重试相同内容`
                  : `服务暂时不可用（503）：${err.message}；可用同一请求号重试相同内容，或刷新核对`,
            });
          } else {
            setLost(null);
            setProblem({ type: 'error', message: err.message });
          }
        } else {
          setLost(decision);
          setProblem({
            type: 'lost',
            message: `响应丢失：${errorMessage(err)}。请求可能已经送达，只能以同一请求号重试相同内容`,
          });
        }
      } finally {
        setSending(false);
      }
    },
    [sending, stale, online, taskId, p.interactionId, message, onSnapshot, onStale],
  );

  const submitNew = (action: string, extra?: Partial<ExecutionDecision>) => {
    const decision: ExecutionDecision = { round, version, requestId: acceptanceId(), action, ...extra };
    void send(decision);
  };

  const blocked = sending || stale || !online || !!lost;
  const kindLabel = waitReasonLabel(p.kind) || executionLabel(p.kind);

  return (
    <section className="exec-pending" aria-label={`待办：${kindLabel}`} data-kind={p.kind}>
      <div className="exec-pending-head">
        <Space size={6} wrap>
          <Tag color="orange">{kindLabel}</Tag>
          <Typography.Text strong>{p.summary || kindLabel}</Typography.Text>
        </Space>
      </div>

      {!online && <Alert type="warning" showIcon message="当前离线：恢复连接并刷新核对版本后才能提交决定" />}
      {problem && (
        <Alert
          type={problem.type === 'invalid' || problem.type === 'lost' ? 'warning' : 'error'}
          showIcon
          message={problem.message}
          action={
            problem.type === 'lost' || problem.type === 'unavailable' ? (
              <Space size={4}>
                <Button
                  size="small"
                  type="primary"
                  disabled={!lost || sending}
                  onClick={() => {
                    if (lost) void send(lost);
                  }}
                >
                  同号重试
                </Button>
                <Button size="small" onClick={onStale}>
                  刷新核对
                </Button>
              </Space>
            ) : problem.type === 'conflict' || problem.type === 'gone' ? (
              <Button size="small" onClick={onStale}>
                刷新
              </Button>
            ) : undefined
          }
        />
      )}

      {p.kind === 'approval' && <ApprovalBody p={p} blocked={blocked} sending={sending} submitNew={submitNew} />}
      {p.kind === 'question' && (
        <QuestionBody
          p={p}
          blocked={blocked}
          sending={sending}
          answer={answer}
          setAnswer={setAnswer}
          submitNew={submitNew}
        />
      )}
      {p.kind === 'budget' && (
        <BudgetBody p={p} execution={execution} blocked={blocked} sending={sending} submitNew={submitNew} />
      )}
      {p.kind === 'reconcile' && (
        <ReconcileBody
          p={p}
          blocked={blocked}
          sending={sending}
          resolution={resolution}
          setResolution={setResolution}
          goal={goal}
          setGoal={setGoal}
          confirmLower={confirmLower}
          setConfirmLower={setConfirmLower}
          submitNew={submitNew}
        />
      )}
      {p.kind === 'safety' && <SafetyBody p={p} blocked={blocked} sending={sending} submitNew={submitNew} />}
    </section>
  );
}

interface BodyProps {
  p: ExecutionPending;
  blocked: boolean;
  sending: boolean;
  submitNew: (action: string, extra?: Partial<ExecutionDecision>) => void;
}

function ApprovalBody({ p, blocked, sending, submitNew }: BodyProps) {
  const parsed = parseReviewDiff(p.diff);
  const canApprove = p.actions.includes('approve_once') && parsed.ok && !!p.expectedDigest;
  const canDeny = p.actions.includes('deny') && !!p.expectedDigest;
  const digest = p.expectedDigest ?? '';
  return (
    <Space direction="vertical" size={8} style={{ width: '100%' }}>
      <Descriptions
        size="small"
        bordered
        column={1}
        items={[
          {
            key: 'source',
            label: '来源',
            children: p.source ? `运行 ${p.source.runId} · 轮次 ${p.source.turnId}` : '—',
          },
          { key: 'tool', label: '工具', children: <code>{p.tool || '—'}</code> },
          {
            key: 'path',
            label: '相对路径',
            children: <code style={{ wordBreak: 'break-all' }}>{p.path || '—'}</code>,
          },
          {
            key: 'before',
            label: '写前版本',
            children: <code style={{ wordBreak: 'break-all' }}>{p.before || '—'}</code>,
          },
          {
            key: 'after',
            label: '拟写后版本',
            children: <code style={{ wordBreak: 'break-all' }}>{p.after || '—'}</code>,
          },
        ]}
      />
      {parsed.ok ? (
        <Descriptions
          size="small"
          bordered
          column={1}
          title="差异摘要（脱敏，不含原文）"
          items={[
            { key: 'kind', label: '操作', children: executionLabel(parsed.diff.kind) },
            {
              key: 'lines',
              label: '增删行数',
              children: `新增 ${parsed.diff.added} 行 / 删除 ${parsed.diff.removed} 行`,
            },
            {
              key: 'bytes',
              label: '字节数',
              children: `写前 ${parsed.diff.beforeBytes} → 写后 ${parsed.diff.afterBytes}`,
            },
            {
              key: 'beforeDigest',
              label: '写前摘要',
              children: <code style={{ wordBreak: 'break-all', fontSize: 12 }}>{parsed.diff.beforeDigest || '—'}</code>,
            },
            {
              key: 'afterDigest',
              label: '写后摘要',
              children: <code style={{ wordBreak: 'break-all', fontSize: 12 }}>{parsed.diff.afterDigest}</code>,
            },
          ]}
        />
      ) : (
        <Alert
          type="error"
          showIcon
          message={`无法安全审阅：${parsed.reason}`}
          description="不能批准这次写入；只能拒绝，或刷新后重新核对。"
        />
      )}
      {!p.actions.includes('approve_once') && p.actions.includes('deny') && parsed.ok && (
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          这次写入不满足安全批准条件，只能拒绝。
        </Typography.Text>
      )}
      {!p.expectedDigest && (
        <Alert type="error" showIcon message="缺少本次待办的审阅摘要（expectedDigest），不能提交决定" />
      )}
      <Space wrap>
        {p.actions.includes('approve_once') && (
          <Button
            type="primary"
            disabled={!canApprove || blocked}
            loading={sending}
            onClick={() => submitNew('approve_once', { expectedDigest: digest })}
          >
            批准一次
          </Button>
        )}
        {p.actions.includes('deny') && (
          <Button danger disabled={!canDeny || blocked} onClick={() => submitNew('deny', { expectedDigest: digest })}>
            拒绝
          </Button>
        )}
        {!p.actions.includes('approve_once') && !p.actions.includes('deny') && (
          <Typography.Text type="secondary">当前没有可提交的决定</Typography.Text>
        )}
      </Space>
    </Space>
  );
}

function QuestionBody({
  p,
  blocked,
  sending,
  answer,
  setAnswer,
  submitNew,
}: BodyProps & { answer: string; setAnswer: (v: string) => void }) {
  const options = p.options ?? [];
  const canSubmit = !!answer && options.includes(answer);
  return (
    <Space direction="vertical" size={8} style={{ width: '100%' }}>
      <Typography.Text style={{ whiteSpace: 'pre-wrap' }}>{p.question || p.summary}</Typography.Text>
      {options.length ? (
        <Radio.Group
          aria-label="选择回答"
          value={answer || undefined}
          onChange={(e) => setAnswer(e.target.value as string)}
          style={{ display: 'grid', gap: 6 }}
        >
          {options.map((o) => (
            <Radio key={o} value={o} disabled={blocked}>
              {o}
            </Radio>
          ))}
        </Radio.Group>
      ) : (
        <Alert type="warning" showIcon message="这条提问没有可选项" />
      )}
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        只提交你选中的原选项，不默认代选，也不记录回答正文。
      </Typography.Text>
      {p.actions.includes('answer') ? (
        <Button
          type="primary"
          disabled={!canSubmit || blocked}
          loading={sending}
          onClick={() => submitNew('answer', { answer })}
        >
          提交回答
        </Button>
      ) : (
        <Typography.Text type="secondary">当前没有可提交的决定</Typography.Text>
      )}
    </Space>
  );
}

function BudgetBody({ p, execution, blocked, sending, submitNew }: BodyProps & { execution: ExecutionSnapshot }) {
  const b = p.budget ?? execution.budget;
  const before = b.limit;
  const used = b.used;
  const remaining = b.remaining;
  const afterLimit = {
    model: before.model + BUDGET_EXTEND.model,
    tool: before.tool + BUDGET_EXTEND.tool,
    debug: before.debug + BUDGET_EXTEND.debug,
  };
  const afterRemaining = {
    model: remaining.model + BUDGET_EXTEND.model,
    tool: remaining.tool + BUDGET_EXTEND.tool,
    debug: remaining.debug + BUDGET_EXTEND.debug,
  };
  const vec = (v: { model: number; tool: number; debug: number }) =>
    `模型 ${v.model} / 工具 ${v.tool} / 调试 ${v.debug}`;
  return (
    <Space direction="vertical" size={8} style={{ width: '100%' }}>
      <Alert
        type="warning"
        showIcon
        message="追加预算会继续调用模型并产生费用"
        description={`一次追加模型 ${BUDGET_EXTEND.model}、工具 ${BUDGET_EXTEND.tool}、调试 ${BUDGET_EXTEND.debug}；已用量和计时不变。`}
      />
      <Descriptions
        size="small"
        bordered
        column={1}
        items={[
          { key: 'beforeLimit', label: '追加前上限', children: vec(before) },
          { key: 'beforeRemain', label: '追加前剩余', children: vec(remaining) },
          { key: 'used', label: '已用（不变）', children: vec(used) },
          { key: 'afterLimit', label: '追加后上限', children: vec(afterLimit) },
          { key: 'afterRemain', label: '追加后剩余', children: vec(afterRemaining) },
          {
            key: 'time',
            label: '计时（不变）',
            children: `已活动 ${Math.round(b.activeMs / 1000)} 秒；${b.maxRunMs === null ? '不限时' : `上限 ${Math.round(b.maxRunMs / 1000)} 秒`}`,
          },
        ]}
      />
      {p.actions.includes('extend_budget') ? (
        <Button type="primary" disabled={blocked} loading={sending} onClick={() => submitNew('extend_budget')}>
          追加预算并继续
        </Button>
      ) : (
        <Typography.Text type="secondary">当前没有可提交的决定</Typography.Text>
      )}
    </Space>
  );
}

const itemColumns: ColumnsType<ReconcileItem> = [
  { title: '工具', dataIndex: 'tool', key: 'tool', width: 90 },
  {
    title: '目标',
    dataIndex: 'target',
    key: 'target',
    render: (v: string) => <code style={{ wordBreak: 'break-all' }}>{v || '—'}</code>,
  },
  {
    title: '状态',
    dataIndex: 'status',
    key: 'status',
    width: 90,
    render: (v: string) => <Tag>{executionLabel(v)}</Tag>,
  },
  {
    title: '结果码',
    dataIndex: 'resultCode',
    key: 'resultCode',
    width: 100,
    render: (v: string) => executionLabel(v),
  },
  {
    title: '写前 / 期望 / 现场',
    key: 'digests',
    render: (_, it) => (
      <div style={{ fontSize: 12, wordBreak: 'break-all' }}>
        <div>写前：{it.before || '—'}</div>
        <div>期望：{it.expected || '—'}</div>
        <div>现场：{it.current || '—'}</div>
      </div>
    ),
  },
];

function ReconcileBody({
  p,
  blocked,
  sending,
  resolution,
  setResolution,
  goal,
  setGoal,
  confirmLower,
  setConfirmLower,
  submitNew,
}: BodyProps & {
  resolution: string;
  setResolution: (v: string) => void;
  goal: string;
  setGoal: (v: string) => void;
  confirmLower: boolean;
  setConfirmLower: (v: boolean) => void;
}) {
  const resolutions = p.resolutions ?? [];
  const hasKeep = resolutions.includes('keep');
  const hasReplan = resolutions.includes('replan');
  const hasLower = typeof p.activeLowerBoundMs === 'number';
  const lower = hasLower ? (p.activeLowerBoundMs as number) : 0;
  const canSubmit =
    !!p.expectedDigest &&
    !!resolution &&
    (resolution === 'keep' ? !hasLower || confirmLower : resolution === 'replan' ? goal.trim().length > 0 : false);
  const submit = () => {
    const extra: Partial<ExecutionDecision> = { expectedDigest: p.expectedDigest, resolution };
    if (resolution === 'keep' && hasLower) extra.acceptedActiveMs = lower;
    if (resolution === 'replan') extra.remainingGoal = goal.trim();
    submitNew('reconcile', extra);
  };
  return (
    <Space direction="vertical" size={8} style={{ width: '100%' }}>
      <Typography.Text type="secondary" style={{ fontSize: 12 }}>
        下面是最后可信步骤与现场摘要；请按现场决定保留现有进度还是重新规划。
      </Typography.Text>
      <Table<ReconcileItem>
        rowKey="callId"
        size="small"
        columns={itemColumns}
        dataSource={p.items ?? []}
        pagination={false}
        scroll={{ x: 640 }}
        locale={{ emptyText: '没有需要核对的动作' }}
      />
      {hasLower && (
        <Alert
          type="warning"
          showIcon
          message={`活动时长有未核实的下界：${lower} 毫秒`}
          description="确认现场时必须明确接受这个下界，并原值回送 acceptedActiveMs；活动时长按实测与下界中更保守的值记录。"
        />
      )}
      {!p.expectedDigest && <Alert type="error" showIcon message="缺少核对现场摘要（expectedDigest），不能提交" />}
      {resolutions.length === 0 ? (
        <Alert type="warning" showIcon message="当前没有可选的核对方式，请刷新后重试" />
      ) : (
        <>
          <Radio.Group
            aria-label="核对方式"
            value={resolution || undefined}
            onChange={(e) => setResolution(e.target.value as string)}
            style={{ display: 'grid', gap: 6 }}
          >
            {hasKeep && (
              <Radio value="keep" disabled={blocked}>
                确认现场（保留现有进度）
              </Radio>
            )}
            {hasReplan && (
              <Radio value="replan" disabled={blocked}>
                重新规划（填写剩余目标）
              </Radio>
            )}
          </Radio.Group>
          {resolution === 'keep' && hasLower && (
            <Checkbox checked={confirmLower} disabled={blocked} onChange={(e) => setConfirmLower(e.target.checked)}>
              我确认活动时长有未核实的下界（{lower} 毫秒），按原值回送 acceptedActiveMs
            </Checkbox>
          )}
          {resolution === 'replan' && (
            <div>
              <Input.TextArea
                aria-label="剩余目标"
                rows={3}
                maxLength={4000}
                disabled={blocked}
                placeholder="填写重新规划要完成的剩余目标（1 至 4000 个字符）"
                value={goal}
                onChange={(e) => setGoal(e.target.value)}
              />
              <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                重新规划沿用本轮余额，不追加预算。
              </Typography.Text>
            </div>
          )}
        </>
      )}
      {p.actions.includes('reconcile') ? (
        <Button type="primary" disabled={!canSubmit || blocked} loading={sending} onClick={submit}>
          提交核对
        </Button>
      ) : (
        <Typography.Text type="secondary">当前没有可提交的决定</Typography.Text>
      )}
    </Space>
  );
}

function SafetyBody({ p, blocked, sending, submitNew }: BodyProps) {
  return (
    <Space direction="vertical" size={8} style={{ width: '100%' }}>
      <Alert
        type="error"
        showIcon
        message={`保护失败原因：${p.code || p.summary || '未知'}`}
        description={
          <>
            <div>{p.summary || '引擎的安全检查不可用'}</div>
            <div>
              请先恢复保护机制（发行清单、工作目录身份与冻结策略），恢复后仅用本待办的 expectedDigest
              请求复核；复核不传处理方式。
            </div>
          </>
        }
      />
      {!p.expectedDigest && <Alert type="error" showIcon message="缺少安全待办摘要（expectedDigest），不能请求复核" />}
      {p.actions.includes('reconcile') ? (
        <Button
          type="primary"
          disabled={blocked || !p.expectedDigest}
          loading={sending}
          onClick={() => submitNew('reconcile', { expectedDigest: p.expectedDigest })}
        >
          恢复后请求复核
        </Button>
      ) : (
        <Typography.Text type="secondary">当前没有可提交的决定</Typography.Text>
      )}
    </Space>
  );
}

// ---------------------------------------------------------------------------
// 收紧权限
// ---------------------------------------------------------------------------

function policyToInput(p?: ExecutionPolicy | null): ExecutionPolicyInput {
  return {
    readRoots: [...(p?.readRoots ?? [])],
    writeRoots: [...(p?.writeRoots ?? [])],
    createRoots: [...(p?.createRoots ?? [])],
    modifyRoots: [...(p?.modifyRoots ?? [])],
    requiredFiles: (p?.requiredFiles ?? []).map((f) => ({ ...f })),
    debugCheckIds: [...(p?.debugCheckIds ?? [])],
  };
}

export function RestrictPolicyModal({
  taskId,
  execution,
  onClose,
  onSnapshot,
  onStale,
}: {
  taskId: number;
  execution: ExecutionSnapshot;
  onClose: () => void;
  onSnapshot: (snap: ExecutionSnapshot) => void;
  onStale: () => void;
}) {
  const { message } = App.useApp();
  const from = execution.policy;
  const [policy, setPolicy] = useState<ExecutionPolicyInput>(() => policyToInput(from));
  const [sending, setSending] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);
  const [lost, setLost] = useState<ExecutionRestrictInput | null>(null);
  const [stale, setStale] = useState(false);
  // T511：资料授权只能收紧——取消勾选附件或显式关闭知识库；不能新增或扩大。
  const origAtts = execution.context?.attachments ?? [];
  const origKnowledge = Boolean(execution.context?.knowledge?.enabled);
  const [attachmentIds, setAttachmentIds] = useState<number[]>(() => origAtts.map((a) => a.id));
  const [keepKnowledge, setKeepKnowledge] = useState(origKnowledge);
  const contextTouched = origAtts.length > 0 || origKnowledge;
  const nextContext = {
    attachments: origAtts.filter((a) => attachmentIds.includes(a.id)),
    knowledge: {
      enabled: origKnowledge && keepKnowledge,
      scopes: origKnowledge && keepKnowledge ? (execution.context?.knowledge?.scopes ?? ['project', 'global']) : [],
      embedding: origKnowledge && keepKnowledge ? (execution.context?.knowledge?.embedding ?? null) : null,
      rerank: origKnowledge && keepKnowledge ? (execution.context?.knowledge?.rerank ?? null) : null,
    },
  };

  const cleaned = { ...(cleanExecutionPolicy(policy) ?? policyToInput(from)) };
  if (origKnowledge) {
    cleaned.allowKnowledge = keepKnowledge;
  } else {
    delete cleaned.allowKnowledge;
  }
  const invalid = from ? restrictPolicyProblem(from, cleaned) : '当前任务没有可收紧的执行策略';
  const blocked = sending || stale || !!lost;

  const send = useCallback(
    async (input: ExecutionRestrictInput) => {
      if (sending || stale) return;
      setSending(true);
      setProblem(null);
      try {
        const snap = await api.restrictExecution(taskId, input);
        setLost(null);
        message.success('已受理收紧权限');
        onSnapshot(snap);
        onClose();
      } catch (err) {
        if (err instanceof ApiError) {
          if (err.status === 409) {
            setStale(true);
            setLost(null);
            setProblem(`冲突（409）：${err.message}`);
            onStale();
          } else if (err.status === 404) {
            setStale(true);
            setLost(null);
            setProblem(`任务或绑定不存在（404）：${err.message}`);
            onStale();
          } else if (err.status === 422) {
            setLost(null);
            setProblem(err.message);
          } else if (err.status === 503 || err.status === 0) {
            setLost(input);
            setProblem(
              err.status === 0
                ? `响应丢失：${err.message}。请求可能已经送达，只能以同一请求号重试相同内容`
                : `服务暂时不可用（503）：${err.message}；可用同一请求号重试相同内容`,
            );
          } else {
            setLost(null);
            setProblem(err.message);
          }
        } else {
          setLost(input);
          setProblem(`响应丢失：${errorMessage(err)}。请求可能已经送达，只能以同一请求号重试相同内容`);
        }
      } finally {
        setSending(false);
      }
    },
    [sending, stale, taskId, message, onSnapshot, onClose, onStale],
  );

  const confirm = () => {
    if (invalid) return;
    void send({
      round: execution.round,
      version: execution.version,
      requestId: acceptanceId(),
      execution: cleaned,
      ...(origAtts.length > 0 ? { attachmentIds } : {}),
    });
  };

  return (
    <Modal
      open
      width={680}
      title="收紧执行权限"
      onCancel={onClose}
      footer={
        <Space wrap>
          {lost && (
            <Button type="primary" loading={sending} disabled={stale} onClick={() => void send(lost)}>
              同号重试
            </Button>
          )}
          {!lost && (
            <Button type="primary" loading={sending} disabled={!!invalid || blocked} onClick={confirm}>
              确认收紧
            </Button>
          )}
          <Button onClick={onClose}>取消</Button>
        </Space>
      }
    >
      <Space direction="vertical" size={10} style={{ width: '100%' }}>
        <Alert
          type="warning"
          showIcon
          message="收紧后的影响"
          description="正在执行的一轮会按暂停停止，需要你决定是否继续；未消费的一次性批准和尚未投递的授权会作废。若旧会话读过已撤权的内容，任务会停在待核对，只能重新规划。只能收紧，不能扩大或修改必交物；资料授权也只能取消附件或关闭知识库，无法撤回先前已经发送给模型的内容。"
        />
        {problem && (
          <Alert
            type="error"
            showIcon
            message={problem}
            action={
              stale ? (
                <Button size="small" onClick={onStale}>
                  刷新
                </Button>
              ) : undefined
            }
          />
        )}
        <Descriptions
          size="small"
          bordered
          column={1}
          items={[
            {
              key: 'before',
              label: '变更前',
              children: <span style={{ wordBreak: 'break-word' }}>{policySummary(from)}</span>,
            },
            {
              key: 'after',
              label: '变更后',
              children: <span style={{ wordBreak: 'break-word' }}>{policySummary(cleaned)}</span>,
            },
            {
              key: 'contextBefore',
              label: '资料授权（变更前）',
              children: <span style={{ wordBreak: 'break-word' }}>{contextSummary(execution.context)}</span>,
            },
            {
              key: 'contextAfter',
              label: '资料授权（变更后）',
              children: <span style={{ wordBreak: 'break-word' }}>{contextSummary(nextContext)}</span>,
            },
          ]}
        />
        {invalid && <Alert type="error" showIcon message={invalid} />}
        <div>
          <Typography.Text strong>资料授权（只能收紧）</Typography.Text>
          {!contextTouched ? (
            <Typography.Text type="secondary" style={{ display: 'block', fontSize: 12, marginTop: 4 }}>
              当前任务没有资料授权。
            </Typography.Text>
          ) : (
            <Space direction="vertical" size={6} style={{ width: '100%', marginTop: 4 }}>
              {origAtts.length > 0 ? (
                origAtts.map((att) => (
                  <Checkbox
                    key={att.id}
                    checked={attachmentIds.includes(att.id)}
                    disabled={blocked}
                    onChange={(e) =>
                      setAttachmentIds((prev) =>
                        e.target.checked ? [...prev, att.id] : prev.filter((x) => x !== att.id),
                      )
                    }
                  >
                    #{att.id} {att.name}（{fmtBytes(att.size)}，版本 {att.version.slice(0, 12)}…）
                  </Checkbox>
                ))
              ) : (
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  当前任务没有附件授权。
                </Typography.Text>
              )}
              {origKnowledge && (
                <Checkbox
                  checked={keepKnowledge}
                  disabled={blocked}
                  onChange={(e) => setKeepKnowledge(e.target.checked)}
                >
                  保留知识库检索授权（本项目与全局）
                </Checkbox>
              )}
              <Alert
                type="warning"
                showIcon
                message="无法撤回先前外发"
                description="取消附件或关闭知识库后不能恢复；撤销前已经发送给模型或服务的内容无法撤回。工具组合改变时任务会先停止并回收旧进程，进入待核对，只能重新规划到干净会话或取消；保留已发生的写入、预算与活动时间。"
              />
            </Space>
          )}
        </div>
        <ExecutionPolicyFields
          value={policy}
          onChange={(v) => {
            if (v) setPolicy(v);
          }}
          presets={undefined}
          restrictFrom={from ?? undefined}
          disabled={blocked}
        />
        {!from && <Alert type="warning" showIcon message="当前任务没有冻结的执行策略，无法收紧" />}
      </Space>
    </Modal>
  );
}

// ---------------------------------------------------------------------------
// 私有会话保留与清除
// ---------------------------------------------------------------------------

const SESSION_COLOR: Record<string, string> = {
  none: 'default',
  protected: 'orange',
  retained: 'blue',
  clearing: 'processing',
  failed: 'red',
  cleared: 'green',
};

export function ExecutionSessionSection({
  taskId,
  round,
  version,
  session,
  online,
  onSnapshot,
  onStale,
}: {
  taskId: number;
  round: number;
  version: number;
  session: ExecutionSession | null;
  online: boolean;
  onSnapshot: (snap: ExecutionSnapshot) => void;
  onStale: () => void;
}) {
  const { message } = App.useApp();
  const [open, setOpen] = useState(false);
  const [confirmed, setConfirmed] = useState(false);
  const [sending, setSending] = useState(false);
  const [problem, setProblem] = useState<string | null>(null);
  const [lost, setLost] = useState<{ round: number; version: number; requestId: string; confirm: boolean } | null>(
    null,
  );
  const [stale, setStale] = useState(false);

  if (!session) return null;

  const send = async (body: { round: number; version: number; requestId: string; confirm: boolean }) => {
    if (sending || stale) return;
    if (!online) {
      setProblem('当前离线：恢复连接并刷新核对版本后才能清除会话');
      return;
    }
    setSending(true);
    setProblem(null);
    try {
      const snap = await api.clearExecutionSession(taskId, body);
      setLost(null);
      setOpen(false);
      setConfirmed(false);
      message.success('已受理清除私有会话');
      onSnapshot(snap);
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.status === 409) {
          setStale(true);
          setLost(null);
          setProblem(`冲突（409）：${err.message}`);
          onStale();
        } else if (err.status === 404) {
          setStale(true);
          setLost(null);
          setProblem(`任务不存在（404）：${err.message}`);
          onStale();
        } else if (err.status === 422) {
          setLost(null);
          setProblem(err.message);
        } else if (err.status === 503 || err.status === 0) {
          setLost(body);
          setProblem(
            err.status === 0
              ? `响应丢失：${err.message}。请求可能已经送达，只能以同一请求号重试相同内容`
              : `服务暂时不可用（503）：${err.message}；可用同一请求号重试相同内容`,
          );
        } else {
          setLost(null);
          setProblem(err.message);
        }
      } else {
        setLost(body);
        setProblem(`响应丢失：${errorMessage(err)}。请求可能已经送达，只能以同一请求号重试相同内容`);
      }
    } finally {
      setSending(false);
    }
  };

  const current = session;
  const detail =
    current.state === 'protected'
      ? `受保护${current.reason ? '：' + current.reason : ''}。任务未终结、有在途执行、待验收或共享规范仍被引用时不会清理。`
      : current.state === 'retained'
        ? `${current.expiresAt ? `预计保留至 ${fmtTime(current.expiresAt)}，到期后自动清理。` : '保留中，到期后自动清理。'}清除后将永久失去续接能力。`
        : current.state === 'clearing'
          ? '正在清除会话目录；完成后变为已清除或清除失败。'
          : current.state === 'failed'
            ? `清除失败${current.reason ? '：' + current.reason : ''}。${current.canClear ? '可以安全重试。' : ''}`
            : current.state === 'cleared'
              ? '私有会话已清除，不能再用它续接。'
              : '还没有建立私有会话（首次执行后出现）。';

  return (
    <div className="exec-session" aria-label="私有会话">
      <Space size={8} wrap>
        <Typography.Text strong>私有会话</Typography.Text>
        <Tag color={SESSION_COLOR[current.state] ?? 'default'}>{sessionText(current)}</Tag>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {detail}
        </Typography.Text>
        {current.canClear && (
          <Button
            size="small"
            danger
            disabled={!online || sending}
            onClick={() => {
              setConfirmed(false);
              setProblem(null);
              setLost(null);
              setStale(false);
              setOpen(true);
            }}
          >
            {current.state === 'failed' ? '重试清除私有会话' : '清除私有会话'}
          </Button>
        )}
      </Space>
      <Modal
        open={open}
        title="清除私有会话"
        onCancel={() => setOpen(false)}
        footer={
          <Space wrap>
            {lost && (
              <Button type="primary" loading={sending} disabled={stale} onClick={() => void send(lost)}>
                同号重试
              </Button>
            )}
            <Button
              danger
              type="primary"
              loading={sending}
              disabled={!confirmed || !!lost || stale || !online}
              onClick={() => void send({ round, version, requestId: acceptanceId(), confirm: true })}
            >
              确认清除
            </Button>
            <Button onClick={() => setOpen(false)}>取消</Button>
          </Space>
        }
      >
        <Space direction="vertical" size={8} style={{ width: '100%' }}>
          <Alert
            type="warning"
            showIcon
            message="清除后将永久失去续接能力"
            description="这会删除该任务的私有会话目录；必要的脱敏决策与验收证据仍会保留。临时目录清理与此操作相互独立。"
          />
          {problem && <Alert type="error" showIcon message={problem} />}
          <Checkbox checked={confirmed} onChange={(e) => setConfirmed(e.target.checked)}>
            我确认清除私有会话，之后不能再续接该会话
          </Checkbox>
        </Space>
      </Modal>
    </div>
  );
}
