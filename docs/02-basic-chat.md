# 第二階段：基本對話（ADK Web UI 與 Bubble Tea TUI）

接通 Gemini 與 ADK 後，下一步是替 Agent 裝上好用的互動介面。本階段會介紹兩種互補的介面：開發除錯必備的 **ADK Developer Web UI**，以及以 Go 打造的終端機介面 **Bubble Tea TUI**。

## 學習目標

1. 透過 ADK Go 內建的 Web Launcher 啟動 Developer Web UI，觀察對話事件、工具呼叫與 Trace。
2. 理解 Bubble Tea 的 Elm Architecture（`Model` / `Init` / `Update` / `View`）如何驅動終端機介面。
3. 掌握在 Bubble Tea 中接通 ADK 非同步 SSE 串流的關鍵設計模式。

---

## 為什麼需要兩種介面？

| 面向 | ADK Developer Web UI | Bubble Tea TUI |
| --- | --- | --- |
| **主要用途** | 開發期除錯、觀察 Event / Trace / Agent Graph | 工程師日常在終端機使用的主要操作介面 |
| **建置成本** | 極低，直接呼叫 ADK 內建 Launcher 即可啟動 | 需自行設計狀態機、排版與快捷鍵 |
| **可觀測性** | 完整呈現 Session 狀態、每個事件與追蹤圖 | 聚焦精簡的對話流與工具呼叫摘要 |
| **客製彈性** | 固定為官方開發介面 | 完全掌控指令（如 `/status`、`/skills`）、樣式與互動流程 |

在開發 Coding Agent 時，最佳節奏是：**開發與排查邏輯時開 Web UI 看內部事件；日常使用與展示體驗時用 Bubble Tea TUI**，兩者共用同一個 ADK Root Agent。

---

## 介紹 ADK Developer Web UI

與 Python 版需要額外執行 `adk web` 指令不同，**ADK Go 直接將 API Server 與 Web UI 封裝成 Go 套件**（`cmd/launcher/web`），可以直接編譯進同一個執行檔裡。

### 關鍵設計重點

- **只綁定 `127.0.0.1`**：開發用 Web API 本身沒有登入驗證，而後面的階段會讓 Agent 具備操作檔案與執行指令的能力，因此必須限定本機存取，不要對外網介面開放。
- **Origin Guard 防護**：將 `-webui_address` 設為 `http://localhost:<port>`、`-api_server_address` 設為 `http://localhost:<port>/api`（同一個本機埠號來源），ADK 會拒絕不符的 `Host` 與 `Origin`，防止 DNS Rebinding 或惡意網頁跨站呼叫本機 Agent。
- **拉長逾時設定**：ADK 預設的 HTTP write timeout（15 秒）與 SSE write timeout（2 分鐘）對深度推理或多輪工具呼叫來說偏短，建議透過 `-write-timeout` 與 `-sse-write-timeout` 調長（例如 `15m`）。
- **啟用 Debug API**：加上 `-include_debug_api`，Web UI 才能顯示 Traces 與 Agent Graph 面板。

### 關鍵程式碼：內嵌 ADK Web UI

把同一個 `root` Agent 交給 `web.NewLauncher`，由它自行管理 API Server、Web UI 與 Session：

```go
// 精簡自 internal/infrastructure/adk/web.go（WebArgs / ServeWeb），省略錯誤處理
origin := "http://localhost:" + strconv.Itoa(port)
args := []string{
	"-host", "127.0.0.1",
	"-port", strconv.Itoa(port),
	"-write-timeout", "15m",
	"api", "-webui_address", origin, "-sse-write-timeout", "15m", "-include_debug_api",
	"webui", "-api_server_address", origin + "/api",
}

l := web.NewLauncher(api.NewLauncher(), webui.NewLauncher())
l.Parse(args)
l.Run(ctx, &launcher.Config{
	AgentLoader: adkagent.NewSingleLoader(root),
})
```

---

## 介紹 TUI — Bubble Tea

**Bubble Tea** 是 Go 生態系最熱門的 TUI 框架，採用 **Elm Architecture**（單向資料流狀態機），通常會搭配同家族的兩個套件一起使用：

- **`bubbletea`**：核心事件迴圈與 `tea.Model` 介面。
- **`bubbles`**：現成互動元件，例如單行輸入框（`textinput`）、可捲動內容區（`viewport`）、等待動畫（`spinner`）。
- **`lipgloss`**：類似 CSS 的終端機樣式與版面排列（`JoinVertical`、寬度換行、配色）。

### Elm Architecture 與 ADK 串流的整合

```mermaid
flowchart TD
    K["鍵盤 / 視窗事件"] --> U["Update(msg)"]
    S["ADK SSE Event<br/>(透過 p.Send 推入)"] --> U
    U -->|"更新 Model 狀態"| V["View() 渲染終端機畫面"]
    U -->|"回傳 tea.Cmd"| G["背景 Goroutine<br/>執行 ADK Runner"]
    G -->|"每個串流片段"| S
    G -->|"結束時回傳 doneMsg"| U
```

整合 Bubble Tea 與 ADK 時，有三個非常實用的工程細節：

