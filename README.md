# FreeToken Router - 免费大模型聚合网关

绿色版，单文件 exe，解压即用。双击 `FreeTokenRouter.exe` 打开**独立桌面窗口**（WebView2 内核，没有浏览器地址栏），本地起一个 OpenAI 兼容服务（默认 `127.0.0.1:34567`），把多个免费渠道的 key 聚合起来，按策略智能路由。

## 目录结构

| 路径 | 用途 |
|---|---|
| `dist/` | **最终交付版**：`FreeTokenRouter.exe` + `config.json` + `README.md`，整个文件夹拷走即可用 |
| `*.go` / `go.mod` | 源码（Go 1.23；桌面窗口用纯 Go 的 WebView2 绑定，无 CGO） |
| `config.json` | 配置模板（占位 key），编译时复制到 `dist/` |
| `build.bat` | 编译脚本，输出到 `dist/FreeTokenRouter.exe` |
| `docs/review/` | 历史审核记录（非运行所需） |
| `*_test.go` | 单元测试与集成测试 |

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
| Models | 左侧服务商列表，右侧该服务商的模型清单、实测 TTFT / TPS 与失败次数。**不展示额度**：各厂商重置窗口与各模型消耗倍率都不同，算不出准数（详见「额度为什么不在界面上显示」）。窗口拉窄时列表收成窄条、表格折行，右侧配置始终和列表并排可见（不会掉到列表下面），极窄（≤520px）时列表改成顶部胶囊条、详情占满整行；任何宽度都不会出现横向滚动条 |
| Chat | 选网关模型 `freetoken-auto`（按服务商顺序自动选）或具体模型直接发消息；显示实际路由到的渠道、耗时与响应，支持流式 |
| Logs | 查看 `freetoken-router.log` 最近 300 行，可 2 秒自动刷新 |
| Settings | 图形化增删服务商、填 API Key 与模型清单；选择界面语言（中/英）、主题（暗/亮）；远程访问时填界面令牌（只存本浏览器）；保存后立即热重载（端口改动需重启）。配额上限（`rpm/rpd/tpm/tpd`）不在界面上，需要时手改 `config.json` |

窗口依赖系统 WebView2 运行时（Windows 10/11 一般随 Edge 自带）；运行时缺失时会自动回落到系统浏览器，功能不受影响。关闭窗口即退出程序。`config.json` 里 `"open_browser": false` 可改为无窗口后台运行。

程序图标：深蓝渐变底 + 青绿渐变的「空心圆环 + 三条辐射辐条」枢纽图形（网关聚合多渠道的意象），已嵌入 exe，标题栏、任务栏和资源管理器都会显示。图标源文件在 `assets/icon.ico`（由 `assets/gen_icon.ps1` 绘制），嵌入资源由 `app.manifest` + `rsrc_windows_amd64.syso` 提供；改动图标后重新生成并构建：`rsrc -arch amd64 -manifest app.manifest -ico assets/icon.ico -o rsrc_windows_amd64.syso`，再 `go build`。

exe 以 Windows GUI 子系统编译，双击不会弹控制台；运行日志写入同目录 `freetoken-router.log`。

## 路由：按服务商顺序

客户端 `model` 填 **`freetoken-auto`**（这是 `/v1/models` 里唯一列出的模型），网关按 `config.json` 里 `channels` 数组的顺序决定实际走哪家：**排最上面的服务商最优先**，额度用完、连续失败进冷却或请求装不下时才自动降级到下一个。`model` 填 `auto`（或留空）效果相同；也可以直接填具体模型名（如 `deepseek-ai/DeepSeek-V3`），网关会跨渠道找提供该模型的渠道并转发。

服务商顺序在「模型」页用每行右侧的 ▲▼ 调整，保存后即时生效。

同一家服务商内部仍按负载摊平、实测延迟与错误率挑模型（这些都是实测数据，不需要手填）。

## 上下文窗口与最大输出

