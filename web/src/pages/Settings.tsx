// 系统设置：健康判定的全局默认值、调度、巡检、时区、保留期、监听地址与端口
//（规格 FR-047、FR-048、FR-057、FR-060、FR-135、FR-136），以及原「系统配置」页的
// 目录、缓存与全局知识库（FR-237 起合并到本页，实现在 SystemConfig.tsx）。
//
// 时长类的字段在界面上按便于阅读的单位显示（健康/巡检用秒、调度重试与低优等待用分钟、
// 等待额度上限用小时），保存时换算成毫秒；后端只认毫秒。

import {
  Alert,
  App,
  Button,
  Card,
  Col,
  Divider,
  Form,
  Input,
  InputNumber,
  Popconfirm,
  Row,
  Space,
  Switch,
  Typography,
} from 'antd';
import type { FormInstance } from 'antd';
import { useState } from 'react';
import { api, DEFAULT_PROMPT_TEMPLATE, DEFAULT_SCHEDULE_SETTINGS, errorMessage } from '../api';
import type { HealthSettings, ScheduleSettings, Settings, SettingsView } from '../api/types';
import { PageTitle } from '../components/PageTitle';
import { TimeZoneSelect } from '../components/TimeZoneSelect';
import { useResource } from '../hooks/useResource';
import { isDesktopShell } from '../desktop';
import SystemConfig from './SystemConfig';

/** 规格里的初始默认值（contracts/dashboard-api.md 第 10 节）。 */
export const DEFAULT_SETTINGS: Settings = {
  listen: { address: '127.0.0.1', port: 8787 },
  health: {
    failureThreshold: 3,
    cooldownBaseMs: 30_000,
    cooldownMaxMs: 600_000,
    cooldownJitterMs: 5_000,
    backoffDefaultMs: 60_000,
    backoffStreakToEject: 5,
    maxAttemptsPerCall: 3,
    timeBudgetMs: 180_000,
    connectTimeoutMs: 10_000,
    streamFirstByteTimeoutMs: 60_000,
    streamIdleTimeoutMs: 300_000,
    nonStreamTotalTimeoutMs: 300_000,
    recoverySuccessesRequired: 5,
    recoverySharePercent: 20,
  },
  probe: { enabled: false, intervalMs: 300_000 },
  timezone: 'Asia/Shanghai',
  logRetentionDays: 30,
  schedule: DEFAULT_SCHEDULE_SETTINGS,
};

/** 与后端的判定一致：只有这些算本机回环地址。 */
const LOOPBACK = new Set(['127.0.0.1', '::1', 'localhost', '0:0:0:0:0:0:0:1']);

const isLoopback = (address: string) => LOOPBACK.has(address.trim().toLowerCase());

const ADDRESS_SUGGESTIONS = [
  { address: '127.0.0.1', label: '仅本机（推荐）' },
  { address: '0.0.0.0', label: '所有网卡' },
];

interface HealthForm {
  failureThreshold: number;
  cooldownBase: number;
  cooldownMax: number;
  cooldownJitter: number;
  backoffDefault: number;
  backoffStreakToEject: number;
  maxAttemptsPerCall: number;
  timeBudget: number;
  connectTimeout: number;
  streamFirstByteTimeout: number;
  streamIdleTimeout: number;
  nonStreamTotalTimeout: number;
  recoverySuccessesRequired: number;
  recoverySharePercent: number;
}

interface ScheduleForm {
  maxConcurrent: number;
  /** 重试间隔，分钟。 */
  retryInterval: number;
  /** 等待额度上限，小时。 */
  quotaWaitMax: number;
  /** 低优先级最长等待，分钟（0 表示关闭公平性提升）。 */
  lowMaxWait: number;
  workdirExclusive: boolean;
  promptTemplate: string;
  /** 扫描范围，每行一个目录。 */
  scanPathsText: string;
}

