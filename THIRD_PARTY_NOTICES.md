# 第三方组件与版权声明

TGW 自身采用 [Apache-2.0](LICENSE)。下列组件归各自权利人所有。点击许可名称可查看版权声明、许可条款、免责声明及随附的 NOTICE、PATENTS 等内容。表中列出主许可，组件内部的其他许可见相应全文。

分发 TGW 时，请将 `LICENSE`、本文件和完整的 `licenses/` 目录随程序一同提供。更新依赖或更换构建平台后，请重新核对版本、许可和实际打包内容。

## 仓库中的工具与模板

[GitHub Spec Kit 1.4.0](https://github.com/github/spec-kit/blob/v1.4.0/LICENSE) 的脚本、模板及技能见 [.specify](.specify/) 和 [.claude/skills](.claude/skills/)，版本来自 [初始化记录](.specify/init-options.json)。Copyright GitHub, Inc.，采用 [MIT](licenses/spec-kit-MIT.txt)。

## Go 运行时与模块

依据 [go.mod](go.mod) 和本地 Windows 版的 `go version -m tgw.exe` 构建信息。另列模块清单中未出现在该构建中的依赖，包括 SDK 测试使用的模块。

### Windows 构建

| 组件 | 版本 | 许可与版权声明 |
| --- | --- | --- |
| Go | 1.26.11 | [BSD-3-Clause](licenses/go/Go-1.26.11.txt) |
| github.com/cespare/xxhash/v2 | v2.3.0 | [MIT](licenses/go/github.com_cespare_xxhash_v2-v2.3.0.txt) |
| github.com/dustin/go-humanize | v1.1.0 | [MIT](licenses/go/github.com_dustin_go-humanize-v1.1.0.txt) |
| github.com/gabriel-vasile/mimetype | v1.4.3 | [MIT](licenses/go/github.com_gabriel-vasile_mimetype-v1.4.3.txt) |
| github.com/gin-contrib/sse | v0.1.0 | [MIT](licenses/go/github.com_gin-contrib_sse-v0.1.0.txt) |
| github.com/gin-gonic/gin | v1.10.1 | [MIT](licenses/go/github.com_gin-gonic_gin-v1.10.1.txt) |
| github.com/go-playground/locales | v0.14.1 | [MIT](licenses/go/github.com_go-playground_locales-v0.14.1.txt) |
| github.com/go-playground/universal-translator | v0.18.1 | [MIT](licenses/go/github.com_go-playground_universal-translator-v0.18.1.txt) |
| github.com/go-playground/validator/v10 | v10.20.0 | [MIT](licenses/go/github.com_go-playground_validator_v10-v10.20.0.txt) |
| github.com/google/uuid | v1.6.0 | [BSD-3-Clause](licenses/go/github.com_google_uuid-v1.6.0.txt) |
| github.com/leodido/go-urn | v1.4.0 | [MIT](licenses/go/github.com_leodido_go-urn-v1.4.0.txt) |
| github.com/mattn/go-isatty | v0.0.24 | [MIT](licenses/go/github.com_mattn_go-isatty-v0.0.24.txt) |
| github.com/MoeForge/moego | v0.1.0-alpha.5 | [MIT](licenses/go/github.com_MoeForge_moego-v0.1.0-alpha.5.txt) |
| github.com/ncruces/go-strftime | v1.1.0 | [MIT](licenses/go/github.com_ncruces_go-strftime-v1.1.0.txt) |
| github.com/pelletier/go-toml/v2 | v2.4.3-0.20260624044523-35f78d5908f1 | [MIT](licenses/go/github.com_pelletier_go-toml_v2-v2.4.3-0.20260624044523-35f78d5908f1.txt) |
| github.com/redis/go-redis/v9 | v9.19.0 | [BSD-2-Clause](licenses/go/github.com_redis_go-redis_v9-v9.19.0.txt) |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | [BSD-3-Clause](licenses/go/github.com_remyoudompheng_bigfft-v0.0.0-20230129092748-24d4a6f8daec.txt) |
| github.com/router-for-me/CLIProxyAPI/v8 | v8.1.15 | [MIT](licenses/go/github.com_router-for-me_CLIProxyAPI_v8-v8.1.15.txt) |
| github.com/sirupsen/logrus | v1.9.3 | [MIT](licenses/go/github.com_sirupsen_logrus-v1.9.3.txt) |
| github.com/ugorji/go/codec | v1.2.12 | [MIT](licenses/go/github.com_ugorji_go_codec-v1.2.12.txt) |
| go.etcd.io/bbolt | v1.5.0 | [MIT](licenses/go/go.etcd.io_bbolt-v1.5.0.txt) |
| go.uber.org/atomic | v1.11.0 | [MIT](licenses/go/go.uber.org_atomic-v1.11.0.txt) |
| golang.org/x/crypto | v0.58.0 | [BSD-3-Clause](licenses/go/golang.org_x_crypto-v0.58.0.txt) |
| golang.org/x/net | v0.62.0 | [BSD-3-Clause](licenses/go/golang.org_x_net-v0.62.0.txt) |
| golang.org/x/sys | v0.49.0 | [BSD-3-Clause](licenses/go/golang.org_x_sys-v0.49.0.txt) |
| golang.org/x/text | v0.43.0 | [BSD-3-Clause](licenses/go/golang.org_x_text-v0.43.0.txt) |
| google.golang.org/protobuf | v1.34.2 | [BSD-3-Clause](licenses/go/google.golang.org_protobuf-v1.34.2.txt) |
| gopkg.in/yaml.v3 | v3.0.1 | [MIT、Apache-2.0](licenses/go/gopkg.in_yaml.v3-v3.0.1.txt) |
| modernc.org/libc | v1.80.1 | [BSD-3-Clause](licenses/go/modernc.org_libc-v1.80.1.txt) |
| modernc.org/mathutil | v1.7.1 | [BSD-3-Clause](licenses/go/modernc.org_mathutil-v1.7.1.txt) |
| modernc.org/memory | v1.12.1 | [BSD-3-Clause](licenses/go/modernc.org_memory-v1.12.1.txt) |
| modernc.org/sqlite | v1.64.0 | [BSD-3-Clause](licenses/go/modernc.org_sqlite-v1.64.0.txt) |

### 其他 Go 模块

| 组件 | 版本 | 许可与版权声明 |
| --- | --- | --- |
| github.com/anthropics/anthropic-sdk-go | v1.84.0 | [MIT](licenses/go/github.com_anthropics_anthropic-sdk-go-v1.84.0.txt) |
| github.com/bahlo/generic-list-go | v0.2.0 | [BSD-3-Clause](licenses/go/github.com_bahlo_generic-list-go-v0.2.0.txt) |
| github.com/buger/jsonparser | v1.1.2 | [MIT](licenses/go/github.com_buger_jsonparser-v1.1.2.txt) |
| github.com/bytedance/sonic | v1.11.6 | [Apache-2.0](licenses/go/github.com_bytedance_sonic-v1.11.6.txt) |
| github.com/bytedance/sonic/loader | v0.1.1 | [Apache-2.0](licenses/go/github.com_bytedance_sonic_loader-v0.1.1.txt) |
| github.com/cloudwego/base64x | v0.1.4 | [Apache-2.0](licenses/go/github.com_cloudwego_base64x-v0.1.4.txt) |
| github.com/cloudwego/iasm | v0.2.0 | [Apache-2.0](licenses/go/github.com_cloudwego_iasm-v0.2.0.txt) |
| github.com/go-logr/logr | v1.4.2 | [Apache-2.0](licenses/go/github.com_go-logr_logr-v1.4.2.txt) |
| github.com/go-logr/stdr | v1.2.2 | [Apache-2.0](licenses/go/github.com_go-logr_stdr-v1.2.2.txt) |
| github.com/goccy/go-json | v0.10.2 | [MIT](licenses/go/github.com_goccy_go-json-v0.10.2.txt) |
| github.com/invopop/jsonschema | v0.14.0 | [MIT](licenses/go/github.com_invopop_jsonschema-v0.14.0.txt) |
| github.com/json-iterator/go | v1.1.12 | [MIT](licenses/go/github.com_json-iterator_go-v1.1.12.txt) |
| github.com/klauspost/cpuid/v2 | v2.3.0 | [MIT](licenses/go/github.com_klauspost_cpuid_v2-v2.3.0.txt) |
| github.com/modern-go/concurrent | v0.0.0-20180306012644-bacd9c7ef1dd | [Apache-2.0](licenses/go/github.com_modern-go_concurrent-v0.0.0-20180306012644-bacd9c7ef1dd.txt) |
| github.com/modern-go/reflect2 | v1.0.2 | [Apache-2.0](licenses/go/github.com_modern-go_reflect2-v1.0.2.txt) |
| github.com/openai/openai-go | v1.12.0 | [Apache-2.0](licenses/go/github.com_openai_openai-go-v1.12.0.txt) |
| github.com/pb33f/ordered-map/v2 | v2.3.1 | [Apache-2.0](licenses/go/github.com_pb33f_ordered-map_v2-v2.3.1.txt) |
| github.com/standard-webhooks/standard-webhooks/libraries | v0.0.1 | [MIT](licenses/go/github.com_standard-webhooks_standard-webhooks_libraries-v0.0.1.txt) |
| github.com/tidwall/gjson | v1.18.0 | [MIT](licenses/go/github.com_tidwall_gjson-v1.18.0.txt) |
| github.com/tidwall/match | v1.1.1 | [MIT](licenses/go/github.com_tidwall_match-v1.1.1.txt) |
| github.com/tidwall/pretty | v1.2.1 | [MIT](licenses/go/github.com_tidwall_pretty-v1.2.1.txt) |
| github.com/tidwall/sjson | v1.2.5 | [MIT](licenses/go/github.com_tidwall_sjson-v1.2.5.txt) |
| github.com/twitchyliquid64/golang-asm | v0.15.1 | [BSD-3-Clause](licenses/go/github.com_twitchyliquid64_golang-asm-v0.15.1.txt) |
| go.opentelemetry.io/auto/sdk | v1.1.0 | [Apache-2.0](licenses/go/go.opentelemetry.io_auto_sdk-v1.1.0.txt) |
| go.opentelemetry.io/otel | v1.33.0 | [Apache-2.0](licenses/go/go.opentelemetry.io_otel-v1.33.0.txt) |
| go.opentelemetry.io/otel/metric | v1.33.0 | [Apache-2.0](licenses/go/go.opentelemetry.io_otel_metric-v1.33.0.txt) |
| go.opentelemetry.io/otel/trace | v1.33.0 | [Apache-2.0](licenses/go/go.opentelemetry.io_otel_trace-v1.33.0.txt) |
| go.yaml.in/yaml/v4 | v4.0.0-rc.2 | [MIT、Apache-2.0](licenses/go/go.yaml.in_yaml_v4-v4.0.0-rc.2.txt) |
| golang.org/x/arch | v0.8.0 | [BSD-3-Clause](licenses/go/golang.org_x_arch-v0.8.0.txt) |
| golang.org/x/sync | v0.24.0 | [BSD-3-Clause](licenses/go/golang.org_x_sync-v0.24.0.txt) |

## 看板依赖

根据 [package-lock.json](web/package-lock.json) 收录未标记为仅开发用途的包，含间接依赖。此清单不代表每个包都被打进最终页面，也不涵盖仅用于开发的 npm 工具。

两个 npm 包未附许可文件，按包中声明的 MIT 许可补入上游版权声明和条款，来源为 [Ant Design Icons](https://github.com/ant-design/ant-design-icons/blob/master/LICENSE) 和 [toggle-selection](https://github.com/sudodoki/toggle-selection/blob/master/LICENSE)。

| 组件 | 版本 | 许可与版权声明 |
| --- | --- | --- |
| @ant-design/colors | 7.2.1 | [MIT](licenses/npm/ant-design_colors-7.2.1.txt) |
| @ant-design/cssinjs | 1.24.0 | [MIT](licenses/npm/ant-design_cssinjs-1.24.0.txt) |
| @ant-design/cssinjs-utils | 1.1.3 | [MIT](licenses/npm/ant-design_cssinjs-utils-1.1.3.txt) |
| @ant-design/fast-color | 2.0.6 | [MIT](licenses/npm/ant-design_fast-color-2.0.6.txt) |
| @ant-design/icons | 5.6.1 | [MIT](licenses/npm/ant-design_icons-5.6.1.txt) |
| @ant-design/icons-svg | 4.6.0 | [MIT](licenses/npm/ant-design_icons-svg-4.6.0.txt) |
| @ant-design/react-slick | 1.1.2 | [MIT](licenses/npm/ant-design_react-slick-1.1.2.txt) |
| @babel/runtime | 7.29.17 | [MIT](licenses/npm/babel_runtime-7.29.17.txt) |
| @emotion/hash | 0.8.0 | [MIT](licenses/npm/emotion_hash-0.8.0.txt) |
| @emotion/unitless | 0.7.5 | [MIT](licenses/npm/emotion_unitless-0.7.5.txt) |
| @rc-component/async-validator | 5.1.2 | [MIT](licenses/npm/rc-component_async-validator-5.1.2.txt) |
| @rc-component/color-picker | 2.0.1 | [MIT](licenses/npm/rc-component_color-picker-2.0.1.txt) |
| @rc-component/context | 1.4.0 | [MIT](licenses/npm/rc-component_context-1.4.0.txt) |
| @rc-component/mini-decimal | 1.1.4 | [MIT](licenses/npm/rc-component_mini-decimal-1.1.4.txt) |
| @rc-component/mutate-observer | 1.1.0 | [MIT](licenses/npm/rc-component_mutate-observer-1.1.0.txt) |
| @rc-component/portal | 1.1.2 | [MIT](licenses/npm/rc-component_portal-1.1.2.txt) |
| @rc-component/qrcode | 1.1.3 | [MIT](licenses/npm/rc-component_qrcode-1.1.3.txt) |
| @rc-component/tour | 1.15.1 | [MIT](licenses/npm/rc-component_tour-1.15.1.txt) |
| @rc-component/trigger | 2.3.1 | [MIT](licenses/npm/rc-component_trigger-2.3.1.txt) |
| @reduxjs/toolkit | 2.16.0 | [MIT](licenses/npm/reduxjs_toolkit-2.16.0.txt) |
| @standard-schema/spec | 1.1.0 | [MIT](licenses/npm/standard-schema_spec-1.1.0.txt) |
| @standard-schema/utils | 0.3.0 | [MIT](licenses/npm/standard-schema_utils-0.3.0.txt) |
| @types/d3-array | 3.2.2 | [MIT](licenses/npm/types_d3-array-3.2.2.txt) |
| @types/d3-color | 3.1.3 | [MIT](licenses/npm/types_d3-color-3.1.3.txt) |
| @types/d3-ease | 3.0.2 | [MIT](licenses/npm/types_d3-ease-3.0.2.txt) |
| @types/d3-interpolate | 3.0.4 | [MIT](licenses/npm/types_d3-interpolate-3.0.4.txt) |
| @types/d3-path | 3.1.1 | [MIT](licenses/npm/types_d3-path-3.1.1.txt) |
| @types/d3-scale | 4.0.9 | [MIT](licenses/npm/types_d3-scale-4.0.9.txt) |
| @types/d3-shape | 3.2.0 | [MIT](licenses/npm/types_d3-shape-3.2.0.txt) |
| @types/d3-time | 3.0.4 | [MIT](licenses/npm/types_d3-time-3.0.4.txt) |
| @types/d3-timer | 3.0.2 | [MIT](licenses/npm/types_d3-timer-3.0.2.txt) |
| @types/prop-types | 15.7.15 | [MIT](licenses/npm/types_prop-types-15.7.15.txt) |
| @types/react | 18.3.32 | [MIT](licenses/npm/types_react-18.3.32.txt) |
| @types/use-sync-external-store | 0.0.6 | [MIT](licenses/npm/types_use-sync-external-store-0.0.6.txt) |
| antd | 5.29.3 | [MIT](licenses/npm/antd-5.29.3.txt) |
| classnames | 2.5.1 | [MIT](licenses/npm/classnames-2.5.1.txt) |
| compute-scroll-into-view | 3.2.2 | [MIT](licenses/npm/compute-scroll-into-view-3.2.2.txt) |
| cookie | 1.1.1 | [MIT](licenses/npm/cookie-1.1.1.txt) |
| copy-to-clipboard | 3.3.3 | [MIT](licenses/npm/copy-to-clipboard-3.3.3.txt) |
| csstype | 3.2.4 | [MIT](licenses/npm/csstype-3.2.4.txt) |
| d3-array | 3.2.5 | [ISC](licenses/npm/d3-array-3.2.5.txt) |
| d3-color | 3.1.1 | [ISC](licenses/npm/d3-color-3.1.1.txt) |
| d3-ease | 3.0.2 | [BSD-3-Clause](licenses/npm/d3-ease-3.0.2.txt) |
| d3-format | 3.1.3 | [ISC](licenses/npm/d3-format-3.1.3.txt) |
| d3-interpolate | 3.0.2 | [ISC](licenses/npm/d3-interpolate-3.0.2.txt) |
| d3-path | 3.1.1 | [ISC](licenses/npm/d3-path-3.1.1.txt) |
| d3-scale | 4.0.3 | [ISC](licenses/npm/d3-scale-4.0.3.txt) |
| d3-shape | 3.2.1 | [ISC](licenses/npm/d3-shape-3.2.1.txt) |
| d3-time | 3.1.1 | [ISC](licenses/npm/d3-time-3.1.1.txt) |
| d3-time-format | 4.1.1 | [ISC](licenses/npm/d3-time-format-4.1.1.txt) |
| d3-timer | 3.0.2 | [ISC](licenses/npm/d3-timer-3.0.2.txt) |
| dayjs | 1.11.23 | [MIT](licenses/npm/dayjs-1.11.23.txt) |
| decimal.js-light | 2.5.1 | [MIT](licenses/npm/decimal.js-light-2.5.1.txt) |
| es-toolkit | 1.53.2 | [MIT](licenses/npm/es-toolkit-1.53.2.txt) |
| eventemitter3 | 5.0.4 | [MIT](licenses/npm/eventemitter3-5.0.4.txt) |
| immer | 11.2.14 | [MIT](licenses/npm/immer-11.2.14.txt) |
| internmap | 2.0.3 | [ISC](licenses/npm/internmap-2.0.3.txt) |
| js-tokens | 4.0.0 | [MIT](licenses/npm/js-tokens-4.0.0.txt) |
| json2mq | 0.2.0 | [MIT](licenses/npm/json2mq-0.2.0.txt) |
| loose-envify | 1.4.0 | [MIT](licenses/npm/loose-envify-1.4.0.txt) |
| rc-cascader | 3.34.0 | [MIT](licenses/npm/rc-cascader-3.34.0.txt) |
| rc-checkbox | 3.5.0 | [MIT](licenses/npm/rc-checkbox-3.5.0.txt) |
| rc-collapse | 3.9.0 | [MIT](licenses/npm/rc-collapse-3.9.0.txt) |
| rc-dialog | 9.6.0 | [MIT](licenses/npm/rc-dialog-9.6.0.txt) |
| rc-drawer | 7.3.0 | [MIT](licenses/npm/rc-drawer-7.3.0.txt) |
| rc-dropdown | 4.2.1 | [MIT](licenses/npm/rc-dropdown-4.2.1.txt) |
| rc-field-form | 2.7.1 | [MIT](licenses/npm/rc-field-form-2.7.1.txt) |
| rc-image | 7.12.0 | [MIT](licenses/npm/rc-image-7.12.0.txt) |
| rc-input | 1.8.0 | [MIT](licenses/npm/rc-input-1.8.0.txt) |
| rc-input-number | 9.5.0 | [MIT](licenses/npm/rc-input-number-9.5.0.txt) |
| rc-mentions | 2.20.0 | [MIT](licenses/npm/rc-mentions-2.20.0.txt) |
| rc-menu | 9.16.1 | [MIT](licenses/npm/rc-menu-9.16.1.txt) |
| rc-motion | 2.9.5 | [MIT](licenses/npm/rc-motion-2.9.5.txt) |
| rc-notification | 5.6.4 | [MIT](licenses/npm/rc-notification-5.6.4.txt) |
| rc-overflow | 1.5.0 | [MIT](licenses/npm/rc-overflow-1.5.0.txt) |
| rc-pagination | 5.1.0 | [MIT](licenses/npm/rc-pagination-5.1.0.txt) |
| rc-picker | 4.11.3 | [MIT](licenses/npm/rc-picker-4.11.3.txt) |
| rc-progress | 4.0.0 | [MIT](licenses/npm/rc-progress-4.0.0.txt) |
| rc-rate | 2.13.1 | [MIT](licenses/npm/rc-rate-2.13.1.txt) |
| rc-resize-observer | 1.4.3 | [MIT](licenses/npm/rc-resize-observer-1.4.3.txt) |
| rc-segmented | 2.7.1 | [MIT](licenses/npm/rc-segmented-2.7.1.txt) |
| rc-select | 14.16.8 | [MIT](licenses/npm/rc-select-14.16.8.txt) |
| rc-slider | 11.1.9 | [MIT](licenses/npm/rc-slider-11.1.9.txt) |
| rc-steps | 6.0.1 | [MIT](licenses/npm/rc-steps-6.0.1.txt) |
| rc-switch | 4.1.0 | [MIT](licenses/npm/rc-switch-4.1.0.txt) |
| rc-table | 7.54.0 | [MIT](licenses/npm/rc-table-7.54.0.txt) |
| rc-tabs | 15.7.0 | [MIT](licenses/npm/rc-tabs-15.7.0.txt) |
| rc-textarea | 1.10.2 | [MIT](licenses/npm/rc-textarea-1.10.2.txt) |
| rc-tooltip | 6.4.0 | [MIT](licenses/npm/rc-tooltip-6.4.0.txt) |
| rc-tree | 5.13.1 | [MIT](licenses/npm/rc-tree-5.13.1.txt) |
| rc-tree-select | 5.27.0 | [MIT](licenses/npm/rc-tree-select-5.27.0.txt) |
| rc-upload | 4.11.0 | [MIT](licenses/npm/rc-upload-4.11.0.txt) |
| rc-util | 5.44.4 | [MIT](licenses/npm/rc-util-5.44.4.txt) |
| rc-virtual-list | 3.19.2 | [MIT](licenses/npm/rc-virtual-list-3.19.2.txt) |
| react | 18.3.1 | [MIT](licenses/npm/react-18.3.1.txt) |
| react-dom | 18.3.1 | [MIT](licenses/npm/react-dom-18.3.1.txt) |
| react-is | 18.3.1 | [MIT](licenses/npm/react-is-18.3.1.txt) |
| react-is | 19.3.1 | [MIT](licenses/npm/react-is-19.3.1.txt) |
| react-redux | 9.3.1 | [MIT](licenses/npm/react-redux-9.3.1.txt) |
| react-router | 7.18.7 | [MIT](licenses/npm/react-router-7.18.7.txt) |
| react-router-dom | 7.18.7 | [MIT](licenses/npm/react-router-dom-7.18.7.txt) |
| recharts | 3.11.3 | [MIT](licenses/npm/recharts-3.11.3.txt) |
| redux | 5.0.1 | [MIT](licenses/npm/redux-5.0.1.txt) |
| redux-thunk | 3.1.0 | [MIT](licenses/npm/redux-thunk-3.1.0.txt) |
| reselect | 5.2.0 | [MIT](licenses/npm/reselect-5.2.0.txt) |
| resize-observer-polyfill | 1.5.1 | [MIT](licenses/npm/resize-observer-polyfill-1.5.1.txt) |
| scheduler | 0.23.2 | [MIT](licenses/npm/scheduler-0.23.2.txt) |
| scroll-into-view-if-needed | 3.2.1 | [MIT](licenses/npm/scroll-into-view-if-needed-3.2.1.txt) |
| set-cookie-parser | 2.7.3 | [MIT](licenses/npm/set-cookie-parser-2.7.3.txt) |
| string-convert | 0.2.1 | [MIT](licenses/npm/string-convert-0.2.1.txt) |
| stylis | 4.4.0 | [MIT](licenses/npm/stylis-4.4.0.txt) |
| throttle-debounce | 5.0.2 | [MIT](licenses/npm/throttle-debounce-5.0.2.txt) |
| tiny-invariant | 1.3.3 | [MIT](licenses/npm/tiny-invariant-1.3.3.txt) |
| toggle-selection | 1.0.6 | [MIT](licenses/npm/toggle-selection-1.0.6.txt) |
| use-sync-external-store | 1.7.0 | [MIT](licenses/npm/use-sync-external-store-1.7.0.txt) |
| victory-vendor | 38.1.1 | [MIT AND ISC AND BSD-3-Clause](licenses/npm/victory-vendor-38.1.1.txt) |
