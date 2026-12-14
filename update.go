package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 更新源：GitHub 公开仓库的 latest release。只替换 exe，config.json / stats.json
// 原地不动，所以升级不需要重新配置。
const (
	updateRepo        = "aichuangyi/Freetoken-Router"
	updateMarker      = "update-attempt.json"
	updateDeferMarker = "update-defer.json"           // 用户取消自动更新后，下次启动直接应用的标记
	updatePendingExe  = "FreeTokenRouter.exe.pending" // 取消后预先下载好，下次启动开界面之前换上
	maxUpdateZip      = 64 << 20                      // 更新包上限，防止被指向一个巨大的文件
	maxUpdateExe      = 48 << 20
	minUpdateSize     = 1 << 20 // 小于这个尺寸的上传包一定不对（正常 exe 约 7MB）
)

// updateOKMarker 新进程起来后写、旧进程等到的就绪标记（main.go 写、update.go 等）
const updateOKMarker = "update-ok"

// updateAPIBase 允许把更新源指到本地假服务（仅用于联调，见 README「自更新」一节）
var updateAPIWarnOnce sync.Once

func updateAPIBase() string {
	if v := strings.TrimSpace(os.Getenv("FTR_UPDATE_API")); v != "" {
		updateAPIWarnOnce.Do(func() {
			log.Printf("[update] FTR_UPDATE_API 已设置：更新源指向 %s（仅联调用，正式环境应走 GitHub）", v)
		})
		return strings.TrimRight(v, "/")
	}
	return "https://api.github.com"
}

// updateHTTP 单独一个客户端：更新走的是慢网络，不能拖累转发请求的超时设置。
var updateHTTP = &http.Client{Timeout: 60 * time.Second}

// exitProcess 在替换成功后退出旧进程（测试里替换掉，避免把测试跑成自杀）
var exitProcess = os.Exit

// restartSelfFn 启动新进程（测试里替换掉，避免真把测试 exe 拉起来）
var restartSelfFn = restartSelf

// ---------- GitHub release 结构（只取用得到的字段） ----------

type ghAsset struct {
	Name   string `json:"name"`
	URL    string `json:"browser_download_url"`
	Size   int64  `json:"size"`
	Digest string `json:"digest,omitempty"` // GitHub 给的 sha256:...，有就强校验
}

type ghRelease struct {
	TagName string    `json:"tag_name"`
	Name    string    `json:"name"`
	Body    string    `json:"body"`
	HTMLURL string    `json:"html_url"`
	Assets  []ghAsset `json:"assets"`
}

// UpdateState 给界面看的更新状态（JSON 字段名直接就是界面用的）
type UpdateState struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	HasUpdate bool   `json:"has_update"`
	Notes     string `json:"notes,omitempty"`
	URL       string `json:"url,omitempty"`
	CheckedAt int64  `json:"checked_at"`
	Checking  bool   `json:"checking"`
	Applying  bool   `json:"applying"`
	Auto      bool   `json:"auto"`
	Error     string `json:"error,omitempty"`
}

// Updater 负责检查、下载、自替换。全局只有一个实例。
type Updater struct {
	mu          sync.Mutex
	checking    bool
	applying    bool
	checked     time.Time
	latest      string
	hasNew      bool
	notes       string
	pageURL     string
	assetURL    string
	assetSz     int64
	assetDigest string
	err         string

	// beforeRestart 在换完文件、启动新进程之前调用：让 main 把统计落盘再走。
	beforeRestart func()
}

var globalUpdater = &Updater{}

func (u *Updater) State() UpdateState {
	u.mu.Lock()
	defer u.mu.Unlock()
	st := UpdateState{
		Current:   Version,
		Latest:    u.latest,
		HasUpdate: u.hasNew,
		Notes:     u.notes,
		URL:       u.pageURL,
		Checking:  u.checking,
		Applying:  u.applying,
		Error:     u.err,
	}
	if !u.checked.IsZero() {
		st.CheckedAt = u.checked.Unix()
	}
	return st
}

// Applying 升级是否正在应用（下载 / 解压 / 替换 / 等新进程就绪）。
// 界面据此铺全窗遮罩，窗口层据此拒绝关闭与注销，避免升级被打断。
func (u *Updater) Applying() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.applying
}

func (u *Updater) checkedAt() time.Time {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.checked
}

