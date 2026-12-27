# 第三方组件与版权声明

TGW 自身采用 [Apache-2.0](LICENSE)。下列组件归各自权利人所有。点击许可名称可查看版权声明、许可条款、免责声明及随附的 NOTICE、PATENTS 等内容。表中列出主许可，组件内部的其他许可见相应全文。

分发 TGW 时，请将 `LICENSE`、本文件和完整的 `licenses/` 目录随程序一同提供。更新依赖或更换构建平台后，请重新核对版本、许可和实际打包内容。

## 可选桌面入口

[桌面工程](desktop-starters/README.md)独立锁定版本。Electron 45.8.2 保留运行时随附的许可与 Chromium 声明。electron-builder 26.18.0 与 Tauri CLI 2.13.1 只用于开发构建。新增的随包依赖许可见 [licenses/desktop](licenses/desktop/)。

- Electron 窗口状态使用 electron-window-state 5.0.3、jsonfile 4.0.0、mkdirp 0.5.6、minimist 1.2.8（MIT）及 graceful-fs 4.2.12（Blue Oak 1.0.0）。
- Tauri 2.13.1、tauri-build 2.8.1 和官方插件 dialog 2.9.0、single-instance 2.5.5、window-state 2.5.1 采用 MIT 许可。正式分发前还需按目标系统核对 Rust 传递依赖、系统 WebView 与签名。

## 仓库中的工具与模板

