import { Alert, Button, Checkbox, Input, Modal, Popconfirm, Space, Tag, Typography } from 'antd';
import { useState } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { api } from '../api';
import type { AcceptanceAction, AcceptanceStatus, CheckResult, Task, TaskAcceptance, TaskDetail } from '../api/types';
import { useAction } from '../hooks/useAction';
import { fmtTime } from '../lib/format';
import { policySummary } from '../lib/execution';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import { acceptanceId, modeNames } from './AcceptanceFields';

const labels: Record<AcceptanceStatus, [string, string]> = {
  pending: ['待执行成功', 'default'],
  checking: ['检查中', 'processing'],
  reviewing: ['待确认', 'orange'],
  passed: ['验收通过', 'green'],
  failed: ['检查未通过', 'red'],
  error: ['检查异常', 'volcano'],
  rejected: ['人工退回', 'red'],
};

function Status({ status }: { status: AcceptanceStatus }) {
  const [label, color] = labels[status] ?? [status, 'default'];
  return <Tag color={color}>{label}</Tag>;
}

export function AcceptanceBadge({ task }: { task: Task }) {
  if (task.blockedBy?.length)
    return <Tag color="orange">等待前置 {task.blockedBy.map((id) => '#' + id).join('、')}</Tag>;
  if (task.acceptance && task.state === 'done') return <Status status={task.acceptance.status} />;
  if (!task.acceptance && task.state === 'done' && (!task.taskKind || task.taskKind === 'normal'))
    return <Tag>未验收</Tag>;
  return null;
}

function Results({ results }: { results?: CheckResult[] }) {
  return (
    <>
      {results?.map((r) => (
        <div key={r.id} className="acceptance-result">
          <div className="acceptance-line">
            <Typography.Text strong>{r.name}</Typography.Text>
            <Tag color={labels[r.status][1]}>{r.status === 'passed' ? '检查通过' : labels[r.status][0]}</Tag>
          </div>
          <Typography.Text type="secondary">
            {r.startedAt ? fmtTime(r.startedAt) + ' · ' : ''}
            {r.durationMs} ms · {r.exitCode == null ? '无退出码' : '退出码 ' + r.exitCode}
            {r.version ? ' · 预设 ' + r.version.slice(0, 12) : ''}
          </Typography.Text>
          {r.summary && <pre>{r.summary}</pre>}
        </div>
      ))}
    </>
  );
}

export function AcceptancePanel({ detail, onChanged }: { detail: TaskDetail; onChanged: () => void }) {
  const { search } = useLocation();
  const a = detail.acceptance;
  return (
    <>
      {Boolean(detail.blockedBy?.length) && (
        <Alert
          type="warning"
          showIcon
          message="等待前置任务通过验收"
          description={
            <Space wrap>
              {detail.blockedBy?.map((id) => (
                <Link key={id} to={`/tasks/${id}${search}`}>
                  查看任务 #{id}
                </Link>
              ))}
            </Space>
          }
        />
      )}
      {a ? (
        <Decision key={`${detail.id}-${a.version}-${a.round}`} a={a} task={detail} onChanged={onChanged} />
      ) : (
        (!detail.taskKind || detail.taskKind === 'normal') &&
        detail.state === 'done' && (
          <Alert type="info" showIcon message="执行成功 · 未验收" description="没有验收方案，保留原始执行记录。" />
        )
      )}
    </>
  );
}

