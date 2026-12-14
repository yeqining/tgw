// 实时变更（契约第 11 节）：订阅 GET /api/stream（SSE），收到事件后通知订阅者重新拉取数据。
//
// 整个应用共用一条连接：第一个订阅者打开 EventSource，最后一个退订时关闭。
// 网关重启或网络断开后浏览器会自动重连；连接被服务端关闭时由这里重新打开。
// 每次重新连上都会发出一个合成的 reconnected 信号，让订阅者补拉断线期间错过的变化。

import { useEffect, useRef, useSyncExternalStore } from 'react';
import type { StreamEventName } from './types';

/** reconnected 不是后端事件，是重连成功后由这里发出的信号。 */
export type StreamSignal = StreamEventName | 'reconnected';

export type StreamListener = (event: StreamSignal, data: unknown) => void;

export type StreamStatus = 'idle' | 'connecting' | 'open' | 'reconnecting';

const EVENT_NAMES: StreamEventName[] = [
  'runtime.changed',
  'calls.changed',
  'thresholds.changed',
  'config.changed',
  'tasks.changed',
  'projects.changed',
  'system.changed',
  'rag.changed',
  'ping',
];

/** 除 ping 以外的全部信号：默认情况下数据在任一变化后重新拉取。 */
export const ALL_SIGNALS: StreamSignal[] = [...EVENT_NAMES.filter((name) => name !== 'ping'), 'reconnected'];

function parseData(raw: unknown): unknown {
  if (typeof raw !== 'string' || raw === '') return undefined;
  try {
    return JSON.parse(raw);
  } catch {
    return raw;
  }
}

class StreamBus {
  private source: EventSource | null = null;
  private listeners = new Map<StreamSignal, Set<StreamListener>>();
  private statusListeners = new Set<() => void>();
  private status: StreamStatus = 'idle';
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private connectedBefore = false;
  private readonly url: string;

  constructor(url = '/api/stream') {
    this.url = url;
  }

  getStatus = (): StreamStatus => this.status;

  private setStatus(next: StreamStatus) {
    if (this.status === next) return;
    this.status = next;
    for (const fn of this.statusListeners) fn();
  }

  /** 订阅连接状态（给顶部状态条用）。写成箭头函数属性：useSyncExternalStore 会不经绑定直接调用它。 */
  subscribeStatus = (fn: () => void): (() => void) => {
    this.statusListeners.add(fn);
    return () => {
      this.statusListeners.delete(fn);
    };
  };

  /** 订阅若干信号；返回退订函数。 */
  on(signals: readonly StreamSignal[], listener: StreamListener): () => void {
    for (const signal of signals) {
      const set = this.listeners.get(signal) ?? new Set<StreamListener>();
      set.add(listener);
      this.listeners.set(signal, set);
    }
    this.open();
    let done = false;
    return () => {
      if (done) return;
      done = true;
      for (const signal of signals) {
        const set = this.listeners.get(signal);
        set?.delete(listener);
        if (set && set.size === 0) this.listeners.delete(signal);
      }
      // 没有订阅者时关掉连接，页面关掉后不留悬挂的长连接。
      if (this.listeners.size === 0) this.close();
    };
  }

  private dispatch(signal: StreamSignal, data: unknown) {
    const set = this.listeners.get(signal);
    if (!set) return;
    for (const listener of [...set]) listener(signal, data);
  }

  private open() {
    if (this.source || this.reconnectTimer) return;
    if (typeof EventSource === 'undefined') return; // 测试环境没有 EventSource 时静默跳过
    this.setStatus('connecting');
    const source = new EventSource(this.url);
    this.source = source;

    source.onopen = () => {
      this.setStatus('open');
      if (this.connectedBefore) this.dispatch('reconnected', undefined);
      this.connectedBefore = true;
    };
    source.onerror = () => {
      // 网络断开时浏览器会按 retry 自动重连（readyState 为 CONNECTING）；
      // 连接被关闭（CLOSED，例如网关返回了非 200）时需要自己重新打开。
      if (this.source !== source) return;
      this.setStatus('reconnecting');
      if (source.readyState === EventSource.CLOSED) {
        this.teardown();
        this.reconnectTimer = setTimeout(() => {
          this.reconnectTimer = null;
          this.open();
        }, 2000);
      }
    };
    for (const name of EVENT_NAMES) {
      source.addEventListener(name, (event) => {
        this.dispatch(name, parseData((event as MessageEvent).data));
      });
    }
  }

  private teardown() {
    this.source?.close();
    this.source = null;
  }

  private close() {
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    this.teardown();
    this.connectedBefore = false;
    this.setStatus('idle');
  }
}

export const streamBus = new StreamBus();

/** 在组件里订阅信号；组件卸载时自动退订。signals 应是常量或 useMemo 过的数组。 */
export function useStream(signals: readonly StreamSignal[], listener: StreamListener): void {
  const listenerRef = useRef(listener);
  listenerRef.current = listener;
  // 只在信号集合变化时重新订阅；监听函数始终取最新的一份。
  const key = signals.join('|');
  useEffect(() => streamBus.on(signals, (event, data) => listenerRef.current(event, data)), [key]);
}

/** 事件流的连接状态（给顶部状态条用）。 */
export function useStreamStatus(): StreamStatus {
  return useSyncExternalStore(streamBus.subscribeStatus, streamBus.getStatus);
}
