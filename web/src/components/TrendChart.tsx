// 按时间桶的调用趋势图：请求量（柱）与成功量、失败量（线）。

import { Bar, CartesianGrid, ComposedChart, Legend, Line, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import dayjs from 'dayjs';
import type { SeriesPoint } from '../api/types';

interface Props {
  data: SeriesPoint[] | null;
  height?: number;
}

export function TrendChart({ data, height = 220 }: Props) {
  const rows = (data ?? []).map((p) => ({ ...p, label: dayjs(p.bucketStart).format('MM-DD HH:mm') }));
  return (
    <ResponsiveContainer width="100%" height={height}>
      <ComposedChart data={rows} margin={{ top: 8, right: 16, left: 0, bottom: 0 }}>
        <CartesianGrid strokeDasharray="3 3" vertical={false} />
        <XAxis dataKey="label" minTickGap={32} />
        <YAxis allowDecimals={false} />
        <Tooltip />
        <Legend />
        <Bar name="请求" dataKey="requests" fill="#1677ff" />
        <Line name="成功" type="monotone" dataKey="success" stroke="#389e0b" dot={false} />
        <Line name="失败" type="monotone" dataKey="failed" stroke="#cf1322" dot={false} />
      </ComposedChart>
    </ResponsiveContainer>
  );
}
