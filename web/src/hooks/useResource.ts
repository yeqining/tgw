// 数据获取：挂载时拉取，收到实时事件或调用 refresh 时重新拉取。
// 重新拉取期间保留旧数据，页面不会闪烁；只有第一次加载才显示「加载中」。

import { useCallback, useEffect, useRef, useState } from 'react';
import { errorMessage } from '../api/client';
import { ALL_SIGNALS, useStream } from '../api/stream';
import type { StreamSignal } from '../api/stream';

export interface Resource<T> {
  /** 最近一次成功拉取的数据；还没有成功过时为 null。 */
  data: T | null;
  /** 最近一次拉取的错误信息；成功后清空。 */
  error: string | null;
  /** 是否正在第一次加载（还没有任何数据）。 */
  loading: boolean;
  /** 手动触发重新拉取。 */
  refresh: () => void;
  /** 直接替换当前数据（写操作成功后立刻反映，不必等下一次拉取）。 */
  setData: (next: T | null) => void;
}

/**
 * @param loader 拉取函数；只在 deps 变化或收到刷新信号时调用。
 * @param deps 决定何时重新拉取的依赖（例如时间范围）。
 * @param signals 订阅哪些实时信号；默认订阅全部，任一变化都会重新拉取。
 * @param refreshEveryMs 定时重新拉取的间隔；用于「相对当前时刻」的数据，例如滑动窗口的已用量。
 */
export function useResource<T>(
  loader: () => Promise<T>,
  deps: readonly unknown[] = [],
  signals: readonly StreamSignal[] = ALL_SIGNALS,
  refreshEveryMs?: number,
): Resource<T> {
  const [data, setDataState] = useState<T | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loaded, setLoaded] = useState(false);
  const [tick, setTick] = useState(0);
  const loaderRef = useRef(loader);
  loaderRef.current = loader;

  useEffect(() => {
    let cancelled = false;
    loaderRef.current().then(
      (next) => {
        if (cancelled) return;
        setDataState(next);
        setError(null);
        setLoaded(true);
      },
      (err: unknown) => {
        if (cancelled) return;
        setError(errorMessage(err));
        setLoaded(true);
      },
    );
    return () => {
      cancelled = true;
    };
    // eslint 规则 react-hooks/exhaustive-deps 未启用；deps 由调用方显式给出。
  }, [...deps, tick]);

  const refresh = useCallback(() => setTick((t) => t + 1), []);
  useStream(signals, refresh);

  useEffect(() => {
    if (!refreshEveryMs) return;
    const timer = setInterval(refresh, refreshEveryMs);
    return () => clearInterval(timer);
  }, [refresh, refreshEveryMs]);

  return {
    data,
    error,
    loading: !loaded,
    refresh,
    setData: (next) => {
      setDataState(next);
      setLoaded(true);
    },
  };
}
