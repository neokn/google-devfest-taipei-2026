# 第八階段：實戰一 — 讀取 `AGENTS.md` 作為 System Prompt

從這個階段開始，我們要正式用前面七個階段打造好的 `goost` CLI，**讓它幫自己開發新功能**，並搭配 `/reload` 即時驗證與原地生效。第一個實戰功能是支援讀取專案根目錄的 **`AGENTS.md`**，在啟動時載入並併入 System Prompt。

## 學習目標

1. 實際操作「把需求交給 `goost`，由它自己分派規劃、實作與測試 → `/reload` 原地重啟 → 實測驗證」的開發循環。
2. 理解 `AGENTS.md`（常駐專案規範）與 `SKILL.md`（按需載入工作手冊）的差異與互補。
3. 以安全邊界（`os.Root`、大小上限、缺失容錯）將專案指令併入 ADK `Instruction`。

---

## `AGENTS.md` 與 `SKILL.md` 的分工

| 比較項目 | `AGENTS.md` | `SKILL.md`（第五階段） |
| --- | --- | --- |
| **載入時機** | 啟動時即載入，每輪對話常駐於 System Prompt | 按需載入（Progressive Disclosure） |
| **適合放什麼** | 整個專案共通的規範、回覆語言、架構紅線、常用指令 | 特定任務才需要的操作步驟與檢查清單 |
| **寫作原則** | 精簡高密度，避免佔用過多常駐 token | 可細拆流程並附 `references/` 細節檔 |

---

## 功能規格

讓 `goost` 實作前，先把需求與邊界定清楚：

1. **檔案位置與安全讀取**：啟動時從工作目錄讀取 `AGENTS.md`；必須透過 `os.Root` 讀取，防止指向工作目錄外的 symlink 把本機機密帶進 System Prompt。
2. **缺檔容錯**：工作目錄沒有 `AGENTS.md`（或檔案為空白）時不報錯，照常使用原本的系統指令。
3. **附加而非覆蓋**：有內容時，將 `AGENTS.md` 附加在原本的 `Instruction` 後方（加上明確標題分隔），保留原本的角色定義與 Sub-agent 委派規則。
4. **大小上限**：限制最大讀取長度（例如 32 KB，超過時截斷並標記），避免誤放大型檔案塞爆每輪對話的 context window。
5. **作用範圍一致**：確認載入後的專案規則只加在 Coordinator，還是同時提供給 `planner` / `executor`（建議至少讓實際執行與規劃的子代理也能看到專案規範）。
6. **狀態可見（加分）**：在 `/status` 顯示是否已載入 `AGENTS.md`（例如 `agents.md loaded` 或 `agents.md none`）。

---

## 關鍵設計與程式碼關聯

### 1. 透過 `os.Root` 安全讀取 `AGENTS.md`

```go
data, err := root.ReadFile("AGENTS.md")
if errors.Is(err, os.ErrNotExist) {
	return "", nil // 沒有 AGENTS.md 不是錯誤
}
content := strings.TrimSpace(truncate(data, 32*1024))
```

### 2. 併入 `llmagent.Config.Instruction`

```go
func composeInstruction(base, agentsMD string) string {
	if agentsMD == "" {
		return base
	}
	return base + "\n\n## Project Instructions (AGENTS.md)\n\n" + agentsMD
}

// 傳入 Root Agent 與需要遵守專案規範的 Sub-agents
ag, _ := llmagent.New(llmagent.Config{
	Name:        "goost",
	Model:       llm,
	Instruction: composeInstruction(CoordinatorInstruction, agentsMD),
	SubAgents:   subAgents,
})
```

---

## 動手玩 CLI：用 `goost` 幫自己加上這個功能

### 步驟 1：啟動 `goost` 並交代需求

```bash
./make.sh run
```

在 TUI 輸入以下需求，`goost` 會自己決定何時交給 `planner` 規劃、`executor` 實作與測試：

> 幫 goost 新增讀取工作目錄 `AGENTS.md` 的功能：啟動時透過既有的 `os.Root` 讀取，不存在或內容空白時不報錯，超過 32 KB 截斷，附加在系統指令後方，讓 `planner` 與 `executor` 也看得到，並在 `/status` 顯示是否載入。補上單元測試，涵蓋存在、不存在、內容為空、超過上限截斷，以及 symlink 逃逸被拒絕，最後確認 `go test ./...` 全數通過。

完成後檢視它改了哪些檔案、測試是否全數通過，再進下一步。

### 步驟 2：原地重載生效

在 TUI 直接輸入：

```text
/reload
```

等待 `go build`、`go vet`、`go test` 全部綠燈並原地重啟。

### 步驟 3：實測 `AGENTS.md` 行為

在工作目錄建立一份容易肉眼驗證的 `AGENTS.md`：

```markdown
# Project Rules

- 一律使用台灣繁體中文回覆。
- 每則最終回覆的最後一行都加上 `[AGENTS.md OK]`。
```

重新啟動（或執行 `/reload`）後：

1. 輸入 `/status`，確認顯示已載入 `AGENTS.md`。
2. 隨意問一個問題，確認回覆結尾真的出現 `[AGENTS.md OK]`。
3. 移除測試用的 `AGENTS.md` 再重啟，確認沒有檔案時程式依舊正常運作。

---

## 官方文件與延伸閱讀

- [AGENTS.md 開放慣例（agents.md）](https://agents.md/)
- [ADK Go `agent/llmagent` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/agent/llmagent)
- [Go 標準庫 `os.Root` 套件文件](https://pkg.go.dev/os#Root)
