# 编译与测试（docs/BUILD.md）

面向贡献者。普通用户不需要编译——发布包解压即用。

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

发布打包：`pack.bat` 产出 `FreeTokenRouter-v<版本>.zip`（exe + README + README.en + CHANGELOG + LICENSE + docs + 空模板 config），版本号自动取自 `version.go`，不碰 `dist/` 工作目录。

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

Go 版全部跑 `httptest`，不写 `stats.json`、不占端口。

### 竞态检测（-race）

`-race` 需要 cgo，Windows 上要一个 gcc 兼容的 C 编译器。装一次绿色版 MinGW-w64 即可：解压即用，不改系统 PATH，不需要管理员权限。

1. 从 <https://github.com/brechtsanders/winlibs_mingw/releases> 下载 `winlibs-x86_64-posix-seh-gcc-*-mingw-w64ucrt-*.zip`（约 264 MB，解压后约 0.9 GB）。
2. 把压缩包内层的 `mingw64` 目录放到 `%LOCALAPPDATA%\ftr-toolchain\mingw64`。
3. 运行 `tools\test-race.ps1`：脚本按 PATH → `%LOCALAPPDATA%\ftr-toolchain` → 仓库内 `.toolchain` 的顺序找 gcc，打开 cgo 后执行 `go test -race -count=1 ./...`。

手工等价命令：

```powershell
$env:PATH = "$env:LOCALAPPDATA\ftr-toolchain\mingw64\bin;$env:PATH"
$env:CGO_ENABLED = "1"
go test -race -count=1 ./...
```

cgo 链接时会打印一条 `ld.exe: .rsrc merge failure: multiple non-default manifests`：`rsrc_windows_amd64.syso` 自带 manifest，cgo 又追加了一个。链接仍然成功、race 版本有效；正式构建走 `CGO_ENABLED=0`，不受影响。

实测环境 MinGW-w64 gcc 16.2.0 + Go 1.23.4：`go test -race -count=1 ./...` → `ok freetoken-router 28.111s`，无数据竞争报告。

`concurrency_test.go` 会起 100 个 goroutine 同抢一个模型的额度，既查数据竞争，也断言计数精确对上（请求数与 token 数不能丢、不能重复记）。
