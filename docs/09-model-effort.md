# 第九階段：實戰二 — 新增 `/model` 與 `/effort` 即時切換設定

不同任務對速度、成本與推理深度的需求差很多：查一個小問題時不需要開最高思考強度，但做複雜重構或除錯時又希望模型多想幾步。本階段繼續用 `goost` 替自己加上 **`/model`** 與 **`/effort`** 兩個 TUI 指令，在對話期間隨時切換模型與思考強度。

## 學習目標

1. 在 TUI 中新增帶參數的 Slash Command（`/model` 與 `/effort`）並同步更新狀態列與 `/status`。
2. 認識 `google.golang.org/genai` 的 `ThinkingLevel` 設定，並確保切換後同時套用到 Root Agent 與所有 Sub-agents / Workflow 成員。
3. 理解在 ADK Go 中重建 Agent 時，「重置 Session」與「跨重建保留 Session」兩種設計取捨。

---

## 功能規格

### 1. `/model` 指令

- `/model`（不帶參數）：顯示目前使用的模型名稱與切換用法。
- `/model <model-name>`：將目前模型切換為指定名稱（例如不同世代或輕量版 Gemini 模型），立即更新底部狀態列與 `/status`，於下一則訊息生效。

### 2. `/effort` 指令

- `/effort`（不帶參數）：顯示目前的思考強度與合法選項。
- `/effort <level>`：大小寫不敏感接受四種等級，對應 `genai.ThinkingLevel` 常數：
  - `minimal` → `genai.ThinkingLevelMinimal`
  - `low` → `genai.ThinkingLevelLow`
  - `medium` → `genai.ThinkingLevelMedium`
  - `high` → `genai.ThinkingLevelHigh`（預設）
- 輸入不在清單內的值時，顯示明確的錯誤與合法選項，不更動目前設定。
- （選配）同步支援啟動參數 `--effort` 與環境變數 `GOOST_EFFORT`。

---

## 兩個最關鍵的設計眉角

### 1. 切換後必須重建 Agent，且同步傳給所有 Sub-agents

在 ADK Go 中，`Model` 與 `ThinkingConfig` 是在建立 `llmagent` 時設定進去的（包含底下的 `planner`、`executor` 與三個 Workflow 成員）。因此切換 `/model` 或 `/effort` 時不能只改 TUI 上顯示的字串，還需要：

- 把新的 `model` 與 `thinkingLevel` 傳入建立 `SendPrompt` 的工廠函式；
- 清空 TUI 裡已快取的 `sendPrompt` 實例，讓下一則訊息透過 `ensure()` 以新設定重新組裝；
- 確保 `ThinkingLevel` **同時**傳進 Root Agent 與 `SubAgentOptions`，避免只改到 Coordinator，實際幹活的 `executor` 還停在舊的 effort。

### 2. 重建 Agent 時，對話紀錄（Session）怎麼辦？

```mermaid
flowchart LR
    Switch["執行 /model 或 /effort"] --> A["方案 A（簡潔版）<br/>重建 Assistant 與新 Session<br/>介面明確提示已開啟新上下文"]
    Switch --> B["方案 B（進階版）<br/>外提共用 session.Service 與 sessionID<br/>只重建 Agent + Runner，無縫延續對話"]
```

- **方案 A（推薦先完成）**：清空 `sendPrompt` 讓下一次呼叫直接重建整個 `Assistant`，並在系統訊息明確寫出「已切換設定並開啟新對話上下文」，做到介面誠實不誤導。
- **方案 B（Bonus 挑戰）**：把 `session.InMemoryService()` 與 `sessionID` 提升到比 `Assistant` 更外層保存，切換設定時用同一個 `SessionService` 與 `sessionID` 重建 `llmagent` 與 `runner`，即可在不遺失對話歷史的情況下中途換模型或調思考強度。

---

## 關鍵設計與程式碼關聯

### 1. 將 `/effort` 字串解析為 `genai.ThinkingLevel`：分兩層做

archtest 不准 presentation（`tui`、`cli`）import `google.golang.org/...`，所以 TUI 裡不能出現 `genai.ThinkingLevel`。做法是拆成兩步：

```go
// internal/presentation/cli：只認得名稱，TUI 與 --effort 共用
var Efforts = []string{"minimal", "low", "medium", "high"}

func ParseEffort(raw string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(raw))
	if slices.Contains(Efforts, e) {
		return e, nil
	}
	return "", fmt.Errorf("unknown effort %q (choose: %s)", raw, strings.Join(Efforts, ", "))
}

// internal/infrastructure/adk：名稱轉成 Gemini 的思考等級，只在這裡做一次
var thinkingLevels = map[string]genai.ThinkingLevel{
	"minimal": genai.ThinkingLevelMinimal,
	"low":     genai.ThinkingLevelLow,
	"medium":  genai.ThinkingLevelMedium,
	"high":    genai.ThinkingLevelHigh,
}
```

