package drill

// v0.3 真实进程工作区与系统配置演练（FR-217 到 FR-235，SC-203、SC-204）：
// 启动独立的真实 tgw.exe 进程（不传 --data-dir），端到端验证：
//   1. 从旧版 <dir>/data/ 自动迁移真实数据库与 master.key 到 .tgw/db/，原目录保留不删；
//   2. 默认同级生成隐藏目录 .tgw 与 .tmp（Windows 校验隐藏属性）；
//   3. PUT /api/system/storage 修改 .tmp 立即生效（上传附件落入新目录）；
//   4. 修改 .tgw 写入 .tgw-bootstrap.json 并置 restartRequired，真正终止并重启进程后新 .tgw 目录生效（建出库、密钥与日志）；
//   5. 真实 >5MB 知识库文件与 >50MB 附件上传被 413 file_too_large 拦截；
//   6. FTS5 长词与短词降级检索均返回带 [命中词] 标记的高亮片段。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgw/internal/workspace"
)

// startStandaloneGateway 启动一个独立的真实 TGW 进程：
// exePath 是放置在隔离目录里的 tgw 可执行文件；cwd 故意传与 exePath 不同目录，
// 验证默认布局确实把 .tgw 与 .tmp 建在 tgw.exe 同级而非当前工作目录（FR-217）。
// compatDataDir 非空时带 --data-dir（模拟 v0.1/v0.2 旧版）；为空时走 v0.3 默认布局。
func startStandaloneGateway(t *testing.T, exePath, cwd, childTemp, compatDataDir string, port int) *gateway {
	t.Helper()
	var args []string
	if compatDataDir != "" {
		args = append(args, "--data-dir", compatDataDir)
	}
	g := &gateway{
		base:    "http://127.0.0.1:" + strconv.Itoa(port),
		port:    port,
		dataDir: compatDataDir,
		client:  &http.Client{Timeout: 60 * time.Second},
		log:     &bytes.Buffer{},
	}
	g.cmd = exec.Command(exePath, args...)
	g.cmd.Dir = cwd
	// 过滤父环境里的 TGW_DATA_DIR / TGW_LISTEN / TEMP / TMP / TMPDIR：
	// 给子进程独立临时目录，避免 inTempBuildDir 把放在 t.TempDir 里的 exeCopy 误判为 go run 缓存。
	var env []string
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "TGW_DATA_DIR=") ||
			strings.HasPrefix(upper, "TGW_LISTEN=") ||
			strings.HasPrefix(upper, "TGW_NO_BROWSER=") ||
			strings.HasPrefix(upper, "TEMP=") ||
			strings.HasPrefix(upper, "TMP=") ||
			strings.HasPrefix(upper, "TMPDIR=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"TGW_LISTEN="+net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
		"TGW_NO_BROWSER=1",
		"TEMP="+childTemp,
		"TMP="+childTemp,
		"TMPDIR="+childTemp,
	)
	g.cmd.Env = env
	g.cmd.Stdout, g.cmd.Stderr = g.log, g.log
	if err := g.cmd.Start(); err != nil {
		t.Fatalf("启动独立 TGW 失败：%v", err)
	}
	if err := waitReady(g.base+"/api/health", 30*time.Second); err != nil {
		stopProcess(g.cmd)
		t.Fatalf("独立 TGW 未就绪：%v\n%s", err, g.log.String())
	}
	var sess struct {
		Token string `json:"token"`
	}
	r := send(g.client, http.MethodGet, g.base+"/api/session", nil, nil)
	if r.status != http.StatusOK || json.Unmarshal(r.body, &sess) != nil || sess.Token == "" {
		stopProcess(g.cmd)
		t.Fatalf("读取独立 TGW 会话失败：status=%d body=%s", r.status, r.body)
	}
	g.token = sess.Token
	return g
}

func copyExecutable(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("打开 %s 失败：%v", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatalf("创建 %s 失败：%v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatalf("复制可执行文件失败：%v", err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("关闭 %s 失败：%v", dst, err)
	}
}

func stopStandaloneGateway(g *gateway) {
	if g == nil || g.cmd == nil {
		return
	}
	stopProcess(g.cmd)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(g.port), 150*time.Millisecond)
		if err != nil {
			break
		}
		c.Close()
		time.Sleep(80 * time.Millisecond)
	}
}

