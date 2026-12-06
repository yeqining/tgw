// 时区选择：浏览器提供时区列表时从列表里选，否则退回手填。

import { Input, Select } from 'antd';

const ZONES: string[] | null = typeof Intl.supportedValuesOf === 'function' ? Intl.supportedValuesOf('timeZone') : null;

const OPTIONS = (ZONES ?? []).map((zone) => ({ value: zone, label: zone }));

interface Props {
  id?: string;
  value?: string;
  placeholder?: string;
  onChange?: (value: string) => void;
}

export function TimeZoneSelect(props: Props) {
  if (OPTIONS.length > 0) {
    return <Select showSearch optionFilterProp="value" options={OPTIONS} {...props} />;
  }
  return (
    <Input
      id={props.id}
      value={props.value}
      placeholder={props.placeholder}
      onChange={(event) => props.onChange?.(event.target.value)}
    />
  );
}
