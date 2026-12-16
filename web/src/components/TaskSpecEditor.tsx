import { EditOutlined, ReloadOutlined } from '@ant-design/icons';
import { Alert, Button, Form, Input, Modal, Select, Space, Typography } from 'antd';
import { useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { api, errorMessage } from '../api';
import { useResource } from '../hooks/useResource';
import { FORM_MODAL_PROPS } from '../lib/formModal';
import './taskSpec.css';

interface Props {
  cwd: string;
  prompt: string;
  criteria: string;
  onClose: () => void;
  onSave: (path: string, requirement: string) => void;
}

export function TaskSpecEditor({ cwd, prompt, criteria, onClose, onSave }: Props) {
  const groups = useResource(
    () => api.listGroups({ selectable: true }),
    [],
    ['config.changed', 'runtime.changed', 'reconnected'],
  );
  const available = groups.error ? [] : (groups.data ?? []);
  const generation = useRef<AbortController>();
  const [groupId, setGroup] = useState<number>();
  const [requirement, setRequirement] = useState(prompt);
  const [constraints, setConstraints] = useState('');
  const [acceptance, setAcceptance] = useState(criteria);
  const [feedback, setFeedback] = useState('');
  const [title, setTitle] = useState(Array.from(prompt.trim().split('\n')[0]).slice(0, 32).join(''));
  const [content, setContent] = useState('');
  const [previous, setPrevious] = useState('');
  const [pending, setPending] = useState<'draft' | 'save'>();
  const [error, setError] = useState('');
  const busy = !!pending;
  const selected = available.find((g) => g.id === groupId);
  const hasDraft = !!content.trim();
  const generate = async () => {
    if (!selected || busy || !requirement.trim()) return;
    const controller = new AbortController();
    generation.current = controller;
    setPending('draft');
    setError('');
    try {
      const result = await api.draftTaskSpec(
        {
          groupId: selected.id,
          requirement,
          constraints,
          acceptance,
          draft: content,
          feedback,
        },
        controller.signal,
      );
      if (controller.signal.aborted) return;
      setPrevious(content);
      setContent(result.content);
      setFeedback('');
      if (!title.trim()) setTitle(Array.from(requirement.trim().split('\n')[0]).slice(0, 32).join(''));
    } catch (e) {
      if (controller.signal.aborted) return;
      setError(errorMessage(e));
      groups.refresh();
    } finally {
      generation.current = undefined;
      setPending(undefined);
    }
  };
  const save = async () => {
    if (busy || !hasDraft || !title.trim()) return;
    setPending('save');
    setError('');
    try {
      const saved = await api.saveTaskSpec({ cwd, title: title.trim(), content });
      onSave(saved.specPath, requirement);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setPending(undefined);
    }
  };
  return (
    <Modal
      {...FORM_MODAL_PROPS}
      open
      title="辅助编写 SPEC"
      width={980}
      centered
      styles={{ body: { maxHeight: 'calc(100dvh - 176px)', overflowY: 'auto', padding: '2px 4px' } }}
      closable={!busy}
      onCancel={onClose}
      footer={
        <>
          {error && <Alert type="error" showIcon message={error} style={{ textAlign: 'left', marginBottom: 12 }} />}
          <Space wrap>
            {pending === 'draft' ? (
              <Button onClick={() => generation.current?.abort()}>停止生成</Button>
            ) : (
              <Button onClick={onClose} disabled={busy}>
                取消
              </Button>
            )}
            <Button
              type="primary"
              onClick={save}
              loading={pending === 'save'}
              disabled={!hasDraft || !title.trim() || pending === 'draft'}
            >
              保存并使用规范
            </Button>
          </Space>
        </>
      }
    >
      <Form layout="vertical" component={false}>
        <div className="task-spec-editor">
          <section>
            <Form.Item label="Token 组" htmlFor="spec-group">
              <div className="spec-group-picker">
                <Select
                  id="spec-group"
                  showSearch
                  optionFilterProp="label"
                  placeholder="选择生成规范的模型"
                  loading={groups.loading}
                  disabled={busy || !available.length}
                  value={selected?.id}
                  onChange={setGroup}
                  options={available.map((g) => ({ value: g.id, label: g.modelName }))}
                />
                <Button icon={<ReloadOutlined />} aria-label="刷新 Token 组" onClick={groups.refresh} disabled={busy} />
              </div>
            </Form.Item>
            {groups.error ? (
              <Alert type="warning" showIcon message={groups.error} />
            ) : !groups.loading && !available.length ? (
              <Alert
                type="info"
                showIcon
                message={
                  <span>
                    暂无可用组，可直接手写，或前往{' '}
                    <Link to="/groups" target="_blank" rel="noreferrer">
                      配置 Token 组
                    </Link>{' '}
                    后刷新。
                  </span>
                }
              />
            ) : null}
            <Form.Item label="需求描述" htmlFor="spec-requirement">
              <Input.TextArea
                id="spec-requirement"
                disabled={busy}
                value={requirement}
                onChange={(e) => setRequirement(e.target.value)}
                rows={4}
                placeholder="谁在什么场景下，需要完成什么？"
              />
            </Form.Item>
            <Form.Item label="范围与约束" htmlFor="spec-constraints">
              <Input.TextArea
                id="spec-constraints"
                disabled={busy}
                value={constraints}
                onChange={(e) => setConstraints(e.target.value)}
                rows={2}
                placeholder="例如仅调整导出内容，保留原表的样式和公式"
              />
            </Form.Item>
            <Form.Item label="规格验收标准" htmlFor="spec-acceptance">
              <Input.TextArea
                id="spec-acceptance"
                disabled={busy}
                value={acceptance}
                onChange={(e) => setAcceptance(e.target.value)}
                rows={2}
                placeholder="怎样判断需求已经满足？"
              />
            </Form.Item>
            {hasDraft && (
              <Form.Item label="修订意见" htmlFor="spec-feedback">
                <Input.TextArea
                  id="spec-feedback"
                  disabled={busy}
                  value={feedback}
                  onChange={(e) => setFeedback(e.target.value)}
                  rows={2}
                  placeholder="例如补充文件不存在时的处理方式"
                />
              </Form.Item>
            )}
            <Button
              block
              icon={<EditOutlined />}
              onClick={generate}
              loading={pending === 'draft'}
              disabled={pending === 'save' || !selected || !requirement.trim()}
            >
              {hasDraft ? '按意见修订' : '生成草稿'}
            </Button>
            <div className="spec-hint">
              生成和修订会消耗所选组的额度，发送以上内容和当前草稿。不会读取项目文件或附件。
            </div>
          </section>
          <section>
            <Form.Item label="规范目录标题" htmlFor="spec-title">
              <Input
                id="spec-title"
                maxLength={48}
                disabled={busy}
                value={title}
                onChange={(e) => setTitle(e.target.value)}
                placeholder="例如 报表导出"
              />
            </Form.Item>
            <div className="spec-doc-label">
              <label htmlFor="spec-content">SPEC 正文 · Markdown</label>
              {previous && (
                <Button
                  type="link"
                  size="small"
                  disabled={busy}
                  onClick={() => {
                    setContent(previous);
                    setPrevious('');
                  }}
                >
                  撤销修订
                </Button>
              )}
            </div>
            <Input.TextArea
              id="spec-content"
              className="spec-content"
              rows={15}
              disabled={busy}
              value={content}
              onChange={(e) => setContent(e.target.value)}
              placeholder="在这里手写规范，或生成草稿后审阅、编辑。请核对范围与待确认事项，再保存到工作目录。"
            />
            <div className="spec-hint">
              将在 <Typography.Text code>{cwd}</Typography.Text> 下新建
              specs/编号-标题/spec.md。保存后返回任务配置，不会自动提交任务。
            </div>
          </section>
        </div>
      </Form>
    </Modal>
  );
}
