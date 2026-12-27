// Command tgw 是 TGW（Token & Task Gateway）的程序入口：既是词元网关，更是任务网关。
//
// TGW 代理多家大模型上游，对外签发自己的 Key；上游不可用时无感切换，恢复后自动上架；
// 支持挂在上游和对外 Key 上的窗口阈值；全部配置与调用情况通过本机看板查看和操作。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	// Windows 没有系统时区数据库，把 tzdata 编进程序，否则日历对齐的阈值无法加载时区。
	_ "time/tzdata"

	"tgw/internal/admin"
	"tgw/internal/cli"
	"tgw/internal/config"
	"tgw/internal/crypto"
	"tgw/internal/gateway"
	"tgw/internal/health"
	"tgw/internal/model"
	"tgw/internal/probe"
	"tgw/internal/store"
	"tgw/internal/threshold"
	"tgw/internal/workbench"
	"tgw/internal/workspace"
	"tgw/web"
)

// Version 是程序版本。
const Version = "0.5.0"

func main() { os.Exit(run()) }

func run() int {
	// v0.2 命令行子命令（contracts/cli.md 第 1 节；tasks.md T124）：
	// `tgw task …` 进入命令行客户端，不启动服务；其余保持 v0.1 启动流程与 --version 不变。
	if len(os.Args) > 1 && os.Args[1] == "task" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return cli.Run(ctx, os.Args[2:], os.Stdout, os.Stderr)
	}

	// v0.3：未指定数据目录时用默认布局（tgw.exe 同级的 .tgw 与 .tmp），见 layout.go。
	dataDirFlag := flag.String("data-dir", "", "兼容布局的数据目录（也可用环境变量 "+config.EnvDataDir+"）；不指定时用 tgw.exe 同级的 .tgw")
	desktop := flag.Bool("desktop", false, "桌面壳专用：仅监听本机，标准输入关闭时退出")
	showVersion := flag.Bool("version", false, "打印版本后退出")
	noBrowser := flag.Bool("no-browser", false, "启动后不自动打开浏览器（也可用环境变量 "+envNoBrowser+"=1）")
	flag.Parse()
	if *showVersion {
		fmt.Println("tgw " + Version)
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var layout *workspace.Layout
	var ln net.Listener
	var override *model.ListenSettings
	var err error
	if *desktop {
		base, settings, e := desktopSettings()
		if e != nil || *dataDirFlag != "" {
			fmt.Println("TGW_DESKTOP_ERROR settings")
			fmt.Fprintln(os.Stderr, "请核对 TGW_DESKTOP_HOME、TGW_DESKTOP_PORT，桌面模式不接受 --data-dir")
			return 1
		}
		override = settings
		ln, err = desktopListener(settings)
		if err != nil {
			fmt.Printf("TGW_DESKTOP_ERROR port %d\n", settings.Port)
			fmt.Fprintln(os.Stderr, "桌面网关无法监听本机端口：", err)
			return 1
		}
		defer ln.Close()
		go monitorDesktop(os.Stdin, stop)
		layout, err = workspace.ResolveWithBase(base, "")
	} else {
		override = listenOverride(os.Getenv("TGW_LISTEN"))
		layout, err = resolveLayout(*dataDirFlag, os.Getenv(config.EnvDataDir))
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	logFile := newLogger(layout.LogsDir)
	defer logFile.Close()
	slog.SetDefault(logFile.logger)
	if layout.MigratedFrom != "" {
		slog.Info("已把旧数据目录的库复制到新布局", "from", layout.MigratedFrom, "to", layout.DBDir)
	}
	slog.Info("TGW 启动", "version", Version, "dataDir", layout.TgwDir, "dbDir", layout.DBDir, "tmpDir", layout.TmpDir, "compat", layout.Overridden)

	// 同一个数据目录只允许一个实例，避免两个进程同时改阈值计数与健康状态。
	release, err := acquireInstance(layout.TgwDir)
	if err != nil {
		if *desktop {
			fmt.Println("TGW_DESKTOP_ERROR busy")
		}
		slog.Error("无法启动：这个数据目录已被另一个实例使用", "err", err)
		fmt.Fprintln(os.Stderr, "无法启动：这个数据目录已被另一个 TGW 实例使用。请先关闭那个实例。")
		return 1
	}
	defer release()

	masterKey, err := crypto.LoadOrCreateMasterKey(layout.DBDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	clock := model.Real()
	st, err := store.Open(ctx, layout.DBDir, clock, masterKey)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer st.Close()

	holder := &model.Holder{}
	hm := health.New(clock, holder.Load, st)
	defer hm.Close()
	engine := threshold.New(st, clock)
	gw := gateway.New(holder, hm, engine, st, clock, nil)
	api := admin.New(st, holder, hm, engine, clock)
	api.DraftSpec = gw.DraftSpec
	api.Version = Version
	api.Layout = layout
	api.RAG = admin.NewRAGService(st, nil, func() string { return layout.RAGDir })

	// 环境变量 TGW_LISTEN（host:port）覆盖设置页里的监听地址：用于自动化演练、固定端口部署或同时运行多个实例。
	api.ListenOverride = override

	// 启动恢复：加载配置与运行状态，把上次运行时未完成的调用标记为失败。
	if err := api.Reload(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "加载配置失败：", err)
		return 1
	}
	runtimes, err := st.LoadRuntimes(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "加载运行状态失败：", err)
		return 1
	}
	members, err := st.LoadMemberRuntimes(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "加载成员运行状态失败：", err)
		return 1
	}
	hm.Load(runtimes, members)
	hm.Sync()
	if n, err := st.FailStaleCalls(ctx, clock.Now()); err == nil && n > 0 {
		slog.Info("已把上次运行时未完成的调用标记为失败", "count", n)
	}
	hm.SetNotifier(api.NotifyHealth)
	// 调用记录与阈值用量的变化也要推送给看板（规格 FR-049）。
	gw.Notify = api.NotifyCall

	prober := &probe.Prober{Store: st, Snap: holder, Health: hm, Engine: engine, Clock: clock, Shoot: gw.ProbeUpstream,
		Notify: api.NotifyCall}
	api.Probe = prober.Run
	api.FetchModels = func(ctx context.Context, t admin.ModelsTarget) ([]string, error) {
		return gw.FetchUpstreamModels(ctx, gateway.ModelsTarget{BaseURL: t.BaseURL, Protocol: t.Protocol, Credential: t.Credential})
	}
	probeSched := probe.NewScheduler(prober, holder, hm, clock)

	// v0.5（008 T704、T705、T712）：OpenWorker 任务工作台。侧车随包放在 tgw.exe 旁的 workbench/，状态根在数据根的 workbench/；
	// 浏览器只经同源入口 /workbench/ 访问，侧车令牌只留在 TGW 与侧车之间。启用与停用的接口在 T712：
	// 专属 Key 的密文与启用状态存在 TGW 库里，启动时若已启用，等监听地址确定后自动拉起侧车（失败留在状态里，可重试）。
	wbState, wbStateErr := st.GetWorkbenchState(ctx)
	if wbStateErr != nil {
		slog.Warn("读取工作台启用状态失败", "err", wbStateErr)
	}
	wbEnabled := wbStateErr == nil && wbState != nil && wbState.Enabled
	var listen model.ListenSettings
	// 桌面工作区、兼容数据目录及便携版解包目录可能各不相同，不能从工作区加载程序。
	packageDir := ""
	if executable, err := os.Executable(); err == nil {
		packageDir = filepath.Join(filepath.Dir(executable), "workbench")
	}
	wb := workbench.New(workbench.Options{
		Version:    Version,
		PackageDir: packageDir,
		StateDir:   filepath.Join(layout.TgwDir, workbench.StateDirName),
		BaseURL:    func() string { return dashboardURL(listen.Address, listen.Port) },
		Key: func() (string, error) {
			return st.WorkbenchKey(context.Background())
		},
		Models: func() ([]string, string, error) {
			names, err := st.WorkbenchModelNames(context.Background())
			if err != nil {
				return nil, "", err
			}
			if len(names) == 0 {
				return nil, "", nil
			}
			return names, names[0], nil // TGW_WORKBENCH_MODEL 默认取授权组的第一个对外模型名
		},
	})
	defer wb.Stop()
	api.Workbench = wb

	mux := http.NewServeMux()
	mux.Handle("/v1/", gw)
	mux.Handle("/api/", api.Handler())
	mux.Handle("/workbench/", api.WorkbenchHandler())
	// 侧车回调 TGW 的无状态服务（排序与让路建议、网关调用记录、冻结检查证据与项目资料）：
	// 只认本机回环上带本次启动令牌的请求，全部只读（008 T706、T735、T736）。
	projectLookup := func(ctx context.Context, id int64) (*model.Project, error) { return st.GetProject(ctx, id) }
	memoryIndex := func(ctx context.Context, uuid string) (string, error) {
		return workspace.ReadMemoryIndex(layout, uuid)
	}
	taskMemoryList := func(ctx context.Context, uuid string) ([]string, error) {
		infos, err := workspace.ListTaskMemoryInfos(layout, uuid)
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(infos))
		for _, info := range infos {
			names = append(names, info.Name)
		}
		return names, nil
	}
	taskMemoryRead := func(ctx context.Context, uuid, name string) (string, error) {
		return workspace.ReadTaskMemory(layout, uuid, name)
	}
	acceptanceStatus := func(ctx context.Context, taskID int64) (string, bool, error) {
		a, err := st.Acceptance(ctx, taskID)
		if err != nil || a == nil {
			return "", false, err
		}
		return a.Status, true, nil
	}
	internalSvc := workbench.Service{
		Calls: st.CallsForRun,
		Check: &workbench.CheckService{
			Project:          projectLookup,
			ProjectByCwd:     st.ProjectByCwd,
			AcceptanceConfig: st.AcceptanceConfig,
			TaskProject:      wb.TaskProject,
		},
		Project: &workbench.ProjectService{
			Project: projectLookup,
			ProjectByUUID: func(ctx context.Context, uuid string) (*model.Project, error) {
				return st.ProjectByUUID(ctx, uuid)
			},
			TaskProject:      wb.TaskProject,
			MemoryIndex:      memoryIndex,
			TaskMemoryList:   taskMemoryList,
			TaskMemoryRead:   taskMemoryRead,
			AcceptanceStatus: acceptanceStatus,
			SearchRAG: func(ctx context.Context, projectID int64, query string, limit int) ([]*model.RAGSearchHit, error) {
				return st.SearchRAG(ctx, store.RAGQuery{ProjectID: &projectID, Q: query, Limit: limit, ExcludeGlobal: true})
			},
		},
	}
	mux.Handle("/internal/workbench/", wb.InternalHandler(internalSvc))
	if *desktop {
		mux.Handle("/", web.DesktopHandler())
	} else {
		mux.Handle("/", web.StaticHandler())
	}
	api.Start(ctx)

	addr, port, _ := api.Listen()
	listen = model.ListenSettings{Address: addr, Port: port}
	addr = net.JoinHostPort(listen.Address, strconv.Itoa(listen.Port))
	if ln == nil {
		ln, err = net.Listen("tcp", addr)
	}
	if err != nil {
		slog.Error("无法启动：监听失败", "addr", addr, "err", err)
		fmt.Fprintf(os.Stderr, "无法监听 %s：%v\n请关闭占用该地址的进程，或在看板的设置页修改监听地址与端口后重启。\n", addr, err)
		return 1
	}
	api.EffectiveListen = func() (string, int) { return listen.Address, listen.Port }
	probeSched.Reconfigure(ctx)

	// v0.5（008 T703、FR-719）：主程序不再装配旧任务调度器——不恢复、不接单、不清扫旧任务，也不读它们来派活。
	// 新任务只由 OpenWorker 工作台受理（internal/workbench）。旧任务与 agent 接口整体停用
	// （api.LegacyTasksRetired）；旧调度器、agent 适配器与受管 Rust 引擎已在 008 阶段四（T739、T740）删除。
	api.LegacyTasksRetired = true
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 15 * time.Second}
	serveErr := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
	}()
	go retentionLoop(ctx, st, clock)
	// 启动恢复（T712）：上次已启用工作台时，在监听地址确定、HTTP 服务开始接受请求之后自动拉起侧车。
	// 异步进行，不阻塞看板启动；失败（缺组件、启动失败等）留在 Status 里，由状态接口展示并可经重试接口重来。
	if wbEnabled {
		go func() {
			if err := wb.Start(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("工作台自动启动失败", "err", err)
			}
		}()
	}
	// 每秒推进到期的健康状态迁移（限流退避结束、冷却结束、配额或阈值下架到期），
	// 没有流量时看板与选路也能按时反映出来（规格 FR-049）。
	go hm.RunRefreshLoop(ctx, time.Second)

	url := dashboardURL(listen.Address, listen.Port)
	slog.Info("已就绪", "dashboard", url, "listen", addr, "loopback", model.IsLoopbackAddress(listen.Address))
	if *desktop {
		fmt.Println("TGW_DESKTOP_READY", url)
	} else {
		fmt.Printf("TGW %s 已启动\n  看板：%s\n  网关：%s/v1（OpenAI Chat Completions、OpenAI Responses）、%s（Anthropic Messages）\n",
			Version, url, url, url)
	}
	if !model.IsLoopbackAddress(listen.Address) {
		fmt.Println("  注意：监听地址不是回环地址，本机以外的机器可能访问到网关与看板。")
	}
	if !*desktop && shouldOpenBrowser(*noBrowser, os.Getenv(envNoBrowser)) {
		go func() {
			if err := openBrowser(url); err != nil {
				slog.Warn("自动打开浏览器失败", "url", url, "err", err)
			}
		}()
	}

	select {
	case <-ctx.Done():
		slog.Info("收到退出信号，正在关闭")
	case err := <-serveErr:
		slog.Error("HTTP 服务异常退出", "err", err)
	}
	probeSched.Stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv.Shutdown(shutdownCtx)
	wb.Stop() // 先停受理，再结束侧车进程树（contracts/sidecar.md 第 5 节）
	hm.Drain()
	if err := api.CloseRAG(); err != nil {
		slog.Warn("释放知识库向量文件映射失败", "err", err)
	}
	return 0
}