客户端里那两栏（上下文窗口 / 最大输出）只是**安全下限**，不用跟着上游改：

- 填「上下文 64000」「最大输出 8192」就够 —— 它们只决定客户端自己什么时候开始截断对话；
- 到底能不能发，由网关按**本次请求的真实大小**和**候选模型的实际窗口**判断。

真实窗口是个变数：免费档 128k 用完就换下一家，下一家可能只有 64k。所以网关做四件事：

1. **按模型记窗口**（`channel.model_limits`，形如 `{"m": {"context": 128000, "max_out": 8192}}`）。
   在模型页点「获取可用模型」时，上游 `/v1/models` 报的 `context_length`、
   `top_provider.max_completion_tokens` 会自动写进去；拿不到就手填，留空 = 未知（不拦截）。
2. **装不下的候选直接跳过**：按 `messages` 估算大小（中文约 1 token/字，英文约 4 字符/token），
   超过某个候选的 `context` 就不去试它，省掉一次注定失败的 400。
3. **钳制输出长度**：客户端要 `max_tokens: 64000`、这个候选只给 4096，发出去就是 4096。
   只在 `max_out` 已知时才钳 —— 未知就原样透传，免得把正常回答截短。
4. **从错误里学**：上游仍然回「context length / too long」时，把这次的请求大小记成该模型上限
   （只改内存、不写回 `config.json`，重启即忘）。这类错误**不算模型故障**，不会让它进冷却。

全部候选都装不下时直接回 **400**，写明「大约要多少 / 最大只有多少」，而不是含糊的 503；
`GET /v1/models` 的 `context_length` 报的是所有候选里**最小**的那个 —— 客户端照它截断，
下一条请求落到小窗口候选时才不会炸。

## 失败与重试

一次请求最多尝试 3 个候选，只有还没向客户端写过任何字节时才会切换：

| 上游状态 | 处理 |
|---|---|
| 连接失败 / 408 / 425 / 429 / 5xx / 522 / 524 / 529 | 记为渠道故障，换下一个候选 |
| 401 / 403 | 禁用该 key（`stats.json` 标记 `disabled`）；同渠道还有其它 key 就先换 key，否则换候选 |
| 429 | 该 key 冷却 20 秒；同渠道还有其它 key 就先换 key，否则换候选 |
| 400 / 404 / 422 等 | 请求自身问题，**原样回传**，不惩罚渠道 |
| 200 但响应体是 `{"error":...}` | 未提交 header 前换下一个候选 |

流式请求会先校验首帧再提交 header，所以"上游 200 但首帧报错"也能降级。一旦开始向客户端推流，中途断流无法换渠道，只能结束。

## 配置说明

```json
{
  "listen": "127.0.0.1",
  "port": 34567,
  "auth_token": "",
  "channels": [
    {
      "name": "openrouter",
      "base_url": "https://openrouter.ai/api/v1",
      "api_key": "${OPENROUTER_KEY}",
      "models": ["model-a", "model-b"],
      "enabled": true,
      "rpm": 15,
      "rpd": 1500,
      "tpm": 0,
      "tpd": 0,
      "model_quotas": {
        "model-b": { "rpd": 50, "tpd": 100000 }
      }
    }
  ],
}
```

