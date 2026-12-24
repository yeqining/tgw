import type { RoutingStrategy } from '../api/types';

export const strategyLabels: Record<RoutingStrategy, string> = {
  session: '会话优先',
  cache: '缓存优先',
  random: '加权随机',
  primary: '主备模式',
  legacy: '上游粘滞（旧版）',
};
export const strategyHints: Record<RoutingStrategy, string> = {
  session: '新会话按权重分配。后续请求固定上游和模型，故障切换成功后改绑，空闲 60 分钟后失效。',
  cache: '优先复用会话。新会话优先匹配最近 5 分钟的长前缀，其次参考同一项目的任务，最后按权重分配。',
  random: '每次请求独立按权重分配，适合无关的短请求。',
  primary: '优先选择权重最高的可用成员，恢复后可回切。同权按上游编号、模型名排序。',
  legacy: '仅固定上游，同一上游的多个模型仍按权重分配。',
};
const reasons: Record<string, string> = {
  session: '复用会话',
  upstream: '复用上游',
  prefix: '匹配公共前缀',
  project: '同项目偏好',
  weighted: '按权重分配',
  primary: '主备顺序',
  unavailable: '原成员不可选',
  pinned_off: '人工下架',
  removed: '原成员已移除',
  recovery: '恢复期降低份额',
  protocol: '优先同协议成员',
  model_not_found: '上游模型不存在',
  member_changed: '上游内更换模型',
  threshold: '上游阈值已满',
  failure: '上游故障',
  rate_limited: '上游限流',
  quota_exhausted: '额度耗尽',
  credential_invalid: '凭据失效',
  explicit: 'X-TGW-Session-ID',
  metadata: 'metadata.user_id',
  task_run: '任务执行',
  user: 'user（弱标识）',
};
export function routeLabel(value?: string) {
  return value ? (reasons[value] ?? value) : '—';
}