// uploadStreamFile 以流式 multipart 上传指定字节数的载荷（用 io.Pipe 避免在内存中分配几十 MB）。
func uploadStreamFile(t *testing.T, g *gateway, path, field, fileName string, totalBytes int64, fillByte byte, fields map[string]string) resp {
	t.Helper()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	contentType := mw.FormDataContentType()

	go func() {
		defer pw.Close()
		for k, v := range fields {
			if err := mw.WriteField(k, v); err != nil {
				_ = pw.CloseWithError(err)
				return
			}
		}
		part, err := mw.CreateFormFile(field, fileName)
		if err != nil {
			_ = pw.CloseWithError(err)
			return
		}
		chunk := bytes.Repeat([]byte{fillByte}, 64*1024)
		rem := totalBytes
		for rem > 0 {
			n := int64(len(chunk))
			if rem < n {
				n = rem
			}
			if _, err := part.Write(chunk[:n]); err != nil {
				// 服务端 413 提前断开连接属于预期，安静退出写协程
				return
			}
			rem -= n
		}
		_ = mw.Close()
	}()

	req, err := http.NewRequest(http.MethodPost, g.base+path, pr)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("X-TGW-Session", g.token)
	res, err := g.client.Do(req)
	if err != nil {
		t.Fatalf("上传 %s 请求失败：%v", path, err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return resp{status: res.StatusCode, header: res.Header, body: body}
}

func TestV3DrillDefaultLayoutMigrationAndRestart(t *testing.T) {
	workDir := filepath.Clean(t.TempDir())
	otherCwd := filepath.Clean(t.TempDir())
	childTemp := filepath.Clean(t.TempDir())
	legacyDir := filepath.Join(workDir, "data")
	exeCopy := filepath.Join(workDir, filepath.Base(tgwBin))
	copyExecutable(t, tgwBin, exeCopy)
	port := freePort()

	var current *gateway
	t.Cleanup(func() {
		stopStandaloneGateway(current)
		// Windows 下进程刚退出时内核短暂持有可执行文件句柄，重试移除确保 TempDir 清理成功
		for range 20 {
			if err := os.Remove(exeCopy); err == nil || os.IsNotExist(err) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
	})

	// 1. 先以旧版兼容模式 --data-dir <workDir>/data 启动真进程，写入一条真实上游配置，制造真实旧库与主密钥。
	current = startStandaloneGateway(t, exeCopy, otherCwd, childTemp, legacyDir, port)
	var upCreated struct {
		ID int64 `json:"id"`
	}
	rUp := current.api(http.MethodPost, "/api/upstreams", map[string]any{
		"name":       "legacy-upstream",
		"baseUrl":    fakeA.base,
		"protocol":   "openai",
		"credential": "sk-legacy-secret-123456",
		"models":     []string{modelFake},
	}, &upCreated)
	if rUp.status != http.StatusCreated || upCreated.ID == 0 {
		t.Fatalf("旧版模式创建上游失败：status=%d body=%s", rUp.status, rUp.body)
	}
	stopStandaloneGateway(current)
	current = nil

	// 2. 不传 --data-dir 启动默认布局真进程（cwd 故意指向 otherCwd）：
	//    应在 tgw.exe 同级 workDir 自动生成隐藏 .tgw/.tmp 并无损迁移 legacyDir，otherCwd 不应出现 .tgw。
	current = startStandaloneGateway(t, exeCopy, otherCwd, childTemp, "", port)

	if _, err := os.Stat(filepath.Join(otherCwd, ".tgw")); !os.IsNotExist(err) {
		t.Errorf("FR-217：.tgw 应建在 tgw.exe 同级而非当前工作目录 otherCwd")
	}

	wantTgw := filepath.Join(workDir, ".tgw")
	wantTmp := filepath.Join(workDir, ".tmp")
	for _, mustExist := range []string{
		filepath.Join(wantTgw, "db", "tgw.db"),
		filepath.Join(wantTgw, "db", "master.key"),
		filepath.Join(wantTgw, "logs"),
		filepath.Join(wantTgw, "memory"),
		filepath.Join(wantTgw, "rag", "global"),
		filepath.Join(wantTgw, "agents"),
		filepath.Join(wantTmp, "_unassigned"),
		filepath.Join(legacyDir, "tgw.db"), // 旧目录必须完好保留
	} {
		if _, err := os.Stat(mustExist); err != nil {
			t.Errorf("默认布局/迁移后路径缺失 %s：%v", mustExist, err)
		}
	}
	if runtime.GOOS == "windows" {
		if !workspace.IsHidden(wantTgw) || !workspace.IsHidden(wantTmp) {
			t.Errorf("SC-203：Windows 下默认 .tgw 与 .tmp 必须带隐藏属性：tgw=%v tmp=%v",
				workspace.IsHidden(wantTgw), workspace.IsHidden(wantTmp))
		}
	}

	var stor struct {
		TgwDir            string `json:"tgwDir"`
		TmpDir            string `json:"tmpDir"`
		TgwHidden         bool   `json:"tgwHidden"`
		TmpHidden         bool   `json:"tmpHidden"`
		MigratedFrom      string `json:"migratedFrom"`
		DataDirOverridden bool   `json:"dataDirOverridden"`
		PendingTgwDir     string `json:"pendingTgwDir"`
		RestartRequired   bool   `json:"restartRequired"`
	}
	if r := current.api(http.MethodGet, "/api/system/storage", nil, &stor); r.status != http.StatusOK {
		t.Fatalf("GET /api/system/storage 失败：%d %s", r.status, r.body)
	}
	if stor.DataDirOverridden {
		t.Errorf("默认启动不应报告 dataDirOverridden=true")
	}
	if !strings.EqualFold(filepath.Clean(stor.MigratedFrom), filepath.Clean(legacyDir)) {
		t.Errorf("SC-204：migratedFrom 应指向旧 data 目录：got=%q want=%q", stor.MigratedFrom, legacyDir)
	}
	if runtime.GOOS == "windows" && (!stor.TgwHidden || !stor.TmpHidden) {
		t.Errorf("系统配置接口应如实报告隐藏属性：%+v", stor)
	}

	// 验证旧版写入的上游已完整迁移过来
	var ups []struct {
		ID   int64  `json:"id"`
		Name string `json:"name"`
	}
	if r := current.api(http.MethodGet, "/api/upstreams", nil, &ups); r.status != http.StatusOK {
		t.Fatalf("读取迁移后的上游失败：%d %s", r.status, r.body)
	}
	if len(ups) != 1 || ups[0].Name != "legacy-upstream" {
		t.Errorf("SC-204：旧库数据未完整迁移：%+v", ups)
	}

	// 3. 通过 PUT /api/system/storage 修改 .tmp 与 .tgw：
	//    .tmp 立即生效；.tgw 写引导文件并提示需要重启。
	newTmp := filepath.Join(t.TempDir(), "custom-tmp")
	newTgw := filepath.Join(t.TempDir(), "custom-tgw")
	if r := current.api(http.MethodPut, "/api/system/storage", map[string]any{
		"tmpDir": newTmp,
		"tgwDir": newTgw,
	}, &stor); r.status != http.StatusOK {
		t.Fatalf("PUT /api/system/storage 失败：%d %s", r.status, r.body)
	}
	if !strings.EqualFold(filepath.Clean(stor.TmpDir), filepath.Clean(newTmp)) {
		t.Errorf(".tmp 路径应立即生效：got=%q want=%q", stor.TmpDir, newTmp)
	}
	if !stor.RestartRequired || !strings.EqualFold(filepath.Clean(stor.PendingTgwDir), filepath.Clean(newTgw)) {
		t.Errorf("修改 .tgw 路径后应置 restartRequired 与 pendingTgwDir：%+v", stor)
	}

	// 建项目并上传一个小附件：不重启即可确认落到 newTmp/<uuid>/attachments/
	projDir := filepath.Join(t.TempDir(), "drill-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	var proj struct {
		ID   int64  `json:"id"`
		UUID string `json:"uuid"`
	}
	if r := current.api(http.MethodPost, "/api/projects", map[string]any{
		"name": "演练项目",
		"cwd":  projDir,
	}, &proj); r.status != http.StatusCreated {
		t.Fatalf("创建项目失败：%d %s", r.status, r.body)
	}

	rAttOK := uploadStreamFile(t, current, fmt.Sprintf("/api/projects/%d/attachments", proj.ID), "file", "small.bin", 1024, 'A', nil)
	if rAttOK.status != http.StatusCreated {
		t.Fatalf("上传小附件失败：%d %s", rAttOK.status, rAttOK.body)
	}
	var attView struct {
		ExistsOnDisk bool   `json:"existsOnDisk"`
		AbsPath      string `json:"absPath"`
	}
	if err := json.Unmarshal(rAttOK.body, &attView); err != nil {
		t.Fatal(err)
	}
	if !attView.ExistsOnDisk || !strings.HasPrefix(strings.ToLower(filepath.ToSlash(attView.AbsPath)), strings.ToLower(filepath.ToSlash(newTmp))+"/") {
		t.Errorf(".tmp 切换后新上传附件应立即落在 newTmp 中：%+v", attView)
	}

	// 4. 边界验证：真实 >5MB 知识库文件与 >50MB 附件被 413 拦截（FR-232 / FR-233）。
	rBigRAG := uploadStreamFile(t, current, "/api/rag/documents", "file", "huge.md", workspace.MaxRAGFileBytes+1024, 'x',
		map[string]string{"title": "超限知识库"})
	if rBigRAG.status != http.StatusRequestEntityTooLarge || !strings.Contains(string(rBigRAG.body), "file_too_large") {
		t.Errorf("FR-233：>5MB 知识库文件应返回 413 file_too_large，得到 %d %s", rBigRAG.status, rBigRAG.body)
	}
	rBigAtt := uploadStreamFile(t, current, fmt.Sprintf("/api/projects/%d/attachments", proj.ID), "file", "huge.bin", workspace.MaxAttachmentBytes+1024, 'y', nil)
	if rBigAtt.status != http.StatusRequestEntityTooLarge || !strings.Contains(string(rBigAtt.body), "file_too_large") {
		t.Errorf("FR-232：>50MB 附件应返回 413 file_too_large，得到 %d %s", rBigAtt.status, rBigAtt.body)
	}

	// 5. 真正杀进程重启（不传 --data-dir）：读取 .tgw-bootstrap.json，使 newTgw 真实生效！
	stopStandaloneGateway(current)
	current = nil
	current = startStandaloneGateway(t, exeCopy, otherCwd, childTemp, "", port)

	if r := current.api(http.MethodGet, "/api/system/storage", nil, &stor); r.status != http.StatusOK {
		t.Fatalf("重启后读取 /api/system/storage 失败：%d %s", r.status, r.body)
	}
	if !strings.EqualFold(filepath.Clean(stor.TgwDir), filepath.Clean(newTgw)) {
		t.Errorf("FR-223：重启后 .tgw 路径未切换到 newTgw：got=%q want=%q", stor.TgwDir, newTgw)
	}
	if !strings.EqualFold(filepath.Clean(stor.TmpDir), filepath.Clean(newTmp)) {
		t.Errorf("FR-223：重启后 .tmp 路径应保持 newTmp：got=%q want=%q", stor.TmpDir, newTmp)
	}
	if stor.PendingTgwDir != "" || stor.RestartRequired {
		t.Errorf("重启生效后不应再提示 restartRequired：%+v", stor)
	}
	for _, p := range []string{
		filepath.Join(newTgw, "db", "tgw.db"),
		filepath.Join(newTgw, "db", "master.key"),
		filepath.Join(newTgw, "logs", "tgw.log"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("重启后新数据目录下应生成 %s：%v", p, err)
		}
	}

	// 6. 在重启后的新库中写入知识库文档，验证长词 FTS5 与短词降级均返回带 [命中词] 标记的高亮片段（FR-234）。
	if r := current.api(http.MethodPost, "/api/rag/documents", map[string]any{
		"title":   "灰度手册",
		"content": "生产发布采用 CanaryFlow 分批灰度，出现异常立即回滚。",
	}, nil); r.status != http.StatusCreated {
		t.Fatalf("写入知识库文档失败：%d %s", r.status, r.body)
	}
	var searchRes struct {
		Items []struct {
			Snippet string `json:"snippet"`
		} `json:"items"`
	}
	if r := current.api(http.MethodGet, "/api/rag/search?q=CanaryFlow", nil, &searchRes); r.status != http.StatusOK ||
		len(searchRes.Items) != 1 || !strings.Contains(searchRes.Items[0].Snippet, "[CanaryFlow]") {
		t.Errorf("FTS5 长词检索应返回带 [CanaryFlow] 的高亮片段：status=%d res=%+v", r.status, searchRes)
	}
	if r := current.api(http.MethodGet, "/api/rag/search?q=回滚", nil, &searchRes); r.status != http.StatusOK ||
		len(searchRes.Items) != 1 || !strings.Contains(searchRes.Items[0].Snippet, "[回滚]") {
		t.Errorf("短词降级检索应返回带 [回滚] 的高亮片段：status=%d res=%+v", r.status, searchRes)
	}
}
