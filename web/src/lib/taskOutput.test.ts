import { describe, expect, it } from 'vitest';
import { parseTaskOutput } from './taskOutput';

describe('任务输出解析', () => {
  it('提取 Codex 消息、命令和错误并保留混合日志', () => {
    const raw = [
      '{"type":"thread.started","thread_id":"private"}',
      '开始处理',
      '{"type":"item.completed","item":{"type":"command_execution","command":"go test","aggregated_output":"ok","exit_code":0}}',
      '{"type":"item.completed","item":{"type":"agent_message","text":"已完成测试"}}',
      '{"type":"turn.completed","usage":{"input_tokens":42}}',
    ].join('\n');
    const result = parseTaskOutput(raw);
    expect(result.latest).toEqual({ kind: 'message', text: '已完成测试' });
    expect(result.entries).toEqual([
      { kind: 'log', text: '开始处理' },
      { kind: 'tool', text: 'go test\nok' },
    ]);
    expect(parseTaskOutput(raw + '\n{"type":"turn.failed","error":{"message":"请求中断"}}').latest).toEqual({
      kind: 'error',
      text: '请求中断',
    });
  });
  it('只保留一次最终回复，截断行、未知事件和空输出仍可处理', () => {
    const text =
      '{"type":"assistant","message":{"content":[{"type":"text","text":"完成"}]}}\n{"type":"result","result":"完成"}';
    expect(parseTaskOutput(text).entries).toHaveLength(0);
    expect(parseTaskOutput('  plain\n{broken').latest?.text).toBe('  plain\n{broken');
    expect(parseTaskOutput('{"custom":42}').latest?.text).toBe('{"custom":42}');
    expect(parseTaskOutput('').latest).toBeUndefined();
  });
});
