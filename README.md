# FreeToken Router - 免费大模型聚合网关

中文 | [English](README.en.md) · [配置详解](docs/CONFIG.md) · [运行数据与探针](docs/OPERATIONS.md) · [编译与测试](docs/BUILD.md) · 版本历史见 [CHANGELOG.md](CHANGELOG.md)

绿色版，单文件 exe，解压即用。双击 `FreeTokenRouter.exe` 打开**独立桌面窗口**（WebView2 内核，没有浏览器地址栏），本地起一个 OpenAI 兼容服务（默认 `127.0.0.1:34567`），把多个免费渠道的 key 聚合起来，按你配置的服务商顺序路由。

## 快速开始

1. **编辑 `dist/config.json`**（或直接在界面「模型」页里填），给内置服务商填上 API Key
2. **双击 `dist/FreeTokenRouter.exe`**，启动后打开独立桌面窗口（没有 exe 先运行根目录 `build.bat` 编译）
3. 客户端（Cherry Studio、NextChat 等）只填三样：名称随便写、地址 `http://127.0.0.1:34567/v1`、模型选 `freetoken-auto`（列表里只有这一个）

`auth_token` 为空时客户端 API Key 随便填；设置后，客户端把「API Key」框填成这个令牌即可，客户端软件会自动带上请求头，你不用手写。

## 界面

双击后打开独立桌面窗口（WebView2 内核），没有地址栏，任务栏显示 FreeToken Router。左侧五个页签：

| 页签 | 作用 |
|---|---|
| Console | 总请求成功数、当日成功数、启用渠道数；已启用渠道按总请求数动态排名，两行显示模型数量、成功率、首 token、当日请求与占比（停用渠道不显示） |
| Models | 左侧服务商列表，右侧该服务商的模型清单、实测 TTFT / TPS 与失败次数。窗口拉窄时列表收成窄条、表格折行，右侧配置始终和列表并排可见；任何宽度都不会出现横向滚动条 |
| Chat | 选网关模型 `freetoken-auto`（按服务商顺序自动选）或具体模型直接发消息；显示实际路由到的渠道、耗时与响应，支持流式 |
| Logs | 查看 `freetoken-router.log` 最近 300 行，可 2 秒自动刷新 |
| Settings | 图形化增删服务商、填 API Key 与模型清单；选择界面语言（中/英）、主题（暗/亮）；保存后立即热重载（端口改动需重启）；配额上限（`rpm/rpd/tpm/tpd`）不在界面上，需要时手改 `config.json` |

窗口依赖系统 WebView2 运行时（Windows 10/11 一般随 Edge 自带）；运行时缺失时会自动回落到系统浏览器，功能不受影响。关闭窗口即退出程序。`config.json` 里 `"open_browser": false` 可改为无窗口后台运行。程序图标已嵌入 exe（深蓝渐变底 + 青绿渐变的「空心圆环 + 三条辐射辐条」枢纽图形），改动图标见 [docs/BUILD.md](docs/BUILD.md)。

## 路由：按服务商顺序

客户端 `model` 填 **`freetoken-auto`**（这是 `/v1/models` 里唯一列出的模型），网关按 `config.json` 里 `channels` 数组的顺序决定实际走哪家：**排最上面的服务商最优先**，额度用完、连续失败进冷却或请求装不下时才自动降级到下一个。单请求最多尝试 3 个候选、整体 45 秒截止，超时直接回最后一个错误。`model` 填 `auto`（或留空）效果相同；也可以直接填具体模型名（如 `deepseek-ai/DeepSeek-V3`），网关会跨渠道找提供该模型的渠道并转发。

服务商顺序在「模型」页用每行右侧的 ▲▼ 调整，保存后即时生效。

同一家服务商内部按实测数据挑模型：请求样本攒够门槛的先参与排序，之后**错误率优先于速度与负载**（又稳又慢的不该被快但常坏的压过去），错误率同档再按负载摊平，最后才看首 token；样本不够的模型保持配置顺序垫后（冷启动）。这些都是实测数据，不需要手填。

渠道能力并不总是同构：有的渠道不支持工具调用。网关按请求特征分级——带 `tools`、`functions`，或 `response_format` 为 `json_schema` 的请求是「强连贯」：粘性锁定 30 分钟，并自动跳过运行时标记为「不支持 tools」的渠道（某渠道对带 tools 的请求回 400 参数错误即被标记，重启后清除）；纯文本请求是「弱连贯」：粘性只记 5 分钟，遇到 429 直接换候选而不是原地退避等待。

## 配置（摘要）

- 配置文件是 `dist/config.json`，界面「模型」页保存的就是它；改完约 1 秒内自动生效（服务商、key、配额），端口和监听地址改动需要重启
- `auth_token` 是客户端口令（留空则 `/v1/*` 不校验）；`admin_token` 只管 `/api/*` 管理接口，顶替不了 `auth_token`
- 把 `listen` 改成 `0.0.0.0` 对外提供服务时**必须设置 `auth_token`**，否则程序拒绝启动并说明原因
- 一个服务商只需要一把 `api_key`；支持 `${ENV_VAR}` 占位。**完整字段说明、内置服务商清单、上下文窗口判断、失败重试策略见 [docs/CONFIG.md](docs/CONFIG.md)**

## 体检探针

启动时会对每个已启用服务商的每个模型发一次极小真实请求（`max_tokens: 16`，提示词 `ping`）确认渠道可用；界面不展示结果，只走 API：`GET /api/probe` 看最近结果、`POST /api/probe` 立即复扫。可选配置（在 `config.json` 根对象里，字段全部可省略；下面是片段，不是完整文件）：

```json
{
  "probe": {
    "enabled": true,
    "timeout_sec": 12,
    "max_tokens": 16
  }
}
```

不想让程序发探针请求，就把 `"enabled"` 设为 `false`。完整说明见 [docs/OPERATIONS.md](docs/OPERATIONS.md)。

## 自动更新

程序启动 5 秒后自动向 GitHub 的 [aichuangyi/Freetoken-Router](https://github.com/aichuangyi/Freetoken-Router) latest release 查新版本。自动更新前会先弹提示框告知新版本：点「确定」立即更新并重启使用最新版；点「取消」本次不更新，同时后台先把更新包下载好，下次启动软件时在开界面前直接换上最新版——打开即是新版，不再「先跑一遍旧版、过一会又重启」（不再弹窗）；手动「立即更新」不弹窗。`config.json` 与统计原地不动，升级不用重新配置。

发布包下载后由程序自替换 exe 并重启：字节数与 SHA256 双校验防篡改，替换前留 `.old` 备份，新版本有问题就把 `FreeTokenRouter.exe.old` 改回 `FreeTokenRouter.exe` 恢复旧版。杀软对自替换 exe 可能误报，添加信任即可。设置页「更新」区有当前/最新版本、手动「检查更新 / 立即更新」与「启动时自动更新」开关。

## 已知限制

- 端口/监听地址改动需重启（渠道配置可热重载）
- 流式已改为「首个含 content 的帧」才向客户端写响应头（首帧只带 role、或上游直接回 JSON 错误时会换候选），但一旦写出仍无法再换渠道
- 体检只在软件启动时跑一轮，不自动重扫；程序长期挂着时结果会变旧（需要时看 `GET /api/probe`，或 `POST /api/probe` 立即复扫）

## 尚未实现

- [ ] 支持 `/v1/embeddings` 等端点
- [ ] Linux / macOS 交叉编译
- [ ] 配置一键导出/导入（目前只能改 `config.json` 或走界面保存）

已完成的改动按版本记录在 [CHANGELOG.md](CHANGELOG.md)。
