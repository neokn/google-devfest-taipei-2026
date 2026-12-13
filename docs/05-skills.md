# 第五階段：Skills（Agent Skills 與漸進式載入）

當 Agent 有了本地工具與 MCP 之後，下一個常見痛點是 **System Prompt 過度膨脹**：一旦把 Code Review 清單、Commit 撰寫規範、部署流程、除錯 SOP 全部塞進 `Instruction`，不只每輪對話都在燒 token，無關規則還會分散模型的注意力。本階段介紹如何透過 **Agent Skills（`SKILL.md`）** 與 ADK Go 的 **`skilltoolset`**，讓專業知識按需載入。

## 學習目標

1. 理解 **Progressive Disclosure（漸進式揭露）** 如何節省 context window 並提高規則遵循度。
2. 釐清 **Tools、MCP 與 Skills** 三者的分工界線。
3. 使用 ADK Go 的 `skilltoolset` 載入本地技能目錄，並動手撰寫一份自己的 `SKILL.md`。

---

## 為什麼需要 Skills？Progressive Disclosure 三層載入

Agent Skills 把每一份領域工作流程封裝成獨立資料夾，透過 ADK `skilltoolset` 自動暴露三個工具（`list_skills`、`load_skill`、`load_skill_resource`），讓模型分三層按需讀取：

```mermaid
flowchart LR
    L1["L1：索引摘要<br/>自動注入 system instruction<br/>（list_skills 可再查詢）<br/>只讀 name + description"] -->|"任務符合描述才載入"| L2["L2：工作步驟<br/>load_skill<br/>讀取 SKILL.md 正文"]
    L2 -->|"正文要求參考附件才載入"| L3["L3：延伸資源<br/>load_skill_resource<br/>讀取 references/ 檢查表或範本"]
```

- **L1（低成本常駐索引）**：`skilltoolset` 會在每次呼叫模型時，自動把所有技能的 `name` 與 `description`（`<available_skills>` XML）附加到 system instruction；`list_skills` 則是讓模型需要時能再查一次同一份清單。模型一開始只需要知道「有哪些技能」與「何時該用」，消耗極少 token。
- **L2（按需載入 SOP）**：只有使用者提出相關任務（例如「幫我寫 commit message」或「審查這段 Go 程式」）時，才載入對應的 `SKILL.md` 完整指令。
- **L3（細節隨用隨取）**：較長的檢查清單或規範放在 `references/` 底下，需要時再用 `load_skill_resource` 讀取。

---

## Tools vs. MCP vs. Skills 怎麼分工？

| 概念 | 在 Agent 裡的角色 | 解決什麼問題 | 舉例 |
| --- | --- | --- | --- |
| **Tools（`functiontool` / `geminitool`）** | 內建手腳 | 執行專案核心的本機動作或模型原生能力 | `read_file`、`edit_file`、`run_shell`、`google_search` |
| **MCP（`mcptoolset`）** | 外接擴充埠 | 用標準協定連接外部系統與第三方服務 | 查資料庫、讀 Issue Tracker、操作外部 API |
| **Skills（`skilltoolset`）** | 專業操作手冊（SOP） | 教導模型**何時與如何組合工具**完成特定任務與輸出格式 | Commit 規範、Go Code Review 檢查流程、團隊發布手冊 |

簡單記憶法：**Tools 與 MCP 決定 Agent「能做什麼」；Skills 決定 Agent「該怎麼做好」**。

---

## `SKILL.md` 目錄結構與寫法

