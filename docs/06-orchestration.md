# 第六階段：Sub-agents 與 Workflow Orchestration

當 Agent 的工具越來越多，把「規劃、改檔、審查、驗證」全部塞在同一個 Agent 裡，容易出現指令互相干擾、權限過大（例如只請它規劃卻順手改檔），或流程不穩定的問題。本階段介紹如何用 Google ADK Go 把單一 Agent 拆成 **Coordinator + 專職 Sub-agents**，並搭配 **Sequential / Parallel / Loop** 三種確定性 Workflow Agent 編排複雜任務。

## 學習目標

1. 以**權限最小化**拆分不改本機檔案的 `planner` 與具寫入能力的 `executor`，由根 Agent 透過 `transfer_to_agent` 動態委派。
2. 理解「LLM 動態路由」與「確定性 Workflow Agent」的差異，掌握 `sequentialagent`、`parallelagent`、`loopagent` 與 `exitlooptool` 的組合方式。
3. 處理 Multi-Agent 的實務細節：防止 Workflow 成員中途跳出、以及併發串流輸出防交錯。

---

## 整體編排架構

根 Agent `goost` 轉為協調者（Coordinator），本身不直接執行寫入動作，而是依任務性質交給對應的子代理或工作流：

```mermaid
flowchart TB
    Root["goost (Coordinator)<br/>依意圖呼叫 transfer_to_agent"]

    Root --> Planner["planner<br/>(本機唯讀：list_files / read_file / 網路搜尋 / MCP / Skills)"]
    Root --> Executor["executor<br/>(全權限：檔案 / run_shell / MCP / Skills)"]

    Root --> Seq["plan_and_review<br/>(SequentialAgent · 唯讀)"]
    Seq --> D["plan_drafter"] --> R["plan_reviewer"]

    Root --> Par["parallel_review<br/>(ParallelAgent · 唯讀)"]
    Par --> Sec["security_reviewer"]
    Par --> Perf["performance_reviewer"]

    Root --> Loop["implement_and_verify<br/>(LoopAgent · 上限 3 輪)"]
    Loop --> Imp["implementer<br/>(修改程式碼)"] --> Ver["verifier<br/>(跑 build/test + exit_loop)"]
    Ver -.->|"未通過則重跑"| Imp
```

---

## 兩種編排策略：動態委派 vs. 確定性 Workflow

| 比較面向 | LLM 動態委派（`SubAgents`） | 確定性 Workflow Agent |
| --- | --- | --- |
| **決策方式** | 由 Coordinator 依指令與各成員的 `Description` 呼叫 `transfer_to_agent` | 執行順序寫死在程式結構中，不靠 LLM 臨場決定下一步 |
| **適用場景** | 開放式任務分流（單純規劃 vs. 執行操作） | 固定流程（起草再審、多角度併發審查、修改後反覆測試） |
| **安全與可控性** | 透過拆分工具清單達成權限隔離（如 `planner` 拿不到寫入工具） | 可設 `MaxIterations` 防止無窮迴圈，並鎖定成員跑完流程不中途跳出 |

### 實務設計重點

1. **工具邊界即權限邊界**：不要只在 Prompt 叫 `planner` 或 `verifier`「不要改檔」，而是根本不把 `write_file`、`edit_file` 傳給它們。Gemini 內建的 `google_search` 與 `url_context` 只讀取公開網頁，可安全共享給本機唯讀的角色。`planner` 另外掛了 MCP 與 Skills、`verifier` 另外掛了 Skills（不含 MCP）；`planner` 仍不能改本機檔案或跑指令，`verifier` 仍不能改檔（只有 `run_shell` 用來跑 build/test），但 MCP 工具可能對外部系統產生副作用，這部分不在本機工具邊界之內。
2. **鎖住 Workflow 成員不亂跳**：Workflow 裡的子 Agent 應設 `DisallowTransferToParent: true` 與 `DisallowTransferToPeers: true`，讓整條管線確定跑到結束，下一輪對話再自動回到 Coordinator。
3. **併發串流防交錯**：`parallelagent` 內的 `security_reviewer` 與 `performance_reviewer` 會同時推論，若把兩者的 `Partial` 片段直接印出來會互相穿插。事件轉換層對併發成員略過 `Partial`、只輸出完整結果，就能保持畫面整潔。
4. **每次建立新 Root Agent 要重建 Sub-agents**：ADK 在掛載 `SubAgents` 時會將每個子代理綁定到單一父代理，因此不能把同一組子代理實例重複掛給多個 Root Agent。

---

## 關鍵程式碼

### 1. 組裝 Coordinator、`planner`（本機唯讀）與 `executor`（全權限）

