import { act, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { useState } from 'react';
import { ALL_SIGNALS, streamBus, useStream, useStreamStatus } from '../stream';
import type { StreamSignal } from '../stream';

/** 假的 EventSource：记录连接的打开与关闭，并让测试手动触发事件。 */
class FakeEventSource {
  static instances: FakeEventSource[] = [];
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 2;
  readyState = 0;
  onopen: (() => void) | null = null;
  onerror: (() => void) | null = null;
  closed = false;
  private listeners = new Map<string, (event: { data: string }) => void>();

  readonly url: string;

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  addEventListener(name: string, listener: (event: { data: string }) => void) {
    this.listeners.set(name, listener);
  }

  close() {
    this.closed = true;
    this.readyState = 2;
  }

  emit(name: string, data: string) {
    this.listeners.get(name)?.({ data });
  }
}

function Probe({ signals = ['calls.changed'] }: { signals?: StreamSignal[] }) {
  const status = useStreamStatus();
  const [received, setReceived] = useState<string[]>([]);
  useStream(signals, (signal) => setReceived((prev) => [...prev, signal]));
  return (
    <>
      <span data-testid="status">{status}</span>
      <span data-testid="received">{received.join(',')}</span>
    </>
  );
}

describe('实时变更的事件流', () => {
  beforeEach(() => {
    FakeEventSource.instances = [];
    Object.defineProperty(window, 'EventSource', { value: FakeEventSource, configurable: true, writable: true });
  });

  afterEach(() => {
    Object.defineProperty(window, 'EventSource', { value: undefined, configurable: true, writable: true });
  });

  it('订阅后打开连接：连接中 → 已连接；收到事件后通知订阅者', async () => {
    render(<Probe />);

    expect(screen.getByTestId('status')).toHaveTextContent('connecting');
    expect(FakeEventSource.instances).toHaveLength(1);
    expect(FakeEventSource.instances[0].url).toBe('/api/stream');

    act(() => FakeEventSource.instances[0].onopen?.());
    expect(screen.getByTestId('status')).toHaveTextContent('open');

    act(() => FakeEventSource.instances[0].emit('calls.changed', '{}'));
    act(() => FakeEventSource.instances[0].emit('runtime.changed', '{"upstreamIds":[1]}'));
    // 只订阅了 calls.changed，别的事件不会被转交。
    expect(screen.getByTestId('received')).toHaveTextContent(/^calls\.changed$/);
  });

  it('整个应用共用一条连接，最后一个订阅者退订时关闭', () => {
    const first = render(<Probe />);
    const second = render(<Probe />);
    expect(FakeEventSource.instances).toHaveLength(1);

    first.unmount();
    expect(FakeEventSource.instances[0].closed).toBe(false);
    second.unmount();
    expect(FakeEventSource.instances[0].closed).toBe(true);
  });

  it('连接被服务端关闭时自动重连，重连成功后发出 reconnected 让页面补拉数据', async () => {
    vi.useFakeTimers();
    try {
      render(<Probe signals={['calls.changed', 'reconnected']} />);
      const first = FakeEventSource.instances[0];
      act(() => first.onopen?.());

      // 服务端关闭连接：readyState 为 CLOSED，需要自己重新打开。
      first.readyState = 2;
      act(() => first.onerror?.());
      expect(screen.getByTestId('status')).toHaveTextContent('reconnecting');
      expect(FakeEventSource.instances).toHaveLength(1);

      await act(async () => {
        vi.advanceTimersByTime(2_100);
      });
      expect(FakeEventSource.instances).toHaveLength(2);

      act(() => FakeEventSource.instances[1].onopen?.());
      expect(screen.getByTestId('status')).toHaveTextContent('open');
      expect(screen.getByTestId('received')).toHaveTextContent('reconnected');
    } finally {
      vi.useRealTimers();
    }
  });

  it('浏览器自己重连期间（readyState 仍为 CONNECTING）显示重连中，不另开连接', () => {
    render(<Probe />);
    const source = FakeEventSource.instances[0];
    source.readyState = 0;
    act(() => source.onerror?.());
    expect(screen.getByTestId('status')).toHaveTextContent('reconnecting');
    expect(FakeEventSource.instances).toHaveLength(1);
    // 同一个总线在全部订阅者退订后回到未连接状态，下一次订阅会重新打开连接。
    expect(streamBus.getStatus()).toBe('reconnecting');
  });

  it('订阅 tasks.changed 时能收到任务变更推送，且 ALL_SIGNALS 包含它', () => {
    expect(ALL_SIGNALS).toContain('tasks.changed');
    expect(ALL_SIGNALS).toContain('projects.changed');
    expect(ALL_SIGNALS).toContain('system.changed');
    const payloads: unknown[] = [];
    const off = streamBus.on(['tasks.changed', 'projects.changed', 'system.changed'], (sig, data) =>
      payloads.push({ sig, data }),
    );
    try {
      act(() => FakeEventSource.instances[0].emit('tasks.changed', '{"taskIds":[7,8]}'));
      act(() => FakeEventSource.instances[0].emit('projects.changed', '{}'));
      act(() => FakeEventSource.instances[0].emit('system.changed', '{}'));
      expect(payloads).toEqual([
        { sig: 'tasks.changed', data: { taskIds: [7, 8] } },
        { sig: 'projects.changed', data: {} },
        { sig: 'system.changed', data: {} },
      ]);
    } finally {
      off();
    }
  });
});
