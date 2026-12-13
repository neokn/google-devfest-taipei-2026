# Google DevFest Taipei 2026 Workshop 講義總覽

這份文件對應 **Go + Google ADK Go（v2）+ Bubble Tea** 的實作 Workshop，分九個階段：前七階段帶你從零打造具備工具、Sandbox、MCP、Skills、多代理編排與自我重載的 Coding Agent；最後兩階段直接用這個 CLI 替自己開發新功能並原地重載生效。

## 整體架構一覽

```mermaid
flowchart TB
    UI["互動介面<br/>ADK Web UI / Bubble Tea TUI / CLI -p"] --> Runner["ADK Runner + Session"]
    UI -.->|"/reload: build + vet + test + exec"| Reload["Self-Reload<br/>原子換檔與原地重啟"]
    Runner --> Agent["ADK Coordinator Agent"]
    Agent <--> Gemini["Gemini Model<br/>Vertex AI (ADC) / Gemini API Key"]
    Agent --> Sub["Sub-agents & Workflows<br/>planner / executor / Sequential / Parallel / Loop"]
    Sub --> Local["本地工具 + 雙層 Sandbox<br/>list/read/write/edit + run_shell"]
    Sub --> Native["Gemini 內建工具<br/>Google Search / URL Context"]
    Sub --> MCP["MCP Toolset<br/>.mcp.json (stdio / http / sse)"]
    Sub --> Skills["Skill Toolset<br/>SKILL.md 漸進式載入"]
```

---

## 九階段文件目錄

### 課前準備

| 階段 | 文件 | 主題 | 檢查項目 |
| --- | --- | --- | --- |
| **環境檢查** | [0-setup.md](./0-setup.md) | 課前環境準備與檢查 | Antigravity（`agy` CLI 或 IDE）、Git、Go 1.27.x、gcloud（選配）安裝與驗證 |

### Part 1：打造 Coding Agent Harness（階段 1–7）

| 階段 | 文件 | 主題 | 關鍵元件與概念 |
| --- | --- | --- | --- |
| **第一階段** | [01-gemini-adk.md](./01-gemini-adk.md) | 接通 Gemini 與 ADK | `adkgemini.NewModel`、`llmagent`、`runner`、`session`、ADC vs. API Key 選用時機 |
| **第二階段** | [02-basic-chat.md](./02-basic-chat.md) | 基本對話介面 | ADK Developer Web UI（`cmd/launcher/web`）、Bubble Tea TUI（Elm Architecture + SSE 串流） |
| **第三階段** | [03-tools-and-sandbox.md](./03-tools-and-sandbox.md) | 工具與 Sandbox | 檔案工具（`functiontool`）、Gemini `GoogleSearch` / `UrlContext`、`os.Root` + `mvdan.cc/sh` + OS 原生 Sandbox |
| **第四階段** | [04-mcp.md](./04-mcp.md) | MCP 外部工具整合 | `.mcp.json`、`mcptoolset`、`stdio` / `http` / `sse`、保留字、容錯降級、OAuth 與保護機制 |
| **第五階段** | [05-skills.md](./05-skills.md) | Agent Skills | `SKILL.md`、Progressive Disclosure（L1/L2/L3）、`skilltoolset`、Tools / MCP / Skills 分工 |
| **第六階段** | [06-orchestration.md](./06-orchestration.md) | Sub-agents 與 Workflow 編排 | Coordinator + `planner` / `executor`、`sequentialagent`、`parallelagent`、`loopagent`、`exitlooptool` |
| **第七階段** | [07-reload.md](./07-reload.md) | `/reload` 自我編譯與原地重啟 | `go build/vet/test` 三關驗證、`os.Rename` 原子置換、TUI 收尾與 `syscall.Exec` |

### Part 2：實際玩這個 CLI — 讓 Agent 幫自己加功能（階段 8–9）

| 階段 | 文件 | 主題 | 實戰重點 |
| --- | --- | --- | --- |
| **第八階段** | [08-agents-md.md](./08-agents-md.md) | 實戰一：讀取 `AGENTS.md` | 用 `goost` 自己實作安全讀取 `AGENTS.md` 併入 System Prompt，並以 `/reload` 生效驗證 |
| **第九階段** | [09-model-effort.md](./09-model-effort.md) | 實戰二：`/model` 與 `/effort` | 用 `goost` 自己實作即時切換模型與 `ThinkingLevel`，處理 Sub-agents 同步與 Session 取捨 |

---

## 環境前置需求

工具的安裝與檢查請看[環境準備與檢查](./0-setup.md)，Gemini 憑證的設定見[第一階段](./01-gemini-adk.md)。

### 常用指令

`make.sh` / `make.ps1` 的用法（含 Windows 提醒）請看[根目錄 README](../README.md) 的「跑起第一個 Bubble Tea Agent」一節。

---

## 官方核心資源

- [Google ADK 官方文件站（adk.dev）](https://adk.dev/)
- [Google ADK Go Quickstart](https://adk.dev/get-started/go/)
- [ADK Go v2 API 文件（pkg.go.dev）](https://pkg.go.dev/google.golang.org/adk/v2)
- [ADK Go GitHub 專案](https://github.com/google/adk-go)