func (u *Updater) setErr(err error) {
	u.mu.Lock()
	u.err = err.Error()
	// 检查失败就清掉上次的 latest/notes/url：界面会「一边报错、一边显示旧最新版」，自相矛盾
	u.latest = ""
	u.notes = ""
	u.pageURL = ""
	u.assetURL = ""
	u.assetSz = 0
	u.hasNew = false
	u.mu.Unlock()
}

// CheckAsync 后台检查一次；已经在检查/更新中就直接跳过，不排队。
func (u *Updater) CheckAsync() {
	u.mu.Lock()
	if u.checking || u.applying {
		u.mu.Unlock()
		return
	}
	u.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := u.Check(ctx); err != nil {
			log.Printf("[update] 检查失败：%v", err)
		}
	}()
}

// Check 查一次最新版本。GitHub 匿名额度是 60 次/小时，调用方要自己节流。
func (u *Updater) Check(ctx context.Context) error {
	u.mu.Lock()
	if u.checking {
		u.mu.Unlock()
		return nil
	}
	u.checking = true
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.checking = false
		u.checked = time.Now()
		u.mu.Unlock()
	}()

	url := updateAPIBase() + "/repos/" + updateRepo + "/releases/latest"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		u.setErr(err)
		return err
	}
	req.Header.Set("User-Agent", "FreeTokenRouter/"+Version)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := updateHTTP.Do(req)
	if err != nil {
		u.setErr(err)
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		err = fmt.Errorf("GitHub 返回 %d %s", resp.StatusCode, strings.TrimSpace(string(body)))
		u.setErr(err)
		return err
	}

	var rel ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel); err != nil {
		err = fmt.Errorf("解析 release 失败：%w", err)
		u.setErr(err)
		return err
	}
	asset, ok := pickUpdateAsset(rel.Assets, rel.TagName)

	u.mu.Lock()
	u.latest = strings.TrimSpace(rel.TagName)
	u.notes = strings.TrimSpace(rel.Body)
	u.pageURL = rel.HTMLURL
	u.err = ""
	if ok {
		u.assetURL = asset.URL
		u.assetSz = asset.Size
		u.assetDigest = strings.TrimPrefix(asset.Digest, "sha256:")
	} else {
		u.assetURL = ""
		u.assetSz = 0
		u.assetDigest = ""
	}
	// 有更新但 release 里没有可下载的包：按“没有更新”处理更诚实——
	// 界面上摆一个点不动的“立即更新”没有意义。
	u.hasNew = ok && versionNewer(rel.TagName, Version)
	u.mu.Unlock()
	return nil
}

// finishApply 复位「升级中」标记。成功路径由 exitProcess 收场，走不到这里；
// 其余所有路径都必须走到，否则界面遮罩和窗口拦截会永久生效。
func (u *Updater) finishApply() {
	u.mu.Lock()
	u.applying = false
	u.mu.Unlock()
}

// applyFailed 记下失败原因并结束升级态：前端据此把遮罩切成失败态并给出「知道了」，
// 窗口也随之恢复可关闭。err 不可为 nil。
func (u *Updater) applyFailed(err error) {
	u.mu.Lock()
	u.applying = false
	u.err = err.Error()
	u.mu.Unlock()
	log.Printf("[update] 失败：%v", err)
}

