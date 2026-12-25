import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ApiError, api } from '../../api';
import type { ExecutionEventItem, ExecutionEventPage } from '../../api/types';
import { useExecutionEvents } from '../../hooks/useExecutionEvents';
import { executionSnapshot, T0, taskDetail } from '../../test/fixtures';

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
    this.listeners.get(name)?.(event(name, data));
  }
}

function event(name: string, data: string) {
  return { name, data };
}

function ev(seq: number, round = 1): ExecutionEventItem {
  return { seq, round, runId: null, at: T0 + seq * 1000, kind: 'run_end', summary: `事件 ${seq}` };
}

function page(seqs: number[], nextAfter: number, hasMore = false): ExecutionEventPage {
  return { items: seqs.map((s) => ev(s)), nextAfter, hasMore };
}

function Probe({
  taskId,
  minAfter,
  lastSeq,
  onStale,
}: {
  taskId: number | null;
  minAfter: number | null;
  lastSeq: number | null;
  onStale?: () => void;
}) {
  const s = useExecutionEvents(taskId, minAfter, lastSeq, onStale);
  return (
    <div>
      <span data-testid="seqs">{s.events.map((e) => e.seq).join(',')}</span>
      <span data-testid="cursor">{s.cursor ?? 'null'}</span>
      <span data-testid="flags">{`${s.ready ? 'ready' : 'waiting'}|${s.prefixCleaned ? 'cleaned' : 'clean'}|${s.error ?? ''}`}</span>
      <button onClick={s.retry}>retry</button>
    </div>
  );
}