interface FormValues {
  listenAddress: string;
  listenPort: number;
  health: HealthForm;
  schedule: ScheduleForm;
  probeEnabled: boolean;
  /** 巡检间隔，秒。 */
  probeInterval: number;
  timezone: string;
  logRetentionDays: number;
}

const MINUTE_MS = 60_000;
const HOUR_MS = 3_600_000;
const toSeconds = (ms: number) => ms / 1000;
const toMillis = (seconds: number) => Math.round(seconds * 1000);
const toMinutes = (ms: number) => ms / MINUTE_MS;
const minutesToMs = (minutes: number) => Math.round(minutes * MINUTE_MS);
const toHours = (ms: number) => ms / HOUR_MS;
const hoursToMs = (hours: number) => Math.round(hours * HOUR_MS);

function toForm(s: Settings): FormValues {
  const sched = s.schedule ?? DEFAULT_SCHEDULE_SETTINGS;
  return {
    listenAddress: s.listen.address,
    listenPort: s.listen.port,
    health: {
      failureThreshold: s.health.failureThreshold,
      cooldownBase: toSeconds(s.health.cooldownBaseMs),
      cooldownMax: toSeconds(s.health.cooldownMaxMs),
      cooldownJitter: toSeconds(s.health.cooldownJitterMs),
      backoffDefault: toSeconds(s.health.backoffDefaultMs),
      backoffStreakToEject: s.health.backoffStreakToEject,
      maxAttemptsPerCall: s.health.maxAttemptsPerCall,
      timeBudget: toSeconds(s.health.timeBudgetMs),
      connectTimeout: toSeconds(s.health.connectTimeoutMs),
      streamFirstByteTimeout: toSeconds(s.health.streamFirstByteTimeoutMs),
      streamIdleTimeout: toSeconds(s.health.streamIdleTimeoutMs),
      nonStreamTotalTimeout: toSeconds(s.health.nonStreamTotalTimeoutMs),
      recoverySuccessesRequired: s.health.recoverySuccessesRequired,
      recoverySharePercent: s.health.recoverySharePercent,
    },
    schedule: {
      maxConcurrent: sched.maxConcurrent,
      retryInterval: toMinutes(sched.retryIntervalMs),
      quotaWaitMax: toHours(sched.quotaWaitMaxMs),
      lowMaxWait: toMinutes(sched.lowMaxWaitMs),
      workdirExclusive: sched.workdirExclusive,
      promptTemplate: sched.promptTemplate,
      scanPathsText: (sched.scanPaths ?? []).join('\n'),
    },
    probeEnabled: s.probe.enabled,
    probeInterval: toSeconds(s.probe.intervalMs),
    timezone: s.timezone,
    logRetentionDays: s.logRetentionDays,
  };
}

function toSettings(v: FormValues, pauseAll: boolean): Settings {
  const h = v.health;
  const s = v.schedule;
  const health: HealthSettings = {
    failureThreshold: h.failureThreshold,
    cooldownBaseMs: toMillis(h.cooldownBase),
    cooldownMaxMs: toMillis(h.cooldownMax),
    cooldownJitterMs: toMillis(h.cooldownJitter),
    backoffDefaultMs: toMillis(h.backoffDefault),
    backoffStreakToEject: h.backoffStreakToEject,
    maxAttemptsPerCall: h.maxAttemptsPerCall,
    timeBudgetMs: toMillis(h.timeBudget),
    connectTimeoutMs: toMillis(h.connectTimeout),
    streamFirstByteTimeoutMs: toMillis(h.streamFirstByteTimeout),
    streamIdleTimeoutMs: toMillis(h.streamIdleTimeout),
    nonStreamTotalTimeoutMs: toMillis(h.nonStreamTotalTimeout),
    recoverySuccessesRequired: h.recoverySuccessesRequired,
    recoverySharePercent: h.recoverySharePercent,
  };
  const schedule: ScheduleSettings = {
    maxConcurrent: s.maxConcurrent,
    retryIntervalMs: minutesToMs(s.retryInterval),
    quotaWaitMaxMs: hoursToMs(s.quotaWaitMax),
    lowMaxWaitMs: minutesToMs(s.lowMaxWait),
    workdirExclusive: s.workdirExclusive,
    promptTemplate: s.promptTemplate,
    scanPaths: (s.scanPathsText ?? '')
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean),
    pauseAll,
  };
  return {
    listen: { address: v.listenAddress.trim(), port: v.listenPort },
    health,
    probe: { enabled: v.probeEnabled, intervalMs: toMillis(v.probeInterval) },
    timezone: v.timezone,
    logRetentionDays: v.logRetentionDays,
    schedule,
  };
}

