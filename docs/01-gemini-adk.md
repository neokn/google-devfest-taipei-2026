# 第一階段：接通 Gemini 與 Google ADK Go

本階段目標是完成本機環境設定，透過 **Google ADK Go（v2）** 接通 **Gemini** 模型，並弄清楚 **ADC（Vertex AI）** 與 **API Key（Gemini Developer API）** 的差異與選用時機。

## 學習目標

1. 理解 Google ADK Go 中 `Model`、`LlmAgent`、`Session` 與 `Runner` 的分工。
2. 完成 Gemini 連線設定（Vertex AI ADC 或 Gemini API Key 二擇一）。
3. 判斷不同場景（個人實驗、團隊開發、CI/CD、正式環境）該選用哪種認證方式。

---

## ADK Go 的最小執行迴圈

在 Google ADK Go 裡，與 LLM 對話不是直接送出單一 HTTP 請求，而是透過四個核心元件（Model、LlmAgent、Session、Runner）組成的執行迴圈：

```mermaid
flowchart LR
    U["使用者訊息"] --> R["Runner"]
    R <--> S["Session Service<br/>(保存對話紀錄與狀態)"]
    R --> A["LlmAgent<br/>(模型 + 系統指令 + 工具)"]
    A --> M["Gemini Model<br/>(Vertex AI / Gemini API)"]
    M --> A
    A --> R
    R --> E["Event 串流<br/>(Partial 文字 / 最終回覆 / 工具事件)"]
```

- **Model（`model.LLM`）**：封裝底層模型與連線設定，決定連向 Vertex AI 或 Gemini Developer API。
- **LlmAgent（`llmagent`）**：定義 Agent 的名稱、系統指令（`Instruction`）、推論設定（例如 `ThinkingConfig`），以及後續階段會掛上的工具與子代理。
- **Session（`session.Service`）**：維護多輪對話歷史與狀態。本機開發與 Workshop 階段使用 `session.InMemoryService()` 即可。
- **Runner（`runner.Runner`）**：驅動整個事件迴圈。呼叫 `runner.Run(...)` 後，會以 Go 迭代器持續產出 `*session.Event`，供介面即時串流顯示。

---

## 兩種認證方式：ADC 與 API Key

Gemini 提供兩條主要接入路徑，在 `google.golang.org/genai` 裡對應兩種 `Backend`：

### 1. Vertex AI + ADC（Application Default Credentials）

透過 Google Cloud 的標準憑證探索鏈（ADC）取得短效權杖，連向 Vertex AI 端點：

- **需要設定**：`GOOGLE_CLOUD_PROJECT`（必填）、`GOOGLE_CLOUD_LOCATION`（選填，預設 `global`）。
- **本機驗證**：執行一次 `gcloud auth application-default login`，SDK 就會自動讀取本機 ADC 憑證，程式碼中不需要手動塞入任何金鑰。
- **伺服器環境**：在 Cloud Run、GKE 或 Compute Engine 上會自動使用綁定的 Service Account（Workload Identity），不需要額外設定檔案。

### 2. Gemini Developer API + API Key

向 Google AI Studio 申請一把 API Key，直接連向 Gemini Developer API：

- **需要設定**：`GEMINI_API_KEY`（或 `GOOGLE_API_KEY`）。
- **特性**：不依賴 GCP 專案與 IAM 設定，填入環境變數就能立刻呼叫模型。

### 專案中的預設優先順序

實作上建議**優先採用 Vertex AI（ADC），未設定時再回退 API Key**。憑證缺失時，TUI 會等到使用者送出第一則訊息才建立模型並回報清楚的錯誤訊息，讓使用者仍可開啟程式用 `/status` 檢查目前設定狀態；`-p` 與 `--web` 則在啟動時就建立模型，缺少憑證會直接顯示錯誤並結束。

---

## ADC 與 API Key 建議使用時機