// ApplyAsync 下载并自替换，成功后会重启进程。
func (u *Updater) ApplyAsync() error {
	u.mu.Lock()
	if u.applying {
		u.mu.Unlock()
		return errors.New("已经在更新中")
	}
	if u.assetURL == "" || !u.hasNew {
		u.mu.Unlock()
		return errors.New("当前没有可用的新版本")
	}
	u.applying = true
	u.err = ""
	assetURL, size, tag, digest := u.assetURL, u.assetSz, u.latest, u.assetDigest
	u.mu.Unlock()

	go func() {
		// 正常收场靠 exitProcess(0)：进程直接没了，applying 不复位也无所谓。
		// 但其余每条路径（下载/替换失败、取 exe 路径失败、起不来新进程、
		// 新版本 15 秒未就绪、回滚）都会留在当前进程里继续跑——必须把
		// applying 复位并给出原因，否则 v1.5.5 的界面遮罩与窗口拦截会一直
		// 生效：窗口关不掉、托盘退不掉，用户只能去任务管理器杀进程。
		defer u.finishApply()
		if err := applyUpdate(assetURL, size, digest); err != nil {
			u.applyFailed(err)
			return
		}
		log.Printf("[update] 已替换到 %s，正在启动新版本", tag)
		if u.beforeRestart != nil {
			u.beforeRestart()
		}
		// 陈旧就绪标记必须先清：上一次更新若中途失败、旧进程没机会消费，标记会留在目录里；
		// 不清的话这一轮第一轮轮询就「命中」→ 旧进程提前退出而新版本可能根本没起来。
		_ = os.Remove(markerPath(updateOKMarkerPath))
		// 先起新进程再退出旧进程：新进程带 FTR_RESTARTED=1，会等旧进程释放端口。
		// 起不来就不退出——旧进程还能用，别把程序直接弄没了。
		exe, err := selfExePath()
		if err != nil {
			u.applyFailed(fmt.Errorf("取 exe 路径失败：%v，已保留当前版本，请手动打开新版本", err))
			return
		}
		if err := restartSelf(exe); err != nil {
			u.applyFailed(fmt.Errorf("新版本启动失败：%v，已保留当前版本，请手动打开新版本", err))
			return
		}
		if waitForNewVersion(exe, 15*time.Second) {
			// 新进程确认就绪（写出了 update-ok 标记）：旧进程直接退出，端口让给新进程。
			// .old 由新进程在 bind 成功后自己清理——旧进程退出后文件仍可改名。
			exitProcess(0)
			return
		}
		// 15 秒还没就绪：回滚到旧版本继续跑，绝不把用户留在「更新完程序没了」的状态
		if err := rollbackUpdate(exe); err != nil {
			u.applyFailed(fmt.Errorf("新版本 %s 未就绪且回滚失败：%v，请手动把 %s.old 改回 %s", tag, err, exe, exe))
			return
		}
		u.applyFailed(fmt.Errorf("新版本 %s 15 秒内未就绪，已自动回滚到旧版本", tag))
	}()
	return nil
}

// readDeferRecord 读预下载标记（路径统一落 exe 旁，见 markerPath）。
func readDeferRecord() (deferRecord, error) {
	var rec deferRecord
	b, err := os.ReadFile(markerPath(updateDeferPath))
	if err != nil {
		return rec, err
	}
	if err := json.Unmarshal(b, &rec); err != nil {
		return rec, err
	}
	return rec, nil
}

// deferExpired 预下载的 defer 标记超过 7 天就作废（用户一直没启动到换文件那步）。
func deferExpired() bool {
	rec, err := readDeferRecord()
	if err != nil || rec.At <= 0 {
		return false
	}
	return time.Since(time.Unix(rec.At, 0)) > 7*24*time.Hour
}

// confirmUpdateRestart 自动更新前问用户一句：确定才下载应用并重启，取消就等下次启动。
// FTR_UPDATE_NO_DIALOG=1（联调/e2e）跳过弹窗直接放行。
func confirmUpdateRestart(tag string) bool {
	if v := strings.TrimSpace(os.Getenv("FTR_UPDATE_NO_DIALOG")); v != "" {
		return true
	}
	return showUpdateConfirm("发现新版本", fmt.Sprintf(
		"已发现新版本 %s。\n\n点「确定」：立即更新并重启，使用最新版。\n点「取消」：本次不更新，会先在后台下载更新包，下次启动打开即是最新版。", tag))
}

// confirmUpdateRestartFn 弹窗确认（测试里替换掉，免得真的弹框阻塞测试）
var confirmUpdateRestartFn = confirmUpdateRestart

// AutoOnStart 启动时自动检查并更新。同一个版本 24 小时内只自动尝试一次：
// 替换失败也能继续用旧版，不至于每次启动都卡在同一个错误上。
func (u *Updater) AutoOnStart(delay time.Duration, autoEnabled func() bool) {
	time.Sleep(delay)
	if autoEnabled != nil && !autoEnabled() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := u.Check(ctx); err != nil {
		log.Printf("[update] 自动检查失败：%v", err)
		return
	}
	u.autoUpdateStep()
}