1. **不能在 `Update` 裡阻塞呼叫模型**：`Update` 必須立刻回傳，畫面才不會卡死。送出訊息時要回傳一個 `tea.Cmd`（背景 goroutine）呼叫 send-prompt use case（其 ADK adapter 再呼叫 `runner.Run`），再透過 `p.Send(eventMsg{...})` 把每個串流事件即時送回主迴圈，並用 `tea.Batch` 同時啟動 `spinner.Tick` 顯示思考中動畫。
2. **串流片段與完整事件的去重**：ADK SSE 串流會先送出多筆 `Partial == true` 的文字片段，最後補上一筆 `Partial == false` 的完整內容。介面層應該把 Partial 逐段附加到同一則訊息；收到非 Partial 的結束事件時直接覆寫該則內容並結束串流，避免回覆重複出現兩次。
3. **延遲初始化（Lazy Init）**：打開 TUI 時不立刻建立模型連線，等到使用者送出第一則訊息時才初始化，讓使用者就算尚未設定憑證，也能順利啟動 TUI 並用 `/status`、`/help` 排查問題。

### 關鍵程式碼：串接 Bubble Tea 與 ADK 串流

#### 1. 透過 `p.Send` 把背景串流事件推回主迴圈

```go
// 精簡自 internal/presentation/tui/run.go（Run）
p := tea.NewProgram(m, tea.WithAltScreen(), tea.WithMouseCellMotion())
m.SetSender(func(msg tea.Msg) { p.Send(msg) }) // 供背景 goroutine 推入 eventMsg
p.Run()
```

#### 2. `tea.Batch` 非同步呼叫 ADK，並在 `Update` 接收事件

```go
// 送出訊息：同時啟動 spinner 與背景串流（精簡自 internal/presentation/tui/model.go）
func (m *Model) startChat(text string) tea.Cmd {
	m.buf.Add(transcript.KindUser, "", text)
	m.busy = true
	m.busyLabel = "thinking"
	m.refresh()
	return tea.Batch(m.spin.Tick, func() tea.Msg {
		uc, err := m.ensure() // 延遲初始化：第一次送出訊息才建立模型
		if err != nil {
			return doneMsg{err: err}
		}
		err = uc.Handle(m.ctx, sendprompt.Command{Prompt: text}, func(ev sendprompt.Event) error {
			if m.send != nil {
				m.send(eventMsg{ev: ev}) // 每筆 SSE 片段立即送回 Update
			}
			return nil
		})
		return doneMsg{err: err} // 回合結束，解除 busy
	})
}

// Update 收到訊息後更新狀態，Bubble Tea 自動重繪 View()
switch msg := msg.(type) {
case eventMsg:
	m.buf.Apply(msg.ev) // 累加 Partial 或以完整事件收尾
	m.refresh()
case doneMsg:
	m.busy = false
	m.busyLabel = ""
	if msg.err != nil {
		m.buf.Add(transcript.KindError, "", msg.err.Error())
	}
	m.refresh()
}
```

#### 3. `View` 以 `lipgloss` 組合固定上下欄與可捲動對話區

```go
// 精簡自 internal/presentation/tui/view.go（View）
m.vp.Height = max(3, m.height - lipgloss.Height(header) - lipgloss.Height(footer) - lipgloss.Height(status))
return lipgloss.JoinVertical(lipgloss.Left, header, m.vp.View(), footer, status)
```

---

## 動手操作與驗證

### 1. 體驗 ADK Developer Web UI

```bash
./make.sh build
./make.sh run --web --port 9090
```

在瀏覽器開啟 `http://localhost:9090`，選擇 Agent `goost` 後送出一則問題，並切換以下檢視觀察：

- **Events**（對話區上方的 Events / Traces 切換鈕）：每次模型回覆的詳細事件結構；點選事件可在左側 Info 面板查看內容。
- **Traces**（同一個切換鈕）：整輪呼叫的耗時與步驟拆解。
- **State**（左側面板的分頁）：目前對話的 Session 狀態。

按 `Ctrl+C` 結束 Web UI。

### 2. 體驗 Bubble Tea TUI

```bash
./make.sh run
```

試試看以下互動操作：

- 直接輸入問題並按 `Enter`，觀察頂部 spinner 與即時串流文字。
- 輸入 `/status` 查看目前使用的模型與認證方式。
- 輸入 `/help` 查看所有支援的指令與快捷鍵（`PgUp` / `PgDn` 或滑鼠滾輪捲動歷史對話）。
- 輸入 `/quit` 或按 `Ctrl+C` 離開。

### 3. 順便試試非互動模式（`-p`）

適合寫進腳本或快速驗證單次回合：

```bash
./make.sh run -p "列出 Go 寫 CLI 工具最常見的三個考量"
```

---

## 官方文件與延伸閱讀

- [ADK Go `cmd/launcher/web` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/cmd/launcher/web)
- [ADK Go `cmd/launcher/web/webui` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/cmd/launcher/web/webui)
- [Google ADK Go Quickstart（含 Web UI 說明）](https://adk.dev/get-started/go/)
- [Bubble Tea 官方文件與範例](https://github.com/charmbracelet/bubbletea)
- [Bubbles TUI 元件庫](https://github.com/charmbracelet/bubbles)
- [Lip Gloss 終端機排版與樣式庫](https://github.com/charmbracelet/lipgloss)