function Decision({ a, task, onChanged }: { a: TaskAcceptance; task: TaskDetail; onChanged: () => void }) {
  const [checked, setChecked] = useState<number[]>([]);
  const [modal, setModal] = useState<'reject' | 'rework' | null>(null);
  const [reason, setReason] = useState('');
  const { run, busy } = useAction();
  const criteria = a.plan.criteria ?? [];
  const reviewing = a.status === 'reviewing';
  const issue = ['failed', 'error', 'rejected'].includes(a.status);
  const canApprove = reviewing && criteria.length > 0 && checked.length === criteria.length;
  const ex = task.execution;
  async function decide(action: AcceptanceAction) {
    if (busy) return;
    const success = await run(
      () =>
        api.decideAcceptance(task.id, action, {
          version: a.version,
          requestId: acceptanceId(),
          ...(action === 'approve' ? { checked } : {}),
          ...((action === 'reject' || action === 'rework') && reason.trim() ? { reason: reason.trim() } : {}),
        }),
      {
        approve: '验收通过',
        reject: '已退回，等待你决定是否返工',
        review: '已重新提交复核',
        redeliver: '已登记新的交付版本',
        rerun: '已请求重跑检查',
        rework: '已创建返工轮次',
      }[action],
    );
    if (success) setModal(null);
    onChanged();
  }
  return (
    <section className="acceptance-section" data-status={a.status} aria-label="任务验收">
      <div className="acceptance-line">
        <Space size={6} wrap>
          <Typography.Text strong>第 {a.round} 轮验收</Typography.Text>
          {ex && <Tag color="blue">执行第 {ex.round} 轮</Tag>}
        </Space>
        <Space wrap>
          <Typography.Text type="secondary">
            {a.source === 'project'
              ? '项目默认'
              : a.source === 'batch'
                ? '批次指定'
                : a.source === 'draft'
                  ? '草稿指定'
                  : '任务指定'}{' '}
            · {modeNames[a.plan.mode]}
          </Typography.Text>
          <Status status={a.status} />
        </Space>
      </div>
      {a.digest && (
        <Typography.Text type="secondary" className="mono" copyable={{ text: a.digest }}>
          交付版本 {a.digest.slice(0, 16)}
        </Typography.Text>
      )}
      {a.reason && (
        <Typography.Text type={issue ? 'danger' : 'secondary'} style={{ whiteSpace: 'pre-wrap' }}>
          {a.reason}
        </Typography.Text>
      )}
      <Results results={a.results} />
      {!!criteria.length &&
        (reviewing ? (
          <Checkbox.Group
            value={checked}
            onChange={(ids) => setChecked(ids as number[])}
            style={{ display: 'grid', gap: 6 }}
          >
            {criteria.map((c, i) => (
              <Checkbox key={i} value={i}>
                {c}
              </Checkbox>
            ))}
          </Checkbox.Group>
        ) : (
          <ol style={{ margin: 0, paddingLeft: 18 }}>
            {criteria.map((c, i) => (
              <li key={i}>{c}</li>
            ))}
          </ol>
        ))}
      {reviewing && (
        <div className="acceptance-line">
          <Typography.Text type="secondary">
            已核对 {checked.length} / {criteria.length} 项
          </Typography.Text>
          <Space wrap>
            <Button danger disabled={busy} onClick={() => setModal('reject')}>
              退回并说明原因
            </Button>
            <Button type="primary" loading={busy} disabled={!canApprove} onClick={() => void decide('approve')}>
              确认通过
            </Button>
          </Space>
        </div>
      )}
      {(issue || reviewing) && (
        <Space wrap>
          {issue && a.digest && a.plan.mode !== 'manual' && (
            <Button disabled={busy} onClick={() => void decide('rerun')}>
              仅重跑检查
            </Button>
          )}
          {a.status === 'rejected' && (
            <Button disabled={busy} onClick={() => void decide('review')}>
              重新复核
            </Button>
          )}
          {issue && (
            <Button type="primary" disabled={busy} onClick={() => setModal('rework')}>
              让 agent 返工
            </Button>
          )}
          <Popconfirm
            title="登记当前工作目录为新交付？"
            description={
              ex
                ? '将重新验收当前文件，保留原有证据，不启动 agent；外部重交不增加执行轮次。'
                : '将重新验收当前文件，保留原有证据，不启动 agent。'
            }
            okText="确认重新交付"
            onConfirm={() => decide('redeliver')}
          >
            <Button type="link" disabled={busy}>
              文件已更新，重新交付
            </Button>
          </Popconfirm>
        </Space>
      )}
      {!!task.acceptanceHistory?.length && (
        <details className="acceptance-ledger">
          <summary>验收记录（{task.acceptanceHistory.length}）</summary>
          {task.acceptanceHistory
            .slice()
            .reverse()
            .map((e, i) => (
              <article key={i}>
                第 {e.round} 轮 <Status status={e.status} />
                {fmtTime(e.at)}
                {e.digest && <div className="mono">交付版本 {e.digest.slice(0, 16)}</div>}
                {e.reason && <div>{e.reason}</div>}
                <Results results={e.results} />
              </article>
            ))}
        </details>
      )}
      <Modal
        {...FORM_MODAL_PROPS}
        title={modal === 'reject' ? '退回验收' : '确认返工内容'}
        open={modal !== null}
        okText={modal === 'reject' ? '确认退回' : '确认并启动返工'}
        confirmLoading={busy}
        okButtonProps={{ disabled: modal === 'reject' && !reason.trim() }}
        onOk={() => modal && void decide(modal)}
        onCancel={() => {
          setModal(null);
          setReason('');
        }}
      >
        {modal === 'rework' ? (
          <>
            <Alert
              showIcon
              type="warning"
              message="将重新启动 agent 并消耗额度"
              description="本轮原因与检查摘要将作为返工依据。"
            />
            {ex && (
              <div className="acceptance-rework" style={{ fontSize: 12 }}>
                <div>基线：当前交付版本 {a.digest ? a.digest.slice(0, 16) : '—'} 将登记为返工基线。</div>
                <div>授权：沿用当前执行范围（{policySummary(ex.policy)}）。</div>
                <div>新预算：第 {ex.round + 1} 轮执行重新分配 模型 32 / 工具 64 / 调试 3；已用量与计时不继承。</div>
              </div>
            )}
            <p>{a.reason}</p>
            <Results results={a.results} />
          </>
        ) : (
          <p>退回后等待你决定是否返工，不会自动启动 agent。</p>
        )}
        <Input.TextArea
          rows={3}
          aria-label={modal === 'reject' ? '退回原因' : '补充说明'}
          placeholder={modal === 'reject' ? '请填写具体的退回原因' : '给 agent 的补充说明（可选）'}
          value={reason}
          onChange={(e) => setReason(e.target.value)}
        />
      </Modal>
    </section>
  );
}
