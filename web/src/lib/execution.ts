// 受管执行（OpenWorker）的看板辅助：策略摘要、脱敏差异解析、等待细因与动作的中文名。

import type {
  ContextAvailability,
  ContextPreview,
  ContextReceipt,
  ContextSource,
  ExecutionArtifact,
  ExecutionBudget,
  ExecutionPolicy,
  ExecutionPolicyInput,
  ExecutionReceipt,
  ExecutionSession,
  WaitReason,
} from '../api/types';

export const WAIT_REASON_LABEL: Record<WaitReason, string> = {
  approval: '待批准',
  question: '待回答',
  budget: '待追加预算',
  reconcile: '待核对',
  safety: '安全检查',
};

export function waitReasonLabel(reason?: string | null): string {
  if (!reason) return '';
  return WAIT_REASON_LABEL[reason as WaitReason] ?? reason;
}

export const EXECUTION_KIND_LABEL: Record<string, string> = {
  approval: '待批准',
  question: '待回答',
  budget: '待追加预算',
  reconcile: '待核对',
  safety: '安全检查',
  create: '新建',
  modify: '修改',
  either: '新建或修改',
  engine: '引擎写入',
  external: '外部交付',
  carried: '沿用上轮',
  none: '与基线一致',
  delivered: '已交付',
  missing: '缺失',
  unfulfilled: '未满足要求',
  changed: '需要核对',
  denied: '已拒绝',
  running: '执行中',
  confirmed: '已确认',
  failed: '失败',
  unknown: '结果不明',
  ok: '成功',
  check_failed: '检查未通过',
  conflict: '冲突',
  invalid: '参数无效',
  io: '读写出错',
  interrupted: '已中断',
  too_large: '超出上限',
  unsupported: '不支持',
  user_denied: '使用者拒绝',
  baseline: '返工基线',
  run_start: '开始执行',
  run_end: '执行结束',
  progress: '进度',
  interaction: '等待交互',
  decision: '已作决定',
  submission: '已提交',
  session: '私有会话',
  stop: '已停止',
  reserve: '模型预扣',
  tool: '工具调用',
  unconfigured: '未配置',
  config_changed: '服务配置已变更',
  index_unavailable: '索引不可用',
  embedding_failed: '嵌入请求失败',
  rerank_failed: '重排失败',
  keyword: '关键词',
  semantic: '语义',
};

export function executionLabel(key?: string | null): string {
  if (!key) return '—';
  return EXECUTION_KIND_LABEL[key] ?? key;
}

/** 提交时的执行策略缺省形态：读与写默认为工作根（.），免批、必交物与调试均为空。 */
export function defaultExecutionPolicy(): ExecutionPolicyInput {
  return {
    readRoots: ['.'],
    writeRoots: ['.'],
    createRoots: [],
    modifyRoots: [],
    requiredFiles: [],
    debugCheckIds: [],
  };
}

/** 把表单里的执行策略整理成请求体：省略的数组用缺省补齐，数组去重并去掉首尾空白。 */
export function cleanExecutionPolicy(v?: ExecutionPolicyInput | null): ExecutionPolicyInput | undefined {
  if (!v) return undefined;
  const arr = (items?: string[]) => Array.from(new Set((items ?? []).map((s) => s.trim()).filter(Boolean)));
  const out: ExecutionPolicyInput = {
    readRoots: arr(v.readRoots ?? ['.']),
    writeRoots: arr(v.writeRoots ?? ['.']),
    createRoots: arr(v.createRoots),
    modifyRoots: arr(v.modifyRoots),
    requiredFiles: (v.requiredFiles ?? []).map((f) => ({ path: f.path.trim(), change: f.change })),
    debugCheckIds: Array.from(new Set(v.debugCheckIds ?? [])),
  };
  // T511：allowKnowledge 显式给出时保留（收紧权限时显式 false 才能撤销知识库授权）。
  if (v.allowKnowledge !== undefined) out.allowKnowledge = v.allowKnowledge;
  return out;
}

/** 一项策略的简短中文摘要（列表、卡片与调度预览用）。 */
export function policySummary(p?: ExecutionPolicy | ExecutionPolicyInput | null): string {
  if (!p) return '默认逐次审批（不预授权写入）';
  const list = (a?: string[]) => (a && a.length ? a.join('、') : '无');
  return `读 ${list(p.readRoots)}；写 ${list(p.writeRoots)}；免批新建 ${list(p.createRoots)}；免批修改 ${list(
    p.modifyRoots,
  )}；必交 ${p.requiredFiles?.length ?? 0} 项；调试检查 ${p.debugCheckIds?.length ?? 0} 项`;
}

export interface ReviewDiff {
  kind: 'create' | 'modify';
  added: number;
  removed: number;
  beforeBytes: number;
  afterBytes: number;
  beforeDigest: string;
  afterDigest: string;
}