每個 Skill 是一個以技能名稱命名的資料夾，結構遵循開放的 [Agent Skills 規格](https://agentskills.io/)：

```text
skills/
├── commit-message/
│   └── SKILL.md
└── go-code-review/
    ├── SKILL.md
    └── references/
        └── checklist.md
```

一份標準的 `SKILL.md` 由 **YAML Frontmatter** 與 **Markdown 指令正文**組成：

```markdown
---
name: go-code-review
description: Structured Go code review focusing on correctness, error handling, concurrency safety, and Explicit Architecture layer boundaries.
---

# Go Code Review

When reviewing Go code in this repository, follow these steps in order:

1. Load `references/checklist.md` using `load_skill_resource` before writing your review.
2. Inspect the target files (and nearby `*_test.go` files) with `list_files` and `read_file`.
3. Evaluate the code against every section of the checklist, prioritizing real bugs, boundary violations, and resource leaks over style nitpicks.
4. Report findings grouped by severity (`P1` bugs/security, `P2` design/boundary/reliability, `P3` minor improvements), citing exact file paths and line numbers, followed by concrete fixes.
```

上面就是本專案 `skills/go-code-review/SKILL.md` 的完整內容。載入時有幾條硬性規則：`name` 必須與資料夾名稱完全相同（否則啟動就報錯），只能用小寫英數與連字號（最長 64 字元）；`description` 必填（最長 1024 字元）；除了 `name`、`description`，只接受 `license`、`compatibility`、`metadata`、`allowed-tools` 這幾個選填欄位，其他欄位會被拒絕。`references/` 之外，`assets/` 與 `scripts/` 也是 `load_skill_resource` 可讀的資源目錄。

### 寫好 Skill 的三個重點

1. **`description` 要寫清楚觸發時機**：模型在 L1 階段只看 `name` 與 `description`，描述越明確，越不容易誤觸發或漏觸發。
2. **步驟明確、可執行**：直接指明該用哪些工具、先後順序、以及最後輸出格式，避免空泛口號。
3. **長清單拆進 `references/`**：把幾十條細項檢核放進參考檔，讓 `SKILL.md` 保持精簡好維護。

---

## 目錄探索與安全重點

### 探索順序與合併來源

專案預設會依序檢查工作目錄（啟動 `goost` 的目錄）底下的 `skills/`、`.agents/skills/` 與 `.goost/skills/`，不存在的預設目錄會直接略過。也可以透過 `--skills` 或環境變數 `GOOST_SKILLS_DIR` 指定一個或多個目錄（以作業系統路徑分隔符號串接，兩者都有設時以 `--skills` 為準）；指定之後會**取代**上述預設目錄而非追加，相對路徑以工作目錄為基準，且指定的目錄必須存在並且是資料夾，否則啟動即報錯。

目錄確定後，每個目錄各建一個 `skill.NewFileSystemSource`（只掃描該目錄的第一層子資料夾）；超過一個目錄時才用 `skill.NewMergedSource` 合併（只有一個目錄就直接使用該來源）。接著在啟動階段先執行一次 `ListFrontmatters` 檢查語法、`name` 與資料夾名稱是否一致，以及跨目錄的重複名稱，有問題立刻報錯而非等到對話途中才失敗；沒有 `SKILL.md` 的子資料夾會被略過。

### 安全提醒：用 `os.Root` 封鎖 Symlink 逃逸

`skilltoolset` 讀取技能檔時通常運行在工具沙盒之外。如果直接傳入 `os.DirFS(dir)`，Go 的 `os.DirFS` 會跟隨目錄內的符號連結（symlink），惡意或誤建的 symlink 可能藉此讀取到 `~/.ssh` 或 `.env`。

改用 `os.OpenRoot(dir)` 並傳入 `root.FS()`，就能確保所有 Skill 檔案與 `references/` 都嚴格限制在該 skills 目錄（例如 `./skills`）內：指向目錄外的 symlink 與 `..` 路徑都會被拒絕。

---

## 關鍵程式碼：建立 ADK `SkillToolset` 並掛載到 Agent

每個目錄透過 `os.OpenRoot` 鎖定後交給 `skill.NewFileSystemSource`，合併並驗證 frontmatter，最後包成 `skilltoolset`。下面是 `internal/infrastructure/skills` 套件 `Load` 的**簡化版**（省略錯誤處理與單一目錄時不合併的分支）：

```go
var sources []skill.Source
for _, dir := range dirs {
	// 以 os.OpenRoot 限制讀取範圍，防止 symlink 跳出技能目錄
	root, _ := os.OpenRoot(dir)
	sources = append(sources, skill.NewFileSystemSource(root.FS()))
}

src := skill.NewMergedSource(sources...)
_, _ = src.ListFrontmatters(ctx) // 啟動時先驗證語法與重複名稱

skillTS, _ := skilltoolset.New(ctx, skilltoolset.Config{Source: src})
```

`skilltoolset` 提供 `list_skills`、`load_skill`、`load_skill_resource` 三個工具，並在掛載它的 Agent 每次呼叫模型時，把技能索引附加到該 Agent 的 system instruction。實際專案裡，`cmd/goost/main.go` 的 `attachSkills` 把 `Catalog.Toolset()` 加進 `rt.toolsets`；這份 `Toolsets` 再經由 `adk.BuildSubAgents` 的 `SubAgentOptions.Toolsets` 交給 **`executor`** 與 **`planner`** 子 Agent（以及 `implement_and_verify` 流程裡的 `implementer`）；`attachSkills` 同時把 skills toolset 單獨記進 `rt.skillToolsets`，再由 `subAgentOptions` 填入 `SubAgentOptions.SkillToolsets`，讓 `verifier` 只拿到 skills、不拿到 MCP：

```go
// internal/infrastructure/adk/subagents.go（節錄，省略錯誤處理與其他欄位）
executor, _ := llmagent.New(llmagent.Config{
	Name:     ExecutorName,
	Model:    llm,
	Tools:    opts.Tools,
	Toolsets: opts.Toolsets, // 含 skilltoolset 與 MCP toolset
	// ...
})
```

根 Agent（coordinator）本身沒有掛 skills 工具，所以它的 system instruction 裡**沒有**技能索引；它只依 `CoordinatorInstruction` 的字面規則（例如使用者要「套用 skills」、執行指令時 `transfer_to_agent` 給 `executor`）決定交給誰。`planner` 與 `verifier` 有 skills 工具（`verifier` 只有 skills，沒有 MCP），但 `plan_and_review`、`parallel_review` 的成員同樣**不會**有 skills 工具。

---

## 動手操作與驗證

### 1. 查看目前載入的 Skills

啟動 TUI（`./make.sh run`），輸入內建指令：

```text
/skills
/status
```

`/skills` 會列出目前已探索到的技能名稱與說明（本專案內建 `commit-message`、`go-code-review`）；`/status` 則顯示目前的模型、認證方式，以及技能數量與名稱（不含說明）。沒有任何技能時會顯示 `No skills loaded.`（`/status` 則是 `skills none`）。

### 2. 觀察漸進式載入流程

在 TUI 或 `--web` 中試試這兩個提問：

- **觸發 `commit-message`**：
  > 幫我根據目前的 git 變更，草擬一份 commit message。
- **觸發 `go-code-review`（含 L3 資源載入）**：
  > 請使用 go-code-review skill，幫我針對這個專案做一次 Go code review。

觀察工具呼叫序列：根 Agent 會先 `transfer_to_agent` 交給 `executor`（skills 工具掛在 `executor`、`planner`，以及 `implement_and_verify` 流程的 `implementer` 與 `verifier` 上），接著 `executor` 呼叫 `load_skill`，需要時再 `load_skill_resource`，並結合 `read_file` / `list_files` / `run_shell` 產出符合規範的結果。因為技能索引已經在 system instruction 裡，模型通常不必先呼叫 `list_skills`，這個工具只是備用。

> 提示：根 Agent 看不到技能索引，只能依 `CoordinatorInstruction` 決定轉給誰；例如「code review」類請求會被導向沒有 skills 工具的 `parallel_review`，「分析程式碼、規劃」類請求會被導向 `planner`。`planner` 雖然也有 skills 工具，但沒有 `run_shell`、`write_file`、`edit_file`，需要跑指令或改檔的 skill 仍應點名走 `executor`。所以上面的提問刻意點名 skill，讓根 Agent 改走 `executor`。實際路由由模型判斷：若工具呼叫序列裡看到的是 `parallel_review` 而不是 `load_skill`，請在提問中明確指定要用哪個 skill（包括 `commit-message`）。

### 3. 寫一個自己的 Skill

在 `skills/` 底下新增一個資料夾與 `SKILL.md`（例如 `skills/explain-architecture/SKILL.md`），寫好 frontmatter（`name` 必須與資料夾名稱相同，例如 `explain-architecture`；另有 `description`）與分析步驟，重新啟動 `./make.sh run` 後輸入 `/skills` 確認它已自動生效，並用自然語言觸發測試（提問時請像上面一樣點名這個 skill，讓根 Agent 轉給 `executor`）。

---

## 官方文件與延伸閱讀

- [Google ADK Agent Skills 官方文件](https://adk.dev/skills/)
- [ADK Go `tool/skilltoolset` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/tool/skilltoolset)
- [ADK Go `tool/skilltoolset/skill` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/tool/skilltoolset/skill)
- [Agent Skills 開放規格（agentskills.io）](https://agentskills.io/)
- [Go 標準庫 `os.Root` 套件文件](https://pkg.go.dev/os#Root)
