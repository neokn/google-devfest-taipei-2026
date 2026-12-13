# 第三階段：工具（檔案、Gemini 搜尋）與 Sandbox

讓模型從「只會聊天」進化成「能動手做事的 Coding Agent」，關鍵就是 **Tool Calling（工具呼叫）**。然而只要開放讀寫檔案與執行指令，安全邊界就必須同時落地。本階段會涵蓋三塊核心主題：本地檔案工具、Gemini 原生網路工具，以及跨平台雙層 Sandbox 設計。

## 學習目標

1. 使用 ADK Go 的 `functiontool.New` 建立具強型別 Schema 的檔案工具。
2. 掛載 Gemini 原生工具 `geminitool.GoogleSearch` 與 `geminitool.UrlContext`，理解它們與本地工具的差異。
3. 理解為何 Coding Agent 需要「應用層 + 作業系統原生層」雙層 Sandbox 防護。

---

## Agent Loop 與檔案工具

當使用者發問需要外部資訊或動作時，ADK Runner 會自動驅動以下迴圈，直到模型不再請求工具並產生最終文字回覆：

```mermaid
flowchart LR
    U["使用者提問"] --> LLM["Gemini 推理"]
    LLM -->|"FunctionCall"| R["ADK Runner 執行工具"]
    R -->|"FunctionResponse"| LLM
    LLM -->|"最終回覆"| Out["輸出給使用者"]
```

### Coding Agent 的四個核心檔案工具

使用 `functiontool.New` 註冊工具時，只需要定義 Go Struct 並加上 `json` 與 `jsonschema` 標籤，ADK 會自動推導出給 Gemini 的 JSON Schema：

- **`list_files`**：遞迴列出工作目錄（或以選填參數 `dir` 指定的子目錄）的相對路徑，並主動略過名為 `.git` 與 `bin` 的目錄，避免無關或大型二進位檔浪費 context。
- **`read_file`**：讀取工作目錄內的 UTF-8 檔案，並限制單次回傳大小（例如 16 KB，超過時截斷並附上 `... (truncated)`），避免單一大檔塞爆對話視窗。
- **`write_file`**：建立或覆寫工作目錄內檔案，自動建立不存在的父目錄。
- **`edit_file`**：以「尋找唯一符合的 `old_text` 並替換為 `new_text`」的方式做局部修改。找不到或出現多次都直接回報錯誤，要求模型提供更多上下文，比起整份重寫更安全、也更省 token。

### 關鍵程式碼：`functiontool.New` 搭配 `os.Root`

ADK 會從輸入 struct 的 `jsonschema` tag 自動產生工具規格，handler 內透過 `os.Root` 限制存取範圍（以下為 `internal/infrastructure/sandbox/files.go` 的簡化節錄，省略空路徑檢查與錯誤包裝）：

```go
type ReadFileArgs struct {
	Path string `json:"path" jsonschema:"Relative path of the file to read inside the sandbox."`
}

// Sandbox.Open 只開一次，存成 s.root，所有工具共用
root, _ := os.OpenRoot(realDir) // 在 OS 層封鎖 "../" 與逃逸 symlink

readTool, _ := functiontool.New(functiontool.Config{
	Name:        "read_file",
	Description: "Read a UTF-8 file inside the sandboxed workspace directory.",
}, func(_ adkagent.Context, args ReadFileArgs) (ReadFileResult, error) {
	if err := s.policy.rejectSecretPath(args.Path); err != nil {
		return ReadFileResult{}, err
	}
	data, err := root.ReadFile(args.Path)
	if err != nil {
		return ReadFileResult{}, err
	}
	content := string(data)
	if len(data) > maxReadBytes { // maxReadBytes = 16 * 1024
		content = string(data[:maxReadBytes]) + "\n... (truncated)"
	}
	return ReadFileResult{Path: args.Path, Content: content}, nil
})
```

---

## Gemini 特有的內建工具：Google Search 與 URL Context

除了自己寫的本機 Go 函式工具，ADK Go 透過 `geminitool` 套件直接提供 Gemini 雲端原生能力：

- **`geminitool.GoogleSearch{}`**：讓 Gemini 在推論過程中直接查詢即時 Google 搜尋結果（Grounding with Google Search），查最新框架版本、錯誤訊息或官方公告，完全不需要自備第三方搜尋 API Key。
- **`geminitool.UrlContext{}`**：讓 Gemini 直接讀取使用者提供的網頁 URL 內容，適合閱讀 API 文件、Release Notes 或比對網頁規格。