- **`listen` / `port`**：监听地址与端口。默认只监听回环；改成 `0.0.0.0` 暴露到局域网时**必须设置 `admin_token`（或 `auth_token`）**，否则程序拒绝启动并弹框提示
- **`auth_token`**：客户端口令，交给 Cherry Studio 等客户端当 API Key 用；留空则 `/v1/*` 不校验。**不要**把它当管理员口令用
- **`admin_token`**：管理员口令，保护 `/api/config`、`/api/status`、`/api/logs` 等界面接口；留空时回落用 `auth_token`
- **`api_key`**：这个服务商的 API Key，**一个服务商只需要一把 key**——同一账号下的多把 key 共用同一份额度，多填不会多出额度，只会让配置、调度和界面都变复杂，所以程序只支持一把。旧配置里的 `api_keys` 数组会在加载时只保留第一把（其余丢弃，保存时不再写回）。支持 `${ENV_VAR}` 占位（如 `"${OPENROUTER_KEY}"`），配置文件里保留占位字面量、只在发请求时展开，所以在界面点保存不会把它落成明文；形似模板占位（`你的_`、`your_`、`xxx` 等）的 key 会被忽略并使该渠道停用
- **`rpm` / `rpd` / `tpm` / `tpd`**：这个服务商那把 key 的每分钟请求数 / 每天请求数 / 每分钟 token / 每天 token 上限，`0` 表示不限。**路由前先按配额过滤**，用尽就换下一个候选（换模型或换服务商）。日窗口按 **UTC 日期**归零（OpenRouter、OpenAI 等主流服务商的免费额度都是 UTC 零点重置）
- **`model_quotas`**：按模型覆盖额度，键是模型名、值同 `rpm/rpd/tpm/tpd`，**没写的字段不加模型级限制**。两层同时生效：key 级是全渠道所有模型共享的那份，模型级只在该模型维度单独计 —— 所以 `{ "rpd": 50 }` 的意思是「这个模型在此渠道下每天最多 50 次，且不吃别的模型的额度」。模型级计数**只在内存里**，重启后当天进度清零（宁可多试几次再吃 429，也不虚报可用）

> **额度为什么不在界面上显示**（v0.5.8 起）：各家免费额度的**重置窗口不一样**（有的每 5 小时滚动一次、有的按 UTC 每日、有的按月），**同一个 key 下不同模型的消耗倍率也不同**，而上游并没有统一的「查剩余额度」接口。所以任何「剩余额度」数字都只能靠猜——宁可不说，也不摆一张不准的表。界面上因此不再出现额度区块；`rpm/rpd/tpm/tpd/model_quotas` 仍然照旧生效（它们限的是「我们自己别超」，不是「宣称上游还有多少」），真实余量请去各家控制台看。以后要展示就接各家自己的用量接口再说。

### 内置服务商（模板自带，界面上不可删除）

| 名称 | Base URL | 备注 |
|---|---|---|
| `openrouter` | `https://openrouter.ai/api/v1` | 需自己填模型名 |
| `sensenova`（商汤） | `https://token.sensenova.cn/v1` | 需自己填模型名 |
| `agnes` | `https://api.agnes-ai.cn/v1` | 需自己填模型名 |
| `tokenrouter` | `https://api.tokenrouter.com/v1` | 需自己填模型名 |
| `qiniu`（七牛云） | `https://api.qnaigc.com/v1` | 需自己填模型名 |

模板里 5 个内置服务商的 `api_key` 与 `models` 故意留空（空 key 或空模型的服务商会自动停用，不会造成"看着在线、一发就失败"）。填法：打开「模型」页 → 左侧选中服务商 → 右侧填 `API Keys`（一个服务商填一把） → 在「模型」区点「拉取模型清单」自动获取上游模型（拉不到时用「+ 添加模型」手填）→ 「保存并热重载」。要加清单外的服务商，点右上角「+ 添加自定义服务商」。

能力分参考：

| 档位 | 分数 | 代表模型 |
|---|---|---|
| 顶级 | 90-100 | DeepSeek-V3, GPT-4o, Claude 3.5 Sonnet |
| 强 | 80-90 | Gemini 2.5 Pro, Llama 3.3 70B, Qwen 72B |
| 中 | 70-80 | Gemini 2.5 Flash, GPT-OSS 120B |
| 轻 | 60-70 | Llama 3.1 8B, Qwen2.5 7B |

## 统计数据

运行后生成 `stats.json`（原子写入：先写 `.tmp` 再 rename）：