// autoUpdateStep 检查到新版本后的落地动作：先弹框问用户，确认才下载应用；
// 用户取消就写 defer 标记，下次启动直接自动更新、不再打扰。
func (u *Updater) autoUpdateStep() {
	st := u.State()
	if !st.HasUpdate {
		return
	}
	if recentUpdateAttempt(st.Latest) {
		log.Printf("[update] %s 已经自动尝试过，跳过（可在设置页手动更新）", st.Latest)
		return
	}
	// 用户上次取消过：本次启动直接自动更新，不再弹窗。
	// 取消时更新包已在后台下载好：启动早期（开界面之前）就换上并重启，
	// 用户打开软件直接就是最新版，不用再经历「先跑旧版、过一会又重启」。
	if tag := deferredUpdateTag(); tag != "" && strings.EqualFold(tag, st.Latest) {
		log.Printf("[update] 用户上次取消过 %s，本次启动直接自动更新", st.Latest)
		if applyPendingUpdate() {
			return // 已替换文件并发起重启，本进程随后退出
		}
		// 待应用包不在（上次后台下载失败）：现场下载并更新
		recordUpdateAttempt(st.Latest)
		_ = os.Remove(updateDeferPath) // 本次已按用户意愿处理完，清掉标记
		if err := u.ApplyAsync(); err != nil {
			log.Printf("[update] 自动更新未开始：%v", err)
		}
		return
	}
	if !confirmUpdateRestartFn(st.Latest) {
		writeDeferUpdate(st.Latest)
		log.Printf("[update] 用户取消 %s 的更新，已在后台下载更新包，下次启动直接换上", st.Latest)
		// 后台把包下好：下次启动开界面之前就完成替换，用户打开即是最新版
		go func() {
			if err := u.stagePendingUpdate(); err != nil {
				log.Printf("[update] 后台下载更新包失败（%v），下次启动时自动重试", err)
			}
		}()
		return
	}
	log.Printf("[update] 用户确认，开始自动更新 %s", st.Latest)
	recordUpdateAttempt(st.Latest)
	if err := u.ApplyAsync(); err != nil {
		log.Printf("[update] 自动更新未开始：%v", err)
	}
}

// ---------- 待应用的更新包（取消后先下好，下次启动直接换） ----------

// updatePendingPath 待应用 exe 的文件名（测试里可改到临时目录）
var updatePendingPath = updatePendingExe

// pendingPath 把（可能是相对的）待应用路径落到 exe 旁边
func pendingPath(exe string) string {
	if filepath.IsAbs(updatePendingPath) {
		return updatePendingPath
	}
	return filepath.Join(filepath.Dir(exe), updatePendingPath)
}

// validExeFile 粗验一个文件是不是 Windows exe（尺寸 + MZ 头）
func validExeFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.Size() < minUpdateSize {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [2]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return false
	}
	return hdr[0] == 'M' && hdr[1] == 'Z'
}

// stagePendingUpdate 把最新 release 的包下载并解出 exe，放到待应用位置。
// 失败就清掉半成品，下次启动再试。
func (u *Updater) stagePendingUpdate() error {
	u.mu.Lock()
	assetURL, size, digest := u.assetURL, u.assetSz, u.assetDigest
	u.mu.Unlock()
	if assetURL == "" {
		return errors.New("当前没有可用的新版本")
	}
	exe, err := selfExePath()
	if err != nil {
		return fmt.Errorf("取不到当前 exe 路径：%w", err)
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return err
	}
	zipPath := updateZipPath(exe)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	if err := downloadFile(ctx, assetURL, zipPath, size, digest); err != nil {
		_ = os.Remove(zipPath)
		return err
	}
	if err := stageExeFromZip(zipPath, pendingPath(exe)); err != nil {
		_ = os.Remove(pendingPath(exe))
		return err
	}
	log.Printf("[update] 更新包已下载到待应用位置，下次启动直接换上")
	return nil
}

// selfExePath 当前可执行文件路径（测试里可替换，避免操作真实测试二进制——Windows 上运行中的 exe 无法写入）
var selfExePath = func() (string, error) { return os.Executable() }

// updateZipName 下载用的 zip 文件名（测试里改到临时目录，避免多个测试共用 exe 旁同名文件）
var updateZipName = "FreeTokenRouter.update.zip"

// updateZipPath 把（可能是绝对的）zip 路径落到 exe 旁边
func updateZipPath(exe string) string {
	if filepath.IsAbs(updateZipName) {
		return updateZipName
	}
	return filepath.Join(filepath.Dir(exe), updateZipName)
}

