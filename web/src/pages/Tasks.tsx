// 任务看板页（tasks.md T152、T162；规格 FR-118、FR-131、FR-134、FR-143、US4、US5 场景 8）。
//
// 八列展示全部任务：排队中、执行中、等待额度、让路中、已暂停、已完成、失败、已取消。
// 通过 SSE 的 tasks.changed 事件自动刷新，任务状态变化在 5 秒内反映到页面。

import { Alert, App, Button, Card, Input, Popconfirm, Select, Space, Switch, Tag, Typography } from 'antd';
import { useEffect, useMemo, useState } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { api } from '../api';
import type { Task, TaskListQuery, TaskPriority, TaskState } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { TaskDetailDrawer } from '../components/TaskDetail';
import { TaskSubmitDrawer } from '../components/TaskSubmitDrawer';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { fmtClock, fmtTokens, taskDurationSummary, truncate } from '../lib/format';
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

function projectIdFromSearch(search: string): number | undefined {
  const raw = new URLSearchParams(search).get('projectId');
  if (!raw) return undefined;
  const n = Number(raw);
  return Number.isSafeInteger(n) && n > 0 ? n : undefined;
}

export default function Tasks() {
  const { run, busy } = useAction();
  const { message } = App.useApp();
  const location = useLocation();
  const navigate = useNavigate();

  // 筛选条件
  const [q, setQ] = useState('');
  const [states, setStates] = useState<TaskState[]>([]);
  const [priorities, setPriorities] = useState<TaskPriority[]>([]);
  const [agentIds, setAgentIds] = useState<number[]>([]);
  const [projectId, setProjectId] = useState<number | undefined>(() => projectIdFromSearch(location.search));
  const [includeFinished, setIncludeFinished] = useState(false);

  // 抽屉状态。详情抽屉打开哪个任务由地址栏决定（见 detailIdFromPath）。
  const detailId = detailIdFromPath(location.pathname);
  const openDetail = (id: number) => navigate(`/tasks/${id}`);
  const closeDetail = () => navigate('/tasks');
  const [submitOpen, setSubmitOpen] = useState(false);
  const [pausingAll, setPausingAll] = useState(false);

  // 用于推进卡片上「已运行 / 已等待 / 已让路」的时长显示
  const [now, setNow] = useState(() => Date.now());

  const query = useMemo<TaskListQuery>(
    () => ({
      q: q.trim() || undefined,
      state: states.length > 0 ? states : undefined,
      priority: priorities.length > 0 ? priorities : undefined,
      agentId: agentIds.length > 0 ? agentIds : undefined,
      projectId,
      includeFinished,
      pageSize: 200,
    }),
    [q, states, priorities, agentIds, projectId, includeFinished],
  );

  const tasksRes = useResource(() => api.listTasks(query), [query], ['tasks.changed', 'reconnected']);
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
        hint="按状态分列展示全部长任务，状态变化在 5 秒内自动更新。点击卡片标题查看详情与输出。"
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
            <Button type="primary" onClick={() => setSubmitOpen(true)}>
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
        <Space size={10} wrap align="center">
          <Input
            allowClear
            placeholder="搜索标题或工作目录"
            value={q}
            onChange={(e) => setQ(e.target.value)}
            style={{ width: 220 }}
          />
          <Select<TaskState[]>
            mode="multiple"
            allowClear
            placeholder="按状态筛选"
            options={TASK_STATE_OPTIONS}
            value={states}
            onChange={setStates}
            style={{ minWidth: 160 }}
            maxTagCount="responsive"
          />
          <Select<TaskPriority[]>
            mode="multiple"
            allowClear
            placeholder="按优先级筛选"
            options={TASK_PRIORITY_OPTIONS}
            value={priorities}
            onChange={setPriorities}
            style={{ minWidth: 140 }}
            maxTagCount="responsive"
          />
          <Select<number[]>
            mode="multiple"
            allowClear
            placeholder="按 agent 筛选"
            options={agentList.map((a) => ({ value: a.id, label: a.name }))}
            value={agentIds}
            onChange={setAgentIds}
            style={{ minWidth: 160 }}
            maxTagCount="responsive"
          />
          {projectList.length > 0 && (
            <Select<number>
              allowClear
              placeholder="按项目筛选"
              aria-label="按项目筛选"
              options={projectList.map((p) => ({ value: p.id, label: p.name }))}
              value={projectId}
              onChange={setProjectId}
              style={{ minWidth: 160 }}
            />
          )}
          <Space size={6}>
            <Switch aria-label="显示已完成" checked={includeFinished} onChange={setIncludeFinished} size="small" />
            <Typography.Text type="secondary" style={{ fontSize: 13 }}>
              显示超过 24 小时的历史终态任务
            </Typography.Text>
          </Space>
          {total > items.length && (
            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
              当前显示 {items.length} / {total} 条
            </Typography.Text>
          )}
        </Space>
      </Card>

      {/* 八列看板 */}
      <div className="kanban-board">
        {TASK_STATE_ORDER.map((state) => {
          const colTasks = byState[state];
          return (
            <section
              key={state}
              role="region"
              aria-label={TASK_STATE_LABEL[state]}
              data-state={state}
              className="kanban-col"
            >
              <div className="kanban-col-head">
                <Tag color={TASK_STATE_COLOR[state]} style={{ margin: 0 }}>
                  {TASK_STATE_LABEL[state]}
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
  const canResume = RESUMABLE.has(task.state);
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
          fontSize: 13,
          color: '#1677ff',
          lineHeight: 1.4,
          wordBreak: 'break-word',
        }}
      >
        #{task.id} {task.title}
      </button>

      {/* 优先级、公平性提升、项目、任务种类、无规格警告、agent */}
      <Space size={4} wrap>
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
          Token {fmtTokens(task.inputTokens)} / {fmtTokens(task.outputTokens)}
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
          {canPause && (
            <Button type="link" size="small" style={{ padding: '0 4px' }} disabled={busy} onClick={onPause}>
              暂停
            </Button>
          )}
          {canResume && (
            <Button type="link" size="small" style={{ padding: '0 4px' }} disabled={busy} onClick={onResume}>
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
