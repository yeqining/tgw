// 仅解释看板已有的脱敏输出。事件里的成功或失败只描述本次输出，不推导任务状态。
type RecordValue = Record<string, unknown>;
export interface OutputEntry {
  kind: 'result' | 'error' | 'message' | 'tool' | 'log' | 'other';
  text: string;
  status?: number;
  duration?: number;
  turns?: number;
}

function record(value: unknown): RecordValue {
  return typeof value === 'object' && value !== null ? (value as RecordValue) : {};
}
function str(value: unknown) {
  return typeof value === 'string' ? value.trim() : '';
}
function message(value: unknown) {
  return str(value) || str(record(value).message);
}

function claudeBlocks(content: unknown): OutputEntry[] {
  if (typeof content === 'string') return [{ kind: 'message', text: content }];
  if (!Array.isArray(content)) return [];
  const blocks: OutputEntry[] = [];
  for (const raw of content) {
    const block = record(raw);
    if (block.type === 'text' && str(block.text)) blocks.push({ kind: 'message', text: str(block.text) });
    if (block.type === 'tool_use') {
      const input = record(block.input);
      blocks.push({
        kind: 'tool',
        text: [str(block.name), str(input.description) || str(input.file_path) || str(input.command)]
          .filter(Boolean)
          .join(' · '),
      });
    }
    if (block.type === 'tool_result') {
      const text = Array.isArray(block.content)
        ? block.content
            .map((v) => str(record(v).text))
            .filter(Boolean)
            .join('\n')
        : str(block.content);
      if (text) blocks.push({ kind: block.is_error ? 'error' : 'tool', text });
    }
  }
  return blocks;
}

function readEvent(event: RecordValue, line: string): OutputEntry[] {
  const status = Number(event.api_error_status);
  switch (event.type) {
    case 'result': {
      const failed =
        event.is_error === true ||
        status >= 400 ||
        str(event.subtype).startsWith('error') ||
        event.terminal_reason === 'api_error';
      const errors = Array.isArray(event.errors) ? event.errors.map(message).filter(Boolean).join('\n') : '';
      const text = str(event.result) || message(event.error) || errors || str(event.api_error_type);
      if (!text && !failed) return [];
      return [
        {
          kind: failed ? 'error' : 'result',
          text: text || '本次执行返回错误，详情见原始输出。',
          status: status >= 400 ? status : undefined,
          duration: typeof event.duration_ms === 'number' ? event.duration_ms : undefined,
          turns: typeof event.num_turns === 'number' ? event.num_turns : undefined,
        },
      ];
    }
    case 'assistant':
    case 'user': {
      const blocks = claudeBlocks(record(event.message).content);
      if (event.error)
        return [
          { kind: 'error', text: blocks.map((b) => b.text).join('\n') || message(event.error) || '模型请求失败' },
        ];
      return blocks;
    }
    case 'error':
    case 'turn.failed':
      return [
        { kind: 'error', text: message(event.error) || message(event.message) || '本轮执行失败，详情见原始输出。' },
      ];
    case 'item.completed': {
      const item = record(event.item);
      if (item.type === 'agent_message') return [{ kind: 'message', text: str(item.text) }];
      if (item.type === 'error')
        return [{ kind: 'error', text: message(item.message) || message(item.error) || '执行出错' }];
      if (item.type === 'command_execution') {
        const failed = item.status === 'failed' || (typeof item.exit_code === 'number' && item.exit_code !== 0);
        return [
          {
            kind: failed ? 'error' : 'tool',
            text: [str(item.command), str(item.aggregated_output)].filter(Boolean).join('\n'),
          },
        ];
      }
      if (item.type === 'file_change' && Array.isArray(item.changes)) {
        return [{ kind: 'tool', text: '文件变更 · ' + item.changes.map((v) => str(record(v).path)).join('、') }];
      }
      if (item.type === 'reasoning') return [];
      break;
    }
    case 'system':
      if (event.subtype === 'init') return [];
      if (message(event.message)) return [{ kind: 'log', text: message(event.message) }];
      break;
    case 'thread.started':
    case 'turn.started':
    case 'turn.completed':
    case 'item.started':
    case 'stream_event':
    case 'rate_limit_event':
      return [];
  }
  return [{ kind: 'other', text: line }];
}

export function parseTaskOutput(raw: string) {
  const entries: OutputEntry[] = [];
  for (const line of raw.split(/\r?\n/)) {
    const trimmed = line.trim();
    if (trimmed.startsWith('{')) {
      try {
        const event = record(JSON.parse(trimmed));
        for (const entry of readEvent(event, line)) {
          if (!entry.text) continue;
          const last = entries.at(-1);
          if (
            last?.text === entry.text &&
            (last.kind === 'message' || last.kind === 'error') &&
            (entry.kind === 'result' || entry.kind === 'error')
          )
            entries.pop();
          entries.push(entry);
        }
        continue;
      } catch {
        // 交错输出或截断的 JSON 行与日志一样保留。
      }
    }
    const last = entries.at(-1);
    if (last?.kind === 'log') last.text += '\n' + line;
    else if (trimmed) entries.push({ kind: 'log', text: line });
  }
  // 将最近的明确结果置顶。Codex 成功时通常只有最后一条 agent_message。
  let index = entries.length - 1;
  for (let i = index; i >= 0; i--) {
    const kind = entries[i].kind;
    if (kind === 'result' || kind === 'error' || kind === 'message') {
      index = i;
      break;
    }
  }
  const [latest] = entries.splice(index, 1);
  return { latest, entries };
}