// markerPath 把标记文件路径落到 exe 旁边：测试传绝对路径直接用；
// 生产传的是相对名，必须跟 exe 同目录。写标记（main.go）与读标记（waitForNewVersion）
// 各自按 CWD 解析的话，只要 CWD 不是 exe 目录（快捷方式设了起始位置、从 bat 启动、
// 在仓库根目录执行 dist\FreeTokenRouter.exe），标记就永远对不上——
// 旧进程等满 15s 回滚，每次更新都失败。
func markerPath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	exe, err := selfExePath()
	if err != nil {
		return p
	}
	return filepath.Join(filepath.Dir(exe), p)
}

func applyUpdate(assetURL string, wantSize int64, wantDigest string) error {
	exe, err := selfExePath()
	if err != nil {
		return fmt.Errorf("取不到当前 exe 路径：%w", err)
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	zipPath := updateZipPath(exe)
	log.Printf("[update] 下载更新包 %s", assetURL)
	if err := downloadFile(ctx, assetURL, zipPath, wantSize, wantDigest); err != nil {
		_ = os.Remove(zipPath)
		return err
	}
	defer func() { _ = os.Remove(zipPath) }()

	if err := stageExeFromZip(zipPath, exe+".new"); err != nil {
		_ = os.Remove(exe + ".new")
		return err
	}
	return applyStaged(exe+".new", exe)
}

// applyPendingUpdate 启动早期（开界面之前）调用：有待应用的包就换文件并重启，
// 让「下次打开软件」直接就是最新版，而不是先跑一遍旧版再重启。
// 返回 true 表示已替换并发起重启（本进程随后退出）；false 表示没动，继续旧版启动。
func applyPendingUpdate() bool {
	exe, err := selfExePath()
	if err != nil {
		log.Printf("[update] 取 exe 路径失败，跳过待应用更新：%v", err)
		return false
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return false
	}
	pending := pendingPath(exe)

	tag := deferredUpdateTag()
	if tag == "" {
		// 没有待更新标记：这份待应用包是陈旧的，直接清掉
		_ = os.Remove(pending)
		return false
	}
	// 待更新标记过期（7 天没启用更新）或指向比当前还旧的版本：整套装废掉，
	// 免得拿旧包多换一次重启。
	if deferExpired() || !versionNewer(tag, Version) {
		log.Printf("[update] 待更新标记已过期或版本过旧（%s），清掉待应用包与标记", tag)
		_ = os.Remove(pending)
		_ = os.Remove(markerPath(updateDeferPath))
		return false
	}
	if !validExeFile(pending) {
		log.Printf("[update] 待应用包损坏，清掉后按普通流程走：%s", pending)
		_ = os.Remove(pending)
		return false
	}
	if err := applyStaged(pending, exe); err != nil {
		log.Printf("[update] 待应用更新替换失败：%v（保留旧版本）", err)
		_ = os.Remove(pending)
		return false
	}
	_ = os.Remove(pending)
	recordUpdateAttempt(tag)
	_ = os.Remove(markerPath(updateDeferPath)) // 本次已按用户意愿处理完，清掉标记

	if err := restartSelfFn(exe); err != nil {
		log.Printf("[update] 启动新进程失败：%v（回滚旧版本继续运行）", err)
		if err := rollbackUpdate(exe); err != nil {
			log.Printf("[update] 回滚失败：%v，请手动把 %s.old 改回 %s", err, exe, exe)
		}
		return false
	}
	if waitForNewVersion(exe, 15*time.Second) {
		exitProcess(0) // 新版本确认就绪，退出让出端口
		return true
	}
	// 15 秒还没就绪：回滚到旧版本继续跑，绝不把用户留在「更新完程序没了」的状态
	if err := rollbackUpdate(exe); err != nil {
		log.Printf("[update] 新版本 %s 未就绪且回滚失败：%v。请手动把 %s.old 改回 %s", tag, err, exe, exe)
	} else {
		log.Printf("[update] 新版本 %s 15 秒内未就绪，已回滚到旧版本，继续运行", tag)
	}
	return false
}

// ---------- 版本比较 ----------

// versionNewer 判断 latest 是否真的比 current 新。只比数字段（1.0.10 > 1.0.9）；
// 主版本段相同的带后缀版本（如 1.0.1-beta）不算更新。
func versionNewer(latest, current string) bool {
	l, c := versionParts(latest), versionParts(current)
	n := len(l)
	if len(c) > n {
		n = len(c)
	}
	for i := 0; i < n; i++ {
		var a, b int
		if i < len(l) {
			a = l[i]
		}
		if i < len(c) {
			b = c[i]
		}
		if a != b {
			return a > b
		}
	}
	return false
}

func versionParts(v string) []int {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, "-+ "); i >= 0 {
		v = v[:i]
	}
	if v == "" {
		return nil
	}
	out := make([]int, 0, 3)
	for _, seg := range strings.Split(v, ".") {
		n, err := strconv.Atoi(strings.TrimSpace(seg))
		if err != nil || n < 0 {
			n = 0
		}
		out = append(out, n)
	}
	return out
}