// retentionLoop 定期删除超过保留期的调用记录、事件与扣减记录。
func retentionLoop(ctx context.Context, st *store.Store, clock model.Clock) {
	run := func() {
		retentionMS, err := st.RetentionMS(ctx)
		if err != nil {
			return
		}
		n, err := st.PurgeBefore(ctx, clock.Now(), retentionMS)
		if err != nil {
			slog.Warn("清理过期记录失败", "err", err)
		} else if n > 0 {
			slog.Info("已清理超过保留期的调用记录", "count", n)
		}
	}
	select {
	case <-time.After(10 * time.Second):
		run()
	case <-ctx.Done():
		return
	}
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			run()
		}
	}
}

// dashboardURL 返回给使用者看的看板地址；监听在任意地址上时展示回环地址。
func dashboardURL(addr string, port int) string {
	if addr == "" || addr == "0.0.0.0" || addr == "::" || addr == "[::]" {
		addr = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(addr, strconv.Itoa(port))
}

// listenOverride 解析环境变量 TGW_LISTEN（host:port，例如 127.0.0.1:9000 或 0.0.0.0:9000）。
// 没有设置或为空时返回 nil；格式不对时程序直接退出，避免带着错误的监听地址运行。
func listenOverride(raw string) *model.ListenSettings {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	host, portText, err := net.SplitHostPort(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "环境变量 TGW_LISTEN 的格式不对（应类似 127.0.0.1:9000）：%v\n", err)
		os.Exit(1)
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		fmt.Fprintf(os.Stderr, "环境变量 TGW_LISTEN 里的端口无效：%q\n", portText)
		os.Exit(1)
	}
	return &model.ListenSettings{Address: host, Port: port}
}