### 2. 建立 Agent 時同時套用最新 `Model` 與 `ThinkingLevel`

```go
llm, _ := gemini.New(ctx, gemini.Config{Model: runtimeModel, ...})

subAgents, _ := adk.BuildSubAgents(llm, adk.SubAgentOptions{
	ThinkingLevel: runtimeEffort, // 同步套用到 planner、executor 與所有 workflow 成員
	ReadOnlyTools: readOnly,
	Tools:         rt.tools,
	Toolsets:      rt.toolsets,
	WebTools:      webTools,
})

assistant, _ := adk.New(ctx, llm, adk.Options{
	Instruction:   instruction,
	ThinkingLevel: runtimeEffort, // 套用到 Coordinator
	SubAgents:     subAgents,
})
```

### 3. TUI 解析指令並重置快取讓下輪生效

比對指令時要比對完整名稱：`strings.HasPrefix(text, "/model")` 會把 `/models` 也當成 `/model`。

```go
// isCommand 只接受「指令本身」或「指令加空白再接參數」
func isCommand(text, name string) bool {
	return text == name || strings.HasPrefix(text, name+" ")
}

case isCommand(text, "/effort"):
	m.setEffort(strings.TrimSpace(strings.TrimPrefix(text, "/effort")))

func (m *Model) setEffort(raw string) {
	effort, err := cli.ParseEffort(raw)
	if err != nil {
		// 先驗證：無效值只報錯，設定與已建好的 Assistant 都不動
		m.addError(err.Error() + "; effort stays " + m.settings.Effort + ".")
		return
	}
	if effort == m.settings.Effort {
		return // 值沒變就不重置，免得平白丟掉對話
	}
	m.settings.Effort = effort
	m.dropSendPrompt() // 清掉快取，下一則訊息以新設定重建（新的 Session）
}
```

`/model` 同理。送出訊息時把當下的 `settings` 交給 `NewSendPrompt(ctx, settings)` 工廠，`main` 再把它蓋回 `cli.Config` 的 `Model` 與 `Effort`。

---

## 動手玩 CLI：用 `goost` 幫自己加上這兩個指令

### 步驟 1：啟動 `goost` 並交代需求

啟動 `./make.sh run`，輸入：

> 幫 goost 的 TUI 新增 `/model [name]` 與 `/effort [minimal|low|medium|high]` 兩個指令，能查看與切換模型和思考強度。切換後底部狀態列、`/status`、`/help` 都要更新，新的 `ThinkingLevel` 要一併傳到 Root Agent 與所有 Sub-agents；切換時重建 Assistant 並開新 Session，在畫面上明確提示已開啟新的對話上下文。補上單元測試，涵蓋查詢、合法切換、無效 effort 拒絕、狀態顯示，以及重建 Assistant 時帶入新參數，最後確認 `go test ./...` 通過。

### 步驟 2：原地重載生效

```text
/reload
```

### 步驟 3：實測驗證

重啟後在 TUI 依序測試：

1. 輸入 `/help` 與 `/status`，確認新指令與目前 `model` / `effort` 都有列出。
2. 輸入 `/effort invalid`，確認會報錯並列出 `minimal, low, medium, high`，且原設定不變。
3. 輸入 `/effort minimal` 問一個簡單問題，再切回 `/effort high` 問一個需要分析程式碼的問題，觀察底部狀態列變化與回覆速度／深度差異。
4. 輸入 `/model <另一個可用的 Gemini 模型>` 並提問，驗證新模型可正常串流回覆。

> **進階挑戰**：完成基本版後，再請 `goost` 把它升級成**方案 B**（共用 `session.Service` 與 `sessionID`），實測先告訴它一個暗號、執行 `/effort low` 切換後再問它剛剛的暗號，確認對話上下文沒有遺失！

---

## 官方文件與延伸閱讀

- [Gemini Thinking（思考模式與等級）官方文件](https://ai.google.dev/gemini-api/docs/thinking)
- [Google Gen AI Go SDK `ThinkingLevel` 定義](https://pkg.go.dev/google.golang.org/genai#ThinkingLevel)
- [ADK Go `agent/llmagent` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/agent/llmagent)
- [ADK Go `session` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/session)