```go
// 本機唯讀規劃者：本地只拿 list_files、read_file，另有 Gemini 網路工具與 MCP、Skills
planner, _ := llmagent.New(llmagent.Config{
	Name:        "planner",
	Description: "Analyzes the repository without editing files or running commands, can consult MCP tools and skills, and produces a numbered execution plan.",
	Model:       llm,
	Tools:       slices.Concat(readOnlyTools, webTools),
	Toolsets:    toolsets, // MCP + Skills；仍沒有 write_file / edit_file / run_shell
})

// 執行者：擁有完整本地工具、網路工具、MCP 與 Skills
executor, _ := llmagent.New(llmagent.Config{
	Name:        "executor",
	Description: "Executes concrete tasks using workspace tools, MCP tools, and skills.",
	Model:       llm,
	Tools:       slices.Concat(allTools, webTools),
	Toolsets:    toolsets, // MCP + Skills
})

// 根 Agent 擔任協調者，透過 SubAgents 自動取得 transfer_to_agent 能力
root, _ := llmagent.New(llmagent.Config{
	Name:        "goost",
	Model:       llm,
	Instruction: CoordinatorInstruction,
	SubAgents:   append([]adkagent.Agent{planner, executor}, workflows...),
})
```

### 2. 三種確定性 Workflow（Sequential / Parallel / Loop）

先用共用設定建立 Workflow 成員，鎖住不讓成員中途轉移控制權：

```go
// Workflow 成員共通設定：跑完自己這一步，不中途轉移
llmagent.Config{
	Name:                     name,
	Model:                    llm,
	Tools:                    memberTools,
	DisallowTransferToParent: true,
	DisallowTransferToPeers:  true,
}
```

再將成員組成三種確定性工作流：

```go
// 1. Sequential：先起草計畫，再由審查者挑錯修訂（皆為唯讀）
planAndReview, _ := sequentialagent.New(sequentialagent.Config{
	AgentConfig: adkagent.Config{
		Name:      "plan_and_review",
		SubAgents: []adkagent.Agent{planDrafter, planReviewer},
	},
})

// 2. Parallel：同時進行安全審查與效能審查（皆為唯讀）
parallelReview, _ := parallelagent.New(parallelagent.Config{
	AgentConfig: adkagent.Config{
		Name:      "parallel_review",
		SubAgents: []adkagent.Agent{securityReviewer, performanceReviewer},
	},
})

// 3. Loop：修改程式碼 → 跑測試驗證 → 通過才呼叫 exit_loop 跳出（最多 3 輪）
exitLoop, _ := exitlooptool.New() // 掛到 verifier 的 Tools 中

implementAndVerify, _ := loopagent.New(loopagent.Config{
	AgentConfig: adkagent.Config{
		Name:      "implement_and_verify",
		SubAgents: []adkagent.Agent{implementer, verifier},
	},
	MaxIterations: 3,
})
```

### 3. 併發成員串流防交錯

在將 ADK `*session.Event` 轉交給介面層時，跳過併發成員的 `Partial` 片段，只保留它們完成後的完整回覆：

```go
var parallelMembers = map[string]bool{
	"security_reviewer":    true,
	"performance_reviewer": true,
}

if ev.Partial && parallelMembers[ev.Author] {
	return assistant.Event{}, false // 等完整事件再一次呈現，避免兩邊文字交錯
}
```

---

## 動手操作與驗證

建議搭配 **ADK Developer Web UI（`./make.sh run --web`）** 觀察 Agent Graph 與 Trace，或直接在 TUI（`./make.sh run`）看每段訊息開頭的 Author 標籤切換：

1. **測試不改檔的委派（`planner`）**：
   > 分析這個專案目前的工具結構，給我一份新增工具的步驟計畫，先不要修改任何檔案。
   - 觀察 `transfer_to_agent` 切換到 `planner`，且只呼叫讀取類工具（`list_files`、`read_file`、網路搜尋；有設定 MCP 或 Skills 時也可能用到它們），不會出現 `write_file`、`edit_file`、`run_shell`。

2. **測試順序工作流（`plan_and_review`）**：
   > 幫我起草一份幫 TUI 加上新指令的計畫，並在動手前先審查修正這份計畫。
   - 觀察依序出現 `plan_drafter` → `plan_reviewer` 兩段回覆。

3. **測試併發工作流（`parallel_review`）**：
   > 幫我對目前專案做一次安全性與效能的 code review。
   - 觀察 `security_reviewer` 與 `performance_reviewer` 同時執行並分別輸出完整報告，且文字不會互相交錯。

4. **測試驗證迴圈（`implement_and_verify`）**：
   > 幫我補一個簡單的單元測試並跑 `go test` 驗證直到通過。
   - 觀察 `implementer` 修改檔案後交給 `verifier` 執行測試，通過後呼叫 `exit_loop` 結束迴圈。

---

## 官方文件與延伸閱讀

- [Google ADK 官方文件站（adk.dev）](https://adk.dev/)
- [ADK Go `agent/llmagent` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/agent/llmagent)
- [ADK Go `workflowagents/sequentialagent` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/agent/workflowagents/sequentialagent)
- [ADK Go `workflowagents/parallelagent` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/agent/workflowagents/parallelagent)
- [ADK Go `workflowagents/loopagent` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/agent/workflowagents/loopagent)
- [ADK Go `tool/exitlooptool` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/tool/exitlooptool)