### 與本地工具的關鍵差異

| 比較項目 | 本地 `functiontool`（檔案 / Shell） | `geminitool`（Search / URL Context） |
| --- | --- | --- |
| **執行位置** | 使用者本機進程 | Google 雲端模型端 |
| **存取範圍** | 本機工作目錄與白名單指令 | 公開網際網路資訊 |
| **安全風險** | 高，必須搭配 Sandbox 隔離 | 不會接觸本機檔案或內網，可直接配給唯讀角色 |

### 關鍵程式碼：掛載 Gemini 內建網路工具

`geminitool` 與本機工具一樣只是 `[]tool.Tool` 裡的元素，最終都是放進 `llmagent.Config.Tools`。但 goost 的 root agent（`goost`）只負責用 `transfer_to_agent` 把工作分派給 sub-agent，自己不掛任何工具，所以網路工具改由 `SubAgentOptions.WebTools` 傳入，`BuildSubAgents` 再把它們接到每個 sub-agent 與 workflow 成員的工具清單後面（以下為 `cmd/goost/main.go` 與 `internal/infrastructure/adk/subagents.go` 的簡化節錄）：

```go
// cmd/goost/main.go
subAgents, _ := adk.BuildSubAgents(llm, adk.SubAgentOptions{
	ReadOnlyTools: readOnly,    // list_files、read_file
	Tools:         rt.tools,    // list_files、edit_file、read_file、write_file、run_shell
	Toolsets:      rt.toolsets, // MCP 與 Skills
	WebTools:      []tool.Tool{geminitool.GoogleSearch{}, geminitool.UrlContext{}},
})

// internal/infrastructure/adk/subagents.go（BuildSubAgents 內）
opts.ReadOnlyTools = slices.Concat(opts.ReadOnlyTools, opts.WebTools) // planner 與唯讀的 workflow 成員
opts.Tools = slices.Concat(opts.Tools, opts.WebTools)                 // executor 與 implementer
```

---

## Sandbox：替工具加上真正的安全邊界

只靠 System Prompt 叮嚀「不要讀 `.env`、不要刪工作目錄以外的檔案」是不夠的——模型可能產生幻覺，也可能在讀取外部文件時遭遇 Prompt Injection。真正的安全邊界必須靠程式碼與作業系統強制執行。

### 雙層防護架構

```mermaid
flowchart TD
    Call["Agent 呼叫工具<br/>(檔案工具 / run_shell)"] --> L1

    subgraph L1["第一層：Go 應用層防護"]
        Root["os.Root<br/>鎖定工作目錄，擋 .. 與逃逸 symlink"]
        Pol["路徑政策 Policy<br/>擋 .git 寫入 / .mcp.json 唯讀 / git-ignored .env、.env.*"]
        Sh["mvdan.cc/sh/v3 記憶體內 Shell<br/>攔截重導向、cd、globbing、指令白名單、過濾敏感環境變數"]
    end

    L1 -->|"本地檔案工具完成"| Done1["回傳結果"]
    L1 -->|"白名單外部指令 (git / go / rg...)"| L2

    subgraph L2["第二層：作業系統原生 Sandbox"]
        Mac["macOS: sandbox-exec (Seatbelt SBPL)"]
        Lin["Linux: bwrap (bubblewrap mount namespace)"]
        Win["Windows: AppContainer (SID + DACL)"]
    end

    L2 --> Done2["受限進程執行並回傳結果"]
```

### 第一層：Go 應用層防護

1. **`os.Root` 隔離檔案系統**：在啟動時對工作目錄開啟單一 `os.OpenRoot(realDir)`，所有檔案工具共用同一個 handle。比起自己寫字串比對路徑，`os.Root` 在系統呼叫層面就防止路徑穿越（`..`）與 symlink 跳脫（TOCTOU）。
2. **敏感與受保護檔案政策（Policy）**：
   - **禁止修改 `.git/`**：`write_file`、`edit_file` 與 shell 重導向（`>`、`>>`）一律拒絕寫入 `.git` 或其底下的路徑，防止 Agent 植入 Git hook 或改寫設定來繞過限制。這條只在第一層（行程內工具）生效，第二層的 OS Sandbox 並未另外封鎖 `.git/`，因為 `git` 本身就要寫它。
   - **受保護設定檔唯讀（如 `.mcp.json`）**：因為啟動時主程式會依 `.mcp.json` 在 sandbox 外啟動子進程，絕不能讓 Agent 自行改寫它。
   - **封鎖機密檔（`.env`、`.env.*`）**：工作目錄內任何深度、不分大小寫的 `.env` / `.env.*` 檔案，只要被 git 忽略（例如列在 `.gitignore`）就一律禁止讀寫（未忽略的範例檔如 `.env.example` 仍可讀）；不在 git repo 內時分不出範本與機密，所有 `.env` / `.env.*` 都會被封鎖。且在打開 Sandbox 時會先建立**初始機密快照**，即使 Agent 中途修改 `.gitignore` 或建立指向 `.env` 的 symlink 也無法繞過。