// pickUpdateAsset 优先精确匹配 FreeTokenRouter-<tag>.zip，其次任意 FreeTokenRouter-*.zip，
// 最后退回 release 里唯一的任意 zip（手工打包的 release 常常只挂一个包）。
func pickUpdateAsset(assets []ghAsset, tag string) (ghAsset, bool) {
	want := "freetokenrouter-" + strings.ToLower(strings.TrimSpace(tag)) + ".zip"
	for _, a := range assets {
		if strings.ToLower(a.Name) == want && a.URL != "" {
			return a, true
		}
	}
	for _, a := range assets {
		n := strings.ToLower(a.Name)
		if a.URL != "" && strings.HasPrefix(n, "freetokenrouter-") && strings.HasSuffix(n, ".zip") {
			return a, true
		}
	}
	for _, a := range assets {
		n := strings.ToLower(a.Name)
		if a.URL != "" && strings.HasSuffix(n, ".zip") {
			return a, true
		}
	}
	return ghAsset{}, false
}

// ---------- 下载 / 解包 / 替换 ----------

func downloadFile(ctx context.Context, url, dest string, wantSize int64, wantDigest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "FreeTokenRouter/"+Version)
	resp, err := updateHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("下载失败：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载失败：HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, maxUpdateZip))
	cerr := f.Close()
	if err != nil {
		return fmt.Errorf("下载中断：%w", err)
	}
	if cerr != nil {
		return cerr
	}
	if n < minUpdateSize {
		return fmt.Errorf("下载的文件只有 %d 字节，不像是更新包", n)
	}
	// GitHub 会报 size；对不上就说明中途被改过（常见于代理插页），不冒险替换
	if wantSize > 0 && n != wantSize {
		return fmt.Errorf("更新包大小不符（期望 %d，实际 %d）", wantSize, n)
	}
	// GitHub 还报 sha256 digest：字节数一致也防不了同长度替换，有 digest 就强校验
	if wantDigest != "" {
		sum, err := sha256File(dest)
		if err != nil {
			return fmt.Errorf("校验更新包失败：%w", err)
		}
		if !strings.EqualFold(sum, wantDigest) {
			return fmt.Errorf("更新包 SHA256 不符（期望 %s）", wantDigest)
		}
	}
	return nil
}

// sha256File 算文件摘要（小写 hex）
func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// stageExeFromZip 从更新包里取出 FreeTokenRouter.exe 落到 dest。
// 只认 PE（MZ 头）且尺寸合理，拦下被代理换成 HTML 错误页的“zip”。
func stageExeFromZip(zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("更新包不是合法 zip：%w", err)
	}
	defer zr.Close()

	var entry *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if strings.EqualFold(filepath.Base(f.Name), "FreeTokenRouter.exe") {
			entry = f
			break
		}
	}
	if entry == nil {
		return errors.New("更新包里没有 FreeTokenRouter.exe")
	}
	rc, err := entry.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	tmp := dest + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(rc, maxUpdateExe))
	cerr := out.Close()
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if cerr != nil {
		_ = os.Remove(tmp)
		return cerr
	}
	if n < minUpdateSize {
		_ = os.Remove(tmp)
		return fmt.Errorf("更新包里的 exe 只有 %d 字节", n)
	}
	f, err := os.Open(tmp)
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	var hdr [2]byte
	_, _ = io.ReadFull(f, hdr[:])
	_ = f.Close()
	if hdr[0] != 'M' || hdr[1] != 'Z' {
		_ = os.Remove(tmp)
		return errors.New("更新包里的 exe 不是 Windows 可执行文件")
	}
	_ = os.Remove(dest)
	return os.Rename(tmp, dest)
}

