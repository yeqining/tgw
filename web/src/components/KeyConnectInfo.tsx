// 对外 Key 的接入方式：接口地址与常见 agent 的配置示例（规格 FR-043）。

import { Button, Descriptions, Typography } from 'antd';
import type { IssuedKey } from '../api/types';

interface Props {
  issuedKey: IssuedKey;
  /** 明文：只有刚创建时才有，之后只显示掩码。 */
  secret?: string;
}

/** 常见 agent 的配置示例。每行是一段 shell 环境变量。 */
export function agentSnippets(key: IssuedKey, secret: string): { title: string; lines: string[] }[] {
  const shown = secret || key.keyHint;
  const snippets: { title: string; lines: string[] }[] = [];
  if (key.groups.length > 0) {
    snippets.push({
      title: 'Claude Code（Anthropic Messages）',
      lines: [
        `export ANTHROPIC_BASE_URL=${key.endpoints.anthropic.baseUrl}`,
        `export ANTHROPIC_AUTH_TOKEN=${shown}`,
        `export ANTHROPIC_MODEL=${key.groups[0].modelName}`,
      ],
    });
    snippets.push({
      title: 'OpenAI 兼容的客户端（Cline、OpenCode、aider 等）',
      lines: [
        `export OPENAI_BASE_URL=${key.endpoints.openai.baseUrl}`,
        `export OPENAI_API_KEY=${shown}`,
        `# 模型名填 ${key.groups.map((g) => g.modelName).join(' 或 ')}`,
      ],
    });
  }
  return snippets;
}

export function KeyConnectInfo({ issuedKey, secret }: Props) {
  return (
    <div>
      <Descriptions
        size="small"
        column={1}
        items={[
          {
            key: 'openai',
            label: 'OpenAI Chat Completions',
            children: <code>{issuedKey.endpoints.openai.baseUrl}</code>,
          },
          {
            key: 'anthropic',
            label: 'Anthropic Messages',
            children: <code>{issuedKey.endpoints.anthropic.baseUrl}</code>,
          },
          {
            key: 'models',
            label: '可用的模型',
            children: issuedKey.groups.map((g) => g.modelName).join('、') || '（没有绑定模型）',
          },
        ]}
      />
      {agentSnippets(issuedKey, secret ?? '').map((snippet) => (
        <div key={snippet.title} style={{ marginBottom: 8 }}>
          <Typography.Text strong>{snippet.title}</Typography.Text>
          <pre
            className="mono"
            style={{ background: '#fafafa', padding: 8, margin: '4px 0 0', whiteSpace: 'pre-wrap' }}
          >
            {snippet.lines.join('\n')}
          </pre>
        </div>
      ))}
    </div>
  );
}

export function CopyButton({ text }: { text: string }) {
  return (
    <Button
      size="small"
      onClick={async () => {
        try {
          await navigator.clipboard.writeText(text);
        } catch {
          // 浏览器不支持或没有权限时，让使用者自己选中复制。
        }
      }}
    >
      复制
    </Button>
  );
}