- 模型维度：流式 TTFT、非流式 TTFB、TPS、请求数、错误数、连续失败、冷却截止、累计 token
- key 维度：当日请求数 / token 数、冷却、是否禁用（只存 key 的哈希，不存明文）
- 延迟用滑动平均（α=0.2），越用越准
- 连续失败 2 次开始冷却（30s 起指数退避，上限 5 分钟），成功即清零；冷却到期后的第一个请求相当于探针
- token 优先取上游 `usage.completion_tokens`，缺失时按字符数估算（流式约 3 字符/token）
- **两套口径，界面上分开写清**：
  - `totals` / `daily`（首页卡片「总请求」「当日请求」）按**客户端请求**计：一次请求只算一次，成功或失败各记一笔；被冷却/配额拒绝、上游全部失败、404 之类都算失败
  - `models` / `keys`（渠道卡片、模型行）按**上游尝试**计：一次客户端请求可能换多个候选，每次真正打到上游的尝试各记一次，所以尝试数可以大于客户端请求数

## 热重载

修改 `config.json` 后约 1 秒内自动生效（渠道、key、配额、能力分）。端口和监听地址改动需要重启。

## 体检探针

启动时（以及手动点「立即体检」/「全部体检」）会对**每个已启用服务商的每个已配置模型**发一次极小的真实请求（`max_tokens: 16`，提示词 `ping`），回答「今天这些渠道还能不能用」。

- **触发时机**：软件启动自动扫一轮；其他时候不扫。要重新确认就调 `POST /api/probe`（重启程序也会复扫）
- **结果分类**：可用 / key 无效 / 限流 / 模型不存在 / 空响应 / 上游故障 / 请求被拒 / 超时 / 网络错误 / 未探测
- 「模型不存在」不只按 404 判定，还会扫 `error.message` 里的 `invalid model`、`does not exist`、`model_not_found` 等关键词 —— 聚合类服务商常把不存在的模型回成 400 或 403
- `200` 但 `choices` 为空、且没有 `usage.completion_tokens` 的记作「空响应」而不是可用（推理模型在 `max_tokens` 太小时正是这样）
- `400` 且错误信息提到 `max_tokens` / `max_completion_tokens` 的视为**可用**（只是这个网关不接受该参数），不会把好渠道标红
- **隔离边界**：探针只写 `probe` 结果和 key 级配额（`quota.Reserve` / `CoolKey` / `DisableKey`），**不碰** `ModelStats`（`req_total` / `consec_fails` / 模型冷却）。所以它不改变路由排序，不会出现「探针误判 → 好渠道被系统性跳过」；反过来，探针消耗的额度是真的，必须记账
- 用 `${ENV_VAR}` 管 key 的用户不受影响：探针在发请求时才展开变量，展开为空则该 key 记为「未探测」并跳过
- 结果存在 `stats.json` 的 `probe` 字段，只走 API：`GET /api/probe` 看最近结果，`POST /api/probe`（可带 `?channel=名称`）立即复扫。**界面不再显示体检结果**（v0.5.1 起，避免给普通用户塞一个看不出用处的「未体检」）

可选配置（`config.json` 的 `probe` 段，全部可省略）：

```json
"probe": {
  "enabled": true,
  "timeout_sec": 12,
  "max_tokens": 16
}
```

不想让程序发探针请求，就把 `"enabled"` 设为 `false`。

## 编译

需要 Go 1.23+，双击 `build.bat`，或：

```bash
set CGO_ENABLED=0
set GOOS=windows
set GOARCH=amd64
go mod download
go build -ldflags "-s -w -H windowsgui" -o dist/FreeTokenRouter.exe .
```

产物单 exe（GUI 子系统，双击不弹控制台），输出到 `dist/`，与 `config.json` 一起就是最终交付文件夹。窗口依赖系统 WebView2 运行时，缺失时自动回落到浏览器。

## 测试

```bash
gofmt -l .
go vet ./...
go test ./...
go test -race ./...   # 需要 cgo，见下方「竞态检测」
```

