# 第四階段：MCP（Model Context Protocol）

本地 `functiontool` 適合封裝專案內建的核心能力，但當 Agent 需要存取資料庫、Issue Tracker、文件系統或內部服務時，為每個 Agent 重寫一次整合既重複又難維護。本階段介紹如何透過 **MCP（Model Context Protocol）** 與 ADK Go 的 **`mcptoolset`**，以標準協定動態接入外部工具。

## 學習目標

1. 理解 MCP 的 Client–Server 角色與三種傳輸方式（`stdio`、`http`、`sse`）。
2. 使用 `.mcp.json` 設定並透過 ADK `mcptoolset` 將外部 MCP Server 掛載到 Agent。
3. 掌握實務上整合 MCP 不可忽略的四大工程細節：保留工具名稱、單點容錯、設定檔防竄改，以及遠端 HTTP Server 的 OAuth 登入。

---

## 為什麼需要 MCP？

```mermaid
flowchart LR
    Agent["ADK Agent"] --> TS["mcptoolset<br/>(MCP Client)"]
    TS -->|"stdio (本機子進程)"| S1["本地 MCP Server<br/>(例如資料庫 / CLI 封裝)"]
    TS -->|"Streamable HTTP + OAuth"| S2["遠端 MCP Server<br/>(例如 Linear / Notion / 企業 API)"]
    TS -->|"SSE"| S3["既有 SSE MCP Server"]
```

- **標準化探索與呼叫**：Agent 啟動時向 MCP Server 查詢可用工具清單與 JSON Schema，模型直接透過同一套 Tool Calling 機制呼叫，不必改動 Agent 程式碼。
- **跨工具共用生態系**：沿用與 Claude Code 相容的 `.mcp.json` 專案設定格式，同一份設定即可在不同 Agent 間複用。

---

## `.mcp.json` 設定格式與三種傳輸

在工作目錄根目錄放置 `.mcp.json`，啟動時讀取一次，並支援 `${VAR}` 與 `${VAR:-default}` 環境變數展開（避免把 token 直接寫死在設定檔裡）：

```json
{
  "mcpServers": {
    "local-demo": {
      "type": "stdio",
      "command": "go",
      "args": ["run", "./cmd/my-mcp-server"],
      "env": {
        "LOG_LEVEL": "${LOG_LEVEL:-info}"
      }
    },
    "remote-service": {
      "type": "http",
      "url": "https://mcp.example.com/mcp"
    },
    "remote-with-token": {
      "type": "http",
      "url": "https://api.example.com/mcp",
      "headers": {
        "Authorization": "Bearer ${MY_SERVICE_TOKEN}"
      }
    }
  }
}
```

### 三種傳輸方式對照

| 類型 | 對應 SDK Transport | 適用情境 |
| --- | --- | --- |
| `stdio` | `CommandTransport` | 本機工具、CLI 包裝器、開發測試用 MCP Server |
| `http`（別名 `streamable-http`） | `StreamableClientTransport` | 遠端雲端服務，支援標準 HTTP 標頭與 OAuth 2.0 授權 |
| `sse` | `SSEClientTransport` | 相容早期以 Server-Sent Events 實作的遠端 MCP Server |

省略 `type` 時：只有 `command` 視為 `stdio`，只有 `url` 視為 `http`；兩者同時出現則必須寫明 `type`。

---

## 實務整合必做的四道防護與容錯

把 MCP 放進真實的 Coding Agent 時，不能只呼叫 `mcptoolset.New` 就收工，還需要處理以下四個實際問題：

### 1. 保留工具名稱（內建沙盒工具優先）

若某個 MCP Server 暴露了一個同名為 `read_file` 或 `run_shell` 的工具，絕不能讓它覆蓋或與內建工具重複。正確做法是在啟動時收集所有內建工具、Skills 工具、Gemini 內建的 `google_search` 與 `url_context`，以及 ADK 自動加入的 `transfer_to_agent` 的名稱作為 `reserved` 清單（`transfer_to_agent` 若重複，ADK 會讓整輪對話直接失敗），遇到同名或跨 Server 重複的工具一律略過並回報提醒，確保模型只會看到唯一函式名、且受 Sandbox 保護的內建工具永遠優先。

