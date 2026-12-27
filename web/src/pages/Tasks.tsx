// 任务看板页（tasks.md T152、T162；规格 FR-118、FR-131、FR-134、FR-143、US4、US5 场景 8）。
//
// 八列展示全部任务：排队中、执行中、等待额度、让路中、已暂停、已完成、失败、已取消。
// 通过 SSE 的 tasks.changed 事件自动刷新，任务状态变化在 5 秒内反映到页面。

import { PlusOutlined, SearchOutlined } from '@ant-design/icons';
import { AcceptanceBadge } from '../components/AcceptancePanel';
import {
  Alert,
  App,
  Button,
  Card,
  Empty,
  Input,
  Pagination,
  Popconfirm,
  Select,
  Space,
  Spin,
  Switch,
  Tag,
  Typography,
} from 'antd';
import { useEffect, useMemo, useState } from 'react';
import { Link, useLocation, useNavigate, useSearchParams } from 'react-router-dom';
import { api } from '../api';
import type { Task, AcceptanceFilter, TaskPriority, TaskState, WaitReason } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { TaskDetailDrawer } from '../components/TaskDetail';
import { TaskSubmitDrawer } from '../components/TaskSubmitDrawer';
import { TokenPair } from '../components/TokenCount';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { waitReasonLabel } from '../lib/execution';
import { fmtClock, taskDurationSummary, truncate } from '../lib/format';
import {
  TASK_KIND_LABEL,
  TASK_PRIORITY_COLOR,
  TASK_PRIORITY_LABEL,
  TASK_PRIORITY_OPTIONS,
  TASK_STATE_COLOR,
  TASK_STATE_LABEL,
  TASK_STATE_OPTIONS,
  TASK_STATE_ORDER,
} from '../lib/labels';

const PAUSABLE = new Set<TaskState>(['queued', 'running', 'waiting_quota', 'yielding']);
const RESUMABLE = new Set<TaskState>(['paused', 'yielding']);
const TERMINAL = new Set<TaskState>(['done', 'failed', 'cancelled']);

/**
 * 从地址栏里取出要打开详情的任务编号：`/tasks/7` → 7，`/tasks` 或 `/tasks/abc` → null。
 *
 * 任务编号放在地址栏里而不是组件状态里，这样「命令行提交后打印的看板链接」能直接打开那个任务，
 * 刷新页面详情还在，浏览器的后退也会关掉抽屉。地址由 App.tsx 的路由 `/tasks/:id?` 送进来。
 */
function detailIdFromPath(pathname: string): number | null {
  const m = /^\/tasks\/(\d+)$/.exec(pathname);
  if (!m) {
    return null;
  }
  const id = Number(m[1]);
  return Number.isSafeInteger(id) && id > 0 ? id : null;
}

const PAGE_SIZE = 50;
const acceptanceOptions: { value: AcceptanceFilter; label: string }[] = [
  { value: 'reviewing', label: '待我确认' },
  { value: 'issues', label: '未通过与异常' },
  { value: 'blocked', label: '等待前置' },
  { value: 'checking', label: '检查中' },
  { value: 'passed', label: '验收通过' },
];
function positiveId(n: number) {
  return Number.isSafeInteger(n) && n > 0;
}
const WAIT_REASONS: WaitReason[] = ['approval', 'question', 'reconcile', 'safety', 'budget'];
const waitOptions: { value: string; label: string }[] = [
  { value: 'all', label: '待我处理' },
  { value: 'approval', label: '待批准' },
  { value: 'question', label: '待回答' },
  { value: 'reconcile', label: '待核对（含预算、安全）' },
];
function parseFilters(search: string) {
  const params = new URLSearchParams(search);
  const states = TASK_STATE_ORDER.filter((v) => params.getAll('state').includes(v));
  const priorities = TASK_PRIORITY_OPTIONS.map((o) => o.value).filter((v) => params.getAll('priority').includes(v));
  const agentIds = params.getAll('agentId').map(Number).filter(positiveId);
  const pid = Number(params.get('projectId'));
  const n = Number(params.get('page'));
  const waitReasons = params
    .getAll('waitReason')
    .filter((v): v is WaitReason => WAIT_REASONS.includes(v as WaitReason));
  const needsAction = params.get('needsAction') === '1' || params.get('needsAction') === 'true';
  return {
    q: params.get('q') ?? '',
    state: states.length ? states : undefined,
    priority: priorities.length ? priorities : undefined,
    agentId: agentIds.length ? agentIds : undefined,
    projectId: positiveId(pid) ? pid : undefined,
    acceptance: acceptanceOptions.find((o) => o.value === params.get('acceptance'))?.value,
    includeFinished: params.get('history') === '1',
    needsAction: needsAction || waitReasons.length > 0 ? true : undefined,
    waitReason: waitReasons.length ? waitReasons : undefined,
    page: positiveId(n) ? n : 1,
    pageSize: PAGE_SIZE,
  };
}

