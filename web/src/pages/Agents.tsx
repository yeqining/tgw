// agent 配置页（规格 FR-133）：扫描本机、登记、启用与停用、启动参数、两档配置（主配置与子 agent 配置）。
// 实时刷新：agent 的任何改动都会推送 config.changed（type = "agent"），useResource 收到后重新拉取。

import { Alert, Button, Card, Space, Table, Tag, Typography } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { api, isRegistered } from '../api';
import type { AgentFound, AgentProfile, AgentScanResult } from '../api/types';
import { AgentCard, SELF_TEST_LABEL, type TierName } from '../components/AgentCard';
import { EnableAgentDialog, ParamsDialog, TierDialog } from '../components/AgentDialogs';
import { useCollection } from '../components/CollectionTools';
import { PageTitle } from '../components/PageTitle';
import { useAction } from '../hooks/useAction';
import { useResource } from '../hooks/useResource';
import { errorMessage } from '../api/client';

export default function Agents() {
  const { run, busy } = useAction();
  const agents = useResource(() => api.list());
  const groups = useResource(() => api.listGroups(), []);
  const [scan, setScan] = useState<{ result: AgentScanResult; at: number } | null>(null);
  const [scanning, setScanning] = useState(false);
  const [scanError, setScanError] = useState<string | null>(null);

  const [enabling, setEnabling] = useState<AgentProfile | null>(null);
  const [tierTarget, setTierTarget] = useState<{ agent: AgentProfile; tier: TierName } | null>(null);
  const [paramsTarget, setParamsTarget] = useState<AgentProfile | null>(null);

  const groupList = groups.data ?? [];
  const list = agents.data ?? [];
  const filtered = useCollection(
    list,
    '搜索 agent、路径或模型',
    (a) => [a.name, a.kind, a.exePath, a.main?.modelName ?? '', a.subagent?.modelName ?? ''],
    <span>已启用 {list.filter((a) => a.enabled).length} 台</span>,
  );

  const doScan = async () => {
    setScanning(true);
    setScanError(null);
    try {
      const result = await api.scan();
      setScan({ result, at: Date.now() });
    } catch (err) {
      setScanError(errorMessage(err));
    } finally {
      setScanning(false);
    }
  };

  const register = (found: AgentFound) =>
    run(async () => {
      await api.create({ kind: found.kind, name: found.name, exePath: found.exePath, version: found.version });
      agents.refresh();
    }, '已登记');
  const registerManaged = () =>
    run(async () => {
      // 受管种类的可执行路径与版本由 TGW 从发行包读取，请求体不带路径、命令模板或子组。
      await api.create({ kind: 'openworker', name: 'OpenWorker' });
      agents.refresh();
    }, '已登记受管引擎');

  // 写操作成功后立刻重新拉取列表，不等 config.changed 推送（规格 FR-134：5 秒内可见，收到即拉取）。
  const stop = (agent: AgentProfile) =>
    run(async () => {
      await api.disable(agent.id);
      agents.refresh();
    }, '已停用');
  const remove = (agent: AgentProfile) =>
    run(async () => {
      await api.delete(agent.id);
      agents.refresh();
    }, '已删除');
  const clearSubagent = (agent: AgentProfile) =>
    run(async () => {
      await api.clearSubagent(agent.id);
      agents.refresh();
    }, '已清除子 agent 配置');

  const columns: ColumnsType<AgentFound> = [
    {
      title: '名称',
      dataIndex: 'name',
      key: 'name',
      render: (_, row) => (
        <Space size={6}>
          <Typography.Text strong>{row.name}</Typography.Text>
          {isRegistered(row, list) ? <Tag color="blue">已登记</Tag> : null}
        </Space>
      ),
    },
    { title: '版本', dataIndex: 'version', key: 'version', width: 120 },
    {
      title: '可执行文件',
      dataIndex: 'exePath',
      key: 'exePath',
      render: (_, row) => (
        <Typography.Text className="mono" style={{ fontSize: 12 }}>
          {row.exePath}
        </Typography.Text>
      ),
    },
    {
      title: '操作',
      key: 'actions',
      width: 100,
      render: (_, row) =>
        isRegistered(row, list) ? null : (
          <Button type="link" size="small" onClick={() => register(row)}>
            登记
          </Button>
        ),
    },
  ];

  return (
    <div>
      <PageTitle
        title="agent"
        hint="TGW 把任务交给本机的 coding agent 执行。扫描到之后登记、启用，任务就能指派给它。"
        extra={
          <Button type="primary" loading={scanning} onClick={doScan}>
            {scanning ? '扫描中' : '扫描本机'}
          </Button>
        }
      />

      {agents.error && <Typography.Text type="danger">无法读取 agent：{agents.error}</Typography.Text>}

      {filtered.tools}
      {groups.error && (
        <Alert
          type="error"
          message="无法读取 Token组"
          description={groups.error}
          action={<Button onClick={groups.refresh}>重试</Button>}
        />
      )}
      {groups.data && groupList.length === 0 && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 16 }}
          message="还没有 Token组，agent 暂时不能启用"
          description="启用 agent 时要为它选定主配置使用的 token group。先到「Token组」页建一个。"
          action={<Link to="/groups">前往 Token组</Link>}
        />
      )}

      <Space direction="vertical" size={12} style={{ width: '100%' }}>
        {list.length === 0 && !agents.loading && !agents.error ? (
          <Card size="small">
            <Typography.Text type="secondary">还没有登记 agent。点右上角的「扫描本机」开始。</Typography.Text>
          </Card>
        ) : !filtered.matches.length ? (
          filtered.empty
        ) : (
          filtered.matches.map((a) => (
            <AgentCard
              key={a.id}
              agent={a}
              canEnable={groupList.length > 0}
              busy={false}
              onChange={agents.refresh}
              onEnable={setEnabling}
              onStop={stop}
              onDelete={remove}
              onParams={setParamsTarget}
              onTier={(agent, tier) => setTierTarget({ agent, tier })}
              onClearSubagent={clearSubagent}
            />
          ))
        )}
      </Space>

      {scanError && <Alert type="error" showIcon style={{ marginTop: 16 }} message={scanError} />}

      {scan && (
        <Card
          size="small"
          title="扫描结果"
          extra={<Typography.Text type="secondary">只列出通过了最小调用验证的候选</Typography.Text>}
          style={{ marginTop: 16 }}
        >
          <Table<AgentFound>
            scroll={{ x: 660 }}
            rowKey={(row) => `${row.kind}:${row.exePath}`}
            columns={columns}
            dataSource={scan.result.found}
            pagination={false}
            size="small"
            locale={{
              emptyText: (
                <Typography.Text type="secondary">
                  这个范围里没有找到能运行的 agent。可以在设置里把安装目录加进扫描路径。
                </Typography.Text>
              ),
            }}
          />
        </Card>
      )}

      {scan && 'managed' in scan.result && (
        <Card size="small" title="受管引擎（OpenWorker）" style={{ marginTop: 16 }}>
          {scan.result.managed ? (
            (() => {
              const m = scan.result.managed!;
              const st = SELF_TEST_LABEL[m.selfTest] ?? { label: m.selfTest, color: 'default' };
              const registeredManaged = list.find((a) => a.kind === 'openworker');
              return (
                <Space direction="vertical" size={8} style={{ width: '100%' }}>
                  <Space size={8} wrap>
                    <Tag color={st.color}>{st.label}</Tag>
                    <span>版本：{m.version || '—'}</span>
                    <span>受管协议：第 {m.protocol} 版</span>
                    <span>能力：{m.capabilities?.length ? m.capabilities.join('、') : '—'}</span>
                  </Space>
                  {m.selfTest !== 'ok' && (
                    <Alert
                      type="error"
                      showIcon
                      message={`受管引擎自检未通过：${st.label}`}
                      description={
                        <>
                          {m.reason || '受管引擎当前不可用。'}
                          <div>
                            修复：请确认同一发行包里的 tgw-openworker、openworker-harness 与 openworker-manifest.json
                            完整且版本一致，重新部署后点击「重新扫描」。
                          </div>
                        </>
                      }
                      action={
                        <Button size="small" loading={scanning} onClick={doScan}>
                          重新扫描
                        </Button>
                      }
                    />
                  )}
                  {registeredManaged ? (
                    <Typography.Text type="secondary">
                      已登记为 #{registeredManaged.id}（{registeredManaged.name}
                      ），可直接在上方卡片管理已有记录，不需要重复登记。
                    </Typography.Text>
                  ) : (
                    <Space size={8} wrap>
                      <Button
                        size="small"
                        type="primary"
                        loading={busy}
                        disabled={m.selfTest !== 'ok'}
                        onClick={() => registerManaged()}
                      >
                        登记受管引擎
                      </Button>
                      {m.selfTest !== 'ok' && (
                        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                          引擎自检通过后才能登记与启用。
                        </Typography.Text>
                      )}
                    </Space>
                  )}
                </Space>
              );
            })()
          ) : (
            <Alert
              type="warning"
              showIcon
              message="未随包提供受管引擎"
              description="当前目录没有找到随包引擎的发行文件（openworker-manifest.json、tgw-openworker、openworker-harness）。修复：使用完整发行包，或运行 scripts/build.ps1 重新构建并重启 TGW 后点击「重新扫描」；未安装时仍可使用旧 agent。"
              action={
                <Button size="small" loading={scanning} onClick={doScan}>
                  重新扫描
                </Button>
              }
            />
          )}
        </Card>
      )}

      {enabling && (
        <EnableAgentDialog
          agent={enabling}
          groups={groupList}
          onClose={() => setEnabling(null)}
          onDone={agents.refresh}
        />
      )}
      {tierTarget && (
        <TierDialog
          agent={tierTarget.agent}
          tier={tierTarget.tier}
          groups={groupList}
          onClose={() => setTierTarget(null)}
          onSaved={agents.refresh}
        />
      )}
      {paramsTarget && (
        <ParamsDialog agent={paramsTarget} onClose={() => setParamsTarget(null)} onSaved={agents.refresh} />
      )}
    </div>
  );
}