export type DiffParseResult = { ok: true; diff: ReviewDiff } | { ok: false; reason: string };

/**
 * 解析服务端返回的脱敏差异摘要（006 契约 10.8）。它不是逐行补丁；缺失、损坏或字段不全时禁止批准。
 */
export function parseReviewDiff(raw?: string | null): DiffParseResult {
  if (!raw) return { ok: false, reason: '缺少脱敏差异摘要，无法安全审阅' };
  let v: unknown;
  try {
    v = JSON.parse(raw);
  } catch {
    return { ok: false, reason: '差异摘要不是合法的 JSON，无法安全审阅' };
  }
  if (!v || typeof v !== 'object') return { ok: false, reason: '差异摘要不完整，无法安全审阅' };
  const d = v as Record<string, unknown>;
  const num = (x: unknown) => typeof x === 'number' && Number.isFinite(x) && x >= 0;
  const str = (x: unknown) => typeof x === 'string' && x.length > 0;
  // 新建没有写前版本：服务端的差异摘要把 beforeDigest 记为空串；修改则前后摘要都必须有。
  const beforeDigestOk = d.kind === 'create' ? typeof d.beforeDigest === 'string' : str(d.beforeDigest);
  if (
    (d.kind !== 'create' && d.kind !== 'modify') ||
    !num(d.added) ||
    !num(d.removed) ||
    !num(d.beforeBytes) ||
    !num(d.afterBytes) ||
    !beforeDigestOk ||
    !str(d.afterDigest)
  ) {
    return { ok: false, reason: '差异摘要字段不全或已损坏，无法安全审阅' };
  }
  return {
    ok: true,
    diff: {
      kind: d.kind,
      added: d.added as number,
      removed: d.removed as number,
      beforeBytes: d.beforeBytes as number,
      afterBytes: d.afterBytes as number,
      beforeDigest: d.beforeDigest as string,
      afterDigest: d.afterDigest as string,
    },
  };
}

export function budgetText(b?: ExecutionBudget | null): string {
  if (!b) return '—';
  return `上限 模型 ${b.limit.model} / 工具 ${b.limit.tool} / 调试 ${b.limit.debug}；已用 ${b.used.model} / ${b.used.tool} / ${b.used.debug}；剩余 ${b.remaining.model} / ${b.remaining.tool} / ${b.remaining.debug}`;
}

export function maxRunText(b?: ExecutionBudget | null): string {
  if (!b) return '—';
  if (b.maxRunMs === null || b.maxRunMs === undefined) return '不限时';
  return `${Math.round(b.activeMs / 1000)} 秒 / 上限 ${Math.round(b.maxRunMs / 1000)} 秒`;
}

export function sessionText(s?: ExecutionSession | null): string {
  if (!s) return '—';
  switch (s.state) {
    case 'none':
      return '未建立会话';
    case 'protected':
      return `受保护${s.reason ? '：' + s.reason : ''}`;
    case 'retained':
      return s.expiresAt ? `保留至 ${new Date(s.expiresAt).toLocaleString()}` : '保留中';
    case 'clearing':
      return '正在清除';
    case 'failed':
      return `清除失败${s.reason ? '：' + s.reason : ''}`;
    case 'cleared':
      return '已清除';
  }
  return s.state;
}

export function artifactLabel(a: ExecutionArtifact): string {
  return executionLabel(a.status);
}

export function receiptLabel(r: ExecutionReceipt): string {
  return `${executionLabel(r.status)} · ${executionLabel(r.resultCode)}`;
}

/** 与服务端 workertools.InRoots 同口径：根 . 覆盖一切，其余按路径前缀（大小写不敏感）判断包含。 */
export function inRoots(roots: string[], target: string): boolean {
  const t = target.toLowerCase();
  return roots.some((r) => r === '.' || t === r.toLowerCase() || t.startsWith(r.toLowerCase() + '/'));
}

/** 收紧权限的客户端预检：只能减少，不能扩大或改必交物（服务端仍会重新核对）。 */
export function restrictPolicyProblem(from: ExecutionPolicy, next: ExecutionPolicyInput): string | null {
  const list = (a?: string[]) => a ?? [];
  const checks: [string, string[], string[]][] = [
    ['可读目录', list(next.readRoots), list(from.readRoots)],
    ['可写目录', list(next.writeRoots), list(from.writeRoots)],
    ['免批新建目录', list(next.createRoots), list(from.createRoots)],
    ['免批修改目录', list(next.modifyRoots), list(from.modifyRoots)],
  ];
  for (const [name, want, cur] of checks) {
    for (const r of want) {
      if (!inRoots(cur, r)) return `只能收紧：${name}里的「${r}」不在当前策略里`;
    }
  }
  for (const id of list(next.debugCheckIds)) {
    if (!list(from.debugCheckIds).includes(id)) return `只能收紧：调试检查「${id}」不在当前策略里`;
  }
  const a = JSON.stringify(next.requiredFiles ?? []);
  const b = JSON.stringify(from.requiredFiles ?? []);
  if (next.requiredFiles !== undefined && a !== b) return '收紧权限不能修改必交物';
  return null;
}