interface HealthField {
  name: keyof HealthForm;
  label: string;
  /** 为 true 时界面单位是秒。 */
  seconds?: boolean;
  min: number;
  max?: number;
  unit?: string;
  extra?: string;
}

const HEALTH_GROUPS: { title: string; intro: string; fields: HealthField[] }[] = [
  {
    title: '故障判定与冷却',
    intro:
      '某个模型连续失败到一定次数后自动下架，同一上游的其他模型不受影响；冷却结束后先试探一次，成功才逐步恢复流量。',
    fields: [
      { name: 'failureThreshold', label: '连续失败多少次后下架', min: 1, max: 100 },
      {
        name: 'cooldownBase',
        label: '冷却起步时长',
        seconds: true,
        min: 1,
        extra: '下架后至少等待这么久才会试探恢复。',
      },
      {
        name: 'cooldownMax',
        label: '冷却上限',
        seconds: true,
        min: 1,
        extra:
          '连续下架时冷却时长翻倍，最多到这个值。组内已经没有在架成员时不翻倍，始终用起步时长。它也是配额试探间隔：模型因配额耗尽下架后，每满这么久放行一次调用作为试探。',
      },
      {
        name: 'cooldownJitter',
        label: '冷却抖动',
        seconds: true,
        min: 0,
        extra: '实际冷却时长再加 0 到这个时长之间的随机量，避免多个上游同时恢复。',
      },
    ],
  },
  {
    title: '限流退避',
    intro: '上游返回 429 时暂时避让，不算故障；连续退避到一定次数才转为故障下架。',
    fields: [
      {
        name: 'backoffDefault',
        label: '遇到 429 的退避时长',
        seconds: true,
        min: 1,
        extra: '上游给了 Retry-After 时优先按它。',
      },
      { name: 'backoffStreakToEject', label: '连续退避多少次后转故障下架', min: 1, max: 100 },
    ],
  },
  {
    title: '单次调用',
    intro: '调用方看到的仍然是一次请求，网关在内部切换成员。',
    fields: [
      { name: 'maxAttemptsPerCall', label: '最多尝试几个成员', min: 1, max: 10 },
      { name: 'timeBudget', label: '调用总时间预算', seconds: true, min: 1, extra: '超过之后不再切换到下一个成员。' },
    ],
  },
  {
    title: '超时',
    intro: '全局默认值；单个上游可以在编辑上游时单独覆盖连接超时与响应超时。',
    fields: [
      { name: 'connectTimeout', label: '连接上游', seconds: true, min: 1 },
      { name: 'streamFirstByteTimeout', label: '流式：首字节', seconds: true, min: 1 },
      {
        name: 'streamIdleTimeout',
        label: '流式：空闲',
        seconds: true,
        min: 1,
        extra: '流式响应里前后两个数据块之间的最长间隔。',
      },
      { name: 'nonStreamTotalTimeout', label: '非流式：总时长', seconds: true, min: 1 },
    ],
  },
  {
    title: '恢复期',
    intro: '下架后的上游冷却结束时先试探，此后一段时间内只分到较少流量，稳定后才完全恢复。',
    fields: [
      { name: 'recoverySuccessesRequired', label: '连续成功多少次后结束恢复期', min: 1, max: 1000 },
      { name: 'recoverySharePercent', label: '恢复期内的流量份额', min: 1, max: 100, unit: '%' },
    ],
  },
];

