// 工作台任务在网关看板里的展示辅助（008 T756）。
// 状态与侧车 tgw_tasks 的取值一致（contracts/sidecar.md）；看板不保存任务，只拿来展示。

/** 工作台任务状态的中文名称，与工作台界面里的说法保持一致。 */
export const WORKBENCH_TASK_STATE_LABEL: Record<string, string> = {
  queued: '排队中',
  running: '执行中',
  waiting_quota: '额度等待',
  yielded: '已让路',
  paused: '已暂停',
  waiting_dep: '等待前置',
  waiting_pending: '待核对',
  waiting_review: '待验收',
  done: '已完成',
  failed: '失败',
  cancelled: '已取消',
};

/** 状态标签颜色（AntD Tag 的 color）。 */
export const WORKBENCH_TASK_STATE_COLOR: Record<string, string> = {
  queued: 'default',
  running: 'processing',
  waiting_quota: 'gold',
  yielded: 'gold',
  paused: 'default',
  waiting_dep: 'default',
  waiting_pending: 'orange',
  waiting_review: 'blue',
  done: 'green',
  failed: 'red',
  cancelled: 'default',
};

/** 终态：完成、失败、取消；其余都算进行中。 */
const TERMINAL_STATES = new Set(['done', 'failed', 'cancelled']);

export function workbenchTaskStateLabel(state: string): string {
  return WORKBENCH_TASK_STATE_LABEL[state] ?? state;
}

export function workbenchTaskStateColor(state: string): string {
  return WORKBENCH_TASK_STATE_COLOR[state] ?? 'default';
}

/** 进行中：还没有到终态（完成、失败、取消）的任务。 */
export function isWorkbenchTaskActive(state: string): boolean {
  return !TERMINAL_STATES.has(state);
}

/** 工作台任务详情的同源深链（#/task/<taskId>，由工作台界面补丁 0009 打开任务面板）。 */
export function workbenchTaskUrl(taskId: string): string {
  return `/workbench/#/task/${encodeURIComponent(taskId)}`;
}