/** 当前地址栏待办筛选对应的下拉值：待我处理 / 单一细因 / 待核对三因并集。 */
function waitFilterValue(waitReasons?: WaitReason[]): string | undefined {
  if (!waitReasons?.length) return undefined;
  if (
    waitReasons.length === 3 &&
    (['reconcile', 'safety', 'budget'] as WaitReason[]).every((r) => waitReasons.includes(r))
  ) {
    return 'reconcile';
  }
  return waitReasons.length === 1 ? waitReasons[0] : 'custom';
}

export default function Tasks() {
  const { run, busy } = useAction();
  const { message } = App.useApp();
  const location = useLocation();
  const navigate = useNavigate();

  // 列表和详情共用筛选地址，避免打开详情后丢失查询条件。
  const [params, setParams] = useSearchParams();
  const filters = useMemo(() => parseFilters(location.search), [location.search]);
  const {
    q,
    state: states,
    priority: priorities,
    agentId: agentIds,
    projectId,
    includeFinished,
    acceptance,
    needsAction,
    waitReason: waitReasons,
    page,
  } = filters;
  const allColumns = params.get('columns') === 'all';
  const waitFilter = waitFilterValue(waitReasons) ?? (needsAction && !waitReasons ? 'all' : undefined);
  const filtered = Boolean(
    q || states || priorities || agentIds || projectId || includeFinished || acceptance || needsAction || waitReasons,
  );
  const update = (key: string, value?: string | number | string[] | number[]) => {
    const next = new URLSearchParams(params);
    if (key !== 'columns') next.delete('page');
    next.delete(key);
    for (const v of Array.isArray(value) ? value : [value]) if (v) next.append(key, String(v));
    setParams(next, { replace: true });
  };
  const updateWait = (value?: string) => {
    const next = new URLSearchParams(params);
    next.delete('page');
    next.delete('needsAction');
    next.delete('waitReason');
    if (value === 'all') next.set('needsAction', '1');
    else if (value === 'approval' || value === 'question') next.append('waitReason', value);
    else if (value === 'reconcile') {
      for (const reason of ['reconcile', 'safety', 'budget']) next.append('waitReason', reason);
    }
    setParams(next, { replace: true });
  };
  const clear = () => setParams(allColumns ? { columns: 'all' } : {}, { replace: true });
  // 抽屉状态。详情抽屉打开哪个任务由地址栏决定（见 detailIdFromPath）。
  const detailId = detailIdFromPath(location.pathname);
  const openDetail = (id: number) => navigate(`/tasks/${id}${location.search}`);
  const closeDetail = () => navigate(`/tasks${location.search}`, { replace: true });
  const [submitOpen, setSubmitOpen] = useState(false);
  const [pausingAll, setPausingAll] = useState(false);

  // 用于推进卡片上「已运行 / 已等待 / 已让路」的时长显示
  const [now, setNow] = useState(() => Date.now());

  const tasksRes = useResource(
    () => api.listTasks({ ...filters, q: q.trim() || undefined }),
    [filters],
    ['tasks.changed', 'reconnected'],
  );
  const agentsRes = useResource(() => api.list(), [], ['config.changed', 'reconnected']);
  const projectsRes = useResource(
    () => api.listProjects().catch(() => ({ items: [] })),
    [],
    ['projects.changed', 'reconnected'],
  );
  const settingsRes = useResource(() => api.getSettings(), [], ['config.changed', 'reconnected']);

  const items = tasksRes.data?.items ?? [];
  const total = tasksRes.data?.total ?? 0;
  const agentList = agentsRes.data ?? [];
  const projectList = projectsRes.data?.items ?? [];
  const pauseAll = settingsRes.data?.schedule?.pauseAll ?? false;

  const hasActive = items.some((t) => !TERMINAL.has(t.state));
  useEffect(() => {
    if (!hasActive) return;
    const timer = setInterval(() => setNow(Date.now()), 10_000);
    return () => clearInterval(timer);
  }, [hasActive]);

  const byState = useMemo(() => {
    const map: Record<TaskState, Task[]> = {
      queued: [],
      running: [],
      waiting_quota: [],
      yielding: [],
      paused: [],
      done: [],
      failed: [],
      cancelled: [],
    };
    for (const item of items) {
      map[item.state]?.push(item);
    }
    return map;
  }, [items]);

  const togglePauseAll = async (checked: boolean) => {
    const current = settingsRes.data?.schedule;
    if (!current) return;
    setPausingAll(true);
    try {
      await run(
        async () => {
          const next = await api.putSettings({ schedule: { ...current, pauseAll: checked } });
          settingsRes.setData(next);
          tasksRes.refresh();
        },
        checked ? '全局调度已暂停，正在执行的任务会继续跑完' : '已恢复全局调度',
      );
    } finally {
      setPausingAll(false);
    }
  };

  const pauseTask = (t: Task) =>
    run(async () => {
      await api.pauseTask(t.id);
      tasksRes.refresh();
    }, `任务 #${t.id} 已暂停`);

  const resumeTask = (t: Task) =>
    run(async () => {
      const next = await api.resumeTask(t.id);
      tasksRes.refresh();
      if (next.state === 'yielding' && next.yieldingTo) {
        message.info(`仍在给任务 #${next.yieldingTo} 让路`);
      } else {
        message.success(`任务 #${t.id} 已继续`);
      }
    });

  const retryTask = (t: Task) =>
    run(
      async () => {
        await api.retryTask(t.id);
        tasksRes.refresh();
      },
      t.state === 'waiting_quota' ? `任务 #${t.id} 已发起立即重试` : `任务 #${t.id} 已重新排队`,
    );

  const cancelTask = (t: Task) =>
    run(async () => {
      await api.cancelTask(t.id);
      tasksRes.refresh();
    }, `任务 #${t.id} 已取消`);

  const changePriority = (t: Task, priority: TaskPriority) =>
    run(async () => {
      await api.patchTaskPriority(t.id, priority);
      tasksRes.refresh();
    }, `任务 #${t.id} 优先级已改为「${TASK_PRIORITY_LABEL[priority]}」`);

  return (
    <div>
      <PageTitle
        title="任务"
        hint="点击任务标题查看执行记录与验收证据。状态变化会在 5 秒内更新。"
        extra={
          <Space size={12} wrap>
            <Space size={6}>
              <Typography.Text strong={pauseAll} type={pauseAll ? 'warning' : undefined}>
                全部暂停
              </Typography.Text>
              <Switch
                aria-label="全部暂停"
                checked={pauseAll}
                loading={pausingAll}
                disabled={!settingsRes.data}
                onChange={togglePauseAll}
              />
            </Space>
            <Button type="primary" icon={<PlusOutlined aria-hidden />} onClick={() => setSubmitOpen(true)}>
              提交任务
            </Button>
          </Space>
        }
      />

      {pauseAll && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 12 }}
          message="全局调度已暂停"
          description="不再启动新的执行；已经在运行的任务会继续跑完。关闭右上角「全部暂停」开关即可恢复调度。"
        />
      )}

      {tasksRes.error && (
        <Alert
          type="error"
          showIcon
          style={{ marginBottom: 12 }}
          message="无法读取任务列表"
          description={tasksRes.error}
        />
      )}

      {/* 筛选栏 */}
      <Card size="small" style={{ marginBottom: 14 }}>
        <div className="task-query">
          <Input
            allowClear
            prefix={<SearchOutlined aria-hidden />}
            placeholder="搜索标题或工作目录"
            aria-label="搜索标题或工作目录"
            value={q}
            onChange={(e) => update('q', e.target.value)}
          />
          <Select<TaskState[]>
            mode="multiple"
            allowClear
            aria-label="按状态筛选"
            placeholder="按状态筛选"
            options={TASK_STATE_OPTIONS.map((o) => (o.value === 'done' ? { ...o, label: '执行结束' } : o))}
            value={states}
            onChange={(v) => update('state', v)}
            maxTagCount="responsive"
          />
          <Select<TaskPriority[]>
            mode="multiple"
            allowClear
            aria-label="按优先级筛选"
            placeholder="按优先级筛选"
            options={TASK_PRIORITY_OPTIONS}
            value={priorities}
            onChange={(v) => update('priority', v)}
            maxTagCount="responsive"
          />
          <Select<number[]>
            mode="multiple"
            allowClear
            aria-label="按 agent 筛选"
            placeholder="按 agent 筛选"
            options={agentList.map((a) => ({ value: a.id, label: a.name }))}
            value={agentIds}
            onChange={(v) => update('agentId', v)}
            maxTagCount="responsive"
          />
          {(projectList.length > 0 || projectId) && (
            <Select<number>
              allowClear
              placeholder="按项目筛选"
              aria-label="按项目筛选"
              options={projectList.map((p) => ({ value: p.id, label: p.name }))}
              value={projectId}
              onChange={(v) => update('projectId', v)}
            />
          )}
          <Select
            allowClear
            placeholder="全部验收状态"
            aria-label="按验收筛选"
            options={acceptanceOptions}
            value={acceptance}
            onChange={(v) => update('acceptance', v)}
          />
          <Select
            allowClear
            placeholder="全部待办"
            aria-label="按待办筛选"
            options={waitOptions}
            value={waitFilter}
            onChange={(v) => updateWait(v)}
          />
        </div>
        <div className="task-filter-meta">
          <Space wrap size={16}>
            <Space size={6}>
              <Switch
                aria-label="显示已完成"
                checked={includeFinished || !!states || !!acceptance}
                disabled={!!states || !!acceptance}
                onChange={(v) => update('history', v ? '1' : undefined)}
                size="small"
              />
              <Typography.Text type="secondary">
                {states || acceptance ? '按状态筛选时包含全部历史' : '包含 24 小时前的历史任务'}
              </Typography.Text>
            </Space>
            <Space size={6}>
              <Switch
                aria-label="显示全部八列"
                size="small"
                checked={allColumns}
                onChange={(v) => update('columns', v ? 'all' : undefined)}
              />
              <Typography.Text type="secondary">显示全部八列</Typography.Text>
            </Space>
          </Space>
          {filtered && (
            <Button type="link" size="small" onClick={clear}>
              清除筛选
            </Button>
          )}
        </div>
      </Card>

      {tasksRes.loading ? (
        <Spin />
      ) : (
        <div className="task-paging">
          <Typography.Text type="secondary">
            共 {total} 条任务{total > PAGE_SIZE ? ' · 列计数仅含本页' : ''}
          </Typography.Text>
          {(total > PAGE_SIZE || page > 1) && (
            <Pagination
              size="small"
              current={page}
              pageSize={PAGE_SIZE}
              total={total}
              showSizeChanger={false}
              onChange={(p) => update('page', p === 1 ? undefined : p)}
            />
          )}
        </div>
      )}
      {!items.length && !tasksRes.loading && !tasksRes.error && !allColumns && (
        <Card>
          <Empty
            image={Empty.PRESENTED_IMAGE_SIMPLE}
            description={page > 1 ? '本页已没有任务' : filtered ? '没有符合筛选条件的任务' : '暂无近期任务'}
          >
            {page > 1 ? (
              <Button onClick={() => update('page')}>回到第一页</Button>
            ) : !filtered ? (
              <Button onClick={() => update('history', '1')}>查看全部历史</Button>
            ) : null}
          </Empty>
        </Card>
      )}

      <div className="kanban-board">
        {TASK_STATE_ORDER.filter((state) => allColumns || byState[state].length).map((state) => {
          const colTasks = byState[state];
          return (
            <section
              key={state}
              role="region"
              aria-label={state === 'done' ? '执行结束' : TASK_STATE_LABEL[state]}
              data-state={state}
              className="kanban-col"
            >
              <div className="kanban-col-head">
                <Tag color={TASK_STATE_COLOR[state]} style={{ margin: 0 }}>
                  {state === 'done' ? '执行结束' : TASK_STATE_LABEL[state]}
                </Tag>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {colTasks.length}
                </Typography.Text>
              </div>
              {colTasks.length === 0 ? (
                <Typography.Text type="secondary" style={{ fontSize: 12, textAlign: 'center', padding: '16px 0' }}>
                  暂无
                </Typography.Text>
              ) : (
                colTasks.map((t) => (
                  <TaskCard
                    key={t.id}
                    task={t}
                    now={now}
                    busy={busy}
                    onOpen={() => openDetail(t.id)}
                    onPause={() => pauseTask(t)}
                    onResume={() => resumeTask(t)}
                    onRetry={() => retryTask(t)}
                    onCancel={() => cancelTask(t)}
                    onPriority={(p) => changePriority(t, p)}
                  />
                ))
              )}
            </section>
          );
        })}
      </div>

      <TaskDetailDrawer taskId={detailId} onClose={closeDetail} onChanged={tasksRes.refresh} />

      <TaskSubmitDrawer
        open={submitOpen}
        agents={agentList}
        projects={projectList}
        defaultProjectId={projectId ?? null}
        onClose={() => setSubmitOpen(false)}
        onCreated={(created) => {
          setSubmitOpen(false);
          tasksRes.refresh();
          openDetail(created.id);
        }}
      />
    </div>
  );
}