覆盖：429 降级重试、流式首帧报错重试、null 请求体拒绝、多模态 content 透传、4xx 不重试、auth_token 校验、RPD 配额用尽、冷却跳过、顺序与排序、两级额度（key 级 / key+model 级）隔离与并发压测。

### 端到端冒烟（无需真实 key）

```bash
go test -run TestSmoke -v
```

`smoke_test.go` 在进程内起一个 mock OpenAI 上游（强模型慢 250ms / 快模型 20ms，校验 Bearer key，支持流式），逐条驱动网关，断言每条请求实际由哪个模型服务：

| 用例 | 期望 |
|---|---|
| `freetoken-auto` | dead 渠道连接失败后降级到 `up` 的第一个模型 |
| `model=auto` | 别名同样按服务商顺序 |
| 流式请求 | 返回 200 且 body 是合法 SSE |
| 指定模型名 `fast-m` | 直连该模型 |
| 指定模型名 `strong-m` | dead 也有它但连不上，降级到 `up:strong-m` |
Go 版全部跑 `httptest`，不写 `stats.json`、不占端口；若想对已构建的 exe 做黑盒验证，`python tools/smoke.py` 仍可用（会复制 exe 到临时目录并额外校验 `stats.json` 生成）。

### 竞态检测（-race）

`-race` 需要 cgo，Windows 上要一个 gcc 兼容的 C 编译器。本机无 gcc 时可用 llvm-mingw 的 `clang`（解包后无需安装）：

```powershell
$env:PATH = "<llvm-mingw>\bin;$env:PATH"
$env:CGO_ENABLED = "1"
$env:CC = "<llvm-mingw>\bin\clang.exe"
go test -race -count=1 ./...
```

`concurrency_test.go` 会起 100 个 goroutine 同抢一个模型的额度，既查数据竞争，也断言计数精确对上（请求数与 token 数不能丢、不能重复记）。

## 状态页

浏览器打开 `http://127.0.0.1:34567/`（双击 exe 默认直接开桌面窗口）查看运行状态。

接口鉴权：来自本机回环地址的 `/api/status`、`/api/config`、`/api/logs` 免鉴权；把 `listen` 改成 `0.0.0.0` 暴露到局域网后，这些管理接口要求 `Authorization: Bearer <admin_token>`（未设置 `admin_token` 时回落用 `auth_token`；两者都为空则直接拒绝启动）。`/v1/*` 客户端接口始终只校验 `auth_token`。远程访问时在界面「设置 → 界面令牌」里填一次口令即可，令牌只存在本浏览器，不会写回 `config.json`。

## 已知限制

- 端口/监听地址改动需重启（渠道配置可热重载）
- 流式已改为「首个含 content 的帧」才向客户端写响应头（首帧只带 role、或上游直接回 JSON 错误时会换候选），但一旦写出仍无法再换渠道
- 分类器目前是规则版，复杂但简短的请求可能判不准
- 体检只在软件启动时跑一轮，不自动重扫；程序长期挂着时结果会变旧（界面从 v0.5.1 起不显示体检结果，需要时看 `GET /api/probe`，或 `POST /api/probe` 立即复扫）

## 待迭代