[GitHub Spec Kit 1.4.0](https://github.com/github/spec-kit/blob/v1.4.0/LICENSE) 的脚本、模板及技能见 [.specify](.specify/) 和 [.claude/skills](.claude/skills/)，版本来自 [初始化记录](.specify/init-options.json)。Copyright GitHub, Inc.，采用 [MIT](licenses/spec-kit-MIT.txt)。

## Go 运行时与模块

依据 [go.mod](go.mod) 和本地 Windows 版的 `go version -m tgw.exe` 构建信息。另列模块清单中未出现在该构建中的依赖，包括 SDK 测试使用的模块。

### Windows 构建

| 组件 | 版本 | 许可与版权声明 |
| --- | --- | --- |
| Go | 1.26.11 | [BSD-3-Clause](licenses/go/Go-1.26.11.txt) |
| github.com/blevesearch/mmap-go | v1.2.0 | [BSD-3-Clause](licenses/go/github.com_blevesearch_mmap-go-v1.2.0.txt) |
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
| github.com/yuin/goldmark/v2 | v2.2.1 | [MIT](licenses/go/github.com_yuin_goldmark_v2-v2.2.1.txt) |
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
| znkr.io/diff | v1.1.4 | [Apache-2.0](licenses/go/znkr.io_diff-v1.1.4.txt) |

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

## OpenWorker 执行引擎（v0.4）

受管宿主 `tgw-openworker.exe` 与引擎的 runner `openworker-harness.exe` 依据 [third_party/openworker](third_party/openworker/) 的固定快照构建。上游 [OpenWorker](https://github.com/andrewyng/openworker)（提交 `5cc16c23c8dd9f196f26d341b825fac956fc9e7a`）采用 [MIT](third_party/openworker/LICENSE)，Copyright (c) 2024 Andrew Ng；TGW 对上游的改动以补丁形式保存在 [third_party/openworker/patches](third_party/openworker/patches/)。

根据两份锁文件与两个构建目标的依赖树（cargo tree --locked --target x86_64-pc-windows-gnu）收录真正链接进 runner（315 个包）与宿主（305 个包）的 crate，去重后 423 个版本。锁文件里其余包属于上游 workspace 的其他成员，不进发行包。此表由 [scripts/openworker-licenses.ps1](scripts/openworker-licenses.ps1) 生成。表中列出主许可，组件内部的其他许可见相应全文。

上游 workspace 的 9 个成员（`openworker-artifacts`、`openworker-compliance`、`openworker-guardrails`、`openworker-observability`、`openworker-runtime`、`openworker-sdk`、`openworker-store-postgres`、`openworker-telemetry`、`openworker-tools`）随两个可执行文件一起分发，采用 [MIT](licenses/openworker/openworker-MIT.txt)。

其中 11 个依赖的发布包里没有附许可文件（`agent-client-protocol`、`agent-client-protocol-derive`、`agent-client-protocol-schema`、`opentelemetry`、`opentelemetry-http`、`opentelemetry-otlp`、`opentelemetry-proto`、`opentelemetry_sdk`、`uuid-simd`、`vsimd`、`winapi-x86_64-pc-windows-gnu`），按各自声明的许可补入上游仓库的全文，来源逐个记在 [third_party/openworker/licenses-supplement/SOURCES.md](third_party/openworker/licenses-supplement/SOURCES.md)。

| 组件 | 版本 | 用于 | 许可与版权声明 |
| --- | --- | --- | --- |
| agent-client-protocol | 5.9.0 | 两者 | [Apache-2.0](licenses/openworker/agent-client-protocol-5.9.0.txt) |
| agent-client-protocol-derive | 5.9.0 | 两者 | [Apache-2.0](licenses/openworker/agent-client-protocol-derive-5.9.0.txt) |
| agent-client-protocol-schema | 1.25.0 | 两者 | [Apache-2.0](licenses/openworker/agent-client-protocol-schema-1.25.0.txt) |
| ahash | 0.8.12 | runner | [MIT OR Apache-2.0](licenses/openworker/ahash-0.8.12.txt) |
| ahash | 0.8.17 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/ahash-0.8.17.txt) |
| aho-corasick | 1.1.5 | 两者 | [Unlicense OR MIT](licenses/openworker/aho-corasick-1.1.5.txt) |
| ambient-authority | 0.0.2 | 两者 | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/ambient-authority-0.0.2.txt) |
| anstream | 1.0.0 | runner | [MIT OR Apache-2.0](licenses/openworker/anstream-1.0.0.txt) |
| anstream | 1.0.1 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/anstream-1.0.1.txt) |
| anstyle | 1.0.14 | runner | [MIT OR Apache-2.0](licenses/openworker/anstyle-1.0.14.txt) |
| anstyle | 1.0.15 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/anstyle-1.0.15.txt) |
| anstyle-parse | 1.0.0 | runner | [MIT OR Apache-2.0](licenses/openworker/anstyle-parse-1.0.0.txt) |
| anstyle-parse | 1.0.1 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/anstyle-parse-1.0.1.txt) |
| anstyle-query | 1.1.5 | runner | [MIT OR Apache-2.0](licenses/openworker/anstyle-query-1.1.5.txt) |
| anstyle-query | 1.1.6 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/anstyle-query-1.1.6.txt) |
| anstyle-wincon | 3.0.11 | runner | [MIT OR Apache-2.0](licenses/openworker/anstyle-wincon-3.0.11.txt) |
| anstyle-wincon | 3.0.12 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/anstyle-wincon-3.0.12.txt) |
| anyhow | 1.0.104 | runner | [MIT OR Apache-2.0](licenses/openworker/anyhow-1.0.104.txt) |
| anyhow | 1.0.105 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/anyhow-1.0.105.txt) |
| async-channel | 2.5.0 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/async-channel-2.5.0.txt) |
| async-stream | 0.3.6 | 两者 | [MIT](licenses/openworker/async-stream-0.3.6.txt) |
| async-stream-impl | 0.3.6 | 两者 | [MIT](licenses/openworker/async-stream-impl-0.3.6.txt) |
| async-task | 4.8.0 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/async-task-4.8.0.txt) |
| async-trait | 0.1.92 | 两者 | [MIT OR Apache-2.0](licenses/openworker/async-trait-0.1.92.txt) |
| atomic-waker | 1.1.2 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/atomic-waker-1.1.2.txt) |
| autocfg | 1.5.1 | runner | [Apache-2.0 OR MIT](licenses/openworker/autocfg-1.5.1.txt) |
| autocfg | 1.5.2 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/autocfg-1.5.2.txt) |
| axum | 0.7.9 | 两者 | [MIT](licenses/openworker/axum-0.7.9.txt) |
| axum-core | 0.4.5 | 两者 | [MIT](licenses/openworker/axum-core-0.4.5.txt) |
| base64 | 0.22.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/base64-0.22.1.txt) |
| base64 | 0.23.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/base64-0.23.1.txt) |
| bit-set | 0.8.0 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/bit-set-0.8.0.txt) |
| bit-vec | 0.8.0 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/bit-vec-0.8.0.txt) |
| bitflags | 2.13.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/bitflags-2.13.2.txt) |
| block-buffer | 0.10.4 | 两者 | [MIT OR Apache-2.0](licenses/openworker/block-buffer-0.10.4.txt) |
| block-buffer | 0.12.1 | runner | [MIT OR Apache-2.0](licenses/openworker/block-buffer-0.12.1.txt) |
| block-buffer | 0.12.2 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/block-buffer-0.12.2.txt) |
| blocking | 1.7.0 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/blocking-1.7.0.txt) |
| borrow-or-share | 0.2.4 | 两者 | [MIT-0](licenses/openworker/borrow-or-share-0.2.4.txt) |
| bstr | 1.13.1 | runner | [MIT OR Apache-2.0](licenses/openworker/bstr-1.13.1.txt) |
| bstr | 1.14.0 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/bstr-1.14.0.txt) |
| bytecount | 0.6.9 | 两者 | [Apache-2.0/MIT](licenses/openworker/bytecount-0.6.9.txt) |
| byteorder | 1.5.0 | runner | [Unlicense OR MIT](licenses/openworker/byteorder-1.5.0.txt) |
| byteorder | 1.5.1 | 宿主 | [Unlicense OR MIT](licenses/openworker/byteorder-1.5.1.txt) |
| bytes | 1.12.1 | runner | [MIT](licenses/openworker/bytes-1.12.1.txt) |
| bytes | 1.12.2 | 宿主 | [MIT](licenses/openworker/bytes-1.12.2.txt) |
| cap-primitives | 4.0.3 | 两者 | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/cap-primitives-4.0.3.txt) |
| cap-std | 4.0.3 | 两者 | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/cap-std-4.0.3.txt) |
| cc | 1.14.0 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/cc-1.14.0.txt) |
| cc | 1.5.1 | runner | [MIT OR Apache-2.0](licenses/openworker/cc-1.5.1.txt) |
| cfg-if | 1.0.5 | 两者 | [MIT OR Apache-2.0](licenses/openworker/cfg-if-1.0.5.txt) |
| chacha20 | 0.10.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/chacha20-0.10.2.txt) |
| clap | 4.6.10 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/clap-4.6.10.txt) |
| clap | 4.6.7 | runner | [MIT OR Apache-2.0](licenses/openworker/clap-4.6.7.txt) |
| clap_builder | 4.6.10 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/clap_builder-4.6.10.txt) |
| clap_builder | 4.6.7 | runner | [MIT OR Apache-2.0](licenses/openworker/clap_builder-4.6.7.txt) |
| clap_derive | 4.6.7 | runner | [MIT OR Apache-2.0](licenses/openworker/clap_derive-4.6.7.txt) |
| clap_derive | 4.6.9 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/clap_derive-4.6.9.txt) |
| clap_lex | 1.1.1 | runner | [MIT OR Apache-2.0](licenses/openworker/clap_lex-1.1.1.txt) |
| clap_lex | 1.1.2 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/clap_lex-1.1.2.txt) |
| cmov | 0.5.4 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/cmov-0.5.4.txt) |
| colorchoice | 1.0.5 | runner | [MIT OR Apache-2.0](licenses/openworker/colorchoice-1.0.5.txt) |
| colorchoice | 1.0.6 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/colorchoice-1.0.6.txt) |
| concurrent-queue | 2.5.0 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/concurrent-queue-2.5.0.txt) |
| const-oid | 0.10.2 | runner | [Apache-2.0 OR MIT](licenses/openworker/const-oid-0.10.2.txt) |
| const-oid | 0.10.3 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/const-oid-0.10.3.txt) |
| convert_case | 0.10.0 | 两者 | [MIT](licenses/openworker/convert_case-0.10.0.txt) |
| cpufeatures | 0.2.17 | 两者 | [MIT OR Apache-2.0](licenses/openworker/cpufeatures-0.2.17.txt) |
| cpufeatures | 0.3.1 | runner | [MIT OR Apache-2.0](licenses/openworker/cpufeatures-0.3.1.txt) |
| cpufeatures | 0.3.2 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/cpufeatures-0.3.2.txt) |
| crossbeam-deque | 0.8.8 | 两者 | [MIT OR Apache-2.0](licenses/openworker/crossbeam-deque-0.8.8.txt) |
| crossbeam-epoch | 0.9.21 | 两者 | [MIT OR Apache-2.0](licenses/openworker/crossbeam-epoch-0.9.21.txt) |
| crossbeam-utils | 0.8.23 | 两者 | [MIT OR Apache-2.0](licenses/openworker/crossbeam-utils-0.8.23.txt) |
| crypto-common | 0.1.7 | 两者 | [MIT OR Apache-2.0](licenses/openworker/crypto-common-0.1.7.txt) |
| crypto-common | 0.2.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/crypto-common-0.2.2.txt) |
| ctutils | 0.4.3 | runner | [Apache-2.0 OR MIT](licenses/openworker/ctutils-0.4.3.txt) |
| ctutils | 0.4.9 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/ctutils-0.4.9.txt) |
| darling | 0.24.1 | 两者 | [MIT](licenses/openworker/darling-0.24.1.txt) |
| darling_core | 0.24.1 | 两者 | [MIT](licenses/openworker/darling_core-0.24.1.txt) |
| darling_macro | 0.24.1 | 两者 | [MIT](licenses/openworker/darling_macro-0.24.1.txt) |
| derive_more | 2.1.1 | 两者 | [MIT](licenses/openworker/derive_more-2.1.1.txt) |
| derive_more-impl | 2.1.1 | 两者 | [MIT](licenses/openworker/derive_more-impl-2.1.1.txt) |
| digest | 0.10.7 | 两者 | [MIT OR Apache-2.0](licenses/openworker/digest-0.10.7.txt) |
| digest | 0.11.3 | 两者 | [MIT OR Apache-2.0](licenses/openworker/digest-0.11.3.txt) |
| displaydoc | 0.2.7 | 两者 | [MIT OR Apache-2.0](licenses/openworker/displaydoc-0.2.7.txt) |
| either | 1.18.0 | runner | [MIT OR Apache-2.0](licenses/openworker/either-1.18.0.txt) |
| either | 1.19.0 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/either-1.19.0.txt) |
| email_address | 0.2.10 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/email_address-0.2.10.txt) |
| email_address | 0.2.9 | runner | [MIT](licenses/openworker/email_address-0.2.9.txt) |
| equivalent | 1.0.2 | runner | [Apache-2.0 OR MIT](licenses/openworker/equivalent-1.0.2.txt) |
| equivalent | 1.0.3 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/equivalent-1.0.3.txt) |
| event-listener | 5.4.2 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/event-listener-5.4.2.txt) |
| event-listener-strategy | 0.5.4 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/event-listener-strategy-0.5.4.txt) |
| fallible-iterator | 0.2.0 | 两者 | [MIT/Apache-2.0](licenses/openworker/fallible-iterator-0.2.0.txt) |
| fallible-iterator | 0.3.0 | 两者 | [MIT/Apache-2.0](licenses/openworker/fallible-iterator-0.3.0.txt) |
| fallible-streaming-iterator | 0.1.9 | 两者 | [MIT/Apache-2.0](licenses/openworker/fallible-streaming-iterator-0.1.9.txt) |
| fancy-regex | 0.16.2 | 两者 | [MIT](licenses/openworker/fancy-regex-0.16.2.txt) |
| fastrand | 2.5.0 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/fastrand-2.5.0.txt) |
| find-msvc-tools | 0.1.14 | runner | [MIT OR Apache-2.0](licenses/openworker/find-msvc-tools-0.1.14.txt) |
| find-msvc-tools | 0.1.18 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/find-msvc-tools-0.1.18.txt) |
| fixedbitset | 0.5.9 | 两者 | [MIT OR Apache-2.0](licenses/openworker/fixedbitset-0.5.9.txt) |
| fluent-uri | 0.3.2 | 两者 | [MIT](licenses/openworker/fluent-uri-0.3.2.txt) |
| fnv | 1.0.7 | 两者 | [Apache-2.0 / MIT](licenses/openworker/fnv-1.0.7.txt) |
| foldhash | 0.2.0 | 宿主 | [Zlib](licenses/openworker/foldhash-0.2.0.txt) |
| form_urlencoded | 1.2.2 | runner | [MIT OR Apache-2.0](licenses/openworker/form_urlencoded-1.2.2.txt) |
| form_urlencoded | 1.2.3 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/form_urlencoded-1.2.3.txt) |
| fraction | 0.15.4 | 两者 | [MIT OR Apache-2.0](licenses/openworker/fraction-0.15.4.txt) |
| fs-set-times | 0.20.3 | runner | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/fs-set-times-0.20.3.txt) |
| fs-set-times | 0.20.4 | 宿主 | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/fs-set-times-0.20.4.txt) |
| fs2 | 0.4.3 | 两者 | [MIT/Apache-2.0](licenses/openworker/fs2-0.4.3.txt) |
| futures | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-0.3.34.txt) |
| futures-channel | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-channel-0.3.34.txt) |
| futures-concurrency | 7.7.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-concurrency-7.7.1.txt) |
| futures-core | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-core-0.3.34.txt) |
| futures-executor | 0.3.34 | runner | [MIT OR Apache-2.0](licenses/openworker/futures-executor-0.3.34.txt) |
| futures-io | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-io-0.3.34.txt) |
| futures-lite | 2.7.0 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/futures-lite-2.7.0.txt) |
| futures-macro | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-macro-0.3.34.txt) |
| futures-sink | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-sink-0.3.34.txt) |
| futures-task | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-task-0.3.34.txt) |
| futures-util | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/futures-util-0.3.34.txt) |
| generic-array | 0.14.7 | 两者 | [MIT](licenses/openworker/generic-array-0.14.7.txt) |
| getrandom | 0.2.17 | 两者 | [MIT OR Apache-2.0](licenses/openworker/getrandom-0.2.17.txt) |
| getrandom | 0.3.4 | runner | [MIT OR Apache-2.0](licenses/openworker/getrandom-0.3.4.txt) |
| getrandom | 0.4.3 | runner | [MIT OR Apache-2.0](licenses/openworker/getrandom-0.4.3.txt) |
| getrandom | 0.4.4 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/getrandom-0.4.4.txt) |
| globset | 0.4.20 | runner | [Unlicense OR MIT](licenses/openworker/globset-0.4.20.txt) |
| globset | 0.4.22 | 宿主 | [Unlicense OR MIT](licenses/openworker/globset-0.4.22.txt) |
| h2 | 0.4.19 | runner | [MIT](licenses/openworker/h2-0.4.19.txt) |
| h2 | 0.4.21 | 宿主 | [MIT](licenses/openworker/h2-0.4.21.txt) |
| hashbrown | 0.12.3 | 两者 | [MIT OR Apache-2.0](licenses/openworker/hashbrown-0.12.3.txt) |
| hashbrown | 0.14.5 | 两者 | [MIT OR Apache-2.0](licenses/openworker/hashbrown-0.14.5.txt) |
| hashbrown | 0.17.1 | runner | [MIT OR Apache-2.0](licenses/openworker/hashbrown-0.17.1.txt) |
| hashbrown | 0.17.2 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/hashbrown-0.17.2.txt) |
| hashlink | 0.9.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/hashlink-0.9.1.txt) |
| heck | 0.5.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/heck-0.5.0.txt) |
| hmac | 0.13.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/hmac-0.13.0.txt) |
| http | 1.5.0 | runner | [MIT OR Apache-2.0](licenses/openworker/http-1.5.0.txt) |
| http | 1.6.0 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/http-1.6.0.txt) |
| http-body | 1.1.0 | 两者 | [MIT](licenses/openworker/http-body-1.1.0.txt) |
| http-body-util | 0.1.5 | 两者 | [MIT](licenses/openworker/http-body-util-0.1.5.txt) |
| httparse | 1.10.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/httparse-1.10.1.txt) |
| httpdate | 1.0.3 | runner | [MIT OR Apache-2.0](licenses/openworker/httpdate-1.0.3.txt) |
| httpdate | 1.0.4 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/httpdate-1.0.4.txt) |
| hybrid-array | 0.4.15 | runner | [MIT OR Apache-2.0](licenses/openworker/hybrid-array-0.4.15.txt) |
| hybrid-array | 0.4.16 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/hybrid-array-0.4.16.txt) |
| hyper | 1.11.1 | runner | [MIT](licenses/openworker/hyper-1.11.1.txt) |
| hyper | 1.13.1 | 宿主 | [MIT](licenses/openworker/hyper-1.13.1.txt) |
| hyper-rustls | 0.27.10 | runner | [Apache-2.0 OR ISC OR MIT](licenses/openworker/hyper-rustls-0.27.10.txt) |
| hyper-rustls | 0.27.11 | 宿主 | [Apache-2.0 OR ISC OR MIT](licenses/openworker/hyper-rustls-0.27.11.txt) |
| hyper-timeout | 0.5.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/hyper-timeout-0.5.2.txt) |
| hyper-util | 0.1.21 | runner | [MIT](licenses/openworker/hyper-util-0.1.21.txt) |
| hyper-util | 0.1.22 | 宿主 | [MIT](licenses/openworker/hyper-util-0.1.22.txt) |
| icu_collections | 2.3.0 | runner | [Unicode-3.0](licenses/openworker/icu_collections-2.3.0.txt) |
| icu_collections | 2.4.0 | 宿主 | [Unicode-3.0](licenses/openworker/icu_collections-2.4.0.txt) |
| icu_locale_core | 2.3.0 | runner | [Unicode-3.0](licenses/openworker/icu_locale_core-2.3.0.txt) |
| icu_locale_core | 2.4.0 | 宿主 | [Unicode-3.0](licenses/openworker/icu_locale_core-2.4.0.txt) |
| icu_normalizer | 2.3.0 | runner | [Unicode-3.0](licenses/openworker/icu_normalizer-2.3.0.txt) |
| icu_normalizer | 2.4.0 | 宿主 | [Unicode-3.0](licenses/openworker/icu_normalizer-2.4.0.txt) |
| icu_normalizer_data | 2.3.0 | runner | [Unicode-3.0](licenses/openworker/icu_normalizer_data-2.3.0.txt) |
| icu_normalizer_data | 2.4.0 | 宿主 | [Unicode-3.0](licenses/openworker/icu_normalizer_data-2.4.0.txt) |
| icu_properties | 2.3.0 | runner | [Unicode-3.0](licenses/openworker/icu_properties-2.3.0.txt) |
| icu_properties | 2.4.0 | 宿主 | [Unicode-3.0](licenses/openworker/icu_properties-2.4.0.txt) |
| icu_properties_data | 2.3.0 | runner | [Unicode-3.0](licenses/openworker/icu_properties_data-2.3.0.txt) |
| icu_properties_data | 2.4.0 | 宿主 | [Unicode-3.0](licenses/openworker/icu_properties_data-2.4.0.txt) |
| icu_provider | 2.3.1 | runner | [Unicode-3.0](licenses/openworker/icu_provider-2.3.1.txt) |
| icu_provider | 2.4.0 | 宿主 | [Unicode-3.0](licenses/openworker/icu_provider-2.4.0.txt) |
| ident_case | 1.0.1 | 两者 | [MIT/Apache-2.0](licenses/openworker/ident_case-1.0.1.txt) |
| idna | 1.1.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/idna-1.1.0.txt) |
| idna_adapter | 1.2.2 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/idna_adapter-1.2.2.txt) |
| ignore | 0.4.33 | runner | [Unlicense OR MIT](licenses/openworker/ignore-0.4.33.txt) |
| ignore | 0.4.35 | 宿主 | [Unlicense OR MIT](licenses/openworker/ignore-0.4.35.txt) |
| indexmap | 1.9.3 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/indexmap-1.9.3.txt) |
| indexmap | 2.14.2 | runner | [Apache-2.0 OR MIT](licenses/openworker/indexmap-2.14.2.txt) |
| indexmap | 2.15.0 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/indexmap-2.15.0.txt) |
| io-extras | 0.19.0 | runner | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/io-extras-0.19.0.txt) |
| io-extras | 0.19.1 | 宿主 | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/io-extras-0.19.1.txt) |
| io-lifetimes | 2.0.4 | 两者 | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/io-lifetimes-2.0.4.txt) |
| io-lifetimes | 3.0.1 | runner | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/io-lifetimes-3.0.1.txt) |
| io-lifetimes | 3.0.2 | 宿主 | [Apache-2.0 WITH LLVM-exception OR Apache-2.0 OR MIT](licenses/openworker/io-lifetimes-3.0.2.txt) |
| ipnet | 2.12.2 | runner | [MIT OR Apache-2.0](licenses/openworker/ipnet-2.12.2.txt) |
| ipnet | 2.12.3 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/ipnet-2.12.3.txt) |
| is_terminal_polyfill | 1.70.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/is_terminal_polyfill-1.70.2.txt) |
| itertools | 0.14.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/itertools-0.14.0.txt) |
| itoa | 1.0.18 | runner | [MIT OR Apache-2.0](licenses/openworker/itoa-1.0.18.txt) |
| itoa | 1.0.19 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/itoa-1.0.19.txt) |
| jsonschema | 0.33.0 | 两者 | [MIT](licenses/openworker/jsonschema-0.33.0.txt) |
| lazy_static | 1.5.0 | runner | [MIT OR Apache-2.0](licenses/openworker/lazy_static-1.5.0.txt) |
| lazy_static | 1.5.1 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/lazy_static-1.5.1.txt) |
| libc | 0.2.189 | runner | [MIT OR Apache-2.0](licenses/openworker/libc-0.2.189.txt) |
| libc | 0.2.191 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/libc-0.2.191.txt) |
| libsqlite3-sys | 0.30.1 | 两者 | [MIT](licenses/openworker/libsqlite3-sys-0.30.1.txt) |
| litemap | 0.8.3 | 两者 | [Unicode-3.0](licenses/openworker/litemap-0.8.3.txt) |
| lock_api | 0.4.14 | 两者 | [MIT OR Apache-2.0](licenses/openworker/lock_api-0.4.14.txt) |
| log | 0.4.34 | runner | [MIT OR Apache-2.0](licenses/openworker/log-0.4.34.txt) |
| log | 0.4.35 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/log-0.4.35.txt) |
| matchit | 0.7.3 | 两者 | [MIT AND BSD-3-Clause](licenses/openworker/matchit-0.7.3.txt) |
| maybe-owned | 0.3.4 | 两者 | [MIT OR Apache-2.0](licenses/openworker/maybe-owned-0.3.4.txt) |
| md-5 | 0.11.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/md-5-0.11.0.txt) |
| memchr | 2.8.3 | runner | [Unlicense OR MIT](licenses/openworker/memchr-2.8.3.txt) |
| memchr | 2.8.4 | 宿主 | [Unlicense OR MIT](licenses/openworker/memchr-2.8.4.txt) |
| mime | 0.3.17 | runner | [MIT OR Apache-2.0](licenses/openworker/mime-0.3.17.txt) |
| mime | 0.3.18 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/mime-0.3.18.txt) |
| mio | 1.2.3 | runner | [MIT](licenses/openworker/mio-1.2.3.txt) |
| mio | 1.2.6 | 宿主 | [MIT](licenses/openworker/mio-1.2.6.txt) |
| native-tls | 0.2.18 | 两者 | [MIT OR Apache-2.0](licenses/openworker/native-tls-0.2.18.txt) |
| num | 0.4.3 | 两者 | [MIT OR Apache-2.0](licenses/openworker/num-0.4.3.txt) |
| num-bigint | 0.4.8 | 两者 | [MIT OR Apache-2.0](licenses/openworker/num-bigint-0.4.8.txt) |
| num-cmp | 0.1.0 | 两者 | [MIT/Apache-2.0](licenses/openworker/num-cmp-0.1.0.txt) |
| num-complex | 0.4.6 | 两者 | [MIT OR Apache-2.0](licenses/openworker/num-complex-0.4.6.txt) |
| num-integer | 0.1.47 | 两者 | [MIT OR Apache-2.0](licenses/openworker/num-integer-0.1.47.txt) |
| num-iter | 0.1.46 | 两者 | [MIT OR Apache-2.0](licenses/openworker/num-iter-0.1.46.txt) |
| num-rational | 0.4.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/num-rational-0.4.2.txt) |
| num-traits | 0.2.19 | 两者 | [MIT OR Apache-2.0](licenses/openworker/num-traits-0.2.19.txt) |
| once_cell | 1.21.4 | 两者 | [MIT OR Apache-2.0](licenses/openworker/once_cell-1.21.4.txt) |
| once_cell_polyfill | 1.70.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/once_cell_polyfill-1.70.2.txt) |
| opentelemetry | 0.33.1 | runner | [Apache-2.0](licenses/openworker/opentelemetry-0.33.1.txt) |
| opentelemetry-http | 0.33.1 | runner | [Apache-2.0](licenses/openworker/opentelemetry-http-0.33.1.txt) |
| opentelemetry-otlp | 0.33.1 | runner | [Apache-2.0](licenses/openworker/opentelemetry-otlp-0.33.1.txt) |
| opentelemetry-proto | 0.33.1 | runner | [Apache-2.0](licenses/openworker/opentelemetry-proto-0.33.1.txt) |
| opentelemetry_sdk | 0.33.1 | runner | [Apache-2.0](licenses/openworker/opentelemetry_sdk-0.33.1.txt) |
| openworker-artifacts | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| openworker-compliance | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| openworker-guardrails | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| openworker-observability | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| openworker-runtime | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| openworker-sdk | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| openworker-store-postgres | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| openworker-telemetry | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| openworker-tools | 0.1.0-beta.7 | 两者 | [MIT](licenses/openworker/openworker-MIT.txt) |
| outref | 0.5.2 | 两者 | [MIT](licenses/openworker/outref-0.5.2.txt) |
| parking | 2.2.1 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/parking-2.2.1.txt) |
| parking_lot | 0.12.5 | 两者 | [MIT OR Apache-2.0](licenses/openworker/parking_lot-0.12.5.txt) |
| parking_lot_core | 0.9.12 | 两者 | [MIT OR Apache-2.0](licenses/openworker/parking_lot_core-0.9.12.txt) |
| percent-encoding | 2.3.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/percent-encoding-2.3.2.txt) |
| phf | 0.13.1 | 两者 | [MIT](licenses/openworker/phf-0.13.1.txt) |
| phf_shared | 0.13.1 | 两者 | [MIT](licenses/openworker/phf_shared-0.13.1.txt) |
| pin-project | 1.1.13 | runner | [Apache-2.0 OR MIT](licenses/openworker/pin-project-1.1.13.txt) |
| pin-project | 1.2.0 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/pin-project-1.2.0.txt) |
| pin-project-internal | 1.1.13 | runner | [Apache-2.0 OR MIT](licenses/openworker/pin-project-internal-1.1.13.txt) |
| pin-project-internal | 1.2.0 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/pin-project-internal-1.2.0.txt) |
| pin-project-lite | 0.2.17 | runner | [Apache-2.0 OR MIT](licenses/openworker/pin-project-lite-0.2.17.txt) |
| pin-project-lite | 0.2.19 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/pin-project-lite-0.2.19.txt) |
| piper | 0.2.5 | 两者 | [MIT OR Apache-2.0](licenses/openworker/piper-0.2.5.txt) |
| pkg-config | 0.3.34 | 两者 | [MIT OR Apache-2.0](licenses/openworker/pkg-config-0.3.34.txt) |
| postgres | 0.19.14 | runner | [MIT OR Apache-2.0](licenses/openworker/postgres-0.19.14.txt) |
| postgres | 0.19.15 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/postgres-0.19.15.txt) |
| postgres-native-tls | 0.5.3 | 两者 | [MIT OR Apache-2.0](licenses/openworker/postgres-native-tls-0.5.3.txt) |
| postgres-protocol | 0.6.12 | runner | [MIT OR Apache-2.0](licenses/openworker/postgres-protocol-0.6.12.txt) |
| postgres-protocol | 0.6.13 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/postgres-protocol-0.6.13.txt) |
| postgres-types | 0.2.14 | runner | [MIT OR Apache-2.0](licenses/openworker/postgres-types-0.2.14.txt) |
| postgres-types | 0.2.15 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/postgres-types-0.2.15.txt) |
| potential_utf | 0.1.6 | 两者 | [Unicode-3.0](licenses/openworker/potential_utf-0.1.6.txt) |
| ppv-lite86 | 0.2.21 | 两者 | [MIT OR Apache-2.0](licenses/openworker/ppv-lite86-0.2.21.txt) |
| proc-macro2 | 1.0.107 | 两者 | [MIT OR Apache-2.0](licenses/openworker/proc-macro2-1.0.107.txt) |
| prost | 0.13.5 | 两者 | [Apache-2.0](licenses/openworker/prost-0.13.5.txt) |
| prost | 0.14.4 | runner | [Apache-2.0](licenses/openworker/prost-0.14.4.txt) |
| prost-derive | 0.13.5 | 两者 | [Apache-2.0](licenses/openworker/prost-derive-0.13.5.txt) |
| prost-derive | 0.14.4 | runner | [Apache-2.0](licenses/openworker/prost-derive-0.14.4.txt) |
| quote | 1.0.47 | 两者 | [MIT OR Apache-2.0](licenses/openworker/quote-1.0.47.txt) |
| rand | 0.10.3 | runner | [MIT OR Apache-2.0](licenses/openworker/rand-0.10.3.txt) |
| rand | 0.10.5 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/rand-0.10.5.txt) |
| rand | 0.8.8 | 两者 | [MIT OR Apache-2.0](licenses/openworker/rand-0.8.8.txt) |
| rand | 0.9.5 | runner | [MIT OR Apache-2.0](licenses/openworker/rand-0.9.5.txt) |
| rand_chacha | 0.3.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/rand_chacha-0.3.1.txt) |
| rand_chacha | 0.9.0 | runner | [MIT OR Apache-2.0](licenses/openworker/rand_chacha-0.9.0.txt) |
| rand_core | 0.10.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/rand_core-0.10.1.txt) |
| rand_core | 0.6.4 | 两者 | [MIT OR Apache-2.0](licenses/openworker/rand_core-0.6.4.txt) |
| rand_core | 0.9.5 | runner | [MIT OR Apache-2.0](licenses/openworker/rand_core-0.9.5.txt) |
| ref-cast | 1.0.27 | 两者 | [MIT OR Apache-2.0](licenses/openworker/ref-cast-1.0.27.txt) |
| ref-cast-impl | 1.0.27 | 两者 | [MIT OR Apache-2.0](licenses/openworker/ref-cast-impl-1.0.27.txt) |
| referencing | 0.33.0 | 两者 | [MIT](licenses/openworker/referencing-0.33.0.txt) |
| regex | 1.13.1 | runner | [MIT OR Apache-2.0](licenses/openworker/regex-1.13.1.txt) |
| regex | 1.13.2 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/regex-1.13.2.txt) |
| regex-automata | 0.4.18 | runner | [MIT OR Apache-2.0](licenses/openworker/regex-automata-0.4.18.txt) |
| regex-automata | 0.4.19 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/regex-automata-0.4.19.txt) |
| regex-syntax | 0.8.11 | runner | [MIT OR Apache-2.0](licenses/openworker/regex-syntax-0.8.11.txt) |
| regex-syntax | 0.8.12 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/regex-syntax-0.8.12.txt) |
| reqwest | 0.12.28 | 两者 | [MIT OR Apache-2.0](licenses/openworker/reqwest-0.12.28.txt) |
| ring | 0.17.14 | 两者 | [Apache-2.0 AND ISC](licenses/openworker/ring-0.17.14.txt) |
| rusqlite | 0.32.1 | 两者 | [MIT](licenses/openworker/rusqlite-0.32.1.txt) |
| rustc-hash | 2.1.3 | runner | [Apache-2.0 OR MIT](licenses/openworker/rustc-hash-2.1.3.txt) |
| rustc-hash | 2.1.5 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/rustc-hash-2.1.5.txt) |
| rustc_version | 0.4.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/rustc_version-0.4.1.txt) |
| rustls | 0.23.45 | runner | [Apache-2.0 OR ISC OR MIT](licenses/openworker/rustls-0.23.45.txt) |
| rustls | 0.23.49 | 宿主 | [Apache-2.0 OR ISC OR MIT](licenses/openworker/rustls-0.23.49.txt) |
| rustls-native-certs | 0.8.4 | runner | [Apache-2.0 OR ISC OR MIT](licenses/openworker/rustls-native-certs-0.8.4.txt) |
| rustls-native-certs | 0.8.5 | 宿主 | [Apache-2.0 OR ISC OR MIT](licenses/openworker/rustls-native-certs-0.8.5.txt) |
| rustls-pemfile | 2.2.0 | 两者 | [Apache-2.0 OR ISC OR MIT](licenses/openworker/rustls-pemfile-2.2.0.txt) |
| rustls-pki-types | 1.15.1 | runner | [MIT OR Apache-2.0](licenses/openworker/rustls-pki-types-1.15.1.txt) |
| rustls-pki-types | 1.16.0 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/rustls-pki-types-1.16.0.txt) |
| rustls-webpki | 0.103.15 | runner | [ISC](licenses/openworker/rustls-webpki-0.103.15.txt) |
| rustls-webpki | 0.103.17 | 宿主 | [ISC](licenses/openworker/rustls-webpki-0.103.17.txt) |
| rustversion | 1.0.23 | 两者 | [MIT OR Apache-2.0](licenses/openworker/rustversion-1.0.23.txt) |
| ryu | 1.0.23 | 两者 | [Apache-2.0 OR BSL-1.0](licenses/openworker/ryu-1.0.23.txt) |
| same-file | 1.0.6 | 两者 | [Unlicense/MIT](licenses/openworker/same-file-1.0.6.txt) |
| schannel | 0.1.29 | runner | [MIT](licenses/openworker/schannel-0.1.29.txt) |
| schannel | 0.1.31 | 宿主 | [MIT](licenses/openworker/schannel-0.1.31.txt) |
| scopeguard | 1.2.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/scopeguard-1.2.0.txt) |
| semver | 1.0.28 | 两者 | [MIT OR Apache-2.0](licenses/openworker/semver-1.0.28.txt) |
| serde | 1.0.229 | runner | [MIT OR Apache-2.0](licenses/openworker/serde-1.0.229.txt) |
| serde | 1.0.230 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/serde-1.0.230.txt) |
| serde_core | 1.0.229 | runner | [MIT OR Apache-2.0](licenses/openworker/serde_core-1.0.229.txt) |
| serde_core | 1.0.230 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/serde_core-1.0.230.txt) |
| serde_derive | 1.0.229 | runner | [MIT OR Apache-2.0](licenses/openworker/serde_derive-1.0.229.txt) |
| serde_derive | 1.0.230 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/serde_derive-1.0.230.txt) |
| serde_json | 1.0.151 | runner | [MIT OR Apache-2.0](licenses/openworker/serde_json-1.0.151.txt) |
| serde_json | 1.0.157 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/serde_json-1.0.157.txt) |
| serde_urlencoded | 0.7.1 | 两者 | [MIT/Apache-2.0](licenses/openworker/serde_urlencoded-0.7.1.txt) |
| serde_with | 3.25.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/serde_with-3.25.0.txt) |
| serde_with_macros | 3.25.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/serde_with_macros-3.25.0.txt) |
| serde_yaml | 0.9.34+deprecated | 两者 | [MIT OR Apache-2.0](licenses/openworker/serde_yaml-0.9.34+deprecated.txt) |
| sha2 | 0.10.9 | 两者 | [MIT OR Apache-2.0](licenses/openworker/sha2-0.10.9.txt) |
| sha2 | 0.11.0 | runner | [MIT OR Apache-2.0](licenses/openworker/sha2-0.11.0.txt) |
| sha2 | 0.11.3 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/sha2-0.11.3.txt) |
| shlex | 2.0.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/shlex-2.0.1.txt) |
| siphasher | 1.0.4 | runner | [MIT OR Apache-2.0](licenses/openworker/siphasher-1.0.4.txt) |
| siphasher | 1.0.5 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/siphasher-1.0.5.txt) |
| slab | 0.4.12 | 两者 | [MIT](licenses/openworker/slab-0.4.12.txt) |
| smallvec | 1.16.2 | runner | [MIT OR Apache-2.0](licenses/openworker/smallvec-1.16.2.txt) |
| smallvec | 1.16.6 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/smallvec-1.16.6.txt) |
| socket2 | 0.5.10 | 两者 | [MIT OR Apache-2.0](licenses/openworker/socket2-0.5.10.txt) |
| socket2 | 0.6.5 | runner | [MIT OR Apache-2.0](licenses/openworker/socket2-0.6.5.txt) |
| socket2 | 0.6.7 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/socket2-0.6.7.txt) |
| stable_deref_trait | 1.2.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/stable_deref_trait-1.2.1.txt) |
| stringprep | 0.1.5 | 两者 | [MIT/Apache-2.0](licenses/openworker/stringprep-0.1.5.txt) |
| strsim | 0.11.1 | 两者 | [MIT](licenses/openworker/strsim-0.11.1.txt) |
| strum | 0.28.0 | 两者 | [MIT](licenses/openworker/strum-0.28.0.txt) |
| strum_macros | 0.28.0 | 两者 | [MIT](licenses/openworker/strum_macros-0.28.0.txt) |
| subtle | 2.6.1 | 两者 | [BSD-3-Clause](licenses/openworker/subtle-2.6.1.txt) |
| syn | 2.0.119 | 两者 | [MIT OR Apache-2.0](licenses/openworker/syn-2.0.119.txt) |
| syn | 3.0.10 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/syn-3.0.10.txt) |
| syn | 3.0.6 | runner | [MIT OR Apache-2.0](licenses/openworker/syn-3.0.6.txt) |
| sync_wrapper | 1.0.2 | runner | [Apache-2.0](licenses/openworker/sync_wrapper-1.0.2.txt) |
| sync_wrapper | 1.0.3 | 宿主 | [Apache-2.0](licenses/openworker/sync_wrapper-1.0.3.txt) |
| synstructure | 0.14.0 | 两者 | [MIT](licenses/openworker/synstructure-0.14.0.txt) |
| thiserror | 2.0.21 | runner | [MIT OR Apache-2.0](licenses/openworker/thiserror-2.0.21.txt) |
| thiserror-impl | 2.0.21 | runner | [MIT OR Apache-2.0](licenses/openworker/thiserror-impl-2.0.21.txt) |
| tinystr | 0.8.4 | runner | [Unicode-3.0](licenses/openworker/tinystr-0.8.4.txt) |
| tinystr | 0.8.5 | 宿主 | [Unicode-3.0](licenses/openworker/tinystr-0.8.5.txt) |
| tinyvec | 1.13.3 | 两者 | [Zlib OR Apache-2.0 OR MIT](licenses/openworker/tinyvec-1.13.3.txt) |
| tokio | 1.54.1 | runner | [MIT](licenses/openworker/tokio-1.54.1.txt) |
| tokio | 1.54.2 | 宿主 | [MIT](licenses/openworker/tokio-1.54.2.txt) |
| tokio-macros | 2.7.2 | 两者 | [MIT](licenses/openworker/tokio-macros-2.7.2.txt) |
| tokio-native-tls | 0.3.1 | 两者 | [MIT](licenses/openworker/tokio-native-tls-0.3.1.txt) |
| tokio-postgres | 0.7.18 | runner | [MIT OR Apache-2.0](licenses/openworker/tokio-postgres-0.7.18.txt) |
| tokio-postgres | 0.7.19 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/tokio-postgres-0.7.19.txt) |
| tokio-rustls | 0.26.6 | 两者 | [MIT OR Apache-2.0](licenses/openworker/tokio-rustls-0.26.6.txt) |
| tokio-stream | 0.1.19 | 两者 | [MIT](licenses/openworker/tokio-stream-0.1.19.txt) |
| tokio-util | 0.7.19 | runner | [MIT](licenses/openworker/tokio-util-0.7.19.txt) |
| tokio-util | 0.7.20 | 宿主 | [MIT](licenses/openworker/tokio-util-0.7.20.txt) |
| tonic | 0.12.3 | 两者 | [MIT](licenses/openworker/tonic-0.12.3.txt) |
| tower | 0.4.13 | 两者 | [MIT](licenses/openworker/tower-0.4.13.txt) |
| tower | 0.5.3 | 两者 | [MIT](licenses/openworker/tower-0.5.3.txt) |
| tower-http | 0.6.11 | 两者 | [MIT](licenses/openworker/tower-http-0.6.11.txt) |
| tower-layer | 0.3.3 | 两者 | [MIT](licenses/openworker/tower-layer-0.3.3.txt) |
| tower-service | 0.3.3 | 两者 | [MIT](licenses/openworker/tower-service-0.3.3.txt) |
| tracing | 0.1.44 | runner | [MIT](licenses/openworker/tracing-0.1.44.txt) |
| tracing | 0.1.45 | 宿主 | [MIT](licenses/openworker/tracing-0.1.45.txt) |
| tracing-attributes | 0.1.31 | runner | [MIT](licenses/openworker/tracing-attributes-0.1.31.txt) |
| tracing-attributes | 0.1.32 | 宿主 | [MIT](licenses/openworker/tracing-attributes-0.1.32.txt) |
| tracing-core | 0.1.36 | runner | [MIT](licenses/openworker/tracing-core-0.1.36.txt) |
| tracing-core | 0.1.37 | 宿主 | [MIT](licenses/openworker/tracing-core-0.1.37.txt) |
| try-lock | 0.2.5 | 两者 | [MIT](licenses/openworker/try-lock-0.2.5.txt) |
| typenum | 1.20.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/typenum-1.20.1.txt) |
| unicode-bidi | 0.3.18 | 两者 | [MIT OR Apache-2.0](licenses/openworker/unicode-bidi-0.3.18.txt) |
| unicode-ident | 1.0.26 | runner | [(MIT OR Apache-2.0) AND Unicode-3.0](licenses/openworker/unicode-ident-1.0.26.txt) |
| unicode-ident | 1.0.27 | 宿主 | [(MIT OR Apache-2.0) AND Unicode-3.0](licenses/openworker/unicode-ident-1.0.27.txt) |
| unicode-normalization | 0.1.25 | runner | [MIT OR Apache-2.0](licenses/openworker/unicode-normalization-0.1.25.txt) |
| unicode-normalization | 0.1.26 | 宿主 | [(MIT OR Apache-2.0) AND Unicode-3.0](licenses/openworker/unicode-normalization-0.1.26.txt) |
| unicode-properties | 0.1.4 | runner | [MIT/Apache-2.0](licenses/openworker/unicode-properties-0.1.4.txt) |
| unicode-properties | 0.1.5 | 宿主 | [(MIT OR Apache-2.0) AND Unicode-3.0](licenses/openworker/unicode-properties-0.1.5.txt) |
| unicode-segmentation | 1.14.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/unicode-segmentation-1.14.0.txt) |
| unicode-xid | 0.2.6 | 两者 | [MIT OR Apache-2.0](licenses/openworker/unicode-xid-0.2.6.txt) |
| unsafe-libyaml | 0.2.11 | 两者 | [MIT](licenses/openworker/unsafe-libyaml-0.2.11.txt) |
| untrusted | 0.9.0 | 两者 | [ISC](licenses/openworker/untrusted-0.9.0.txt) |
| url | 2.5.8 | runner | [MIT OR Apache-2.0](licenses/openworker/url-2.5.8.txt) |
| url | 2.5.9 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/url-2.5.9.txt) |
| utf8_iter | 1.0.4 | runner | [Apache-2.0 OR MIT](licenses/openworker/utf8_iter-1.0.4.txt) |
| utf8_iter | 1.1.0 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/utf8_iter-1.1.0.txt) |
| utf8parse | 0.2.2 | 两者 | [Apache-2.0 OR MIT](licenses/openworker/utf8parse-0.2.2.txt) |
| utf_types | 1.0.0 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/utf_types-1.0.0.txt) |
| uuid | 1.26.1 | runner | [Apache-2.0 OR MIT](licenses/openworker/uuid-1.26.1.txt) |
| uuid | 1.29.3 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/uuid-1.29.3.txt) |
| uuid-simd | 0.8.0 | 两者 | [MIT](licenses/openworker/uuid-simd-0.8.0.txt) |
| vcpkg | 0.2.15 | 两者 | [MIT/Apache-2.0](licenses/openworker/vcpkg-0.2.15.txt) |
| version_check | 0.9.5 | 两者 | [MIT/Apache-2.0](licenses/openworker/version_check-0.9.5.txt) |
| vsimd | 0.8.0 | 两者 | [MIT](licenses/openworker/vsimd-0.8.0.txt) |
| walkdir | 2.5.0 | runner | [Unlicense/MIT](licenses/openworker/walkdir-2.5.0.txt) |
| walkdir | 2.5.1 | 宿主 | [Unlicense/MIT](licenses/openworker/walkdir-2.5.1.txt) |
| want | 0.3.1 | runner | [MIT](licenses/openworker/want-0.3.1.txt) |
| want | 0.3.2 | 宿主 | [MIT](licenses/openworker/want-0.3.2.txt) |
| webpki-roots | 1.0.12 | 宿主 | [CDLA-Permissive-2.0](licenses/openworker/webpki-roots-1.0.12.txt) |
| webpki-roots | 1.0.9 | runner | [CDLA-Permissive-2.0](licenses/openworker/webpki-roots-1.0.9.txt) |
| whoami | 2.1.3 | 两者 | [Apache-2.0 OR BSL-1.0 OR MIT](licenses/openworker/whoami-2.1.3.txt) |
| winapi | 0.3.9 | 两者 | [MIT/Apache-2.0](licenses/openworker/winapi-0.3.9.txt) |
| winapi-util | 0.1.11 | 两者 | [Unlicense OR MIT](licenses/openworker/winapi-util-0.1.11.txt) |
| winapi-x86_64-pc-windows-gnu | 0.4.0 | 两者 | [MIT/Apache-2.0](licenses/openworker/winapi-x86_64-pc-windows-gnu-0.4.0.txt) |
| windows-link | 0.101.0 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/windows-link-0.101.0.txt) |
| windows-link | 0.2.1 | 两者 | [MIT OR Apache-2.0](licenses/openworker/windows-link-0.2.1.txt) |
| windows-sys | 0.101.0 | 宿主 | [MIT OR Apache-2.0](licenses/openworker/windows-sys-0.101.0.txt) |
| windows-sys | 0.52.0 | 两者 | [MIT OR Apache-2.0](licenses/openworker/windows-sys-0.52.0.txt) |
| windows-sys | 0.61.2 | 两者 | [MIT OR Apache-2.0](licenses/openworker/windows-sys-0.61.2.txt) |
| windows-targets | 0.52.6 | 两者 | [MIT OR Apache-2.0](licenses/openworker/windows-targets-0.52.6.txt) |
| windows_x86_64_gnu | 0.52.6 | 两者 | [MIT OR Apache-2.0](licenses/openworker/windows_x86_64_gnu-0.52.6.txt) |
| winx | 0.36.4 | runner | [Apache-2.0 WITH LLVM-exception](licenses/openworker/winx-0.36.4.txt) |
| winx | 0.36.5 | 宿主 | [Apache-2.0 WITH LLVM-exception](licenses/openworker/winx-0.36.5.txt) |
| writeable | 0.6.4 | 两者 | [Unicode-3.0](licenses/openworker/writeable-0.6.4.txt) |
| yoke | 0.8.3 | runner | [Unicode-3.0](licenses/openworker/yoke-0.8.3.txt) |
| yoke | 0.8.4 | 宿主 | [Unicode-3.0](licenses/openworker/yoke-0.8.4.txt) |
| yoke-derive | 0.8.4 | 两者 | [Unicode-3.0](licenses/openworker/yoke-derive-0.8.4.txt) |
| zerocopy | 0.8.59 | runner | [BSD-2-Clause OR Apache-2.0 OR MIT](licenses/openworker/zerocopy-0.8.59.txt) |
| zerocopy | 0.8.66 | 宿主 | [BSD-2-Clause OR Apache-2.0 OR MIT](licenses/openworker/zerocopy-0.8.66.txt) |
| zerofrom | 0.1.8 | 两者 | [Unicode-3.0](licenses/openworker/zerofrom-0.1.8.txt) |
| zerofrom-derive | 0.1.8 | 两者 | [Unicode-3.0](licenses/openworker/zerofrom-derive-0.1.8.txt) |
| zeroize | 1.9.0 | runner | [Apache-2.0 OR MIT](licenses/openworker/zeroize-1.9.0.txt) |
| zeroize | 1.9.2 | 宿主 | [Apache-2.0 OR MIT](licenses/openworker/zeroize-1.9.2.txt) |
| zerotrie | 0.2.5 | 两者 | [Unicode-3.0](licenses/openworker/zerotrie-0.2.5.txt) |
| zerovec | 0.11.8 | runner | [Unicode-3.0](licenses/openworker/zerovec-0.11.8.txt) |
| zerovec | 0.11.9 | 宿主 | [Unicode-3.0](licenses/openworker/zerovec-0.11.9.txt) |
| zerovec-derive | 0.11.6 | runner | [Unicode-3.0](licenses/openworker/zerovec-derive-0.11.6.txt) |
| zerovec-derive | 0.11.7 | 宿主 | [Unicode-3.0](licenses/openworker/zerovec-derive-0.11.7.txt) |
| zmij | 1.0.23 | 两者 | [MIT](licenses/openworker/zmij-1.0.23.txt) |