describe('跨轮事件游标追平（T510 契约第 4 节）', () => {
  beforeEach(() => {
    vi.restoreAllMocks();
    FakeEventSource.instances = [];
    Object.defineProperty(window, 'EventSource', { value: FakeEventSource, configurable: true, writable: true });
  });

  afterEach(() => {
    Object.defineProperty(window, 'EventSource', { value: undefined, configurable: true, writable: true });
  });

  it('从快照 minAfter 分页补齐历史并按序号去重，不请求 0', async () => {
    const calls: number[] = [];
    vi.spyOn(api, 'getExecutionEvents').mockImplementation(async (_id, after = 0) => {
      calls.push(after);
      if (after === 40) return page([41, 42], 42, true);
      if (after === 42) return { items: [ev(43), ev(42)], nextAfter: 43, hasMore: false };
      return page([], after, false);
    });
    render(<Probe taskId={9} minAfter={40} lastSeq={43} />);
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('41,42,43'));
    expect(screen.getByTestId('cursor')).toHaveTextContent('43');
    expect(screen.getByTestId('flags')).toHaveTextContent('ready|cleaned|');
    expect(calls).toEqual([40, 42]);
  });

  it('收到通知从游标追平；处理中再收到通知会在结束后补拉', async () => {
    let release43: ((p: ExecutionEventPage) => void) | null = null;
    vi.spyOn(api, 'getExecutionEvents').mockImplementation((_id, after = 0) => {
      if (after === 40) return Promise.resolve(page([41], 41, false));
      if (after === 41) return Promise.resolve(page([42], 42, false));
      if (after === 42) {
        return new Promise<ExecutionEventPage>((resolve) => {
          release43 = resolve;
        });
      }
      if (after === 43) return Promise.resolve(page([44], 44, false));
      return Promise.resolve(page([], after, false));
    });
    render(<Probe taskId={9} minAfter={40} lastSeq={41} />);
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('41'));
    const source = FakeEventSource.instances[0];
    expect(source).toBeDefined();

    // 第一次通知：追到 42
    act(() => {
      source.readyState = 1;
      source.onopen?.();
      source.emit('tasks.changed', '{}');
    });
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('41,42'));

    // 第二次通知：请求 43 的响应挂起；处理中再收到一次通知，结束后必须补拉 44
    act(() => source.emit('tasks.changed', '{}'));
    await waitFor(() => expect(release43).not.toBeNull());
    act(() => source.emit('tasks.changed', '{}'));
    act(() => release43?.(page([43], 43, false)));
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('41,42,43,44'));

    // 页面重新可见/恢复在线也会从最后连续序号追平
    vi.spyOn(api, 'getExecutionEvents').mockImplementation(async (_id, after = 0) => {
      if (after === 44) return page([45], 45, false);
      return page([], after, false);
    });
    act(() => window.dispatchEvent(new Event('online')));
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('41,42,43,44,45'));
  });

  it('游标过期时重取快照，从新的 minAfter 补齐并提示前缀已清理', async () => {
    const calls: number[] = [];
    vi.spyOn(api, 'getExecutionEvents').mockImplementation(async (_id, after = 0) => {
      calls.push(after);
      if (after === 40) throw new ApiError(409, 'cursor_expired', '事件游标已过期');
      if (after === 50) return page([51, 52], 52, false);
      return page([], after, false);
    });
    const getTask = vi
      .spyOn(api, 'getTask')
      .mockResolvedValue(taskDetail({ id: 9, execution: executionSnapshot({ minAfter: 50, lastSeq: 52 }) }));
    const onStale = vi.fn();
    render(<Probe taskId={9} minAfter={40} lastSeq={42} onStale={onStale} />);
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('51,52'));
    expect(screen.getByTestId('cursor')).toHaveTextContent('52');
    expect(screen.getByTestId('flags')).toHaveTextContent('ready|cleaned|');
    expect(getTask).toHaveBeenCalledWith(9);
    expect(onStale).toHaveBeenCalled();
    expect(calls).toEqual([40, 50]);
    expect(calls).not.toContain(0);
  });

  it('失败保留已读位置并可重试；切换任务会丢弃迟到响应', async () => {
    let fail = false;
    vi.spyOn(api, 'getExecutionEvents').mockImplementation(async (id, after = 0) => {
      if (id === 9) {
        if (after === 40) return page([41, 42], 42, false);
        if (after === 42) {
          if (fail) throw new ApiError(500, 'internal', '事件读取坏了');
          return page([43], 43, false);
        }
      }
      return page([], after, false);
    });
    const { rerender } = render(<Probe taskId={9} minAfter={40} lastSeq={42} />);
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('41,42'));

    // 通知触发失败：已读位置与已合入事件保留
    fail = true;
    const source = FakeEventSource.instances[0];
    act(() => source.emit('tasks.changed', '{}'));
    await waitFor(() => expect(screen.getByTestId('flags')).toHaveTextContent('ready|cleaned|事件读取坏了'));
    expect(screen.getByTestId('seqs')).toHaveTextContent('41,42');
    expect(screen.getByTestId('cursor')).toHaveTextContent('42');

    // 重试后从 42 继续
    fail = false;
    fireEvent.click(screen.getByRole('button', { name: 'retry' }));
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('41,42,43'));
    expect(screen.getByTestId('flags')).toHaveTextContent('ready|cleaned|');

    // 切换任务：旧任务的迟到响应不能覆盖新任务的事件
    let releaseOld: ((p: ExecutionEventPage) => void) | null = null;
    vi.spyOn(api, 'getExecutionEvents').mockImplementation((id, after = 0) => {
      if (id === 1) {
        return new Promise<ExecutionEventPage>((resolve) => {
          releaseOld = resolve;
        });
      }
      if (id === 2 && after === 0) return Promise.resolve(page([10, 11], 11, false));
      return Promise.resolve(page([], after, false));
    });
    rerender(<Probe taskId={1} minAfter={0} lastSeq={1} />);
    await waitFor(() => expect(releaseOld).not.toBeNull());
    rerender(<Probe taskId={2} minAfter={0} lastSeq={11} />);
    await waitFor(() => expect(screen.getByTestId('seqs')).toHaveTextContent('10,11'));
    act(() => releaseOld?.(page([1, 2], 2, false)));
    await waitFor(() => expect(screen.getByTestId('cursor')).toHaveTextContent('11'));
    expect(screen.getByTestId('seqs')).toHaveTextContent('10,11');
  });
});