interface CardProps {
  task: Task;
  now: number;
  busy: boolean;
  onOpen: () => void;
  onPause: () => void;
  onResume: () => void;
  onRetry: () => void;
  onCancel: () => void;
  onPriority: (p: TaskPriority) => void;
}

function TaskCard({ task, now, busy, onOpen, onPause, onResume, onRetry, onCancel, onPriority }: CardProps) {
  const duration = taskDurationSummary(task, now);
  const isTerminal = TERMINAL.has(task.state);
  const canPause = PAUSABLE.has(task.state);
  const waiting = Boolean(task.needsAction) || Boolean(task.waitReason);
  const canResume = RESUMABLE.has(task.state) && !waiting;
  const canRetry = task.state === 'failed' || task.state === 'waiting_quota';

  return (
    <div className="kanban-card" data-task-id={task.id}>
      {/* 标题 */}
      <button
        type="button"
        onClick={onOpen}
        style={{
          background: 'none',
          border: 0,
          padding: 0,
          textAlign: 'left',
          cursor: 'pointer',
          fontWeight: 600,
          fontSize: 14,
          color: 'var(--ink,#143459)',
          lineHeight: 1.4,
          wordBreak: 'break-word',
        }}
      >
        #{task.id} {task.title}
      </button>

      {/* 优先级、公平性提升、项目、任务种类、无规格警告、agent */}
      <Space size={4} wrap>
        <AcceptanceBadge task={task} />
        {task.waitReason && (
          <Tag color="orange" style={{ margin: 0 }}>
            {waitReasonLabel(task.waitReason)}
          </Tag>
        )}
        {task.needsAction && !task.waitReason && (
          <Tag color="orange" style={{ margin: 0 }}>
            待我处理
          </Tag>
        )}
        <Tag color={TASK_PRIORITY_COLOR[task.priority]} style={{ margin: 0 }}>
          {TASK_PRIORITY_LABEL[task.priority]}
        </Tag>
        {task.effectivePriority !== task.priority && (
          <Tag color="cyan" style={{ margin: 0 }}>
            有效：{TASK_PRIORITY_LABEL[task.effectivePriority]}
          </Tag>
        )}
        {task.projectName && task.projectId && (
          <Tag color="geekblue" style={{ margin: 0 }}>
            <Link to={`/projects/${task.projectId}`} style={{ color: 'inherit' }}>
              {task.projectName}
            </Link>
          </Tag>
        )}
        {task.taskKind && task.taskKind !== 'normal' && (
          <Tag color="purple" style={{ margin: 0 }}>
            {TASK_KIND_LABEL[task.taskKind]}
          </Tag>
        )}
        {task.noSpec && (!task.taskKind || task.taskKind === 'normal') && (
          <Tag color="warning" style={{ margin: 0 }}>
            无规格文档
          </Tag>
        )}
        <Tag style={{ margin: 0 }}>{task.agent ? task.agent.name : task.agentId ? `#${task.agentId}` : '默认'}</Tag>
      </Space>

      {/* 让路提示 */}
      {task.state === 'yielding' && (
        <Typography.Text style={{ fontSize: 12, color: '#722ed1' }}>
          {task.yieldingTo ? `在给任务 #${task.yieldingTo} 让路` : '在给高优先级任务让路'}
        </Typography.Text>
      )}

      {/* 等待额度提示 */}
      {task.state === 'waiting_quota' && task.nextRetryAt && (
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          下次重试：{fmtClock(task.nextRetryAt)}
        </Typography.Text>
      )}

      {/* 失败原因简述 */}
      {task.state === 'failed' && task.failureReason && (
        <Typography.Text type="danger" style={{ fontSize: 12 }}>
          {truncate(task.failureReason, 50)}
        </Typography.Text>
      )}

      {/* 时长、Token、重试次数 */}
      <div style={{ fontSize: 12, color: '#595959', display: 'flex', flexDirection: 'column', gap: 2 }}>
        <div>{duration ? duration.text : `结束于 ${fmtClock(task.stateSince)}`}</div>
        <div>
          Token <TokenPair usage={task} />
        </div>
        <div>
          重试：自动 {task.autoRetryCount} · 手动 {task.manualRetryCount}
        </div>
      </div>

      {/* 操作栏 */}
      <div
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          gap: 4,
          paddingTop: 6,
          borderTop: '1px solid #f5f5f5',
          flexWrap: 'wrap',
        }}
      >
        {!isTerminal ? (
          <Select<TaskPriority>
            size="small"
            aria-label={`任务 #${task.id} 优先级`}
            value={task.priority}
            options={TASK_PRIORITY_OPTIONS}
            disabled={busy}
            onChange={onPriority}
            style={{ width: 62 }}
          />
        ) : (
          <span />
        )}
        <Space size={2} wrap>
          {task.state === 'done' && (
            <Button type="link" size="small" onClick={onOpen}>
              {task.acceptance?.status === 'reviewing' ? '去确认' : task.acceptance ? '验收详情' : '查看记录'}
            </Button>
          )}
          {canPause && (
            <Button type="link" size="small" style={{ padding: '0 4px' }} disabled={busy} onClick={onPause}>
              暂停
            </Button>
          )}
          {RESUMABLE.has(task.state) && (
            <Button
              type="link"
              size="small"
              style={{ padding: '0 4px' }}
              disabled={busy || !canResume}
              title={waiting ? '有等待人工处理的待办时不能普通继续' : undefined}
              onClick={onResume}
            >
              继续
            </Button>
          )}
          {canRetry && (
            <Button type="link" size="small" style={{ padding: '0 4px' }} disabled={busy} onClick={onRetry}>
              {task.state === 'waiting_quota' ? '立即重试' : '重试'}
            </Button>
          )}
          {!isTerminal && (
            <Popconfirm
              title={`取消任务 #${task.id}`}
              description="若正在执行将终止 agent 进程，取消后不可恢复。"
              okText="确认取消"
              okButtonProps={{ danger: true }}
              onConfirm={onCancel}
            >
              <Button type="link" size="small" danger style={{ padding: '0 4px' }} disabled={busy}>
                取消
              </Button>
            </Popconfirm>
          )}
        </Space>
      </div>
    </div>
  );
}
