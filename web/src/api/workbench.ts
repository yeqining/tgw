// 任务工作台的看板接口（v0.5，008 contracts/workbench-api.md 第 2 节）。由 index.ts 并入 api 对象。

import { apiGet, apiPost } from './client';
import type { WorkbenchModels, WorkbenchStatus, WorkbenchToggleResult } from './types';

/**
 * 按工作台任务/轮次/会话筛选网关调用日志的地址（008 T714）。
 * 工作台的任务详情扩展面板（T735a）与看板卡片用它生成到调用日志的深链。
 */
export function workbenchCallsLink(taskId: string, round?: number | string, sessionId?: string): string {
  const params = new URLSearchParams();
  if (taskId) params.set('workbenchTask', taskId);
  if (round !== undefined && round !== null && String(round) !== '') params.set('workbenchRound', String(round));
  if (sessionId) params.set('workbenchSession', sessionId);
  const query = params.toString();
  return query ? `/calls?${query}` : '/calls';
}

export const workbenchCalls = {
  getWorkbench: () => apiGet<WorkbenchStatus>('/workbench'),
  getWorkbenchModels: () => apiGet<WorkbenchModels>('/workbench/models'),
  /** 启用工作台：选定主 Token 组并确认已了解费用与数据发送（契约要求 confirm:true）。 */
  enableWorkbench: (groupId: number) => apiPost<WorkbenchToggleResult>('/workbench/enable', { groupId, confirm: true }),
  /** 停用工作台：停止新受理、在途安全暂停、回收侧车；网关与调用历史仍可用。 */
  disableWorkbench: () => apiPost<WorkbenchToggleResult>('/workbench/disable'),
  /** 重新核对组件并拉起侧车；失败时接口返回原因（错误体与状态接口相同）。 */
  retryWorkbench: () => apiPost<WorkbenchStatus | undefined>('/workbench/retry'),
};