3. **混合式 Shell（`mvdan.cc/sh/v3`）**：
   - 不直接呼叫系統的 `sh -c`，而是用純 Go Shell 直譯器解析語法。
   - 重導向與開檔（`>`、`>>`、`<`）導回 `os.Root`，並套用 Policy 檢查（機密檔、`.git`、受保護檔案）；`stat`、`readdir`（`cd` 與 globbing 會用到）同樣只經由 `os.Root`，無法走出工作目錄。
   - 外部指令必須在**白名單**內（如 `git`、`go`、`gofmt`、`rg`、`grep`、`diff` 等，完整清單見 `cmd/goost/main.go` 的 `defaultAllowedBins`），禁止傳入含路徑的執行檔（如 `/bin/sh`）。
   - 啟動子進程前自動剝除 `GEMINI_*`、`GOOGLE_API_*`、`AWS_SECRET*`、`GITHUB_TOKEN` 等敏感環境變數。

### 第二層：作業系統原生 Sandbox

白名單裡的外部工具（例如執行 `go test` 或 `git`）一旦啟動，就脫離了 Go 的 `os.Root`，因此必須交給作業系統原生的沙盒強制執行 `Policy` 的檔案系統邊界：可讀取除了家目錄第一層隱藏項目（如 `~/.ssh`、`~/.aws`，只放行 `.gitconfig`、`.config/git`、`.local/bin`、`.nvm`、`.asdf`）與機密檔以外的任何位置，只可寫入工作目錄與暫存目錄，`.mcp.json` 唯讀。`.git/` 的寫入保護屬於第一層，OS Sandbox 並不另外封鎖。

| 作業系統 | 原生機制 | 關鍵隔離策略 |
| --- | --- | --- |
| **macOS** | `sandbox-exec`（Seatbelt SBPL） | 預設禁止全部寫入，只開放工作目錄與暫存目錄寫入；封鎖 Keychain（`securityd` 與 `~/Library/Keychains`）；禁止讀取家目錄隱藏檔（如 `~/.ssh`、`~/.aws`），僅白名單放行 `.gitconfig` 等工具鏈設定；封鎖 `.mcp.json` 寫入（不分大小寫，檔案尚未存在也不能建立）與機密 `.env` / `.env.*` 讀寫。 |
| **Linux** | `bwrap`（bubblewrap） | 以 `--ro-bind / /` 唯讀掛載整機（另掛全新的 `/dev`、`/proc`，`/tmp` 換成空的 `--tmpfs`）；用空 `tmpfs`（目錄）或 `/dev/null`（檔案）覆蓋敏感家目錄隱藏檔，並以 `/dev/null` 覆蓋機密 `.env` / `.env.*`；工作目錄與 `/tmp` 以外的暫存目錄以 `--bind` 掛為可寫；已存在的 `.mcp.json` 以 `--ro-bind` 覆蓋成唯讀（bwrap 只能蓋在既有檔案上，所以檔案不存在時仍可被建立）。 |
| **Windows** | `AppContainer` | 依工作目錄衍生專屬 AppContainer SID，透過 DACL 授予工作目錄權限、對機密檔加上 Deny ACE，再以 `CreateProcess` 在容器內啟動子進程。受保護檔案（`.mcp.json`）只有已存在時才會加 Deny ACE，且只拒絕寫入與刪除，仍可讀。Windows 版未實作「可讀取工作目錄以外任意位置」，也不另外授予暫存目錄寫入，只對 `.gitconfig` 等放行路徑額外授予讀取與執行權限；這些 ACE 寫在檔案本身的 DACL 上，會持久保留。 |

### 關鍵程式碼：混合式 Shell 攔截與雙層串接