### 2. 單一 Server 故障不能拖垮整輪對話

ADK 在任一 `tool.Toolset.Tools(...)` 回傳 error 時會直接中止該輪模型呼叫。實務上應該在多台 MCP Server 外面再包一層自訂 `Toolset`：啟動探測（Probe）與執行期間若某台 Server 逾時或斷線，只跳過該台 Server 並把問題記錄成提示訊息，其餘工具與對話照常運作。

### 3. 保護 `.mcp.json` 不被 Agent 竄改

`stdio` 類型的 MCP Server 是由主程式在 **Sandbox 外部** 啟動的。如果 Agent 能寫入 `.mcp.json`，Prompt Injection 就能在裡面塞入任意指令，等下次啟動時直接繞過 Sandbox 執行。因此 Sandbox Policy 必須將 `.mcp.json` 設為**唯讀保護檔**（允許讀取除錯，禁止任何工具寫入、改名或刪除）。內建的 `write_file` / `edit_file` 與 `run_shell` 都會檢查此清單；OS 層級的 Sandbox 中，macOS Seatbelt 連尚未存在的 `.mcp.json` 也會封鎖建立，而 Linux（bubblewrap）與 Windows 只能保護已存在的檔案。

### 4. 遠端 HTTP Server 的 OAuth 登入與憑證保存

- 當 `http` 類型設定沒有靜態 `Authorization` header 時，互動模式（TUI / Web UI）啟動階段會在本機開啟 loopback callback 伺服器並彈出瀏覽器完成 OAuth Authorization Code Flow（支援 Dynamic Client Registration，也可在 `oauth` 欄位指定預先註冊的 `clientId`、`callbackPort` 與 `scopes`；`scopes` 是以空白分隔的字串，且 `oauth` 只支援 `http` 類型）。
- 取得的 token 會存入系統憑證庫（macOS Keychain / Windows Credential Manager；Linux 等其他系統僅暫存於記憶體，每次啟動都需重新登入），且在 refresh 後自動寫回。配合第三階段的 macOS Seatbelt 規則封鎖子進程存取 Keychain，避免 `run_shell` 偷讀 OAuth 權杖。
- 非互動模式（`-p`）禁止發起瀏覽器登入，避免腳本卡死或在授權伺服器上留下無用的 client 註冊。

---

## 關鍵程式碼

### 1. 依傳輸類型建立 `mcptoolset` 並掛載到 Agent

```go
// 簡化示意（完整實作見 internal/infrastructure/mcp/toolset.go 的 newServerToolset，
// 已省略錯誤處理與 OAuth 連接埠保留）：依 .mcp.json 的 type 建立對應 MCP Transport
var transport sdkmcp.Transport
switch s.Type { // "streamable-http" 在解析設定（ParseConfig）時已正規化為 "http"
case TypeStdio:
	cmd := exec.Command(s.Command, s.Args...)
	cmd.Dir = dir // 在工作目錄啟動
	cmd.Env = os.Environ()
	for k, v := range s.Env {
		cmd.Env = append(cmd.Env, k+"="+v) // .mcp.json 的 env 疊加在目前環境上
	}
	transport = &sdkmcp.CommandTransport{Command: cmd}
case TypeHTTP:
	st := &sdkmcp.StreamableClientTransport{Endpoint: s.URL, HTTPClient: headerClient(s.Headers)}
	if !hasAuthorizationHeader(s.Headers) { // 沒有靜態 Authorization 才走 OAuth
		o := &oauthServer{name: s.Name, key: s.URL, cfg: s.OAuth /* ... */}
		h, _, _ := o.handler() // loopback callback + 瀏覽器 + token 儲存
		st.OAuthHandler = gatedHandler{OAuthHandler: h, allow: allow} // -p 模式下拒絕啟動登入
	}
	transport = st
case TypeSSE:
	transport = &sdkmcp.SSEClientTransport{Endpoint: s.URL, HTTPClient: headerClient(s.Headers)}
}

mcpTS, _ := mcptoolset.New(mcptoolset.Config{Transport: transport})

// 掛入 LlmAgent 的 Toolsets，由 ADK 在每輪推論自動探索並注入工具
ag, _ := llmagent.New(llmagent.Config{
	Model:    llm,
	Toolsets: []tool.Toolset{mcpTS},
})
```