- [x] Web 管理界面（在线编辑 config、查看实时统计）
- [ ] 启动时自动跑测试题给渠道打分
- [ ] 分类器升级为小模型意图分类
- [ ] 支持 `/v1/embeddings` 等端点
- [ ] Linux / macOS 交叉编译
- [ ] 非回环访问的管理接口改用一次性登录换会话 token，避免每次请求带明文 token
- [ ] 401/403 时只惩罚对应 key，不连带惩罚整个模型
- [ ] `/api/logs` 改为增量读取（目前整文件读入内存）
- [ ] `Channel.weight` 字段落地（加权分配）或从模板移除
- [ ] 配置一键导出/导入（目前只能改 `config.json` 或走界面保存）
- [x] 「体检探针」v0.4：启动时对每个已启用服务商的每个模型发一次极小真实请求（只写 probe 结果与 key 级配额，不碰路由指标）；v0.5.1 起界面不再展示体检结果，改为纯 API（`GET/POST /api/probe`）
- [x] 「配额粒度」v0.5：支持 `model_quotas` 按 `channel:model` 单独限额，并补 `tpd` 每日 token 上限（日窗口按 UTC 零点重置）
- [x] v0.5.8：界面移除「额度」展示（各厂商重置窗口、各模型消耗倍率都不同，上游又没有统一的用量接口，摆出来的数字必然不准）；配置里的 `rpm/rpd/tpm/tpd/model_quotas` 仍生效，只是不在界面上显示，需要时再加回来
- [x] v0.5.9：修掉窄窗口把右侧服务商配置堆到列表下面（≤900px 时列表收成窄条、表格与按钮允许折行、侧边栏让出宽度；≤520px 时列表改成顶部胶囊条），右侧配置在任何宽度下都并排/紧邻可见，且不出横向滚动条
- [x] v0.5.10：侧边栏底部「端点」改「调用地址」，并在版本号右侧加亮色/暗色快捷切换按钮（与设置页的主题下拉、`localStorage` 三处始终同步；≤620px 侧边栏顺带修掉品牌名溢出 36px）
- [x] v0.5.11：侧边栏「调用地址」显示完整 URL（`http://127.0.0.1:34567`），并加「复制」按钮一键拷走（看到的字符串与复制内容完全一致，复制后按钮短暂变「已复制」；英文界面为 `Copy`/`Copied`）

- [x] v0.5.12：修侧边栏「调用地址」漏 `/v1` 的坑——v0.5.11 只补了 `http://`，显示成 `http://127.0.0.1:34567`；照它填进客户端 `base_url`，请求会打到 `/chat/completions`，而服务端只注册了 `/v1/chat/completions` 与 `/v1/models`，于是直接 404。现在显示与复制都是 `http://127.0.0.1:34567/v1`（复制按钮移到「调用地址」标签行右侧，URL 独占一行以免被切成三段）

- [x] v0.5.13：服务商行不再显示「N 个 Key」——本软件每个服务商只用一把 key（`API Keys` 输入框也只留一个），数量恒为 1 的信息没有价值，现在只显示「6 个模型 · 0 次请求」

