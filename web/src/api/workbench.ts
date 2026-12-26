// 任务工作台的看板接口（v0.5，008 contracts/workbench-api.md 第 2 节）。由 index.ts 并入 api 对象。

import { apiGet } from './client';
import type { WorkbenchStatus } from './types';

export const workbenchCalls = {
  getWorkbench: () => apiGet<WorkbenchStatus>('/workbench'),
};