interface ListenProps {
  form: FormInstance<FormValues>;
  initial: SettingsView;
}

/** 监听地址与端口。单独成组件：输入地址时只有这一块重新渲染，不必带着整张表单重绘。 */
function ListenSection({ form, initial }: ListenProps) {
  const address = Form.useWatch('listenAddress', form) ?? initial.listen.address;
  const effective = initial.effective;
  const notLoopback = !isLoopback(address);
  // 启动参数（环境变量 TGW_LISTEN）覆盖了设置页里的地址：说明情况，并禁止在这里修改。
  const overridden = initial.listenOverridden;
  const editable = !overridden;

  if (isDesktopShell()) {
    return (
      <Card size="small" title="桌面网关" style={{ marginBottom: 16 }}>
        <Form.Item name="listenAddress" hidden>
          <Input />
        </Form.Item>
        <Form.Item name="listenPort" hidden>
          <InputNumber />
        </Form.Item>
        <Alert
          type="info"
          showIcon
          message={`仅本机可访问 · ${effective.address}:${effective.port}`}
          description="需要换端口时，先退出桌面应用，再设置环境变量 TGW_DESKTOP_PORT 并重新打开。"
        />
      </Card>
    );
  }

  return (
    <Card
      size="small"
      id="listen"
      title="监听地址与端口"
      extra={
        <Typography.Text type="secondary">
          当前进程实际监听：
          <Typography.Text strong>
            {effective.address}:{effective.port}
          </Typography.Text>
        </Typography.Text>
      }
      style={{ marginBottom: 16 }}
    >
      <Row gutter={16}>
        <Col xs={24} md={16}>
          <Form.Item
            name="listenAddress"
            label="监听地址"
            extra={
              overridden ? '当前由启动参数指定，不能在这里修改。' : '网关接口与看板使用同一个地址。修改后需要重启 TGW。'
            }
            rules={[
              { required: true, whitespace: true, message: '请填写监听地址' },
              { pattern: /^[A-Za-z0-9.:[\]-]+$/, message: '只填地址本身，不带 http:// 和端口' },
            ]}
          >
            <Input placeholder="127.0.0.1" autoComplete="off" disabled={!editable} />
          </Form.Item>
        </Col>
        <Col xs={24} md={8}>
          <Form.Item name="listenPort" label="端口" rules={[{ required: true, message: '请填写端口' }]}>
            <InputNumber min={1} max={65535} precision={0} style={{ width: '100%' }} disabled={!editable} />
          </Form.Item>
        </Col>
      </Row>
      {overridden && (
        <Alert
          type="info"
          showIcon
          style={{ marginBottom: 12 }}
          message={`监听地址由启动参数指定：${effective.address}:${effective.port}`}
          description="启动 TGW 时设置了环境变量 TGW_LISTEN，它优先于设置页里的监听地址。要用设置页里的地址，请去掉这个环境变量后重新启动。"
        />
      )}
      <Space size="small" style={{ marginBottom: 12 }} wrap>
        <Typography.Text type="secondary">快捷选择：</Typography.Text>
        {ADDRESS_SUGGESTIONS.map((s) => (
          <Button
            key={s.address}
            size="small"
            onClick={() => form.setFieldValue('listenAddress', s.address)}
            disabled={!editable || address.trim() === s.address}
          >
            {s.label}（{s.address}）
          </Button>
        ))}
      </Space>
      {notLoopback && (
        <Alert
          type="warning"
          showIcon
          message={`监听地址 ${address.trim()} 不是本机回环地址`}
          description="重启后，能访问到这个地址的所有设备都能使用网关接口、打开看板。任何能打开看板的程序都可以查看上游配置、创建对外 Key 并用掉你的上游额度。只在需要让 WSL 或容器里的 agent 访问时才这样设置，并用系统防火墙把来源限制在自己的设备上。"
        />
      )}
      {address.trim() === '0.0.0.0' && (
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginTop: 8, marginBottom: 0 }}>
          agent 里填网关地址时不能写 0.0.0.0，要填这台电脑在相应网络里的地址（WSL 或容器里通常是宿主机的地址）。
        </Typography.Paragraph>
      )}
    </Card>
  );
}