// applyStaged 把新 exe 换到 target。Windows 允许改名正在运行的程序，
// 所以旧进程能自己完成替换；换失败则回滚，避免留下一个没有主程序的目录。
func applyStaged(staged, target string) error {
	old := target + ".old"
	_ = os.Remove(old) // 上一次留下的备份，删不掉也继续（下面 rename 会失败并报错）
	if err := os.Rename(target, old); err != nil {
		return fmt.Errorf("无法替换正在运行的程序：%w", err)
	}
	if err := os.Rename(staged, target); err != nil {
		_ = os.Rename(old, target)
		return fmt.Errorf("写入新版本失败：%w", err)
	}
	return nil
}

// restartSelf 用新 exe 起一个实例；带 FTR_RESTARTED=1 让它知道要等端口释放。
func restartSelf(exe string) error {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.Env = append(os.Environ(), "FTR_RESTARTED=1")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	return cmd.Start()
}

// updateOKMarkerPath 标记文件路径（测试里改到临时目录）
var updateOKMarkerPath = updateOKMarker

// waitForNewVersion 等新进程写出就绪标记（main.go 在配置加载通过后、listen 之前写）。
// 旧进程据此确认「新版本真的起来了」才退出；超时返回 false，由调用方回滚。
func waitForNewVersion(exe string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(markerPath(updateOKMarkerPath)); err == nil {
			_ = os.Remove(markerPath(updateOKMarkerPath))
			return true
		}
		time.Sleep(200 * time.Millisecond)
	}
	return false
}

// rollbackUpdate 新版本没起来时把 .old 换回去，旧版本继续跑。
func rollbackUpdate(exe string) error {
	old := exe + ".old"
	if _, err := os.Stat(old); err != nil {
		return fmt.Errorf("找不到旧版本备份 %s", old)
	}
	if err := os.Rename(exe, exe+".failed"); err != nil {
		return err
	}
	if err := os.Rename(old, exe); err != nil {
		// 换一半失败：把坏的挪走，尽力恢复旧版
		_ = os.Rename(exe+".failed", exe)
		return err
	}
	_ = os.Remove(exe + ".failed")
	return nil
}

// ---------- 自动更新的一次性尝试标记 ----------

// updateMarkerPath 标记文件放在 exe 旁边（当前目录）；测试里改到临时目录，
// 免得在仓库里留下垃圾。
var updateMarkerPath = updateMarker

type updateAttempt struct {
	Tag string `json:"tag"`
	At  int64  `json:"at"`
}

// recentUpdateAttempt 同一版本 24 小时内是否已经自动尝试过
func recentUpdateAttempt(tag string) bool {
	data, err := os.ReadFile(updateMarkerPath)
	if err != nil {
		return false
	}
	var a updateAttempt
	if err := json.Unmarshal(data, &a); err != nil {
		return false
	}
	if !strings.EqualFold(strings.TrimSpace(a.Tag), strings.TrimSpace(tag)) {
		return false
	}
	return time.Since(time.Unix(a.At, 0)) < 24*time.Hour
}

func recordUpdateAttempt(tag string) {
	data, _ := json.Marshal(updateAttempt{Tag: tag, At: time.Now().Unix()})
	_ = os.WriteFile(updateMarkerPath, data, 0644)
}

// ---------- 自动更新的 defer 标记（用户取消后下次启动直接应用） ----------
// updateDeferPath defer 标记路径（测试里改到临时目录）
var updateDeferPath = updateDeferMarker

type deferRecord struct {
	Tag string `json:"tag"`
	At  int64  `json:"at"`
}

// deferredUpdateTag 用户上次取消的待更新版本；没有标记或标记损坏时返回空
func deferredUpdateTag() string {
	data, err := os.ReadFile(updateDeferPath)
	if err != nil {
		return ""
	}
	var d deferRecord
	if err := json.Unmarshal(data, &d); err != nil {
		return ""
	}
	return strings.TrimSpace(d.Tag)
}

func writeDeferUpdate(tag string) {
	data, _ := json.Marshal(deferRecord{Tag: tag, At: time.Now().Unix()})
	_ = os.WriteFile(updateDeferPath, data, 0644)
}