/** 追加预算一次增加的份额（与服务端 store.DefaultBudgetShare 一致）。 */
export const BUDGET_EXTEND = { model: 32, tool: 64, debug: 3 } as const;

// ---------------------------------------------------------------------------
// T511 资料授权与回执的展示辅助
// ---------------------------------------------------------------------------

const SCOPE_LABEL: Record<string, string> = { project: '本项目', global: '全局' };

export function scopeLabel(scope?: string | null): string {
  if (!scope) return '—';
  return SCOPE_LABEL[scope] ?? scope;
}

/** 一个资料授权范围的简短中文摘要（预览、详情、收紧弹窗用）。 */
export function contextSummary(c?: ContextPreview | null): string {
  if (!c || (!c.attachments?.length && !c.knowledge?.enabled)) return '无资料授权';
  const parts: string[] = [];
  if (c.attachments?.length) {
    parts.push(`附件 ${c.attachments.length} 项：${c.attachments.map((a) => `#${a.id} ${a.name}`).join('、')}`);
  } else {
    parts.push('附件 0 项');
  }
  if (c.knowledge?.enabled) {
    const svc = (s?: { origin: string; model: string } | null) => (s ? `${s.origin}（${s.model}）` : '未配置');
    const scopes = (c.knowledge.scopes ?? []).map(scopeLabel).join('、') || '本项目、全局';
    parts.push(`知识库检索：${scopes}；嵌入 ${svc(c.knowledge.embedding)}；重排 ${svc(c.knowledge.rerank)}`);
  } else {
    parts.push('知识库检索：未开启');
  }
  return parts.join('；');
}

export const AVAILABILITY_LABEL: Record<ContextAvailability, string> = {
  available: '当前可用',
  changed: '内容已变化',
  missing: '已删除或缺失',
  revoked: '已撤销授权',
  unknown: '无法确认',
};

export const AVAILABILITY_REASON: Record<ContextAvailability, string> = {
  available: '版本一致，当前仍可读取',
  changed: '内容与当时使用的版本不同，不显示旧正文',
  missing: '来源文件或文档已不存在',
  revoked: '当前授权已不包含这项来源',
  unknown: '无法确认来源的当前状态',
};

export function availabilityLabel(a?: string | null): string {
  if (!a) return '未核对';
  return AVAILABILITY_LABEL[a as ContextAvailability] ?? a;
}

export function availabilityReason(a?: string | null): string {
  if (!a) return '尚未核对当前状态';
  return AVAILABILITY_REASON[a as ContextAvailability] ?? '状态未知';
}

/** 一项回执来源的定位信息（不含正文，t511 第 4.1 节）。 */
export function contextSourceLabel(src: ContextSource): string {
  if (src.scope || src.docId) {
    const kinds = (src.sources ?? []).map((s) => executionLabel(s)).join('+') || '—';
    const chunk = src.parentId || src.chunkId ? `；父块 ${src.parentId ?? '—'} / 子块 ${src.chunkId ?? '—'}` : '';
    return `${scopeLabel(src.scope)} · 文档 #${src.docId ?? '—'}「${src.title ?? ''}」 · ${kinds}${chunk}`;
  }
  if (src.id) {
    const bytes = src.bytes ? ` · 返回 ${src.bytes} 字节` : '';
    return `附件 #${src.id} ${src.name ?? ''} · 偏移 ${src.offset ?? 0}${bytes}`;
  }
  return '未知来源';
}

/** 回执状态的中文与颜色：硬拒绝与未消解的失败分开显示（t511 第 4.2 节）。 */
export function receiptStatusDisplay(status: string): { label: string; color: string } {
  switch (status) {
    case 'confirmed':
      return { label: '已确认', color: 'green' };
    case 'denied':
      return { label: '硬拒绝（未执行）', color: 'default' };
    case 'failed':
      return { label: '失败（未消解）', color: 'red' };
    case 'interrupted':
      return { label: '已中断', color: 'orange' };
    case 'running':
      return { label: '执行中', color: 'processing' };
    default:
      return { label: executionLabel(status), color: 'default' };
  }
}

/** 检索回执的模式、降级与截断事实（附件回执返回空数组）。 */
export function receiptFacts(r: ContextReceipt): string[] {
  if (!r.mode) return [];
  const facts: string[] = [`模式：${r.mode}`];
  facts.push(r.reranked ? '已重排' : '未重排');
  if (r.degraded) facts.push(`已降级${r.reason ? '：' + executionLabel(r.reason) : ''}`);
  if (r.truncated) facts.push('已截断');
  return facts;
}
