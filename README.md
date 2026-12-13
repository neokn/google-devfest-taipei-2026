# goost — Google DevFest Taipei 2026 Workshop

<p align="center"><img src="docs/images/goost.png" alt="Goost" width="320"></p>

用 Go + [Google ADK Go](https://pkg.go.dev/google.golang.org/adk/v2) + Bubble Tea，在 90 分鐘內從零打造一個終端機 AI Coding Agent Harness！

這個專案已經有一個可啟動的 Bubble Tea TUI，能透過 ADK `llmagent` + `runner` + `session` 與 Gemini 串流對話。講義共九個階段，帶你一步步把它擴充成完整的 Coding Agent。

📊 簡報：[Speaker Deck](https://speakerdeck.com/neokn/google-devfest-taipei-2026-8468c85e-24e5-4f44-8053-ba69156190b4)

---

## 課程大綱

- **Part 1：階段 1–7**，打造 Coding Agent Harness
- **Part 2：階段 8–9**，讓 goost 幫自己加功能

完整的九階段目錄與架構圖請看 [docs/README.md](docs/README.md)。

---

## 快速開始

依序完成下面三步：先備妥環境，再設定憑證，最後把 goost 跑起來。

### 1. 環境需求

需要哪些工具，以及怎麼安裝與檢查，請看 [docs/0-setup.md](docs/0-setup.md)。

### 2. 安裝相依套件與設定認證

```bash
go mod download
cp example.env .env
```

憑證設定（Vertex AI + ADC 或 API Key）請看[第一階段](docs/01-gemini-adk.md)，設定好再往下跑。

### 3. 跑起第一個 Bubble Tea Agent！

**macOS / Linux：**
```bash
./make.sh test    # 單元測試（不需要雲端憑證或 API key）
./make.sh build   # 只編譯執行檔 ./bin/goost
./make.sh run     # 編譯並啟動 Bubble Tea TUI
./make.sh run --web  # 啟動 ADK Developer Web UI（http://localhost:9090）
```

**Windows (PowerShell)：**
```powershell
.\make.ps1 test   # 單元測試（不需要雲端憑證或 API key）
.\make.ps1 build  # 只編譯執行檔 .\bin\goost.exe
.\make.ps1 run    # 編譯並啟動 Bubble Tea TUI
.\make.ps1 run --web  # 啟動 ADK Developer Web UI（http://localhost:9090）
```

> **使用提醒**：
> - **macOS / Linux**：若 clone 後沒有執行權限，請先執行一次 `chmod +x make.sh` 再執行 `./make.sh run`。
> - **Windows (PowerShell)**：若執行原則（ExecutionPolicy）為 `Restricted` 導致無法直接執行 `.\make.ps1`，請先執行一次 `Set-ExecutionPolicy -Scope CurrentUser RemoteSigned`，或改用 `powershell -ExecutionPolicy Bypass -File .\make.ps1 run`。

也可以用單次指令模式測試：

```bash
./make.sh run -p "用三句話介紹什麼是 Agent Harness"
# Windows PowerShell:
.\make.ps1 run -p "用三句話介紹什麼是 Agent Harness"
```

### TUI 操作
- 直接輸入訊息並按 `Enter` 與 Gemini 對話
- `/status`：檢視目前模型、認證方式與已載入的 skills
- `/skills`：列出可用的 skills
- `/reload`：依序執行 go build、go vet、go test，全部通過後就地重啟 goost
- `/help`：顯示指令列表
- `/quit` 或 `Ctrl+C`：離開

---

## 專案結構

依 Explicit Architecture 分層：Core 不認得 ADK，Presentation 只透過 use case 和 Core 說話，`cmd/goost` 負責把 Infrastructure 接到 Core 的 port 上。

```text
cmd/goost/main.go                           進入點，把各元件接起來（讀取 .env、flag、串接 skills 與 MCP、啟動 TUI、-p 或 --web）

internal/core/port/assistant/               Core 需要的 Assistant 介面與自有的 Event 型別（不依賴 ADK）
internal/core/component/conversation/application/usecase/sendprompt/
                                            SendPrompt：送出一則 prompt 的 use case

internal/infrastructure/adk/agent.go        ADK llmagent + runner + session 核心迴圈，把 ADK 事件轉成 Core 的 Event
internal/infrastructure/adk/subagents.go    coordinator 指示，以及 planner 與 executor 兩個 sub-agent
internal/infrastructure/adk/workflows.go    plan_and_review（Sequential）、parallel_review（Parallel）、implement_and_verify（Loop）三個 workflow agent
internal/infrastructure/adk/web.go          ADK Developer Web UI（--web）的啟動參數，只綁 127.0.0.1
internal/infrastructure/gemini/gemini.go    Gemini model 連線設定（Vertex AI ADC / API Key）
internal/infrastructure/mcp/                讀取 .mcp.json，用 mcptoolset 接入 stdio / http / sse 的 MCP server（含 OAuth）
internal/infrastructure/skills/             找出 SKILL.md 目錄，接上 ADK skilltoolset
internal/infrastructure/sandbox/            限制在工作目錄內的檔案工具與 run_shell（os.Root 加作業系統 sandbox）
internal/infrastructure/gotoolchain/        /reload 用的 go build、vet、test 與換掉執行檔
internal/infrastructure/dotenv/dotenv.go    .env 載入

internal/presentation/cli/                  flag 與環境變數解析、-p 單次模式
internal/presentation/transcript/           把 Core 的 Event 串流轉成文字與工具呼叫呈現
internal/presentation/tui/                  Bubble Tea 介面

internal/archtest/                          架構測試：import 方向錯誤時 go test 會失敗

skills/                                     範例 Agent Skills（commit-message、go-code-review）
docs/                                       分階段講義，從 docs/README.md 開始
```

如果卡在環境或連線，請回頭看 [docs/0-setup.md](docs/0-setup.md) 與[第一階段](docs/01-gemini-adk.md)；確認可以正常對話後，就沿著 [docs/README.md](docs/README.md) 的九階段往下做。