| 比較面向 | API Key（Gemini Developer API） | ADC（Vertex AI） |
| --- | --- | --- |
| **上手速度** | 最快，申請金鑰填入環境變數即可 | 需先建立 GCP 專案並啟用 Vertex AI API |
| **憑證型態** | 長效靜態字串，外洩前皆有效 | 短效權杖自動換發，雲端執行免落盤金鑰 |
| **權限治理** | 以金鑰為單位，難區分個別成員權限 | 整合 GCP IAM，可精準控管角色與稽核紀錄 |
| **企業合規與配額** | 偏向個人與快速原型開發 | 具備企業資料保護條款、VPC-SC、專案配額與帳單控管 |
| **常見風險** | 容易誤 commit 進 Git 或在 log 中外洩 | 本機需注意登入帳號與 Quota Project 是否正確 |

### 實務選型建議

- **選用 API Key 的時機**：
  - Workshop 現場、黑客松、個人 side project 或快速驗證點子。
  - 手邊沒有 GCP 專案或尚未開通企業雲端權限。
  - 單人本機測試，且已確認 `.env` 列入 `.gitignore`、不會進版本控制。
- **選用 ADC（Vertex AI）的時機**：
  - 團隊共用開發環境與公司內部工具（避免把同一把 API Key 傳來傳去）。
  - 正式環境（Production）部署於 GCP（Cloud Run、GKE、GCE 等），直接走 Workload Identity 達成零靜態金鑰。
  - 需要 IAM 權限控管、稽核日誌、資料不參與訓練等企業合規要求，或需要將成本歸帳至特定 GCP 專案。

> **安全提醒**：無論採用哪種方式，都不要把 `.env` 或 Service Account JSON 金鑰提交到 Git 版本庫；如果要在 CI/CD 使用 Vertex AI，優先使用 Workload Identity Federation（OIDC），而非長期有效的金鑰檔。

---

## 關鍵程式碼

### 1. 依設定選擇 ADC 或 API Key 並建立 Model

依設定決定 `Backend`（Vertex AI 走 ADC、`Credentials` 留空；否則走 Gemini API Key），再交給 ADK 建立 `model.LLM`。以下為精簡示意，完整實作見 `internal/infrastructure/gemini/gemini.go`（`resolveGeminiConfig`），其中 `Location` 預設值 `global` 由 `internal/presentation/cli` 決定。

```go
var clientCfg *genai.ClientConfig
if cfg.Project != "" {
	// Vertex AI：Credentials 留空，由 genai 自動透過 ADC 取得憑證
	clientCfg = &genai.ClientConfig{
		Backend:  genai.BackendVertexAI,
		Project:  cfg.Project,
		Location: cfg.Location, // 預設 "global"
	}
} else {
	// Gemini Developer API：使用 API Key
	clientCfg = &genai.ClientConfig{
		Backend: genai.BackendGeminiAPI,
		APIKey:  cfg.APIKey,
	}
}

llm, err := adkgemini.NewModel(ctx, cfg.Model, clientCfg)
```

### 2. 組裝 `llmagent`、`session` 與 `runner`

把 `llm` 裝進 `llmagent`，再和 `InMemoryService` 一起交給 `runner`。以下為精簡示意，完整實作見 `internal/infrastructure/adk/agent.go`（`NewRootAgent` 與 `New`），實際還會掛上工具、子代理，並由 `cmd/goost/main.go` 傳入完整的系統指令。

```go
ag, err := llmagent.New(llmagent.Config{
	Name:        "goost",
	Model:       llm,
	Instruction: "You are goost, a helpful coding assistant.",
	GenerateContentConfig: &genai.GenerateContentConfig{
		ThinkingConfig: &genai.ThinkingConfig{
			ThinkingLevel: genai.ThinkingLevelHigh,
		},
	},
})

sessions := session.InMemoryService()
created, err := sessions.Create(ctx, &session.CreateRequest{AppName: "goost", UserID: "local"})

r, err := runner.New(runner.Config{
	AppName:        "goost",
	Agent:          ag,
	SessionService: sessions,
})
```

### 3. 送出訊息並讀取 SSE 串流事件

