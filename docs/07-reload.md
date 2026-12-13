# 第七階段：`/reload`（自我編譯與原地重啟）

當 Coding Agent 具備讀寫檔案與執行測試的能力後，一個很自然的進階體驗就是**讓它直接修改自己的原始碼並就地生效**。本階段介紹 `/reload` 如何做到「驗證全過才換檔、安全收尾終端機、原地取代進程」，即使改壞程式也不會把原本能跑的執行檔弄壞。

## 學習目標

1. 理解為何不能直接覆寫執行中的 binary，必須透過「暫存檔編譯 + 三關驗證 + 原子置換」保護自己。
2. 掌握 Bubble Tea TUI 如何正確安排「退出 alt-screen → 清理資源 → `syscall.Exec` 原地重啟」的生命週期順序。
3. 親手讓 Agent 修改自身程式碼並透過 `/reload` 驗證即時生效與失敗保護。

---

## `/reload` 執行流程

```mermaid
flowchart TD
    Cmd["TUI 輸入 /reload"] --> Bg["背景 Goroutine 執行 BuildAndSwap"]
    Bg --> S1["1. go build -o target.reload.pid"]
    S1 --> S2["2. go vet ./..."]
    S2 --> S3["3. go test ./..."]
    S1 & S2 & S3 -.->|"任一步失敗：刪除暫存檔"| Err["留在原 TUI 顯示錯誤<br/>原執行檔完好無損"]
    S3 -->|"全數通過"| Swap["os.Rename(tmp, target)<br/>原子置換執行檔"]
    Swap --> Quit["回傳 reloadDoneMsg → tea.Quit<br/>還原終端機畫面"]
    Quit --> Clean["關閉 Sandbox os.Root 與 MCP 子進程"]
    Clean --> Exec["syscall.Exec(next, os.Args, os.Environ())<br/>原地啟動新版本，保留原 flags 與環境變數"]
```

---

## 四個關鍵工程設計

### 1. 先編譯到暫存檔，三關全過才原子置換

- 新版本先輸出到 `<target>.reload.<pid>`，接著依序跑完 `go build`、`go vet ./...`、`go test ./...`。
- 只要任一步失敗，`defer` 會刪掉暫存檔並把錯誤回傳給 TUI 顯示，原本正在執行的二進位檔完全不會被動到。
- 三關全過才呼叫 `os.Rename(tmp, target)` 完成原子置換，避免寫檔途中異常中斷留下半殘的執行檔。

### 2. 自動判斷要更新哪一個執行檔

透過 `os.Executable()`（搭配 `filepath.EvalSymlinks`）判斷目前進程是否直接執行 repo 內的執行檔：

- **是**（例如 `./bin/goost`）：就地置換同一個路徑。
- **否**（例如透過 `go run` 跑在系統暫存目錄）：固定輸出並切換到 `<repo>/bin/goost`。

### 3. 退場順序：先還原終端機與關閉資源，再 `exec`

Bubble Tea 執行期間會把終端機切換到 alternate screen 與 raw mode，同時主程式也開著 `os.Root` handle 與 `stdio` MCP 子進程。如果直接在背景 goroutine 呼叫 `syscall.Exec`，會導致終端機狀態錯亂或孤兒進程殘留。

正確順序是：

1. 背景驗證與換檔完成後，送出 `reloadDoneMsg{binary: path}` 回 `Update()`。
2. `Update()` 記錄 `m.reloadBinary` 並回傳 `tea.Quit`，讓 Bubble Tea 正常結束並還原終端機。
3. `tui.Run(m)` 返回主流程後，先執行 `rt.closeFn()` 關閉 MCP Server 與 `os.Root`。
4. 最後呼叫 `syscall.Exec` 用新執行檔取代目前進程，原封不動延續使用者原本帶入的 `os.Args`（如 `--model`、`--skills`）與 `os.Environ()`。