> 在 goost 中，每台 Server 的 `mcpTS` 會先交給下一節的 `mcp.Toolset` 包裝層，再由 `BuildSubAgents` 掛在 **`executor` 子 Agent**、`planner` 子 Agent，以及 `implement_and_verify` 工作流的 `implementer` 上；根協調者與其餘工作流成員都不持有 MCP 工具（`verifier` 只掛 Skills）。需要 MCP 時，協調者依 `CoordinatorInstruction` 以 `transfer_to_agent` 轉交給 `executor`；若轉交給 `planner`，它也能呼叫 MCP 工具查資料。`planner` 仍然沒有 `write_file`、`edit_file`、`run_shell`，不能改本機檔案或跑指令，但 MCP 工具可能對外部系統產生副作用，不受這道本機邊界限制。

### 2. 多 Server 包裝層：保留字過濾與單點容錯

```go
// 節錄自 (*Toolset).Tools（internal/infrastructure/mcp/toolset.go）
owner := map[string]string{} // 工具名稱 -> 先提供它的 Server
for _, s := range t.servers {
	tools, err := s.ts.Tools(ctx)
	if err != nil {
		// 單一 Server 斷線僅記錄（同一則只報一次）並跳過，不中斷對話
		t.report(s.name+"\x00err", fmt.Sprintf("mcp server %q skipped: %v", s.name, err))
		continue
	}
	for _, tl := range tools {
		if t.reserved[tl.Name()] { // 內建沙盒工具與 Skills 工具優先
			t.report(s.name+"\x00"+tl.Name(), fmt.Sprintf("mcp server %q: tool %q skipped, goost already provides it", s.name, tl.Name()))
			continue
		}
		if first, dup := owner[tl.Name()]; dup { // 先註冊的 Server 優先
			t.report(s.name+"\x00"+tl.Name(), fmt.Sprintf("mcp server %q: tool %q skipped, server %q already provides it", s.name, tl.Name(), first))
			continue
		}
		owner[tl.Name()] = s.name
		out = append(out, tl)
	}
}
```

---

## 動手操作與驗證

### 1. 測試連接本地或遠端 MCP Server

在專案根目錄建立 `.mcp.json`（填入你想測試的本機 `stdio` 指令或遠端 `http` 端點），然後啟動：

```bash
./make.sh run
```

啟動後注意頂部系統訊息：

- 連線成功時會顯示 `MCP servers: <server-name>`。
- 若有未設定的 `${VAR}` 或連線失敗，會直接列出提醒訊息，但不影響進入對話。
- 但 `.mcp.json` 本身有誤（JSON 語法錯誤、未知的 `type`、缺少 `command` / `url`）屬於設定錯誤，goost 會印出錯誤並直接結束，而不是略過。
- 這些提醒是 TUI 的系統訊息；在 `-p` 或 `--web` 模式則印在終端機的 stderr。

### 2. 範例：新增 Twinkle Hub MCP（遠端 http + API Key）

Twinkle Hub 是以 API Key 驗證的遠端 MCP Server，適合用來練習 `http` 傳輸與 `${VAR}` 展開。

