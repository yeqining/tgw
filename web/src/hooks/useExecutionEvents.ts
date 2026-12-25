// 受管任务跨轮事件的游标追平（006 契约 t510.md 第 4 节）。
//
// - 首开或游标过期：用快照的 minAfter 作为起点，从 minAfter 补齐保留历史到快照的 lastSeq（继续追到服务端尾部），
//   不用快照的高水位冒充已读历史；前缀已清理时给出提示。
// - 在线刷新、重连与页面重新可见：从最后已合入的连续序号分页追平；通知只触发查询。
// - 按 (taskId, seq) 去重；处理中再收到通知会在当前请求结束后补拉。
// - 切换任务、游标重置或组件卸载后丢弃迟到响应；失败保留已读位置，可重试。

import { useCallback, useEffect, useRef, useState } from 'react';
import { api } from '../api';
import { ApiError, errorMessage } from '../api/client';
import type { ExecutionEventItem, ExecutionEventPage, TaskDetail } from '../api/types';
import { streamBus } from '../api/stream';

const EVENT_PAGE_SIZE = 100;

export interface ExecutionEventsState {
  events: ExecutionEventItem[];
  /** 至少成功读过一页（空页也算）。 */
  ready: boolean;
  loading: boolean;
  error: string | null;
  /** 早期事件已被清理（快照 minAfter > 0 或游标过期后重同步）。 */
  prefixCleaned: boolean;
  /** 最后已合入的连续序号。 */
  cursor: number | null;
  retry: () => void;
}

export function useExecutionEvents(
  taskId: number | null,
  minAfter: number | null,
  lastSeq: number | null,
  onStale?: () => void,
): ExecutionEventsState {
  const [events, setEvents] = useState<ExecutionEventItem[]>([]);
  const [ready, setReady] = useState(false);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [prefixCleaned, setPrefixCleaned] = useState(false);
  const [cursor, setCursor] = useState<number | null>(null);

  const onStaleRef = useRef(onStale);
  onStaleRef.current = onStale;

  // 生命周期（切换任务 / 卸载）与游标重置的代次：迟到的响应按代次丢弃。
  const epochRef = useRef(0);
  const cursorGenRef = useRef(0);
  const seqRef = useRef(new Map<number, ExecutionEventItem>());
  const cursorRef = useRef<number | null>(null);
  const inFlightRef = useRef(false);
  const againRef = useRef(false);

  // 切换任务或卸载：清空本任务的状态，旧请求的响应全部丢弃。
  useEffect(() => {
    epochRef.current += 1;
    cursorGenRef.current += 1;
    seqRef.current = new Map();
    cursorRef.current = null;
    inFlightRef.current = false;
    againRef.current = false;
    setEvents([]);
    setReady(false);
    setLoading(false);
    setError(null);
    setPrefixCleaned(false);
    setCursor(null);
    return () => {
      epochRef.current += 1;
      cursorGenRef.current += 1;
    };
  }, [taskId]);

  const pump = useCallback(async () => {
    if (taskId === null) return;
    if (inFlightRef.current) {
      againRef.current = true;
      return;
    }
    const epoch = epochRef.current;
    inFlightRef.current = true;
    setLoading(true);
    try {
      let gen = cursorGenRef.current;
      let pages = 0;
      for (;;) {
        if (epoch !== epochRef.current) return;
        if (gen !== cursorGenRef.current) {
          againRef.current = true;
          break;
        }
        const after = cursorRef.current;
        if (after === null) break;
        let page: ExecutionEventPage;
        try {
          page = await api.getExecutionEvents(taskId, after, EVENT_PAGE_SIZE);
        } catch (err) {
          if (epoch !== epochRef.current) return;
          if (gen !== cursorGenRef.current) {
            againRef.current = true;
            break;
          }
          if (err instanceof ApiError && err.status === 409 && err.code === 'cursor_expired') {
            // 游标过期：重取详情快照，从新的 minAfter 补齐保留历史。
            let fresh: TaskDetail;
            try {
              fresh = await api.getTask(taskId);
            } catch (err2) {
              if (epoch !== epochRef.current) return;
              setError(errorMessage(err2));
              break;
            }
            if (epoch !== epochRef.current) return;
            if (gen !== cursorGenRef.current) {
              againRef.current = true;
              break;
            }
            const ex = fresh.execution;
            if (!ex) {
              setError('任务此刻没有受管执行快照，无法恢复事件游标');
              break;
            }
            onStaleRef.current?.();
            cursorGenRef.current += 1;
            gen = cursorGenRef.current;
            cursorRef.current = ex.minAfter;
            setCursor(ex.minAfter);
            setPrefixCleaned(true);
            continue;
          }
          setError(errorMessage(err));
          break;
        }
        if (epoch !== epochRef.current) return;
        if (gen !== cursorGenRef.current) {
          againRef.current = true;
          break;
        }
        setError(null);
        let merged = false;
        const map = seqRef.current;
        for (const item of page.items) {
          if (!map.has(item.seq)) {
            map.set(item.seq, item);
            merged = true;
          }
        }
        if (merged) {
          setEvents(Array.from(map.values()).sort((a, b) => a.seq - b.seq));
        }
        const prev = after;
        const next = page.nextAfter;
        cursorRef.current = next;
        setCursor(next);
        setReady(true);
        pages += 1;
        if (page.items.length === 0 || !page.hasMore || next <= prev || pages > 10_000) break;
      }
    } finally {
      if (epoch === epochRef.current) {
        inFlightRef.current = false;
        setLoading(false);
        if (againRef.current) {
          againRef.current = false;
          void pump();
        }
      }
    }
  }, [taskId]);

  // 首次拿到快照或快照推进：初始化游标，或在快照显示前缀已清理时跳到新的 minAfter。
  useEffect(() => {
    if (taskId === null || minAfter === null || lastSeq === null) return;
    if (cursorRef.current === null) {
      cursorRef.current = minAfter;
      setCursor(minAfter);
      if (minAfter > 0) setPrefixCleaned(true);
      void pump();
      return;
    }
    if (minAfter > cursorRef.current) {
      cursorGenRef.current += 1;
      cursorRef.current = minAfter;
      setCursor(minAfter);
      setPrefixCleaned(true);
      void pump();
      return;
    }
    if (cursorRef.current < lastSeq) void pump();
  }, [taskId, minAfter, lastSeq, pump]);

  // 在线通知、重连与页面重新可见：只触发查询，从最后连续序号追平。
  useEffect(() => {
    if (taskId === null) return;
    const trigger = () => {
      if (cursorRef.current !== null) void pump();
    };
    const off = streamBus.on(['tasks.changed', 'reconnected'], trigger);
    const onVisibility = () => {
      if (typeof document !== 'undefined' && document.visibilityState === 'visible') trigger();
    };
    const onOnline = () => trigger();
    document.addEventListener('visibilitychange', onVisibility);
    window.addEventListener('online', onOnline);
    return () => {
      off();
      document.removeEventListener('visibilitychange', onVisibility);
      window.removeEventListener('online', onOnline);
    };
  }, [taskId, pump]);

  const retry = useCallback(() => {
    if (taskId === null || cursorRef.current === null) return;
    setError(null);
    void pump();
  }, [taskId, pump]);

  return { events, ready, loading, error, prefixCleaned, cursor, retry };
}