> **跨平台備註**：Unix（macOS / Linux）透過 `exec_unix.go` 呼叫 `syscall.Exec` 原地取代進程；Windows 則透過 `exec_windows.go` 先將執行中的 `.exe` 改名為 `.old` 備份後換入新檔（下次啟動或重載時清理），再啟動保留相同 flags、環境變數與標準串流的子進程。

### 4. 可注入的 `Runner` 讓測試不依賴真實編譯

將執行外部指令的動作抽象為函式欄位（預設走 `exec.CommandContext`），單元測試即可直接驗證「某一步失敗時暫存檔會被清除、目標檔不動」與「三步皆過才執行 `Rename`」，不需要在測試裡真的反覆編譯整個專案。

---

## 關鍵程式碼

### 1. 三關驗證與原子置換（`BuildAndSwap`）

```go
tmp := fmt.Sprintf("%s.reload.%d", target, os.Getpid())
swapped := false
defer func() {
	if !swapped {
		_ = os.Remove(tmp) // 任一步失敗都清理暫存檔，不污染原執行檔
	}
}()

// 依序通過 build / vet / test 才允許置換
steps := [][]string{
	{"build", "-o", tmp, "./cmd/goost"},
	{"vet", "./..."},
	{"test", "./..."},
}
for _, args := range steps {
	if out, err := run(ctx, repoDir, "go", args...); err != nil {
		return "", fmt.Errorf("%w\n%s", err, out)
	}
}

os.Rename(tmp, target) // 原子置換
swapped = true
return target, nil
```

### 2. TUI 觸發 → 安全收尾 → 原地重啟的串接

```go
// TUI 內輸入 /reload：在背景 goroutine 驗證並換檔，不卡住畫面
func (m *Model) startReload() tea.Cmd {
	m.busy, m.busyLabel = true, "reloading"
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		bin, err := m.deps.Reload(m.ctx)
		return reloadDoneMsg{binary: bin, err: err}
	})
}

// Update 收到 reloadDoneMsg：成功時記錄新路徑並先正常退出 Bubble Tea
case reloadDoneMsg:
	if msg.err != nil {
		m.addError(msg.err) // 失敗留在原介面，不重啟
		return m, nil
	}
	m.reloadBinary = msg.binary
	return m, tea.Quit

// 主程式等 tui.Run 結束並還原終端機後，先關資源再原地 exec
tui.Run(model)
if next := model.ReloadBinary(); next != "" {
	_ = rt.closeFn()                                 // 關閉 MCP 子進程與 os.Root
	syscall.Exec(next, os.Args, os.Environ())        // 原地接手，保留原本 flags 與環境變數
}
```

---

## 動手操作與驗證

### 1. 體驗正常重載

1. 啟動 `./make.sh run`（Windows 用 `.\make.ps1 run`）。
2. 請 Agent 修改自己的一小段輸出（例如歡迎詞或 `/help` 說明文字），或手動修改一個不會破壞測試的字串。
3. 在 TUI 輸入：
   ```text
   /reload
   ```
4. 觀察頂部出現 `reloading` 動畫，待 `go build`、`go vet`、`go test` 全數通過後，終端機會自動以新版本原地重啟，立刻看到修改後的結果。

### 2. 驗證失敗保護機制

1. 故意在任一個 `.go` 檔案製造編譯錯誤或讓一個單元測試失敗。
2. 在 TUI 輸入 `/reload`。
3. 確認畫面直接印出失敗步驟與錯誤訊息、TUI 保持正常可用，且 `./bin/goost` 仍是上一個完好版本（也沒有殘留 `.reload.<pid>` 暫存檔）。

---

## 官方文件與延伸閱讀

- [Go 標準庫 `os.Rename`（原子換檔說明）](https://pkg.go.dev/os#Rename)
- [Go 標準庫 `os.Executable`](https://pkg.go.dev/os#Executable)
- [Go 標準庫 `syscall.Exec`](https://pkg.go.dev/syscall#Exec)
- [Bubble Tea `tea.Quit` 生命週期說明](https://pkg.go.dev/github.com/charmbracelet/bubbletea#Quit)