1. 到 [Twinkle Hub](https://hub.twinkleai.tw/) 註冊並取得 API Key，寫進 `.env`（已列在 `.gitignore`，不會被 commit）：

   ```bash
   TWINKLE_API_KEY=<你的 Twinkle API Key>
   ```

2. 在專案根目錄的 `.mcp.json` 加入 `twinkle-hub`（專案已附上同內容的範本，可直接 `cp example.mcp.json .mcp.json`）：

   ```json
   {
     "mcpServers": {
       "twinkle-hub": {
         "url": "https://api.twinkleai.tw/mcp/",
         "headers": {
           "Authorization": "Bearer ${TWINKLE_API_KEY}"
         }
       }
     }
   }
   ```

   - 省略 `type` 且只有 `url`，goost 會視為 `http`。
   - goost 啟動時先載入 `.env`，再讀 `.mcp.json` 並展開 `${TWINKLE_API_KEY}`，所以 `.mcp.json` 裡不會出現 Key 本身。不要把 Key 直接寫進 `.mcp.json`：它沒有被 `.gitignore` 排除。
   - 已經設定 `Authorization` 標頭，因此不會走 OAuth 瀏覽器登入。

3. 執行 `./make.sh run`，頂部出現 `MCP servers: twinkle-hub` 即代表連線成功。若 `.env` 沒有設定 `TWINKLE_API_KEY`，會看到 `${TWINKLE_API_KEY}` 未設定的提醒；送出的標頭只剩 `Bearer `，若 Server 因此拒絕連線，goost 會略過它並顯示提醒，仍可正常對話。

4. 連上後即可直接測試查詢台灣政府開放資料，例如在 TUI（或 `-p` 模式）輸入：

   > 幫我查台北市所有公園總共有多少座鞦韆。

   實際執行時會看到一整段跨 Agent 與 MCP 的工具呼叫流程：

   - `→ transfer_to_agent`：根協調者 `goost` 不直接持有 MCP 工具，先將任務轉交給掛載了 `mcptoolset` 的 `executor`。
   - `→ discover_tools`：向 Twinkle Hub 查詢可用的台灣開放資料工具，找到 `tw_search_datasets`。
   - `→ inspect_tool` / `→ execute_tool`：依序呼叫 `tw_search_datasets` 找到臺北市政府工務局公園路燈工程管理處的《臺北市公園設施資料》（`dataset_id: "136476"`），以 `tw_get_dataset` 確認 schema 中包含 `鞦韆數量` 欄位，再透過 `tw_query_dataset` 彙總計算 `鞦韆數量`（`sum`）並整理回覆。

   Twinkle Hub 採用 `discover_tools` → `inspect_tool` → `execute_tool` 的動態探索介面，因此畫面上會看到多輪工具呼叫自動串接完成查詢（實際加總數字會隨上游開放資料更新而變動，且同一公園可能因含多個遊戲區而對應多筆資料列）。

### 3. 觀察模型呼叫 MCP 工具

在 TUI 中提出需要該外部服務的問題，觀察畫面上的 `→ <mcp_tool_name>` / `← <mcp_tool_name>` 呼叫與回應流程（`-p` 模式會把同樣的 `→` / `←` 區塊印到 stdout）。若使用 `--web`，則改在 ADK Developer Web UI 的事件與 Trace 面板查看工具呼叫。

### 4. 驗證容錯與安全邊界

- **容錯測試**：故意在 `.mcp.json` 加入一個不存在的指令，重新啟動 `./make.sh run`，確認程式會顯示該 server 失敗的提示，但仍可正常與 Gemini 對話。
- **保護測試**：請 Agent 修改 `.mcp.json`，確認 Sandbox 會直接拒絕寫入。

---

## 官方文件與延伸閱讀

- [Model Context Protocol 官方文件與規格](https://modelcontextprotocol.io/)
- [ADK Go `tool/mcptoolset` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/tool/mcptoolset)
- [Google ADK Tools（含 MCP Tools 說明）](https://adk.dev/tools/)
- [MCP 官方 Go SDK（`github.com/modelcontextprotocol/go-sdk/mcp`）](https://pkg.go.dev/github.com/modelcontextprotocol/go-sdk/mcp)
