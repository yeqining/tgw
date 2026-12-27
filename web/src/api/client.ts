// 看板接口的请求封装（契约第 1、2 节）：统一错误处理、自动携带会话令牌。
//
// 写操作（POST / PATCH / PUT / DELETE）必须带请求头 X-TGW-Session，令牌来自 GET /api/session，
// 这里在第一次写操作时懒加载并缓存；网关重启后令牌会变，收到 401 时换新令牌重试一次。

import type { DeleteImpact, GroupChoice, Session, TaskErrorAgentRef } from './types';

const SESSION_HEADER = 'X-TGW-Session';
const WRITE_METHODS = new Set(['POST', 'PATCH', 'PUT', 'DELETE']);

export interface ApiErrorExtras {
  impact?: DeleteImpact;
  groups?: GroupChoice[];
  guide?: string;
  candidates?: string[];
  agents?: TaskErrorAgentRef[];
}

/** 接口返回的错误。status 为 0 表示没有拿到 HTTP 响应（网关未运行）。 */
export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  /** 删除被引用的对象时（409 confirm_required）附带的受影响对象。 */
  readonly impact?: DeleteImpact;
  /** group_invalid 时（422）附带的可用 token group，供页面直接列出来让使用者选。 */
  readonly groups?: GroupChoice[];
  /** spec_missing 时（422）附带的 spec kit 生成指引。 */
  readonly guide?: string;
  /** spec_ambiguous 时（422）附带的候选规格文档列表。 */
  readonly candidates?: string[];
  /** agent_unavailable 时（422）附带的可用 agent 列表。 */
  readonly agents?: TaskErrorAgentRef[];

  constructor(
    status: number,
    code: string,
    message: string,
    impact?: DeleteImpact,
    groups?: GroupChoice[],
    extras?: Pick<ApiErrorExtras, 'guide' | 'candidates' | 'agents'>,
  ) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.impact = impact;
    this.groups = groups;
    this.guide = extras?.guide;
    this.candidates = extras?.candidates;
    this.agents = extras?.agents;
  }

  /** 是否是「仍有引用，需要带 confirm=true 重发」。 */
  get confirmRequired(): boolean {
    return this.status === 409 && this.code === 'confirm_required';
  }
}

export type QueryScalar = string | number | boolean | null | undefined;
export type QueryValue = QueryScalar | readonly (string | number | boolean)[];

/** 把对象拼成查询串；值为 null / undefined / 空串的项会被省略，数组按同名重复键展开。 */
export function buildQuery(params: Record<string, QueryValue>): string {
  const sp = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value === undefined || value === null || value === '') continue;
    if (Array.isArray(value)) {
      for (const item of value) {
        if (item === '') continue;
        sp.append(key, String(item));
      }
      continue;
    }
    sp.set(key, String(value));
  }
  const text = sp.toString();
  return text ? `?${text}` : '';
}

export function errorMessage(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

// ---------------------------------------------------------------------------
// 会话令牌
// ---------------------------------------------------------------------------

let cachedSession: Session | null = null;
let sessionRequest: Promise<Session> | null = null;

/** 丢弃缓存的令牌：网关重启后令牌会变，下一次写操作会重新获取。 */
export function resetSession(): void {
  cachedSession = null;
  sessionRequest = null;
}

/** 取会话信息（含令牌）。并发的请求共用同一次获取；失败时不会缓存。 */
export function fetchSession(): Promise<Session> {
  if (cachedSession) return Promise.resolve(cachedSession);
  if (!sessionRequest) {
    sessionRequest = request<Session>('GET', '/session')
      .then((session) => {
        cachedSession = session;
        return session;
      })
      .finally(() => {
        sessionRequest = null;
      });
  }
  return sessionRequest;
}

// ---------------------------------------------------------------------------
// 请求
// ---------------------------------------------------------------------------

export interface RequestOptions {
  query?: Record<string, QueryValue>;
  body?: unknown;
  signal?: AbortSignal;
  /** 额外的请求头（例如幂等写操作的 X-Request-Id）；会话头与 Content-Type 优先。 */
  headers?: Record<string, string>;
}

async function toApiError(res: Response): Promise<ApiError> {
  const text = await res.text().catch(() => '');
  try {
    const parsed: unknown = JSON.parse(text);
    if (parsed && typeof parsed === 'object' && 'error' in parsed) {
      const error = (
        parsed as {
          error: {
            code?: string;
            message?: string;
            groups?: GroupChoice[];
            guide?: string;
            candidates?: string[];
            agents?: TaskErrorAgentRef[];
          };
        }
      ).error;
      const impact = 'impact' in parsed ? (parsed as { impact?: DeleteImpact }).impact : undefined;
      return new ApiError(
        res.status,
        error?.code ?? 'unknown',
        error?.message ?? `请求失败（HTTP ${res.status}）`,
        impact,
        error?.groups,
        {
          guide: error?.guide,
          candidates: error?.candidates,
          agents: error?.agents,
        },
      );
    }
  } catch {
    // 不是 JSON（例如网关返回了 HTML），按状态码报错
  }
  return new ApiError(res.status, `http_${res.status}`, `请求失败（HTTP ${res.status}）`);
}

/**
 * 发起一次接口请求。path 以 / 开头、不含 /api 前缀。
 * - 写操作自动带 X-TGW-Session；
 * - 非 2xx 响应抛出 ApiError（code、message 来自后端的 {"error":{...}}）；
 * - 写操作收到 401 时刷新令牌并重试一次（网关重启后的场景）。
 */
export async function request<T>(method: string, path: string, options: RequestOptions = {}): Promise<T> {
  const url = `/api${path}${buildQuery(options.query ?? {})}`;
  const isWrite = WRITE_METHODS.has(method);

  for (let attempt = 1; ; attempt++) {
    const isForm = typeof FormData !== 'undefined' && options.body instanceof FormData;
    const headers: Record<string, string> = { ...(options.headers ?? {}) };
    if (options.body !== undefined && !isForm) headers['Content-Type'] = 'application/json';
    if (isWrite) headers[SESSION_HEADER] = (await fetchSession()).token;

    let res: Response;
    try {
      res = await fetch(url, {
        method,
        headers,
        body:
          options.body === undefined ? undefined : isForm ? (options.body as FormData) : JSON.stringify(options.body),
        signal: options.signal,
      });
    } catch (err) {
      if (options.signal?.aborted) throw err;
      throw new ApiError(0, 'network', '无法连接网关，请确认 TGW 正在运行');
    }

    if (res.status === 401 && isWrite && attempt === 1) {
      resetSession();
      continue;
    }
    if (!res.ok) throw await toApiError(res);
    if (res.status === 204) return undefined as T;
    return (await res.json()) as T;
  }
}

export const apiGet = <T>(path: string, query?: Record<string, QueryValue>) => request<T>('GET', path, { query });

export const apiPost = <T>(path: string, body?: unknown, query?: Record<string, QueryValue>) =>
  request<T>('POST', path, { body, query });

export const apiPostForm = <T>(path: string, body: FormData, query?: Record<string, QueryValue>) =>
  request<T>('POST', path, { body, query });

export const apiPatch = <T>(path: string, body?: unknown) => request<T>('PATCH', path, { body });

export const apiPut = <T>(path: string, body?: unknown) => request<T>('PUT', path, { body });

export const apiDelete = <T>(path: string, query?: Record<string, QueryValue>) => request<T>('DELETE', path, { query });

export const apiDeleteBody = <T>(path: string, body: unknown) => request<T>('DELETE', path, { body });