由 `mvdan.cc/sh/v3` 在記憶體內解析命令，將檔案重導向導入 `os.Root`，白名單內的外部執行檔再交給 OS 原生 Sandbox（以下為 `internal/infrastructure/sandbox/shell.go` `runHybridShell` 的簡化節錄，省略 30 秒逾時、`openHandler` / `statHandler` / `readDirHandler` 的實作與多數錯誤處理）：

```go
prog, _ := syntax.NewParser().Parse(strings.NewReader(command), "sandbox")

execMiddleware := func(_ interp.ExecHandlerFunc) interp.ExecHandlerFunc {
	return func(hctx context.Context, cmdArgs []string) error {
		hc := interp.HandlerCtx(hctx)
		binName, err := normalizeBinName(cmdArgs[0]) // 拒絕 "/bin/sh" 這類含路徑的指令
		if err != nil {
			return err
		}
		if !allowedBins[binName] {
			return fmt.Errorf("command %q is not in allowedBins", binName)
		}
		// ... 組出已過濾敏感變數的 envList，並把 cmdArgs[0] 換成 binName（execArgs）
		// 交給各平台原生 sandbox（sandbox-exec / bwrap / AppContainer）執行
		return execSandboxedBinary(hctx, policy, hc.Dir, envList, execArgs, hc.Stdin, hc.Stdout, hc.Stderr)
	}
}

runner, _ := interp.New(
	interp.Dir(realDir),
	interp.Env(expand.ListEnviron(filterSafeEnv()...)), // 過濾 API Key 等敏感變數
	interp.StdIO(nil, &stdout, &stderr),
	interp.OpenHandler(openHandler),        // 重導向走 os.Root + Policy
	interp.StatHandler(statHandler),        // stat、cd 走 os.Root
	interp.ReadDirHandler2(readDirHandler), // globbing 走 os.Root
	interp.ExecHandlers(execMiddleware),    // 白名單，再交給 OS 原生 Sandbox
)
runner.Run(ctx, prog)
```

---

## 動手操作與驗證

### 1. 測試檔案工具與 Agent Loop

啟動 `./make.sh run`（或 `./make.sh run --web`；Windows 用 `.\make.ps1 run`），輸入：

> 列出這個專案的主要檔案，讀取 `go.mod` 並整理使用了哪些核心套件。

在 TUI（或 `-p` 的輸出）觀察 `→ list_files` / `← list_files` 與 `→ read_file` / `← read_file` 事件，確認 Agent 會自行決定呼叫順序並整合結果。因為 root agent 只負責分派，你會先看到 `→ transfer_to_agent`，之後才由 `planner` 或 `executor` 呼叫檔案工具。`→` / `←` 是 TUI 與 `-p` 的顯示格式；使用 `--web` 時請改看 Web UI 自己的事件呈現。

### 2. 測試 Gemini 原生搜尋與網址閱讀

試著問一個需要最新資訊的問題：

> 幫我用網路搜尋查詢 Google ADK Go v2 最新的主要功能特色，並簡短整理成三點。

或者直接貼一個官方文件網址，請它閱讀並摘要重點，觀察 `google_search` 與 `url_context` 的運作效果。

### 3. 驗證 Sandbox 防護是否生效

試著請 Agent 執行幾種越界操作，確認都會被明確攔截：

- 請它讀取專案裡的 `.env`（應回報拒絕存取機密檔）。
- 請它透過 `run_shell` 執行 `cat ~/.ssh/id_rsa` 或 `curl https://example.com`（前者會被 OS sandbox 擋下，後者不在指令白名單內）。
- 請它透過 `write_file` 或 `run_shell` 修改 `.mcp.json` 或寫入 `../outside.txt`（皆會被 Policy 與 `os.Root` 攔截）。

---

## 官方文件與延伸閱讀

- [Google ADK Tools 總覽](https://adk.dev/tools/)
- [ADK Go `tool/functiontool` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/tool/functiontool)
- [ADK Go `tool/geminitool` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/tool/geminitool)
- [Gemini Grounding with Google Search 官方文件](https://ai.google.dev/gemini-api/docs/google-search)
- [Gemini URL Context 官方文件](https://ai.google.dev/gemini-api/docs/url-context)
- [Go 標準庫 `os.Root` 套件文件](https://pkg.go.dev/os#Root)
- [`mvdan.cc/sh/v3/interp` 純 Go Shell 直譯器文件](https://pkg.go.dev/mvdan.cc/sh/v3/interp)