- [x] v0.5.14：服务商详情重排成「名称 / 内置 / 调用地址 / 已启用」一行 +「API Keys」一行（去掉「基础配置」小标题）；模型表只留「模型 / 请求 / 状态 / 移除」，删掉「能力分 / 速度档 / TTFT」三列——前两者是手填配置（默认 70 / medium），不是测出来的，摆在表里像实测数据；TTFT 虽是真测的，但没跑过流式请求就永远是 0。三个字段后端保留，路由仍在用，`config.json` 的 `profiles` 里照样能改
- [x] v0.5.15：模型页的「+ 添加自定义服务商」按钮从页头右上角挪到左侧服务商列表的最下边（列表再长也不会被顶走，宽度收窄时按钮文字自动折行，任何宽度都不出横向滚动条）
- [x] v0.5.16：照着参考图的字段结构补两处真缺口——① 调用地址下面加一行「实际请求：`{base_url}/chat/completions`」，拼法与 `proxy.go` 完全一致且随输入实时更新（Base URL 少了 `/v1` 这类错误一眼能看出来）；② 模型页页头加「打开配置文件」，调 `POST /api/open-config`（需鉴权）用系统默认编辑器打开同目录的 `config.json`，绿色版解压到哪都找得到。参考图里另外几项**故意没做**：`Provider ID` 在本程序里就是服务商名称本身（再摆一个只读 ID 只会和名称输入框打架）；`API 协议` 下拉——只支持 OpenAI Chat Completions，给个永远只有一个选项的下拉是假的选择权；`压缩阈值`「输入类型 / 支持图片」——后端没有这些能力，摆出来就是骗人；`上下文窗口 / 最大输出` 不做成服务商级字段，因为我们的窗口是**按模型**记的真实值（拉清单自动填、路由按它跳过装不下的候选），多数站点根本不报，加一列会是一大片 0
- [x] v0.5.17：设置页「路由模式」的说明不再单独占一行，直接并进每个选项文字（`auto-smart  按能力分从高到低排序，同档位内摊平流量，失败自动降级`），选中哪档一眼就知道它怎么排，展开下拉还能对读三档，中英文随界面语言实时重渲染；概览页右上角的「路由模式：xxx」变成可点击，点一下切到设置页并把这一项滚到视野中间、描边高亮 1.6 秒，不用自己翻。顺手修掉设置页在窄窗口的横向溢出：「模型画像」每一行原本用 inline `flex:2/1/1` 把名称输入框按默认 20 字符撑到 160px，420px 窗口下把内容区顶出 28px 横向滚动条、380px 顶出 68px；改成 `.prof-row` + `min-width:0` + `flex-wrap` 后按宽度自动折行，输入框不再被压扁（`scrollWidth` 全为 0），380px 也不出横向滚动条
- [x] v0.5.18：删掉设置页的「模型画像 / 添加模型（能力分 / 速度档）」编辑器——逐个模型手配既笨又不实用，用户基本不会去调。能力分改由网关按模型名自动推断（新增 `capability.go`）：名字里能解析出规模数字就直接用（`Qwen/Qwen2.5-72B-Instruct` → 72、`llama-3.1-70b` → 70、`mixtral-8x7b` → 8×7=56，`1.5b` → 2，上限 100），解析不出来再走内置关键词兜底表（`mini`/`flash`/`lite` 40 快档，`opus`/`pro`/`large` 80 慢档，`gpt-4o` 70、`claude-3-opus` 85 等已知名固定值），都没有才落 50/medium；速度档跟着规模走（≤8 ultra、≤14 fast、≤40 medium、>40 slow）。这些数字只用于路由排序（`sortSmart` 的 `Capability/4` 分桶），界面一个字都不显示。`config.json` 的 `profiles` 手写覆盖仍然优先并照旧原样保存，只是两个配置文件里的历史画像清空成 `{}`。另外顺手修掉 ≤520px 下的三处横向溢出（grid-3 的 `minmax(200px)` 底限、grid-3 输入框固有最小宽、客户端入口长地址不断行），320px 宽下设置页也不出横向滚动条。
- [ ] 设置页增加 `admin_token` 输入框（当前只能手改 `config.json`）
- [ ] `weight` 加权分配落地，或从模板和界面里移除
- [x] `go test -race` 与 100 goroutine 同别名压测（用 llvm-mingw 的 clang 补跑，全绿）

