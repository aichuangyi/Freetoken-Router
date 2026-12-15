package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
)

// logFileName 不再是常量：initLogFile 里锚定到 exe 所在目录（dataPath），
// 从任务计划/快捷方式启动时 cwd 未必是 exe 目录，日志不能跟着 cwd 跑。
var logFileName = "freetoken-router.log"

// cleanupOldBackup 清掉上次更新留下的 .old 备份（正常启动顺手清，免得常年占 7MB）。
// 自更新重启的新进程绝不能清：新版本还没证明自己健康（配置校验、listen 都没过），
// .old 是唯一退路——先删了再失败，用户就只剩「重新下载」一条路。
func cleanupOldBackup() {
	if os.Getenv("FTR_RESTARTED") == "1" {
		return
	}
	if exe, err := os.Executable(); err == nil {
		_ = os.Remove(exe + ".old")
	}
}

// isLoopbackHost 判断 Host 头是否指向本机回环（去端口、去 IPv6 方括号）。
// 只做字符串与 IP 字面量判断，不做 DNS 解析：重绑定攻击用的正是「能解析到 127.0.0.1」的域名，
// 一旦去解析就等于自己骗自己。
func isLoopbackHost(h string) bool {
	h = strings.ToLower(strings.TrimSpace(h))
	// 带方括号的 IPv6 字面量：[::1] 或 [::1]:34567
	if strings.HasPrefix(h, "[") {
		if i := strings.Index(h, "]"); i >= 0 {
			h = h[1:i]
		}
	} else if net.ParseIP(h) == nil {
		// 不是裸 IP 字面量（可能是域名或 IPv4:port）：去掉端口再判断
		if i := strings.LastIndex(h, ":"); i >= 0 {
			h = h[:i]
		}
	}
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func main() {
	_ = initLogFile()
	startLogRotator()

	// 上次更新留下的 .old 备份：正常启动顺手清一次，免得备份常年占着 7MB
	//（.old 不可用时 rename 会失败，忽略即可）。自更新重启的新进程不清——
	// 新版本还没证明自己健康（配置校验、listen 都没过），.old 是唯一退路，
	// 先删了再失败，用户就只剩「重新下载」一条路。
	cleanupOldBackup()

	cfg, err := loadConfigFile(configPath())
	if err != nil {
		fatalStartup(fmt.Sprintf("读取 config.json 出错：%v\n\n请确保 config.json 与 exe 在同一目录，且是合法 JSON。", err))
	}
	if err := cfg.checkExposure(); err != nil {
		fatalStartup(err.Error())
	}

	// 开机自启动：注册表值不存在时按配置默认（开启）写入一次；
	// 之后注册表值存在（无论用户还是系统在任务管理器里禁用过）就一律不动——以系统为准。
	if cfg.AutoStartEnabled() {
		if enabled, err := autoStartEnabled(); err == nil && !enabled {
			if err := applyAutoStart(true); err != nil {
				log.Printf("[autostart] %v", err)
			}
		}
	}

	// 待应用的更新包（上次点「取消」时已后台下载好）：开界面之前就换上并重启，
	// 用户打开软件直接就是最新版，不经历「先跑旧版、过一会又重启」。
	if applyPendingUpdate() {
		return
	}

	// 自更新重启时：配置加载通过就立刻写就绪标记，让旧进程放心退出、让出端口。
	// 标记写在 listen 之前——旧进程持端口直到看到标记才退出，新进程必须等旧进程让出端口才能 bind；
	// 如果标记写在 listen 之后，两者互相等待 15s 后新进程 bind 失败、旧进程回滚，每次更新必失败。
	if os.Getenv("FTR_RESTARTED") == "1" {
		// 配置加载通过即写就绪标记（路径由 update.go 的 markerPath 解析到 exe 旁），
		// 让旧进程放心退出、让出端口。标记必须写在 listen 之前——旧进程持端口直到
		// 看到标记才退出，新进程必须等旧进程让出端口才能 bind；写在 listen 之后会
		// 互相等待 15s 后新进程 bind 失败、旧进程回滚，每次更新必失败。
		_ = os.WriteFile(markerPath(updateOKMarkerPath), nil, 0644)
	}

	stats := loadStats()
	router := NewRouter(cfg, stats, configPath())
	srv := &Server{router: router}

	// P1（v1.5.8）：guardHandler 套在最外层，挡掉「浏览器里的其它网页静默调用本机网关」
	// 这一类跨站写请求；命令行客户端不带 Origin/Sec-Fetch-Site，行为不变。
	mux := guardHandler(newMux(srv))

	// Host 头校验（v1.5.3 修2）：只在回环监听时设卡。DNS 重绑定页会把自己的域名解析到
	// 127.0.0.1，浏览器带着攻击者域名来访问本机服务——校验 Host 必须是本机回环名，挡掉这种场景。
	// LAN 监听本来就是给外部设备访问的，不加这道卡（否则局域网访问全被 403）。
	handler := http.Handler(mux)
	if isLoopbackHost(cfg.Listen) || strings.TrimSpace(cfg.Listen) == "" {
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !isLoopbackHost(r.Host) {
				http.Error(w, "forbidden host", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
		})
	}
	httpSrv := &http.Server{
		Addr:              cfg.Address(),
		Handler:           handler,
		ReadHeaderTimeout: 15 * time.Second,
	}

	serveErr := make(chan error, 1)
	ln, err := listenWithRetry(cfg.Address(), bindRetryWindow())
	if err != nil {
		msg := fmt.Sprintf("端口 %s 无法监听：%v", cfg.Address(), err)
		log.Printf("[启动失败] %s", msg)
		router.Close()
		// 自更新重启时 bind 失败：旧进程已经退出（看到了标记），这里回滚 .old 后安静退出，
		// 不弹窗——用户重启程序即可恢复。
		if os.Getenv("FTR_RESTARTED") == "1" {
			if exe, e := os.Executable(); e == nil {
				if rbErr := rollbackUpdate(exe); rbErr != nil {
					log.Printf("[update] 回滚失败：%v，请手动把 %s.old 改回 %s", rbErr, exe, exe)
				} else {
					log.Printf("[update] 新版本 bind 失败，已回滚到旧版本")
				}
			}
			os.Exit(0)
		}
		showFatal("FreeToken Router", msg+"\n\n可能是另一个实例已在运行，或端口被其他程序占用。")
		os.Exit(1)
	}
	go func() { serveErr <- httpSrv.Serve(ln) }()

	// bind 成功 = 新版本真的起来了：清掉 .old 备份（旧进程看到标记时已退出，不会再清理）。
	if os.Getenv("FTR_RESTARTED") == "1" {
		if exe, err := os.Executable(); err == nil {
			_ = os.Remove(exe + ".old")
		}
	}

	// 体检探针：先让窗口出来，再在后台扫一轮（只扫这一次，之后靠界面手动触发）
	go func() {
		time.Sleep(2 * time.Second)
		probeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		router.ProbeAll(probeCtx, "startup", "")
	}()

	// 自更新：启动后自动查一次 GitHub Release，有新版就下载替换并重启进程。
	// 只换 exe，config.json / stats.json 原地不动，所以升级不用重新配置。
	// 换文件前先把统计落盘：下面会直接退出进程，来不及走正常关闭流程。
	globalUpdater.beforeRestart = func() { router.Close() }
	go globalUpdater.AutoOnStart(5*time.Second, func() bool {
		return router.Config().AutoUpdateEnabled()
	})

	var stopOnce sync.Once
	stop := make(chan struct{})
	requestStop := func() { stopOnce.Do(func() { close(stop) }) }

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		select {
		case <-sig:
			log.Println("[退出] 收到停止信号，正在保存统计...")
			requestStop()
		case <-stop:
		}
	}()

	printBanner(cfg)

	// 桌面窗口始终用 127.0.0.1 打开：0.0.0.0/:: 是监听地址不是连接地址，WebView2 打不开。
	// 通配监听包含回环，所以 127.0.0.1 一定能连上。
	url := fmt.Sprintf("http://127.0.0.1:%d/", cfg.Port)
	if openBrowserEnabled(cfg) {
		// 等端口真正就绪再开窗口，否则首帧可能连不上
		if err := waitReady(fmt.Sprintf("127.0.0.1:%d", cfg.Port), 5*time.Second); err != nil {
			log.Printf("[ui] 服务尚未就绪：%v（仍然尝试打开界面）", err)
		}
		log.Printf("[ui] 正在打开桌面窗口 %s", url)
		if runDesktop(url) {
			log.Println("[ui] 窗口已关闭，准备退出")
			requestStop()
		} else {
			log.Println("[ui] WebView2 不可用，回落到系统浏览器")
			openInBrowser(url)
		}
	}

	select {
	case <-stop:
	case err := <-serveErr:
		if err != nil && err != http.ErrServerClosed {
			log.Printf("[服务异常] %v", err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = httpSrv.Shutdown(ctx)
	cancel()
	router.Close()
}

// waitReady 等待本地服务端口可连接
func waitReady(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		conn, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("服务未在 %s 就绪", addr)
}

func openInBrowser(url string) {
	if err := exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start(); err != nil {
		log.Printf("[ui] 打开浏览器失败：%v，请手动访问 %s", err, url)
	}
}

func printBanner(cfg *Config) {
	addr := cfg.Address()
	// 通配监听（0.0.0.0/::）时 0.0.0.0 不是可连接地址：
	// 控制台改展示探测到的局域网地址，探测不到就退回 127.0.0.1，绝不显示连不上的地址。
	if isWildcardListen(cfg.Listen) {
		if ip := lanIPv4(); ip != "" {
			addr = fmt.Sprintf("%s:%d", ip, cfg.Port)
		} else {
			addr = fmt.Sprintf("127.0.0.1:%d", cfg.Port)
		}
	}
	log.Println("========================================")
	log.Printf("  FreeToken Router v%s - 免费大模型聚合网关", Version)
	log.Printf("  桌面窗口: http://127.0.0.1:%d/", cfg.Port)
	log.Printf("  API 端点: http://%s/v1/chat/completions", addr)
	log.Printf("  Responses API: http://%s/v1/responses", addr)
	if cfg.AuthToken != "" {
		log.Println("  鉴权:     已开启（Authorization: Bearer <auth_token>）")
	} else {
		log.Println("  鉴权:     未开启（仅建议本机使用）")
	}
	log.Println("  路由: 按服务商顺序选择（额度用完/故障自动降级到下一个）")
	log.Println("  热重载:   config.json 修改后自动生效")
	log.Println("  日志:     " + logFileName)
	log.Println("========================================")
}

func openBrowserEnabled(cfg *Config) bool {
	if cfg.OpenBrowser == nil {
		return true
	}
	return *cfg.OpenBrowser
}

// initLogFile 打开日志文件；超过 5MB 先滚动到 .1，避免长期运行后无限增长
func initLogFile() error {
	// 与 config.json/stats.json 同一锚定规则：exe 目录优先，兼容旧布局
	logFileName = dataPath(logFileName)
	if fi, err := os.Stat(logFileName); err == nil && fi.Size() > 5<<20 {
		_ = os.Remove(logFileName + ".1")
		_ = os.Rename(logFileName, logFileName+".1")
	}
	f, err := os.OpenFile(logFileName, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	fileLogMu.Lock()
	fileLog = f
	fileLogMu.Unlock()
	log.SetOutput(io.MultiWriter(f, os.Stdout))
	return nil
}

// 长期运行（几个月不重启）时，只在启动那一刻检查日志大小会让文件无限增长。
// 这里用一个后台协程周期检查，超限就滚成 .1 再重开新文件。
var (
	fileLogMu sync.Mutex
	fileLog   *os.File
)

const logSizeLimit = 5 << 20

// rotateLogIfBig 超过上限就把当前日志滚成 .1 并重开一个空文件；返回是否发生了滚动。
func rotateLogIfBig(limit int64) bool {
	fileLogMu.Lock()
	defer fileLogMu.Unlock()
	if fileLog == nil {
		return false
	}
	fi, err := fileLog.Stat()
	if err != nil || fi.Size() <= limit {
		return false
	}
	_ = fileLog.Close()
	fileLog = nil
	_ = os.Remove(logFileName + ".1")
	_ = os.Rename(logFileName, logFileName+".1")
	f, err := os.OpenFile(logFileName, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return false
	}
	fileLog = f
	log.SetOutput(io.MultiWriter(f, os.Stdout))
	return true
}

// startLogRotator 后台每 10 分钟查一次日志大小。
func startLogRotator() {
	go func() {
		for {
			time.Sleep(10 * time.Minute)
			if rotateLogIfBig(logSizeLimit) {
				log.Printf("[log] 超过 5MB，已滚动到 %s.1", logFileName)
			}
		}
	}()
}

// fatalStartup 致命错误统一出口：写日志 + 弹窗 + 退出。
// exe 用 -H windowsgui 编译，没有控制台，只写 stderr 用户会看到"双击后什么都没发生"。
func fatalStartup(msg string) {
	log.Printf("[启动失败] %s", msg)
	fmt.Fprintf(os.Stderr, "[启动失败] %s\n", msg)
	showFatal("FreeToken Router", msg)
	os.Exit(1)
}

// bindRetryWindow 自更新重启时，旧进程可能还没把端口让出来：给新进程一段重试时间。
// 手工启动时窗口为 0——端口被占用应当立刻报错，而不是先干等 15 秒。
func bindRetryWindow() time.Duration {
	if os.Getenv("FTR_RESTARTED") == "1" {
		return 15 * time.Second
	}
	return 0
}

func listenWithRetry(addr string, window time.Duration) (net.Listener, error) {
	deadline := time.Now().Add(window)
	for {
		ln, err := net.Listen("tcp", addr)
		if err == nil {
			return ln, nil
		}
		if window <= 0 || time.Now().After(deadline) {
			return nil, err
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// newMux 注册全部 HTTP 路由。
// 抽成函数是为了让测试能直接检查路由表：v1.4.0 加开机自启动时把
// /api/autostart 那一行写成了「替换」而不是「新增」，顺手覆盖掉了
// /api/models 的注册，于是界面里每一处「拉取模型清单」都拿到
// 404 page not found（兜底路由只认 /、/ui/、/status），一直坏到 v1.4.3。
func newMux(srv *Server) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", srv.handleChat)
	mux.HandleFunc("/v1/models", srv.handleModels)
	mux.HandleFunc("/v1/responses", srv.handleResponses)
	mux.HandleFunc("/", srv.handleRoot)
	mux.HandleFunc("/api/status", srv.handleAPIStatus)
	mux.HandleFunc("/api/stats", srv.handleAPIStats)
	mux.HandleFunc("/api/config", srv.handleAPIConfig)
	mux.HandleFunc("/api/logs", srv.handleAPILogs)
	mux.HandleFunc("/api/probe", srv.handleAPIProbe)
	mux.HandleFunc("/api/models", srv.handleAPIModels)
	mux.HandleFunc("/api/autostart", srv.handleAPIAutoStart)
	mux.HandleFunc("/api/open-config", srv.handleAPIOpenConfig)
	mux.HandleFunc("/api/open-url", srv.handleAPIOpenURL)
	mux.HandleFunc("/api/update", srv.handleAPIUpdate)
	return mux
}
