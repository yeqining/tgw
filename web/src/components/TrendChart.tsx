// 按时间桶的调用趋势图：请求量（柱）与成功量、失败量（线）；存在被拒绝或调用方取消的请求时额外展示「拒绝/取消」线便于对平。

import { Bar, CartesianGrid, ComposedChart, Legend, Line, ResponsiveContainer, Tooltip, XAxis, YAxis } from 'recharts';
import dayjs from 'dayjs';
import type { SeriesPoint } from '../api/types';

interface Props {
  data: SeriesPoint[] | null;
  /** 数字表示固定像素高度；'100%' 用于让图表填满父容器（父容器要有确定高度）。 */
  height?: number | `${number}%`;
}

export function TrendChart({ data, height = 220 }: Props) {
  const rows = (data ?? []).map((p) => ({
    ...p,
    other: Math.max(0, p.requests - p.success - p.failed),
    label: dayjs(p.bucketStart).format('MM-DD HH:mm'),
  }));
  const hasOther = rows.some((r) => r.other > 0);
  return (
    <ResponsiveContainer width="100%" height={height}>
      <ComposedChart data={rows} margin={{ top: 8, right: 16, left: 0, bottom: 0 }}>
        <CartesianGrid stroke="#e1e9f0" strokeDasharray="3 3" vertical={false} />
        <XAxis
          dataKey="label"
          minTickGap={32}
          tick={{ fill: '#597088', fontSize: 11 }}
          axisLine={false}
          tickLine={false}
          tickMargin={8}
        />
        <YAxis
          allowDecimals={false}
          tick={{ fill: '#597088', fontSize: 11 }}
          width={44}
          tickLine={false}
          axisLine={false}
        />
        <Tooltip cursor={{ fill: '#eff5fc' }} contentStyle={{ borderColor: '#dae5f0', borderRadius: 9 }} />
        <Legend iconType="circle" iconSize={8} wrapperStyle={{ fontSize: 12, paddingTop: 10 }} />
        <Bar
          name="请求"
          dataKey="requests"
          fill="#7cafe4"
          maxBarSize={34}
          radius={[3, 3, 0, 0]}
          isAnimationActive={false}
        />
        <Line
          name="成功"
          type="monotone"
          dataKey="success"
          stroke="#07816b"
          strokeWidth={2}
          isAnimationActive={false}
          dot={false}
        />
        <Line
          name="失败"
          type="monotone"
          dataKey="failed"
          stroke="#d25552"
          strokeWidth={2}
          isAnimationActive={false}
          dot={false}
        />
        {hasOther && (
          <Line name="拒绝/取消" type="monotone" dataKey="other" stroke="#faad14" strokeDasharray="4 4" dot={false} />
        )}
      </ComposedChart>
    </ResponsiveContainer>
  );
}