interface FormProps {
  initial: SettingsView;
  onSaved: (next: SettingsView) => void;
}

function SettingsForm({ initial, onSaved }: FormProps) {
  const { message } = App.useApp();
  const [form] = Form.useForm<FormValues>();
  const [busy, setBusy] = useState(false);
  const [saveError, setSaveError] = useState<string | null>(null);
  const effective = initial.effective;
  const listenChanged = initial.restartRequired;

  const save = async (values: FormValues) => {
    setBusy(true);
    setSaveError(null);
    try {
      const view = await api.putSettings(toSettings(values, initial.schedule?.pauseAll ?? false));
      if (view.restartRequired) {
        message.warning('已保存。监听地址或端口要在重启 TGW 后才生效，其余设置已立即生效');
      } else {
        message.success('已保存，立即对新发起的调用生效');
      }
      onSaved(view);
    } catch (err) {
      setSaveError(errorMessage(err));
    } finally {
      setBusy(false);
    }
  };

  const isCooldown = (name: keyof HealthForm) => name === 'cooldownBase' || name === 'cooldownMax';
  // 冷却上限不能小于起步时长：改动其中任何一个都要对照另一个的当前值。
  const cooldownRule = (name: keyof HealthForm) => ({
    validator: async (_rule: unknown, value: number | undefined) => {
      if (value === undefined) return;
      const other = form.getFieldValue(['health', name === 'cooldownBase' ? 'cooldownMax' : 'cooldownBase']);
      if (other === undefined) return;
      if (name === 'cooldownBase' ? value > other : value < other) throw new Error('冷却上限不能小于冷却起步时长');
    },
  });

  return (
    <Form<FormValues> layout="vertical" form={form} initialValues={toForm(initial)} onFinish={save}>
      {listenChanged && (
        <Alert
          type="warning"
          showIcon
          style={{ marginBottom: 16 }}
          message="监听地址或端口已修改，等待重启"
          description={
            <>
              当前进程实际监听的是{' '}
              <b>
                {effective.address}:{effective.port}
              </b>
              ，设置里的{' '}
              <b>
                {initial.listen.address}:{initial.listen.port}
              </b>{' '}
              要重启 TGW 后才生效。
            </>
          }
        />
      )}

      <ListenSection form={form} initial={initial} />

      <Card size="small" id="health" title="健康判定的全局默认值" style={{ marginBottom: 16 }}>
        {HEALTH_GROUPS.map((group, index) => (
          <div key={group.title}>
            <Divider orientation="left" plain style={{ marginTop: index === 0 ? 0 : 12, marginBottom: 12 }}>
              {group.title}
            </Divider>
            <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 12 }}>
              {group.intro}
            </Typography.Paragraph>
            <Row gutter={16}>
              {group.fields.map((field) => (
                <Col xs={24} md={12} key={field.name}>
                  <Form.Item
                    name={['health', field.name]}
                    label={
                      field.seconds
                        ? `${field.label}（秒）`
                        : field.unit
                          ? `${field.label}（${field.unit}）`
                          : field.label
                    }
                    extra={field.extra}
                    dependencies={
                      isCooldown(field.name)
                        ? [
                            ['health', 'cooldownBase'],
                            ['health', 'cooldownMax'],
                          ]
                        : undefined
                    }
                    rules={[
                      { required: true, message: '请填写' },
                      ...(isCooldown(field.name) ? [cooldownRule(field.name)] : []),
                    ]}
                  >
                    <InputNumber min={field.min} max={field.max} precision={0} step={1} style={{ width: '100%' }} />
                  </Form.Item>
                </Col>
              ))}
            </Row>
          </div>
        ))}
      </Card>

      <Card size="small" id="schedule" title="调度" style={{ marginBottom: 16 }}>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 12 }}>
          长任务调度器的运行参数（规格
          FR-135、FR-136）。修改并发数、提示词模板等只对之后启动或受理的任务生效，不终止已在运行的执行。
        </Typography.Paragraph>
        <Row gutter={16}>
          <Col xs={24} md={12}>
            <Form.Item
              name={['schedule', 'maxConcurrent']}
              label="全局并发数"
              extra="同时运行的 agent 进程上限，默认 3，最小 1。单个 agent 可在 agent 页另设更低上限。"
              rules={[{ required: true, message: '请填写全局并发数' }]}
            >
              <InputNumber min={1} precision={0} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
          <Col xs={24} md={12}>
            <Form.Item
              name={['schedule', 'retryInterval']}
              label="重试间隔（分钟）"
              extra="任务因额度不足进入等待后，隔多久重新尝试；默认 30 分钟，最小 1 分钟。修改会追溯更新已在等待的任务。"
              rules={[{ required: true, message: '请填写重试间隔' }]}
            >
              <InputNumber min={1} step={1} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
          <Col xs={24} md={12}>
            <Form.Item
              name={['schedule', 'quotaWaitMax']}
              label="等待额度上限（小时）"
              extra="累计等待额度超过这个时长后任务转为失败；默认 12 小时，必须至少为重试间隔的 2 倍。让路时间不计入。"
              rules={[{ required: true, message: '请填写等待额度上限' }]}
            >
              <InputNumber min={0.01} step={1} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
          <Col xs={24} md={12}>
            <Form.Item
              name={['schedule', 'lowMaxWait']}
              label="低优先级最长等待（分钟）"
              extra="低优先级任务排队超过该时长（不含让路时间）后按中优先级排序；默认 60 分钟，0 表示关闭公平性提升。"
              rules={[{ required: true, message: '请填写低优先级最长等待' }]}
            >
              <InputNumber min={0} step={5} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
          <Col xs={24} md={12}>
            <Form.Item
              name={['schedule', 'workdirExclusive']}
              label="同一工作目录互斥"
              valuePropName="checked"
              extra="开启时同一时刻只允许一个任务在同一工作目录运行，后来的排队，防止多个 agent 互相改乱文件。"
            >
              <Switch checkedChildren="开" unCheckedChildren="关" />
            </Form.Item>
          </Col>
        </Row>

        <Form.Item
          name={['schedule', 'promptTemplate']}
          label="默认提示词模板"
          extra={
            <Space size={8} wrap style={{ marginTop: 4 }}>
              <span>
                任务受理时展开并固定；修改只对之后受理的任务生效。<code>{'{{subagent}}'}</code> 占位符在 agent 配置了子
                agent 档时展开为子 agent 指示，否则展开为空。
              </span>
              <Button
                size="small"
                onClick={() => form.setFieldValue(['schedule', 'promptTemplate'], DEFAULT_PROMPT_TEMPLATE)}
              >
                恢复默认模板
              </Button>
            </Space>
          }
          rules={[{ required: true, whitespace: true, message: '默认提示词模板不能为空' }]}
        >
          <Input.TextArea rows={8} className="mono" />
        </Form.Item>

        <Form.Item
          name={['schedule', 'scanPathsText']}
          label="扫描范围（每行一个目录）"
          extra="在 agent 页点击「扫描本机」时，除系统 PATH 外还会检查这些目录。"
          style={{ marginBottom: 0 }}
        >
          <Input.TextArea rows={3} className="mono" placeholder="每行填写一个目录路径" />
        </Form.Item>
      </Card>

      <Card size="small" id="probes" title="巡检" style={{ marginBottom: 16 }}>
        <Typography.Paragraph type="secondary" style={{ fontSize: 12, marginBottom: 12 }}>
          按固定间隔对「冷却已结束、等待试探」的成员主动发一次很小的请求，发现上游恢复就让它上架。巡检默认关闭，因为每次探测都会消耗上游额度。
        </Typography.Paragraph>
        <Row gutter={16}>
          <Col xs={24} md={8}>
            <Form.Item name="probeEnabled" label="启用巡检" valuePropName="checked">
              <Switch checkedChildren="开" unCheckedChildren="关" />
            </Form.Item>
          </Col>
          <Col xs={24} md={8}>
            <Form.Item
              name="probeInterval"
              label="巡检间隔（秒）"
              rules={[{ required: true, message: '请填写巡检间隔' }]}
            >
              <InputNumber min={10} precision={0} step={10} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
        </Row>
      </Card>

      <Card size="small" id="history" title="时区与保留期" style={{ marginBottom: 16 }}>
        <Row gutter={16}>
          <Col xs={24} md={12}>
            <Form.Item
              name="timezone"
              label="时区"
              extra="新建「日历对齐」的阈值时默认用它；每条阈值可以单独指定。"
              rules={[{ required: true, whitespace: true, message: '请选择时区' }]}
            >
              <TimeZoneSelect />
            </Form.Item>
          </Col>
          <Col xs={24} md={12}>
            <Form.Item
              name="logRetentionDays"
              label="调用记录与事件的保留期（天）"
              extra="超过保留期的记录会被自动删除。不能短于任何一条在用阈值的窗口长度，否则阈值无法准确计数。"
              rules={[{ required: true, message: '请填写保留期' }]}
            >
              <InputNumber min={1} max={3650} precision={0} style={{ width: '100%' }} />
            </Form.Item>
          </Col>
        </Row>
      </Card>

      {saveError && (
        <Alert type="error" showIcon style={{ marginBottom: 16 }} message="保存失败" description={saveError} />
      )}

      <Space wrap id="save-config" className="settings-save">
        <Button type="primary" htmlType="submit" loading={busy}>
          保存设置
        </Button>
        <Button onClick={() => form.resetFields()}>放弃修改</Button>
        <Popconfirm
          title="全部恢复为默认值"
          description="包括监听地址与端口。恢复后还要点「保存设置」才会生效。"
          okText="恢复"
          onConfirm={() => form.setFieldsValue(toForm(DEFAULT_SETTINGS))}
        >
          <Button>全部恢复默认值</Button>
        </Popconfirm>
      </Space>
    </Form>
  );
}