- [x] v0.5.19：按搭子评审报告修 P0 一个致命并发缺陷 + P1 六条。P0：\LearnContextLimit\ 原来持锁原地改 \ModelLimits\ map，而 \GET /api/config\ 在读锁外 marshal 同一份 map——Go 的 map 竞争是 fatal error（不可 recover），并发一撞整个网关直接退出；改成写时复制（克隆渠道切片 + 该渠道的 map 后整体替换，与热重载语义一致），marshal 移进新增 \ConfigJSON()\ 的读锁内，并发回归测试覆盖。P1-1：\checkExposure\ 原来任一口令非空就放行，只设 admin_token + 监听 0.0.0.0 时客户端面（/v1/*）对同网段全开；现在非回环监听必须 auth_token（admin_token 只管 /api/*，顶替不了），界面保存前也复检同一条件，保存即被 400 拒绝。P1-2：上游终态 4xx 原样回传前补 \countClient(false)\，失败统计不再漏记。P1-3：体检分类 401 无条件判鉴权（body 里写「模型不存在」也不再误判成模型名错误），403 先看 body 是不是 key/权限问题再判。P1-4：\	runcateStr\ 改按 rune 切，中文不再被按字节切出乱码。P1-5：探针被取消时不再用半份报告覆盖上一次完整结果。P1-6：保存配置前复检暴露面。另外 POST /api/config 忽略界面回传的 \model_limits\、沿用内存学习值，学习到的上下文上限不会被界面固化（config.json 手配的仍照常生效）。
- [x] v0.5.20：鉴权说法全部改成大白话。README 里「设置后必须带 Authorization: Bearer <auth_token>」改成「客户端把『API Key』框填成这个令牌即可，客户端自动带请求头，你不用手写」；设置页「访问令牌」输入框在填了令牌后，多显示一行同样的提示（一键复制），本地模式（令牌为空）不显示——谁都不用理解 Header 是什么，客户端软件的 Key 框就是令牌。
- [x] v0.5.21：P2 清理。删死代码：`relayUpstreamError`、`FetchModels`（旧接口）、app.js 里六个探针 UI 函数与 zh/en 探针文案（后端 /api/probe 与启动探针保留，界面本来就不展示）；config.json 模板 5 处 `api_keys` 收敛成 `api_key`（loadConfigFile 仍兼容旧配置）。口径统一：DailyStat「当日请求」改按 UTC，与额度按 UTC 零点重置同一个口径（router.go/ui.go/types.go）；启动探针加 2 分钟总超时；`/api/logs` 改只读日志末尾 64KB 再切行（tailLines），大日志不再整读；discover 测试改指 FetchModelCatalog，服务端配置已收敛后删掉 api_keys 兜底分支。
- [x] v0.5.22：服务商顺序即调用顺序。模型页左栏每行加「上移/下移」按钮（▲/▼），config.json 里 channels 数组的顺序就是优先级：越靠上的越优先先用，额度用完、连续失败进冷却或请求装不下时才自动降级到下一个；同一家服务商内部仍按能力档/负载/实测速度挑模型。排序在 sortSmart/sortFast 最前面加渠道顺序维度（Candidate.ChOrder），零 schema 变更。顺带说明：客户端报「404 page not found」多半是请求路径没带 /v1（正确端点 http://127.0.0.1:34567/v1/chat/completions），两个服务商根本没被调用。
- [x] v0.5.28：去掉三种路由模式（auto-smart / auto-balance / auto-fast）——网关本来就按服务商顺序调用，模式没有用武之地。Go 侧删 `route_mode` 配置项、`profiles` 模型画像（capability.go / classifier.go / capability_test.go 一并删除）、`Capability` 字段与 `sortSmart`/`sortFast`/`tierToTTFT`/`tierToTPS`，统一为 `sortCandidates`（服务商顺序 → 负载 → 实测 TTFT → 错误率）。界面删掉设置页「路由模式」下拉、概览页右上角路由胶囊与 Chat 页的 auto-smart 等三个选项（只留 `freetoken-auto` 与具体模型名）；401 提示改到顶栏 `#uiErr`。冒烟脚本同步改成顺序 + 故障转移断言。模型页左中右三段收紧：侧栏 212→176px、服务商列表 264→208px，多出的 ~90px 全给右侧详情，详情头部（名称 / 内置标记 / 调用地址 / 已启用）不再挤到换行。
- [x] v0.5.29：模型页详情的「模型 / 拉取模型清单 / 模型名输入框 / + 添加模型」从两行合并成一行（模型名输入框自适应占中间，两个按钮并排），省掉一整行高度。
- [x] v0.5.30：修左栏服务商名字被截断（	okenr..）——v0.5.28 把列表从 264px 收到 208px 后，「内置」徽标和模型数把名字挤到只剩 49px。列表里不再渲染「内置」徽标（详情头部本来就显示），整行宽度让给名字；鼠标悬停的 title 里仍带完整信息（名称 · 内置 · N 个模型）。