開啟 `StreamingModeSSE` 後，走訪 `runner.Run` 產出的事件串流（`ev.Partial == true` 為片段，最後補上一筆完整回覆）。以下為精簡示意，完整版見 `internal/infrastructure/adk/agent.go` 的 `Assistant.Send` 與 `toEvent`（會檢查 `err`、略過 `ev.Content == nil` 的事件）：

```go
msg := genai.NewContentFromText(prompt, genai.RoleUser)
runCfg := adkagent.RunConfig{StreamingMode: adkagent.StreamingModeSSE}

for ev, err := range r.Run(ctx, "local", created.Session.ID(), msg, runCfg) {
	for _, part := range ev.Content.Parts {
		if part.Thought {
			continue // 略過內部思考內容，只呈現給使用者的回覆
		}
		// 依 ev.Partial 決定逐字附加或收尾覆寫
		handleText(ev.Partial, part.Text)
	}
}
```

---

## 動手操作與驗證

### 1. 下載相依套件並建立 `.env`

請先照[環境準備與檢查](./0-setup.md)裝好必備工具，接著在專案根目錄執行：

```bash
go mod download
cp example.env .env
```

### 2. 設定憑證（二擇一）

**方式 A：使用 Vertex AI + ADC（團隊／正式環境推薦）**

需要 `gcloud` CLI（安裝見[環境準備與檢查](./0-setup.md)）。

1. 登入 Application Default Credentials：
   ```bash
   gcloud auth application-default login
   ```
2. 確認 GCP 專案已啟用 Vertex AI API（每個專案只需執行一次）：
   ```bash
   gcloud services enable aiplatform.googleapis.com --project="your-gcp-project-id"
   ```
3. 在 `.env` 中填入專案 ID（`GOOGLE_CLOUD_LOCATION` 預設為 `global`，`GOOST_MODEL` 選填，不設定就使用程式內建的預設模型）：

   ```env
   GOOGLE_CLOUD_PROJECT="your-gcp-project-id"
   # GOOGLE_CLOUD_LOCATION="global"
   # GOOST_MODEL="gemini-4-neon"
   ```

若改用 Service Account JSON 金鑰檔，請在 `.env` 另外設定 `GOOGLE_APPLICATION_CREDENTIALS=/path/to/key.json`（金鑰檔不要提交到 Git，見前面的安全提醒）。

**方式 B：使用 Gemini API Key（Workshop 快速上手）**

確認 `.env` 中 `GOOGLE_CLOUD_PROJECT` 為空，並填入 API Key：

```env
GEMINI_API_KEY="your-api-key"
```

### 3. 驗證連線

先執行不需要金鑰的單元測試，再透過單次指令確認 Gemini 已接通：

```bash
./make.sh test
./make.sh build
./make.sh run -p "用兩句話說明什麼是 Agent Loop"
```

> Windows (PowerShell) 請將 `./make.sh` 換成 `.\make.ps1`（例如 `.\make.ps1 test`、`.\make.ps1 run -p "..."`）。

如果想確認目前套用的是哪一種認證路徑，可啟動互動模式後輸入 `/status`，畫面會顯示 `ADC · Vertex AI (<project> / <location>)` 或 `API key · Gemini API`。

---

## 官方文件與延伸閱讀

- [Google ADK Go Quickstart](https://adk.dev/get-started/go/)
- [ADK Go v2 套件文件（pkg.go.dev）](https://pkg.go.dev/google.golang.org/adk/v2)
- [`model/gemini` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/model/gemini)
- [`agent/llmagent` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/agent/llmagent)
- [`runner` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/runner)
- [`session` 套件文件](https://pkg.go.dev/google.golang.org/adk/v2/session)
- [Google Gen AI Go SDK（`google.golang.org/genai`）](https://pkg.go.dev/google.golang.org/genai)
- [Google Cloud Application Default Credentials (ADC) 說明](https://cloud.google.com/docs/authentication/application-default-credentials)
- [Gemini Developer API Key 申請與使用說明](https://ai.google.dev/gemini-api/docs/api-key)