const locations = [
  ['listen', '监听'],
  ['health', '健康判定'],
  ['schedule', '调度策略'],
  ['probes', '主动巡检'],
  ['history', '时区与记录'],
  ['save-config', '保存更改'],
  ['storage', '目录与容量'],
  ['paths', '路径设置'],
  ['cleanup', '缓存清理'],
  ['knowledge', '全局知识库'],
];
export default function Settings() {
  // 只在配置变化与重连后重新读取：调用带来的刷新不应该打断正在编辑的表单。
  const settings = useResource(() => api.getSettings(), [], ['config.changed', 'reconnected']);
  // 保存成功后重新挂载表单，让界面以服务端返回的值为准。
  const [formKey, setFormKey] = useState(0);

  return (
    <div>
      <PageTitle
        title="系统设置"
        hint={
          isDesktopShell()
            ? '桌面网关仅在本机运行。目录、缓存与知识库可在各自分区操作。'
            : '监听地址与端口更改后需要重启。目录、缓存与知识库可在各自分区操作。'
        }
      />
      <nav className="settings-nav" aria-label="设置分区">
        {locations.map(([id, name]) => (
          <a key={id} href={'#' + id}>
            {name}
          </a>
        ))}
      </nav>
      {settings.error && (
        <Alert type="error" showIcon style={{ marginBottom: 16 }} message="无法读取设置" description={settings.error} />
      )}
      {settings.data && (
        <SettingsForm
          key={formKey}
          initial={settings.data}
          onSaved={(next) => {
            settings.setData(next);
            setFormKey((k) => k + 1);
          }}
        />
      )}
      {/* FR-237：原「系统配置」页的内容原样追加在设置表单下方，不再单独成页。 */}
      <SystemConfig />
    </div>
  );
}