## OpenWorker 任务工作台（v0.5）

v0.5 的工作台侧车 `openworker-server` 与内嵌界面沿用 [third_party/openworker/app](third_party/openworker/app/) 的固定快照构建。上游 [OpenWorker](https://github.com/andrewyng/openworker)（提交 `388767af406ce95e714aff6b99e2c2ff0a481066`）采用 [MIT](third_party/openworker/app/upstream/LICENSE)，Copyright (c) 2024 Andrew Ng；随包副本是同目录的 [OpenWorker-MIT.txt](third_party/openworker/app/licenses/OpenWorker-MIT.txt)（与原文逐字节相同，SHA-256 `b874c49d0408b72b87638e9cab1349c12d9525e924d2e625525095430b88f449`）。TGW 对上游的改动以补丁形式保存在 [third_party/openworker/app/patches](third_party/openworker/app/patches/) 并登记在 [manifest.json](third_party/openworker/app/manifest.json)。

工作台界面由上游 `surfaces/gui` 经 Vite 构建后嵌入 `tgw.exe`；随包许可清单在 [third_party/openworker/app/licenses](third_party/openworker/app/licenses/)，其中：

- [python.md](third_party/openworker/app/licenses/python.md)：侧车 Python 依赖 82 个包，与 [requirements-lock.txt](third_party/openworker/app/requirements-lock.txt) 的 82 行锁定条目一一对应；各包自带的许可全文在 `licenses/python/<包名>@<版本>/`。
- [npm.md](third_party/openworker/app/licenses/npm.md)：界面 Node 依赖 355 个包（上游 `surfaces/gui/package-lock.json` 的 packages 表含根与链接条目共 430 项）；各包自带的许可全文在 `licenses/npm/<包名>@<版本>/`。
- 两份清单与 `licenses/README.md` 由 [scripts/workbench-licenses.py](scripts/workbench-licenses.py) 从本地锁定依赖生成（不联网），文本文件均为 LF、无 CRLF；需求见 [specs/008-openworker-workbench/tasks.md](specs/008-openworker-workbench/tasks.md)（T745、FR-722、SC-715）与 [plan.md](specs/008-openworker-workbench/plan.md)。

PDF 附件沿用上游 `pyproject.toml` 的取舍：使用 BSD 许可的 pdfium（`pypdfium2`，元数据声明 BSD-3-Clause、Apache-2.0、dependency licenses），不使用 AGPL 许可的 PyMuPDF。v0.4 执行引擎的 Rust 依赖与说明保留在上方「OpenWorker 执行引擎（v0.4）」小节。
