# 環境準備與檢查（Workshop 課前確認）

開始第一階段之前，請先花 3 分鐘確認本機已經裝好以下三項必備工具：**Antigravity（CLI 或 IDE 皆可）**、**Git** 與 **Go 1.27.x**。如果打算走 Vertex AI + ADC 連 Gemini，還要另外安裝 **gcloud CLI**（選配）；只用 API Key 的話可以略過。

課前另外備妥一組 Gemini 憑證：一個 GCP 專案（要啟用 Vertex AI API），或一把 Gemini API Key。實際的設定步驟在[第一階段](./01-gemini-adk.md)。

| 項目 | 必備程度 | 檢查重點 |
| --- | --- | --- |
| **Antigravity（`agy` CLI 或 IDE）** | 必備（二擇一即可） | 能啟動並登入帳號 |
| **Git** | 必備 | `git --version` 有輸出 |
| **Go** | 必備 | `go version` 為 `go1.27.x` |
| **gcloud CLI** | 選配（走 Vertex AI + ADC 才需要） | `gcloud --version` 有輸出 |

---

## 1. Google Antigravity（CLI 或 IDE 擇一即可）

本 Workshop 使用 **Antigravity CLI（`agy`）** 或 **Antigravity IDE / 桌面應用** 都可以，挑你習慣的介面即可。

### 檢查是否已安裝

- **如果你用 CLI（`agy`）**：在終端機執行
  ```bash
  agy --version
  ```
  能看到版本號即代表已安裝；接著執行一次 `agy`，確認已完成帳號登入（輸入 `/quit` 可離開）。
- **如果你用 IDE / 桌面應用**：開啟 **Antigravity IDE** 或 **Antigravity** 應用程式，確認可以正常開啟工作區並完成登入。

### 尚未安裝怎麼裝

#### 方案 A：安裝 Antigravity CLI（`agy`）

- **macOS / Linux**：
  ```bash
  curl -fsSL https://antigravity.google/cli/install.sh | bash
  ```
  macOS 也可以透過 Homebrew 安裝：
  ```bash
  brew install --cask antigravity-cli
  ```
- **Windows（PowerShell）**：
  ```powershell
  irm https://antigravity.google/cli/install.ps1 | iex
  ```
- **Windows（CMD）**：
  ```cmd
  curl -fsSL https://antigravity.google/cli/install.cmd -o install.cmd && install.cmd && del install.cmd
  ```

安裝完成後**重開終端機**，執行 `agy` 依畫面提示完成登入。

#### 方案 B：安裝 Antigravity IDE / 桌面應用

前往官方下載頁 [antigravity.google/download](https://antigravity.google/download) 下載對應作業系統（macOS / Windows / Linux）的安裝檔；安裝並登入即可使用（若已安裝桌面應用，也可從介面右上角的「Install IDE」一鍵安裝 IDE）。

- 官方文件：[Antigravity Getting Started](https://antigravity.google/docs/getting-started)｜[Antigravity CLI](https://antigravity.google/cli)

---

## 2. Git

### 檢查是否已安裝

```bash
git --version
```

正常會看到類似 `git version 2.47.0` 的輸出。

> 若之後要在本機做 commit，可順手確認姓名與 Email 是否已設定（未設定時不會影響 `git clone` 與拉取程式碼）：
> ```bash
> git config --global user.name
> git config --global user.email
> ```

### 尚未安裝怎麼裝

- **macOS**：安裝 Xcode Command Line Tools（內含 Git）
  ```bash
  xcode-select --install
  ```
  或透過 Homebrew：
  ```bash
  brew install git
  ```
- **Windows**：用 `winget` 安裝（或直接到 [git-scm.com/downloads](https://git-scm.com/downloads) 下載安裝程式）
  ```powershell
  winget install --id Git.Git -e --source winget
  ```
- **Linux（Ubuntu / Debian）**：
  ```bash
  sudo apt update && sudo apt install -y git
  ```
- **Linux（Fedora / RHEL）**：
  ```bash
  sudo dnf install -y git
  ```

安裝完成後重開終端機，再跑一次 `git --version` 確認。

---

## 3. Go（需要 Go 1.27.x）

本專案使用 Go 1.27（`make.sh` / `make.ps1` 內建版本檢查），請確認本機版本為 **`go1.27.x`**。

### 檢查是否已安裝與版本是否符合

```bash
go version
```

正確輸出應包含 `go1.27`，例如：

```text
go version go1.27.3 darwin/arm64
```

如果已經 clone 本專案，也可以直接執行專案內建的檢查目標：

```bash
./make.sh check-go
# Windows PowerShell:
.\make.ps1 check-go
```

### 尚未安裝或版本過舊怎麼裝

- **全平台（最推薦）**：前往官方下載頁 [go.dev/dl/](https://go.dev/dl/)，下載對應作業系統與 CPU 架構（Apple Silicon 選 `arm64`，Intel / 一般 PC 選 `amd64`）的 **Go 1.27.x** 安裝檔。
- **macOS（Homebrew）**：
  ```bash
  brew install go     # 新安裝
  brew upgrade go     # 升級既有版本
  ```
- **Windows（winget）**：
  ```powershell
  winget install --id GoLang.Go -e --source winget
  ```
- **Linux（官方壓縮檔）**：從 [go.dev/dl/](https://go.dev/dl/) 下載 `go1.27.x.linux-<arch>.tar.gz` 後解壓至 `/usr/local/go`，並確認 `PATH` 包含 `/usr/local/go/bin`：
  ```bash
  sudo rm -rf /usr/local/go
  sudo tar -C /usr/local -xzf go1.27.*.linux-*.tar.gz
  export PATH=$PATH:/usr/local/go/bin
  ```
  （記得把 `export PATH=$PATH:/usr/local/go/bin` 加進 `~/.bashrc` 或 `~/.zshrc`。）

安裝或升級完成後，**重開終端機**再執行 `go version`，確認已經顯示 `go1.27.x`。

---

## 4. gcloud CLI（選配）

> 走 **Vertex AI + ADC** 才需要這一節；只用 API Key 的話可以略過。

### 檢查是否已安裝

```bash
gcloud --version
```

能看到 `Google Cloud SDK` 的版本號即代表已安裝。

### 尚未安裝怎麼裝

請依作業系統照官方的安裝說明操作：[Google Cloud CLI 官方安裝頁](https://cloud.google.com/sdk/docs/install)。安裝完成後**重開終端機**，再執行一次 `gcloud --version` 確認。

登入 ADC、啟用 Vertex AI API 等憑證設定，請接著看[第一階段](./01-gemini-adk.md)。

---

## 最後總檢查

在終端機一次確認三個必備指令（使用 Antigravity IDE 者可略過 `agy --version`）：

```bash
git --version && go version && agy --version
```

如果要走 Vertex AI + ADC，再單獨確認一次選配的 gcloud（只用 API Key 者可略過）：

```bash
gcloud --version
```

必備的指令都能正常輸出且 Go 為 `1.27.x`，就可以進入 [第一階段：接通 Gemini 與 Google ADK Go](./01-gemini-adk.md)！
