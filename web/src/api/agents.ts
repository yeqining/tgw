// agent 相关的接口调用（契约 dashboard-api.md 第 2 节）。由 index.ts 并入 api 对象，页面只通过 api 访问后端。

import { apiDelete, apiGet, apiPatch, apiPost, apiPut } from './client';
import type { AgentEnabled, AgentFound, AgentInput, AgentProfile, AgentScanResult } from './types';

/**
 * 扫描本机。paths 非空时只扫给出的目录（覆盖默认范围）。
 * 同步返回，可能需要几秒（每个候选的版本调用最多等 5 秒）。
 */
export const scanAgents = (paths?: string[]) =>
  apiPost<AgentScanResult>('/agents/scan', paths && paths.length > 0 ? { paths } : {});

export const agentCalls = {
  scan: scanAgents,
  list: () => apiGet<AgentProfile[]>('/agents'),
  get: (id: number) => apiGet<AgentProfile>(`/agents/${id}`),
  /** 把扫描结果里的一个登记进来（不启用）。 */
  create: (input: AgentInput) => apiPost<AgentProfile>('/agents', input),
  /** 修改名称、启动参数、并发上限、最长运行时长。 */
  patch: (id: number, input: AgentInput) => apiPatch<AgentProfile>(`/agents/${id}`, input),
  /**
   * 启用：必须已确认无人值守的风险（ackUnattended）并选定主配置的 token group；
   * 受管引擎还需确认受管风险（ackManagedRisk）。响应含 Key 明文——只出现这一次（规格 FR-105）。
   */
  enable: (id: number, input: { ackUnattended: boolean; mainGroupId: number; ackManagedRisk?: boolean }) =>
    apiPost<AgentEnabled>(`/agents/${id}/enable`, input),
  /** 停用：TGW 先暂停这个 agent 正在执行的任务，再吊销它的 Key。 */
  disable: (id: number) => apiPost<AgentProfile>(`/agents/${id}/disable`),
  /** 设置（或更换）子 agent 配置的 token group。只改 Key 的绑定，不换 Key。 */
  setSubagent: (id: number, groupId: number) => apiPut<AgentProfile>(`/agents/${id}/subagent`, { groupId }),
  /** 清除子 agent 配置：子 agent 回到使用主配置。 */
  clearSubagent: (id: number) => apiDelete<AgentProfile>(`/agents/${id}/subagent`),
  /** 换主配置的 token group。只改 Key 的绑定，不换 Key。 */
  setMainGroup: (id: number, groupId: number) => apiPut<AgentProfile>(`/agents/${id}/main-group`, { groupId }),
  /** 删除登记。已启用的需先停用；仍有未结束的任务指定它时被拒绝。 */
  delete: (id: number) => apiDelete<void>(`/agents/${id}`),
};

/** 推断一个扫描结果是否已被登记：同一种类、同一个可执行文件。 */
export function isRegistered(found: AgentFound, registered: AgentProfile[]): boolean {
  return registered.some((p) => p.kind === found.kind && sameExe(p.exePath, found.exePath));
}

/** 比较两个可执行文件路径是否指向同一个文件：统一斜杠、去掉末尾斜杠，Windows 盘符路径不区分大小写。 */
export function sameExe(a: string, b: string): boolean {
  const norm = (s: string) => s.replace(/\\/g, '/').replace(/\/+$/, '');
  const x = norm(a);
  const y = norm(b);
  return /^[a-z]:/i.test(x) ? x.toLowerCase() === y.toLowerCase() : x === y;
}

export type { AgentEnabled, AgentFound, AgentInput, AgentProfile, AgentScanResult };
