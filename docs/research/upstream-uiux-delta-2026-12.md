# 上游前端 UIUX 差异研究报告（nofx fork → NoFxAiOS/nofx）

**用途**：为「把 fork 的前端 UIUX 完全同步到上游、同时功能与本地 main 完全一致」写 spec 和拆票提供事实底稿。
**基线**：merge-base `961e016d`（2026-06-21）｜上游目标 `90c7c1ea`（2026-12-18）｜本地 `main` = `3eb9f74a`
**方法**：只读 `git show/diff/ls-tree/grep`，上游 web 全树读取自 `scratch/upstream-uiux-sync/upstream-web/web/`（内容与 `90c7c1ea` 一致）。未运行 npm、未起 dev server。
**日期**：2026-12-20

> **口径说明**：下文「上游新增/修改/删除」均相对 merge-base 计算。实测 `web/` 下 241 个文件有变化（任务简报给 236），`web/src/components` 142 个（简报 140），`web/src/lib` 43 个（简报 40），`pages` 14 个（一致）。差异来自是否把 `package-lock.json`、`public/`、`vendor/` 计入，结论不受影响。

---

## 摘要

1. 上游做的是一次**换壳级改版**，不是组件级同步：Tailwind v3 → v4（删除 `tailwind.config.js`，改 CSS-first `@theme`），暗色 Binance 金 → 浅色钴蓝「NOFX Flow」，品牌字标改为 `nofx`。
2. 上游在同一时段**删除了本地仍在用的核心功能**：Agent 对话（`24f6421a`，分叉后第 6 天）、Telegram 配置（`9308f14b`）、策略编辑器全家桶；同时把 Data 页替换为外部 iframe。
3. 上游新增的核心链路（Frontier 计划、Autopilot、Claw402、Hyperliquid 钱包）依赖 **20+ 个本地后端不存在的接口**；本地后端也完全没有 claw402/hyperliquid/vergex/planning 代码。
4. 本地 main 走了**相反方向**：`f5c8da16` 明确「前端彻底删除 Hyperliquid/claw402 与新手老手模式体系」，随后重建 Gate 行情看板、策略编辑器、Agent 对话与 Telegram。
5. 因此可直接复用的主要是**设计 token、应用外壳、导航、少量通用组件**；业务页面不能整文件覆盖，必须「上游外壳 + 本地功能」重做。
6. 上游 `screenshots/` 自 merge-base 起**零改动**，仍是旧暗色 UI、旧导航、已被上游删除的 AI500 功能，不能作为新 UI 的视觉基线。
7. 上游已切到 **English-only**（`LanguageProvider` 强制 `en`），本地仍是中/英/印尼三语可切换。
8. 上游 `Setup`/`Register` 按 `/api/config.setup_token_required` 动态决定是否要求 setup token；本地不返回该字段，UI 不会显示，但本地后端也没有实现对应的「首个账号需 token」加固。
9. 上游 Data 页已退化为 **`https://vergex.trade/explore` 的 iframe**，本地是原生 Gate 行情看板，同一路由两种实现。
10. 最大技术风险不是样式，而是 **Tailwind v4 语法与暗色硬编码**：本地 `web/src` 有 320 处暗色 hex、48 个文件；上游大量使用 `border-(--x)`、`z-9999`、`bg-size-[...]`、`outline-hidden` 等 v4 写法。

---

## 1. 设计系统

### 1.1 Tailwind：v3 → v4（已核实）

- 上游**删除了** `web/tailwind.config.js`（`git diff 961e016d..90c7c1ea -- web/tailwind.config.js` 显示 `deleted file mode 100644`）。
- `web/postcss.config.js` 从 `tailwindcss + autoprefixer` 改为仅 `@tailwindcss/postcss`（`web/postcss.config.js:1-5 @90c7c1ea`）。
- `web/package.json`：`tailwindcss ^3.4.17 → ^4.3.3`，新增 `@tailwindcss/postcss ^4.3.3`，移除 `autoprefixer`（`web/package.json:42,61 @90c7c1ea`；`git diff 961e016d..90c7c1ea -- web/package.json`）。
- `index.css` 从 `@tailwind base/components/utilities` 改为 `@import 'tailwindcss'` + `@theme { ... }`（`web/src/index.css:6-8 @90c7c1ea`）。
- v4 默认 border color 变为 `currentcolor`，上游专门加了兼容层（`web/src/index.css:106-124 @90c7c1ea`）。
- **v4 专有写法已进入业务组件**：`border-(--panel-border)`（`web/src/components/ui/input.tsx:13-15 @90c7c1ea`）、`z-9999`（`web/src/components/ui/select.tsx:76 @90c7c1ea`）、`bg-size-[40px_40px]`、`outline-hidden`、`backdrop-blur-xs`、`rounded-xs`。全仓统计：`-(--` 14 处、`outline-hidden` 24 处、`bg-size-[` 6 处、`z-9999` 1 处；本地对应为 1/0/0/0 处。**这些类在 Tailwind v3 下不会生效。**

### 1.2 颜色与主题 token：暗色 Neo-Gold → 浅色 NOFX Flow（已核实）

| Token | merge-base | 上游 90c7c1ea | 语义 |
| --- | --- | --- | --- |
| `--nofx-gold` / `--color-nofx-gold` | `#F0B90B` | `#295be8` | 品牌主色由币安金变钴蓝 |
| `--nofx-bg` / `--color-nofx-bg` | `#0B0E11` | `#f6f8fc` | 深空黑 → 纸白 |
| `--nofx-accent` | `#00F0FF` | `#295be8` | 青色霓虹取消 |
| `--nofx-text` | `#EAECEF` | `#192434` | 浅字 → 深墨 |
| `--nofx-success` | `#0ECB81` | `#2e8b57` | 亮绿 → 森林绿 |
| `--nofx-danger` | `#F6465D` | `#d6433a` | 亮红 → 砖红 |
| `--background` | `#0B0E11` | `#f6f8fc` | 页面底色 |
| `--panel-bg` | `rgba(14,18,23,0.6)` | `#ffffff` | 面板 |
| `--header-bg` | `rgba(2,3,4,0.85)` | `rgba(255,255,255,0.85)` | 顶栏 |
| `color-scheme` | `dark` | `light` | 原生控件主题 |

证据：`web/src/index.css:8-28,126-174 @90c7c1ea`；`git diff 961e016d..90c7c1ea -- web/src/index.css`。
暗色模式机制：上游**没有** `.dark` 类、没有 `prefers-color-scheme` 分支，`color-scheme: light` 固定；`--glow-*` 全部置 `none`，`--shadow-*` 改为低对比（`web/src/index.css:130-137,174 @90c7c1ea`）。这是「单主题」，不是「暗色可切换」。

### 1.3 字体、圆角、阴影、动画、插件（已核实）

- 字体：仍从 Google Fonts 外链 `Inter` 与 `IBM Plex Mono`（`web/src/index.css:1-4 @90c7c1ea`），`@theme` 里 `--font-sans`/`--font-mono` 与 merge-base 的 CSS 实际值一致；merge-base 的 `tailwind.config.js` 虽写 `JetBrains Mono`，但 `index.css` 早已使用 `IBM Plex Mono`，**有效字体未变**。
- 圆角：`brand.css` 统一把 `.stat-card/.chart-container/.binance-card` 改为 `14px`（`web/src/styles/brand.css:75-81 @90c7c1ea`）；`ui/input` 从 `rounded` 改 `rounded-sm`（`web/src/components/ui/input.tsx:13 @90c7c1ea`）。
- 阴影：`--shadow-sm/md/lg` 改为白色纸面上的低透明度阴影（`web/src/styles/brand.css:11-13 @90c7c1ea`），`--shadow-glow: none`。
- 动画：`@theme` 保留 `pulse-slow/scan/scan-fast/float/glitch/shimmer`（`web/src/index.css:43-49 @90c7c1ea`），但 `DeepVoidBackground` 已被改成纯容器，不再渲染动画层（`web/src/components/common/DeepVoidBackground.tsx:10-23 @90c7c1ea`）。
- 插件：`tailwind.config.js` 删除后无 `plugins`；Radix 仍只有 `react-alert-dialog` 与 `react-slot` 两个包（版本未变）。

### 1.4 `styles/brand.css`：新增 1534 行「外壳级」样式（已核实）

上游新增 `web/src/styles/brand.css`（`A`，1534 行），覆盖：

- 品牌与顶栏：`.nofx-brand`、`.nofx-wordmark`、`.nofx-navigation`、`.nofx-navigation-inner`、`.nofx-nav-link`、`.nofx-user-*`（`web/src/styles/brand.css:110-306 @90c7c1ea`）。
- 应用外壳：`.nofx-shell`、卡片圆角/阴影覆盖、toast 皮肤（`web/src/styles/brand.css:67-108 @90c7c1ea`）。
- Frontier 计划页：`.planning-page`、`.frontier-workflow`、`.planning-workspace`、`.planning-assistant` 等大段（`web/src/styles/brand.css:339-786 @90c7c1ea`）。
- 配置页：`.config-page`、`.config-sidebar`、`.config-card`、`.config-connection`（`web/src/styles/brand.css:791-1013 @90c7c1ea`）。
- 终端：`.nofx-terminal`、`.nofx-dashboard`（`web/src/styles/brand.css:1015-1147 @90c7c1ea`）。
- 落地页：`.flow-hero`、`.flow-*`（`web/src/styles/brand.css:1149-1534 @90c7c1ea`）。

`main.tsx` 显式 `import './styles/brand.css'`（`web/src/main.tsx:6 @90c7c1ea`）。

### 1.5 静态资源与 HTML 壳（已核实）

- `index.html`：`lang="zh-CN" → "en"`；favicon `/icons/nofx.svg → /icons/nofx-flow.svg`；标题 `NOFX - AI Auto Trading Dashboard → nofx — Intelligence that trades.`（`git diff 961e016d..90c7c1ea -- web/index.html`）。
- `public/` 新增：`brand/nofx-avatar-512.png`、`brand/nofx-avatar.svg`、`icons/nofx-flow.svg`（352 B）、`icons/claw402-mark-color.svg`、`planning/chart.js`（39,641 B）；删除 `icons/claw402.png`、`icons/claw402.svg`（`git diff --name-status 961e016d..90c7c1ea -- web/public`）。
- `BrandLogo` 组件使用 `/icons/nofx-flow.svg` + 小写 `nofx` 字标（`web/src/components/common/BrandLogo.tsx:7-19 @90c7c1ea`）。
- 无本地字体文件（`web/public` 下无 woff/ttf/otf）。

### 1.6 设计系统小结

上游不是「加了一套浅色 token」，而是**把整套视觉语言从暗色赛博终端改成浅色桌面工作台**：背景、面板、顶栏、卡片、按钮、toast、输入框、图表容器全部换色，`brand.css` 还承担了原本属于组件的布局样式。**只拷 token 不拷 `brand.css` 会得到「浅色底 + 暗色组件」的破碎界面；只拷 `brand.css` 不改 token 则大量硬编码暗色仍会透出。**

---

## 2. 应用外壳

### 2.1 `main.tsx` / `App.tsx`（已核实）

- `App.tsx` 完全未变（`App.tsx` 在「双边都未改」清单中），Provider 链仍是 `LanguageProvider > AuthProvider > ConfirmDialogProvider > AppRoutes`。
- `main.tsx` 变了三点：`Toaster theme="dark" richColors` → `theme="light"`、删除暗色内联 style、新增 `import './styles/brand.css'`（`web/src/main.tsx:6,12-20 @90c7c1ea`）。
- 上游 `Toaster` 不再传 `style`，改由 `.nofx-toast` 类控制（`web/src/styles/brand.css:91-107 @90c7c1ea`）。

### 2.2 导航结构：都是顶栏，但内容重排（已核实）

上游 `HeaderBar` 是固定 72px 顶栏（`web/src/router/AppRoutes.tsx:181 @90c7c1ea` 的 `pt-[72px]`；`web/src/styles/brand.css:130-146 @90c7c1ea`），7 个入口：

1. `Data`（无需登录）
2. `Config`（`/traders`，需登录）
3. `Frontier`（`/frontier`，需登录）
4. `Dashboard`（`/dashboard`，需登录）
5. `Strategy`（`/strategy`，需登录）
6. `Realtime`（`/competition`，需登录）
7. `Help`（`/faq`，无需登录）

证据：`web/src/components/common/HeaderBar.tsx:67-96 @90c7c1ea`。顶栏右侧常驻 `HyperliquidWalletConnect`（`web/src/components/common/HeaderBar.tsx:130-133 @90c7c1ea`）。

本地 `HeaderBar` 是 64px 顶栏（`web/src/router/AppRoutes.tsx:175 @main` 的 `pt-16`），7 个入口里有 `Agent (Beta)`、没有 `Frontier`，且右侧是 GitHub/Telegram 社区链接（`web/src/components/common/HeaderBar.tsx:97-145,188-205 @main`）。

**差异本质**：上游把「Agent」入口换成了「Frontier」，并把钱包连接提升为全局顶栏组件；本地把 Agent 作为一级入口。

### 2.3 路由与页面清单（已核实）

上游 `paths.ts`（`web/src/router/paths.ts:1-30 @90c7c1ea`）：

| 路由 | 页面 | 鉴权 | 本地是否存在 |
| --- | --- | --- | --- |
| `/` | `LandingPage` → `FlowLanding` | 否 | 有（本地是旧版分段落地页） |
| `/login` | `LoginPage` | 否 | 有 |
| `/register` | `RegisterPage` | 否 | 有 |
| `/reset-password` | `ResetPasswordPage` | 否 | 有 |
| `/setup` | `SetupPage` | 初始化前 | 有 |
| `/faq` | `FAQPage` | 否 | 有 |
| `/data` | `DataPage` → `StrategyMarketPage`（iframe） | 否 | 有，但实现完全不同 |
| `/settings` | `SettingsPage` | 是 | 有（本地多 Telegram tab） |
| `/frontier` | `TradingPlanningPage` | 是 | **无** |
| `/planning` | 301 → `/frontier` | — | **无** |
| `/welcome` | `BeginnerOnboardingPage` 叠加在 `/traders` 上 | 是 | **无（本地已删）** |
| `/competition` | `CompetitionPage` | 是 | 有 |
| `/strategy-market` | 已登录 → `/strategy`；未登录 → Landing | 条件 | **无（本地已删）** |
| `/traders` | `AITradersPage`；未登录 → `TraderLaunchGuestPage` | 条件 | 有（未登录本地跳 Landing） |
| `/dashboard` | `TerminalDashboard` | 是 | 有（本地是 `TraderDashboardPage`） |
| `/strategy` | `StrategyStudioPage` | 是 | 有 |
| `*` | `Navigate` → `/` | — | 本地是 `PageNotFound` |

证据：`web/src/router/AppRoutes.tsx:412-545 @90c7c1ea`；本地 `web/src/router/AppRoutes.tsx:426-511 @main`、`web/src/router/paths.ts:13-26 @main`。

**双方都有**：Landing、Login、Register、ResetPassword、Setup、FAQ、Data、Settings、Competition、Traders、Dashboard、Strategy。
**只上游有**：`/frontier`、`/welcome`、`/strategy-market`、`TraderLaunchGuestPage`、`/planning` 兼容跳转。
**只本地有**：`/agent`（`AgentChatPage`，923 行）。

### 2.4 布局与页面结构的其他变化（已核实）

- 上游 `AppChrome` 背景写死 `#f6f8fc`、文字 `#192434`（`web/src/router/AppRoutes.tsx:167-169 @90c7c1ea`）；本地写死 `#0B0E11/#EAECEF`（`web/src/router/AppRoutes.tsx:161-164 @main`）。
- 上游 `AppChrome` 的 `main` 是 `pt-[72px]`，本地是 `pt-16`（64px）。
- 上游未登录访问 `/traders` 会渲染 `TraderLaunchGuestPage`（`web/src/router/AppRoutes.tsx:513-527 @90c7c1ea`），本地直接回 `LandingPage`（`web/src/router/AppRoutes.tsx:491-492 @main`）。
- 上游保留了 `pages/TraderDashboardPage.tsx` 文件但**没有任何引用**（`git grep TraderDashboardPage 90c7c1ea -- web/src` 只命中自身与 i18n 注释），实际路由走 `TerminalDashboard`；本地 `TraderDashboardPage` 是实际页面。**这是上游死代码，不要误当「本地 dashboard 的上游版本」。**
- 上游同样保留但不引用的死文件：`components/auth/OnboardingModeSelector.tsx`、`components/common/LanguageSwitcher.tsx`。

---

## 3. 组件清单

### 3.1 按目录统计（相对 merge-base，已核实）

| 目录 | 新增 A | 修改 M | 删除 D | 说明 |
| --- | ---: | ---: | ---: | --- |
| `components/agent` | 0 | 0 | 11 | **整目录删除**（上游放弃 Agent 对话） |
| `components/auth` | 2 | 8 | 0 | 新增 `InsecureOriginWarning`、`BeginnerOnlyExperience.test` |
| `components/charts` | 0 | 7 | 0 | 全部为浅色/v4 语法改造 |
| `components/common` | 7 | 13 | 0 | 新增钱包、品牌、备份、社区链接 |
| `components/faq` | 0 | 4 | 0 | 内容重写 |
| `components/landing` | 1 | 10 | 6 | 新增 `FlowLanding`；删除 6 个旧 section |
| `components/modals` | 1 | 2 | 0 | 新增 `SetupPage.test` |
| `components/planning` | 18 | 0 | 0 | **全新 Frontier 组件群** |
| `components/strategy` | 0 | 1 | 7 | **删除 7 个编辑器**，仅保留 `GridRiskPanel` |
| `components/terminal` | 15 | 0 | 0 | **全新终端组件群** |
| `components/trader` | 8 | 17 | 1 | 新增 Autopilot/Claw402/ConfigPage 样式；删 `TelegramConfigModal` |
| `components/ui` | 0 | 3 | 0 | 仅 3 个基元，全部改浅色/v4 |
| **合计** | **52** | **65** | **25** | 142 个组件文件有变化；仅 2 个未变 |

未变的两个：`components/common/PunkAvatar.tsx`、`components/landing/brand/Marquee.tsx`。

### 3.2 通用 UI 基元：上游没有更多（已核实）

- `components/ui` 仍然只有 `alert-dialog.tsx`、`input.tsx`、`select.tsx` 三个文件，全部为 `M`。**上游没有引入通用的 Button/Card/Table/Modal 基元组件**（`Tooltip` 存在，但位于 `components/trader/`，是业务组件）。
- 按钮样式主要靠 Tailwind 原子类直接写在组件里；`index.css` 的 `.btn-binance/.btn-outline/.btn-danger` 已无引用（死 CSS）。卡片靠 `.stat-card`（2 处）、`.binance-card`（7 处）、`.chart-container`（3 处）；表格靠全局 `th/td` 样式 + 页面手写 `<table>`；`.tooltip`（38 处）与 `.spinner`（4 处）仍在用（`web/src/index.css:615-1000 @90c7c1ea`）。
- 弹窗只有 `ConfirmDialog`（`components/common/ConfirmDialog.tsx`）、`TwoStageKeyModal`（`components/modals/`）、`SetupPage`，没有通用 `Modal`。
- `NofxSelect` 是自研组件（`components/ui/select.tsx`），不是 Radix；Radix 仅用于 `alert-dialog` 与 `slot`。
- 结论：**「同步 UI 基元」这件事在上游不存在**；能同步的是 `ui/*` 三个文件 + `index.css` 遗留类 + `brand.css` 的覆盖规则。

### 3.3 业务组件分组（已核实）

- **认证**：`LoginPage`、`RegisterPage`、`ResetPasswordPage`、`LoginRequiredOverlay`、`RegistrationDisabled`、`InsecureOriginWarning`（新）、`BeginnerOnlyExperience.test`（新）。
- **交易员**：`AITradersPage`、`TradersList`、`ConfigStatusGrid`、`TraderConfigModal`、`TraderConfigViewModal`、`ExchangeConfigModal`、`ModelConfigModal`、`Claw402ConfigForm`（新）、`AutopilotLaunchPanel`（新）、`BeginnerGuideCards`、`DecisionCard`、`PositionHistory`、`ModelCard`、`Tooltip`、`TraderLaunchGuestPage`（新）。
- **图表**：`AdvancedChart`、`ChartTabs`、`ComparisonChart`、`EquityChart`、`ChartWithOrders`、`ChartWithOrdersSimple`、`TradingViewChart`。
- **终端（全新）**：`TerminalDashboard`、`OrderBook`、`LiquidationMap`、`WinrateMatrix`、`KlineChart`、`ExecutionLog`、`SignalMatrix`、`RiskRadar`、`EdgeProfile`、`OrchestrationTopology`、`FlowMarkets`、`Candles`。
- **计划（全新）**：`FrontierAccount`、`FrontierMarkets`、`FrontierSetup`、`FrontierOrderBlocker`、`PlanStructures`、`PlanFunding`、`ExecutionSchedule`、`PlanningActivity`、`PlanningDataPanel`、`PlanningAI500`。
- **落地页**：`FlowLanding`（新）+ `brand/*`、`core/*`；删除 `HeroSection`、`FeaturesSection`、`HowItWorksSection`、`AboutSection`、`CommunitySection`、`AnimatedSection`。
- **通用**：`BrandLogo`（新）、`AIWalletBackup`（新）、`HyperliquidWalletConnect`、`HyperliquidFundsPanel`（新）、`CommunityLinks.test`（新）、`SiteFooter`、`HeaderBar`、`ExchangeIcons`、`ModelIcons`、`PunkAvatar`、`MetricTooltip`、`WebCryptoEnvironmentCheck`、`WhitelistFullPage`、`Container`、`DeepVoidBackground`。

---

## 4. 依赖

### 4.1 `package.json` 变化（已核实，`git diff 961e016d..90c7c1ea -- web/package.json`）

| 变化 | 内容 |
| --- | --- |
| **major 升级** | `tailwindcss ^3.4.17 → ^4.3.3` |
| 新增 | `@tailwindcss/postcss ^4.3.3` |
| 移除 | `autoprefixer ^10.4.20` |
| minor 升级 | `katex ^0.16.27 → ^0.19.0` |
| 新增 scripts | `prebuild`/`predev` = `node scripts/prepare-charting.mjs` |
| 新增 | `overrides.brace-expansion@1/~1.1.16`、`brace-expansion@2/~2.1.2` |

### 4.2 lockfile 实际版本（已核实）

| 包 | base | 上游 | 本地 main |
| --- | --- | --- | --- |
| `tailwindcss` | 3.4.18 | **4.3.3** | 3.4.18 |
| `@tailwindcss/postcss` | — | **4.3.3** | — |
| `@tailwindcss/oxide` | — | **4.3.3**（多平台包） | — |
| `lightningcss` | — | **1.32.0** | — |
| `autoprefixer` | 10.4.22 | **移除** | 10.4.22 |
| `lightweight-charts` | 5.1.0 | 5.1.0 | 5.1.0 |
| `framer-motion` | 12.23.25 | 12.23.25 | 12.23.25 |
| `react` / `react-dom` | 18.3.1 | 18.3.1 | 18.3.1 |
| `@radix-ui/react-alert-dialog` | 1.1.15 | 1.1.15 | 1.1.15 |
| `@radix-ui/react-slot` | 1.2.4 | 1.2.4 | 1.2.4 |
| `katex` | 0.16.27 | **0.19.0** | 0.16.27 |
| `axios` | 1.16.1 | 1.20.0 | 1.16.1 |
| `react-router-dom` | 7.17.0 | 7.18.4 | 7.17.0 |
| `vite` | 6.4.2 | 6.4.5 | 6.4.2 |
| `vitest` | 4.1.8 | 4.1.12 | 4.1.8 |

lockfile 结构变化：base→上游 **33 个包新增、55 个移除、59 个版本变化**（`packages` 节点 624 → 602）。
**本地 main 的 `package.json` 与 `package-lock.json` 相对 merge-base 完全没有变化**（`git diff 961e016d..main -- web/package.json web/package-lock.json` 为空）。

### 4.3 结论

- 真正的 major 只有 **Tailwind 3→4**；`lightweight-charts`、`framer-motion`、Radix、React 全部未变。
- `katex 0.16→0.19` 是 minor，但跨度大，若本地有公式渲染需回归。
- 上游的 `prebuild/predev` 会在每次 dev/build 前拷贝 `vendor/charting` 到 `public/charting_library`；本地没有该 submodule，**直接采用上游 `package.json` 会导致 dev/build 失败**（见第 9 节）。

---

## 5. 交互/流程变化（影响行为，不只是样式）

### 5.1 首次注册/登录：新增 setup token 与明文访问警告（已核实）

- 上游 `SetupPage` 初始 `setupTokenRequired = true`，但 `/api/config` 返回后会按 `setup_token_required === true` 覆盖；提交时只有为 true 才把 token 传给 `register()`（`web/src/components/modals/SetupPage.tsx:69-77,101-106,231-251 @90c7c1ea`）。
- `RegisterPage` 同样按该 flag 控制 token 输入框与「token 为空禁用提交」（`web/src/components/auth/RegisterPage.tsx:26-27,41,70,82,265-276 @90c7c1ea`）。
- 提交链路：`AuthContext.register()` 把 `setup_token` 放进请求体（`web/src/contexts/AuthContext.tsx:205-225 @90c7c1ea`）。
- 本地后端 `/api/config` 只返回 `initialized` 与两个杠杆值，**没有 `setup_token_required`/`beta_mode`**（`api/server.go:449-455 @main`）；`/api/register` 只绑定 `email/password/lang`，**不校验 setup token**（`api/handler_user.go:58-62 @main`）。
- **实际行为**：上游默认 `true`，但 `/api/config` 成功返回后会改成 `config.setup_token_required === true`；本地不返回该字段，因此**不会显示 token 输入框，也不会阻断注册**（`RegisterPage.tsx:38-41 @90c7c1ea` 注释明确「Older servers do not send the flag and do not check a token」）。
- **真正差异**：本地后端没有实现上游 H2（首个账号需要 setup token）的加固；UI 侧也不会提示。若未来本地后端加上该字段但未实现校验/打印，会出现「UI 要求 token、后端不校验」的假安全。
- 另新增 `InsecureOriginWarning`：非 loopback 的 HTTP 访问会警告（`web/src/components/auth/InsecureOriginWarning.tsx @90c7c1ea`；`web/src/lib/insecureOrigin.ts @90c7c1ea`）。

### 5.2 Trader 列表 / Dashboard：从「卡片列表 + 旧 dashboard」改成「配置工作台 + 终端」（已核实）

- `AITradersPage` 被重构为 `.config-page` 布局：左侧 `.config-sidebar`、右侧 `.config-main`，顶部「YOUR WORKSPACE」（`web/src/components/trader/AITradersPage.tsx:781-832 @90c7c1ea`；`web/src/components/trader/ConfigPage.css:1-585 @90c7c1ea`）。
- 新增 `AutopilotLaunchPanel`：把「Claw402 模型 + Hyperliquid 账户 + 余额」打包成一个引导式启动面板，并调用服务端 preflight（`web/src/components/trader/AITradersPage.tsx:766-790 @90c7c1ea`；`web/src/components/trader/AutopilotLaunchPanel.tsx:123-162 @90c7c1ea`）。
- 新增 `TraderLaunchGuestPage`：未登录访问 `/traders` 不再跳 Landing，而是展示「创建账户 → 充值 AI 钱包 → 授权 Hyperliquid」的步骤页（`web/src/components/trader/TraderLaunchGuestPage.tsx:16-40 @90c7c1ea`）。
- Dashboard 路由改用 `TerminalDashboard`（`web/src/router/AppRoutes.tsx:369 @90c7c1ea`），面板包括 OrderBook、LiquidationMap、WinrateMatrix、KlineChart、ExecutionLog、SignalMatrix、RiskRadar、EdgeProfile、OrchestrationTopology、FlowMarkets（`web/src/components/terminal/TerminalDashboard.tsx:493-746 @90c7c1ea`）。
- 本地 dashboard 是 `TraderDashboardPage`：StatCard、GridRiskPanel、ChartTabs、DecisionCard、PositionHistory、ModelUsagePanel（`web/src/pages/TraderDashboardPage.tsx:560-1135 @main`）。
- **行为差异**：上游 dashboard 依赖 Vergex 排行/热图/持仓胜率与外部 HL_INFO；本地依赖 `/api/status`、`/api/account`、`/api/positions`、`/api/decisions`、`/api/statistics`、`/api/ai-usage`。

### 5.3 Trader 创建/编辑：仍是弹窗，但表单语义分叉（已核实）

- 上游 `TraderConfigModal` 保留两步结构，但策略列表请求、默认选中逻辑较简单；**没有** `initial_balance` 字段，也没有本地那套「轮询重置编辑」的防护（`web/src/components/trader/TraderConfigModal.tsx:86-180 @90c7c1ea`）。
- 本地 `TraderConfigModal` 有大量本地修复：首屏按真实配置初始化、`strategyTouched` 防覆盖、按 `trader_id` 重建表单、`initial_balance` 解析（`web/src/components/trader/TraderConfigModal.tsx:96-170 @main`）。
- 上游删除 `TelegramConfigModal`（`git diff --name-status 961e016d..90c7c1ea -- web/src/components/trader` 显示 `D TelegramConfigModal.tsx`），本地仍在 `AITradersPage` 与 `SettingsPage` 使用（`web/src/components/trader/AITradersPage.tsx:20,45,684 @main`；`web/src/pages/SettingsPage.tsx:18,350-353 @main`）。
- 上游新增 `Claw402ConfigForm`（615 行），把模型配置拆成「Claw402 专用表单」与「标准 provider 表单」（`web/src/components/trader/ModelConfigModal.tsx:225-248 @90c7c1ea`）；本地没有 claw402 provider（`api/handler_ai_model.go:544-553 @main` 只有 8 家），该分支不会出现。
- 本地 `ModelConfigModal` 反过来新增了 `reasoningEffort`、`contextWindow`、`maxOutputTokens` 字段（`web/src/components/trader/ModelConfigModal.tsx:32-34,55-57,238-240 @main`）；`SettingsPage` 的保存处理新增 409 能力冲突重试（`web/src/pages/SettingsPage.tsx:141-230 @main`）。上游没有这些字段与处理。

### 5.4 策略 Studio：从「配置编辑器」变成「Claw402 方向榜策略生成器」（已核实）

- 上游 `StrategyStudioPage` 2159 行，核心是 `ListMode = 'claw402' | 'pool'`、方向榜、成本/清算热图、`profileOptions`（careful/balanced/active）、`launchAutopilot`（`web/src/pages/StrategyStudioPage.tsx:30-190 @90c7c1ea`）。
- 上游删除了 `CoinSourceEditor`、`GridConfigEditor`、`IndicatorEditor`、`PromptSectionsEditor`、`PublishSettingsEditor`、`RiskControlEditor`、`TokenEstimateBar`（`git diff --name-status 961e016d..90c7c1ea -- web/src/components/strategy`），只保留 `GridRiskPanel`。
- 本地 `StrategyStudioPage` 1476 行，是三栏布局：左策略列表、中配置分区（Grid / CoinSource / MarketContext / Indicators / RiskControl / 自定义 Prompt）、右 Prompt 预览与 AI 测试（`web/src/pages/StrategyStudioPage.tsx:780-830,1080-1200 @main`）。
- 本地新增 `MarketContextEditor`（市场环境三勾选）与 `TokenEstimateBar`（token 估算），上游没有。
- **结论**：这是两套不同的产品，不是同一页面的两个版本；上游版本依赖 `/api/vergex/*`，本地后端没有。

### 5.5 Settings：tab 数量与交易所流程变化（已核实）

- 上游 `SettingsPage` 只有 `account/models/exchanges` 三个 tab（`web/src/pages/SettingsPage.tsx:21,334-336 @90c7c1ea`）；本地是四个，多 `telegram`（`web/src/pages/SettingsPage.tsx:18,350-353 @main`）。
- 上游 `ExchangeConfigModal` 对 Hyperliquid **禁用手动私钥/API Key 输入**，改为钱包授权流程（`web/src/components/trader/ExchangeConfigModal.tsx:1067-1100 @90c7c1ea`）；本地没有 Hyperliquid 模板（`web/src/components/trader/ExchangeConfigModal.tsx:24-33 @main`）。
- 上游前端硬编码 10 个交易所模板（含 `hyperliquid`，`web/src/components/trader/ExchangeConfigModal.tsx:36-47 @90c7c1ea`）；本地前端硬编码 9 个（无 `hyperliquid`，`web/src/components/trader/ExchangeConfigModal.tsx:24-33 @main`）；本地后端支持 12 个（含 `alpaca/forex/metals`，`api/handler_exchange.go:437-450 @main`），两边前端都未列全。
- 上游 `ModelConfigModal` 的 Claw402 分支需要 `/api/wallet/*` 与 `/api/hyperliquid/*`，本地全无。

### 5.6 Data 页：同一路由，两种实现（已核实）

- 上游 `DataPage` 只有 6 行，直接 `return <StrategyMarketPage />`（`web/src/pages/DataPage.tsx:1-6 @90c7c1ea`）；`StrategyMarketPage` 是 `https://vergex.trade/explore` 的 iframe（`web/src/pages/StrategyMarketPage.tsx:18-21 @90c7c1ea`）。
- 本地 `DataPage` 307 行，是原生 Gate 行情看板：涨跌/资金费/成交量三榜 + 恐惧贪婪/多空/新闻/清算/情绪卡，SWR 30s 轮询（`web/src/pages/DataPage.tsx:1-30,78-108 @main`；`web/src/components/data/* @main`）。
- **行为差异**：上游 Data 需要外网访问 vergex.trade，且内容不受本地控制；本地 Data 完全走本地 `/api/market/*`（`api/handler_market.go:23-80 @main`）。

### 5.7 Landing：从「分段营销页」变成「单页 Flow」（已核实）

- 上游 `LandingPage` 只渲染 `FlowLanding` + `FooterSection`（`web/src/pages/LandingPage.tsx:1-38 @90c7c1ea`）。
- `FlowLanding` 是 217 行单页：Hero「Intelligence that trades.」、交易所条、特性、本地部署（`web/src/components/landing/FlowLanding.tsx:18-45,139-217 @90c7c1ea`），**全英文硬编码，0 处 `t()`**。
- 本地 `LandingPage` 仍拼装 `TerminalHero`、`LiveFeed`、`AgentGrid`、`DeploymentHub`（`web/src/pages/LandingPage.tsx:1-40 @main`），并保留 `About/Features/HowItWorks/Community` 等 section（这些在上游已删除）。

### 5.8 Agent / Chat：上游已删除，本地是核心功能（已核实）

- 上游在 `24f6421a`（2026-06-27，分叉后第 6 天）删除了 `pages/AgentChatPage.tsx`、`stores/agentChatStore.ts`、`types/agent.ts`、整个 `components/agent/*`（`git log --diff-filter=D 90c7c1ea -- web/src/pages/AgentChatPage.tsx`）。
- 本地保留并持续投入：`AgentChatPage` 923 行、9 个 agent 组件、`agentChatStore`、`agentChatStorage`、`/api/agent/chat/stream`（`web/src/pages/AgentChatPage.tsx:1-40 @main`；`api/agent_routes.go:13-39 @main`）。
- **这是最直接的产品冲突**：上游没有可同步的 Agent UI，本地 Agent 必须在上游外壳里重新挂载。

### 5.9 其他流程变化（已核实）

- `/welcome` 变成「AI 钱包充值 QR + 余额轮询」叠加层，不再是新手模式选择（`web/src/pages/BeginnerOnboardingPage.tsx:1-50 @90c7c1ea`）。
- `/strategy-market` 路由保留但只做重定向（`web/src/router/AppRoutes.tsx:503-511 @90c7c1ea`）；本地已删除该路由（`866b9c2c`）。
- `*` 路由：上游回首页，本地回 `PageNotFound`（`web/src/router/AppRoutes.tsx:545 @90c7c1ea` vs `web/src/router/AppRoutes.tsx:510 @main`）。
- 登出：上游改为 `async`，服务端撤销失败时**阻止本地登出并提示**（`web/src/contexts/AuthContext.tsx:266-290 @90c7c1ea`）；本地是 fire-and-forget。

---

## 6. API 耦合：上游调用、本地后端不存在的接口

本地后端路由集中在 `api/server.go:150-431 @main`（`s.route(...)` 注册），另有 `api/agent_routes.go:13-39 @main`。逐项核对结果：

| 上游调用 | 上游调用点 | 本地后端 | 影响 |
| --- | --- | --- | --- |
| `POST /api/planning/chat`（SSE） | `web/src/lib/planning.ts:190 @90c7c1ea` | **无** | Frontier 对话不可用 |
| `GET/POST /api/planning/*`（state/approve/execute/stop/reconcile/close-position/ai500/plugin-data/preferences） | `web/src/lib/planning.ts:142 @90c7c1ea`；`web/src/pages/TradingPlanningPage.tsx:1453 @90c7c1ea` | **无** | Frontier 全链路不可用 |
| `POST /api/wallet/generate` | `web/src/lib/api/wallet.ts:49 @90c7c1ea` | **无** | AI 钱包创建不可用 |
| `POST /api/wallet/export` | `web/src/components/common/AIWalletBackup.tsx:77 @90c7c1ea` | **无** | 钱包备份导出不可用 |
| `GET/POST /api/wallet/*`（validate 等） | `web/src/components/trader/Claw402ConfigForm.tsx:13 @90c7c1ea` | **无** | Claw402 配置不可用 |
| `GET /api/hyperliquid/connect-config` | `web/src/lib/api/wallet.ts:54 @90c7c1ea` | **无** | 钱包连接不可用 |
| `GET /api/hyperliquid/account` | `web/src/lib/api/wallet.ts:61 @90c7c1ea` | **无** | 余额查询不可用 |
| `GET /api/hyperliquid/agent` | `web/src/lib/api/wallet.ts:70 @90c7c1ea` | **无** | 授权状态不可用 |
| `POST /api/hyperliquid/submit-exchange` | `web/src/lib/api/wallet.ts:81 @90c7c1ea` | **无** | 授权提交不可用 |
| `POST /api/onboarding/beginner` | `web/src/lib/api/config.ts:208 @90c7c1ea` | **无** | `/welcome` 不可用 |
| `GET /api/onboarding/beginner/current` | `web/src/lib/api/config.ts:218 @90c7c1ea` | **无** | 同上 |
| `POST /api/launch/preflight` | `web/src/lib/launch/preflight.ts:22 @90c7c1ea` | **无** | Autopilot 启动不可用 |
| `GET /api/traders/:id/preflight` | `web/src/lib/launch/preflight.ts:35 @90c7c1ea` | **无** | 同上 |
| `GET /api/statistics/full` | `web/src/lib/api/data.ts:525 @90c7c1ea` | **无** | TerminalDashboard 全量统计不可用 |
| `GET /api/vergex/direction-change/leaderboard` | `web/src/lib/api/data.ts:348,575 @90c7c1ea` | **无** | 策略页/终端榜单不可用 |
| `GET /api/vergex/direction-change/current` | `web/src/lib/api/data.ts:368 @90c7c1ea` | **无** | 同上 |
| `GET /api/vergex/direction-change/history` | `web/src/lib/api/data.ts:389 @90c7c1ea` | **无** | 同上 |
| `GET /api/vergex/cost-liquidation-heatmap` | `web/src/lib/api/data.ts:401 @90c7c1ea` | **无** | 同上 |
| `GET /api/vergex/holder-winrate-map` | `web/src/lib/api/data.ts:415 @90c7c1ea` | **无** | 胜率矩阵不可用 |
| `GET /api/vergex/holder-winrate-map/holders` | `web/src/lib/api/data.ts:439 @90c7c1ea` | **无** | 同上 |
| `GET /api/vergex/flow-markets` | `web/src/lib/api/data.ts:563 @90c7c1ea` | **无** | FlowMarkets 不可用 |
| `GET /api/prompt-templates` | `web/src/lib/api/config.ts:35 @90c7c1ea` | **无**（且上游无调用点，死代码） | 无影响 |

**已核实**：`grep -rn '"/\(planning\|wallet\|hyperliquid\|vergex\|onboarding\|launch\)' --include='*.go'` 在本地仓库**零命中**；`statistics/full` 也零命中。本地后端没有任何 claw402/hyperliquid/vergex 代码（`grep -rn 'claw402\|hyperliquid\|vergex' --include='*.go'` 零命中）。

### 6.1 反向差异：本地有、上游不调用的接口（已核实）

- `/api/agent/chat`、`/api/agent/chat/stream`、`/api/agent/tickers`（`api/agent_routes.go:13-39 @main`）——上游 Agent 已删。
- `/api/telegram`、`/api/telegram/model`、`/api/telegram/binding`（`api/server.go:312-322 @main`）——上游 Telegram 已删。
- `/api/market/overview|fear-greed|news|announcements|sentiment|liquidations`（`api/server.go:180-185 @main`）——上游 Data 改成 iframe，不再调用。
- `/api/ai-usage`（`api/server.go:270 @main`）——上游删了 `getAIUsage`，改用 `/api/statistics/full`。
- `/api/strategies/estimate-tokens`、`/preview-prompt`、`/test-run`（`api/server.go:188,337-338 @main`）——上游策略页不再使用本地编辑器，需确认是否仍调用（上游 `StrategyStudioPage` 未调用这些）。

### 6.2 契约差异（接口存在但语义不同）

- `POST /api/traders/:id/start|stop`：本地返回 `{message, warnings}` / `{message, warning}`（`web/src/lib/api/traders.ts:56-72 @main`），上游仍按 `void` 处理（`git diff 961e016d..90c7c1ea -- web/src/lib/api/traders.ts` 只显示 `getTraderConfig` 签名变化）。上游 UI 会丢失本地的「启动被门禁拦截」提示。
- `POST /api/register`：本地不校验 `setup_token`（`api/handler_user.go:58-62 @main`），上游 UI 强制要求。
- `GET /api/config`：本地不返回 `setup_token_required`/`beta_mode`（`api/server.go:449-455 @main`）。
- `GET /api/status`：本地有 `safe_mode`（`trader/auto_trader_decision.go:104-105 @main`），但没有上游新增的 `ai_wallet_status`/`ai_wallet_balance_usdc`（上游 `web/src/types/trading.ts:16-26 @90c7c1ea`）。

---

## 7. i18n

### 7.1 上游：保留三语字典，但运行时强制英文（已核实）

- `translations.ts` 仍有 `en/zh/id` 三段（`web/src/i18n/translations.ts:1-4,1137,2196 @90c7c1ea`），共 3286 行。
- `LanguageProvider` 把 `language` 固定为 `'en'`，`setLanguage` 也只写 `'en'`（`web/src/contexts/LanguageContext.tsx:14-24 @90c7c1ea`），注释明确「The product UI is English-only」。
- `LanguageSwitcher` 组件仍在，但**没有任何引用**（`git grep LanguageSwitcher 90c7c1ea -- web/src` 只命中自身定义）。
- `LoginPage`/`SetupPage` 仍保留 `language === 'zh'` 分支，但永远不会命中（`web/src/components/auth/LoginPage.tsx:90-114 @90c7c1ea`）。
- `FlowLanding` 全英文硬编码，0 处 `t()`（`web/src/components/landing/FlowLanding.tsx @90c7c1ea`）。
- 上游 `t()` 调用点约 1117 处（`git grep -o "t('" 90c7c1ea -- web/src | wc -l`），本地约 1045 处。

### 7.2 本地：三语可切换（已核实）

- `translations.ts` 4223 行，`en/zh/id` 三段完整（`web/src/i18n/translations.ts:1-4 @main`）。
- `LanguageProvider` 从 `localStorage` 读 `en|zh|id`，`setLanguage` 真切换（`web/src/contexts/LanguageContext.tsx:14-20 @main`）。
- `LoginPage`、`SetupPage` 仍挂 `LanguageSwitcher`（`web/src/components/auth/LoginPage.tsx:9,67 @main`；`web/src/components/modals/SetupPage.tsx:6,125 @main`）。
- 本地还改了 `i18n/strategy-translations.ts`（相对 base +462/-191），上游未动；这是本地策略编辑器的文案来源，上游没有对应消费方。

### 7.3 新增文案量级：字典在缩，新页面在硬编码（已核实）

- `translations.ts` 行数：merge-base **3821** → 上游 **3286**（净减 535 行）→ 本地 **4223**。上游不是「新增文案」，而是删掉了 agent/策略编辑器/钱包等旧键。
- 上游新页面的 `t()` 使用极少：`FlowLanding.tsx`（217 行）**0 处**、`TerminalDashboard.tsx`（754 行）**0 处**、`TradingPlanningPage.tsx`（2082 行）**1 处**、`AutopilotLaunchPanel.tsx`（585 行）**1 处**。
- 结论：上游新增的界面文案主要是**硬编码英文**，没有进入 `translations.ts`；本地若保留三语，需要为这些页面补键，而不是「同步上游字典」。

### 7.4 结论

上游不是「没有 i18n」，而是**保留了字典、关掉了开关、新页面直接写英文**；本地是三语真切换。若采用上游 UI，必须决定：
- 保留三语 → 需要恢复 `LanguageSwitcher` 与真实 `setLanguage`，并把上游新增的英文文案补进 zh/id；
- 采用英文单语 → 本地现有 zh/id 字典与中文界面全部作废。

---

## 8. 双边差异清单（概要，完整见附录）

| 类别 | 数量 | 说明 |
| --- | ---: | --- |
| 上游新增（A） | 88 | 相对 merge-base；其中 87 个本地没有 |
| 上游修改（M） | 105 | |
| 上游删除（D） | 32 | 含 agent 11 个、strategy 7 个 |
| 本地新增（A） | 34 | 其中 33 个上游没有 |
| 本地修改（M） | 54 | |
| 本地删除（D） | 14 | |
| 只上游有 | **97** | 87 个相对 base 新增 + 10 个「本地已删、上游仍改」 |
| 只本地有 | **61** | 33 个相对 base 新增 + 28 个「上游已删、本地仍改」 |
| 双边都碰过 | **66** | 43 M/M、9 M/D、9 D/M、4 D/D、1 A/A |
| 双边都未改 | 12 | `App.tsx`、`PunkAvatar`、`Marquee` 等 |

**注意**：任务简报的「上游新增 93 / 本地独有 61 / 双边都改 69」与实测略有出入。本报告以 `git diff --name-status` 与 `comm` 的精确结果为准；「双边都改 69」里包含了一侧删除的文件，真正双边都修改的是 **43 个**。

### 8.1 只上游有（按目录）

- `components/auth`（3）：`BeginnerOnlyExperience.test.tsx`、`InsecureOriginWarning.tsx`、`OnboardingModeSelector.tsx`（死代码）
- `components/charts`（3）：`ChartWithOrders.tsx`、`ChartWithOrdersSimple.tsx`、`TradingViewChart.tsx`
- `components/common`（8）：`AIWalletBackup.css/.test.tsx/.tsx`、`BrandLogo.tsx`、`CommunityLinks.test.tsx`、`HyperliquidFundsPanel.tsx`、`HyperliquidWalletConnect.test.tsx/.tsx`
- `components/landing`（1）：`FlowLanding.tsx`
- `components/modals`（1）：`SetupPage.test.tsx`
- `components/planning`（18）：`ExecutionSchedule`、`FrontierAccount(.test)`、`FrontierMarkets(.test)`、`FrontierOrderBlocker(.test)`、`FrontierSetup(.test)`、`PlanFunding(.test)`、`PlanStructures`、`PlanningAI500(.test)`、`PlanningActivity`、`PlanningDataPanel(.test)`、`PlanningExperience.test`
- `components/terminal`（15）：`Candles`、`EdgeProfile`、`ExecutionLog`、`FlowMarkets`、`KlineChart`、`LiquidationMap`、`OrchestrationTopology`、`OrderBook`、`RiskRadar`、`SignalMatrix`、`TerminalDashboard`、`WinrateMatrix(.test)`、`runtimeSafety.test`、`terminal.css`
- `components/trader`（8）：`AutopilotLaunchPanel`、`BeginnerGuideCards`、`Claw402ConfigForm.css/.test.tsx/.tsx`、`ConfigPage.css`、`TraderLaunchGuestPage`、`model-constants.test`
- `contexts`（2）：`AuthContext.test`、`LanguageContext.test`
- `lib/api`（1）：`wallet.ts`
- `lib/demo`（2）：`demoUniverse`、`useDemoEngine`
- `lib`（21）：`frontierAccount(.test)`、`frontierAccounts(.test)`、`frontierWorkspace(.test)`、`hyperliquidWallet(.test)`、`insecureOrigin(.test)`、`onboarding`、`planning(.request/.stream/.Chart/.Presentation .test)`、`planningPresentation(.test)`、`requestErrors(.test)`、`vergexWinrateQuality(.test)`
- `lib/launch`（6）：`launch.test`、`launchAutopilot(.test)`、`preflight`、`resolve`、`types`
- `pages`（6）：`BeginnerOnboardingPage`、`SettingsPage.test`、`StrategyMarketPage`、`TradingPlanningPage.css/.test.tsx/.tsx`
- `styles`（1）：`brand.css`
- `utils`（1）：`format.test.ts`

### 8.2 只本地有（按目录）

- `components/agent`（9）：`AgentStepPanel`、`ChatInput`、`ChatMessages`、`MarketTicker`、`MessageRenderer`、`PositionsPanel`、`TraderStatusPanel`、`UserPreferencesPanel`、`WelcomeScreen`
- `components/data`（8）：`BoardTable(.test)`、`Boards`、`DataCards`、`HelpTip(.test)`、`boardUtils(.test)`
- `components/landing`（6）：`AboutSection`、`AnimatedSection`、`CommunitySection`、`FeaturesSection`、`HeroSection`、`HowItWorksSection`
- `components/strategy`（11）：`CoinSourceEditor`、`GridConfigEditor`、`IndicatorEditor(.test)`、`MarketContextEditor(.test)`、`PromptSectionsEditor`、`RiskControlEditor(.test)`、`TokenEstimateBar(.test)`
- `components/trader`（14）：`DecisionCard.test`、`ModelConfigModal.test`、`ModelUsagePanel(.test)`、`PositionHistory.test`、`TelegramConfigModal`、`TraderConfigModal.test`、`TradersList.test`、`positionDisplay(.test)`、`scanCadence(.test)`、`traderUpdateRequest(.test)`
- `constants`（1）：`timeframes.ts`
- `i18n`（1）：`translations.test.ts`
- `lib`（7）：`agentChatStorage(.test)`、`modelConfigErrors(.test)`、`modelConfigPayload(.test)`、`tokenLimits`
- `lib/api`（1）：`telegram.ts`
- `pages`（1）：`AgentChatPage.tsx`
- `stores`（1）：`agentChatStore.ts`
- `types`（1）：`agent.ts`

### 8.3 双边都碰过（66）

- **M/M（43，真冲突）**：`LoginPage`、`AdvancedChart`、`ChartTabs`、`ExchangeIcons`、`HeaderBar`、`ModelIcons`、`SiteFooter`、`WhitelistFullPage`、`FooterSection`、`AgentTerminal`、`AgentGrid`、`TerminalHero`、`SetupPage`、`AITradersPage`、`ConfigStatusGrid`、`DecisionCard`、`ExchangeConfigModal`、`ModelConfigModal`、`PositionHistory`、`TraderConfigModal`、`TradersList`、`model-constants`、`branding`、`AuthContext`、`faqData`、`translations`、`api/config`、`api/data`、`api/index`、`api/traders`、`httpClient`、`DataPage`、`SettingsPage`、`StrategyStudioPage`、`TraderDashboardPage`、`AppRoutes`、`paths.test`、`paths`、`tradersConfigStore`、`types/config`、`types/strategy`、`types/trading`、`utils/indicators`。
- **M/D（9，上游改、本地删）**：`OnboardingModeSelector`、`ChartWithOrders`、`ChartWithOrdersSimple`、`TradingViewChart`、`HyperliquidWalletConnect`、`BeginnerGuideCards`、`api/wallet`、`BeginnerOnboardingPage`、`StrategyMarketPage`。
- **D/M（9，上游删、本地改）**：`agent/MarketTicker`、`agent/WelcomeScreen`、`landing/CommunitySection`、`landing/FeaturesSection`、`strategy/CoinSourceEditor`、`strategy/IndicatorEditor`、`strategy/RiskControlEditor`、`strategy/TokenEstimateBar`、`pages/AgentChatPage`。
- **D/D（4）**：`agent/AI500Panel`、`agent/HyperliquidSymbolsPanel`、`strategy/PublishSettingsEditor`、`lib/hyperliquidQuickTrade`。
- **A/A（1）**：`components/trader/AITradersPage.test.tsx`（双方各自新增同名测试）。

---

## 9. 图表

### 9.1 上游新增：TradingView charting submodule + 计划图（已核实）

- `web/vendor/charting` 是 **git submodule**，gitlink `ae99ffb9292fff135db2f8cfc5eb631c138f324a`，`.gitmodules` 指向 `https://github.com/tinkle-community/charting_library.git`（`git show 90c7c1ea:.gitmodules`）。
- `web/scripts/prepare-charting.mjs` 在 `prebuild`/`predev` 把 `vendor/charting/charting_library/` 拷到 `public/charting_library/`；缺文件直接抛错（`web/scripts/prepare-charting.mjs:1-25 @90c7c1ea`）。
- `web/vite.config.ts` 在配置阶段读取 `public/planning/chart.js` 并计算 SHA-256 前 16 位，注入 `__PLANNING_CHART_VERSION__`（`web/vite.config.ts:4-8,17 @90c7c1ea`）。
- `web/src/lib/planning.ts` 运行时先加载 `/charting_library/charting_library.standalone.js`，再加载 `/planning/chart.js?v=<hash>`（`web/src/lib/planning.ts:250-270 @90c7c1ea`）。
- `web/public/planning/chart.js` 是 39,641 B 的手写 `WorkspaceChart` 适配层，校验 venue 只允许 `binance/okx/bitget/hyperliquid`（`web/public/planning/chart.js:20-40 @90c7c1ea`）。

### 9.2 上游 `TradingViewChart` 不是 submodule，而是外部 embed（已核实）

`web/src/components/charts/TradingViewChart.tsx:105-140 @90c7c1ea` 创建 `tradingview-widget-container`，注入 `https://s3.tradingview.com/external-embedding/embed-widget-advanced-chart.js`。它与 submodule 是两套东西。

### 9.3 lightweight-charts：版本相同，组件不同（已核实）

- 双方 `lightweight-charts` 锁定 `5.1.0`，`AdvancedChart` 的 import 完全一致（`createChart/IChartApi/ISeriesApi/Time/UTCTimestamp/CandlestickSeries/LineSeries/HistogramSeries/createSeriesMarkers`）。
- 上游 `AdvancedChart` 1201 行（相对 base +84/-85，主要是 v4 语法与浅色）；本地 1405 行（相对 base +359/-156，包含 Gate 行情与本地指标改造）。
- 上游保留 `ChartWithOrders`（531 行）、`ChartWithOrdersSimple`（121 行）、`TradingViewChart`（398 行）；本地在 `f5c8da16` 后已删除这三个文件。
- 本地 `ChartTabs` 被重写为 crypto-only + 策略标的下拉（`web/src/components/charts/ChartTabs.tsx:1-60 @main`）；上游仍保留 hyperliquid/stocks/forex/metals 多市场切换（`web/src/components/charts/ChartTabs.tsx @90c7c1ea`）。

### 9.4 兼容性判断

- **lightweight-charts 层面兼容**：同版本、同 API，`AdvancedChart/EquityChart/ComparisonChart` 可直接复用或按本地版保留。
- **TradingView submodule 不兼容本地现状**：本地没有 submodule、没有 `public/charting_library`、`vite.config.ts` 也不读取 `public/planning/chart.js`；直接采用上游配置会在 `predev` 阶段失败。
- **Frontier 计划图不可用**：即使补齐 submodule，`WorkspaceChart` 只是绘图库，数据与计划仍来自 `/api/planning/*`（本地无）。
- **ChartTabs 语义冲突**：上游多市场 vs 本地 Gate crypto-only，需按本地产品口径决定。

---

## 10. 上游 `screenshots/` 视觉基线

### 10.1 清单（已核实，`git ls-tree -r --name-only 90c7c1ea -- screenshots`）

| 文件 | 尺寸 | 推断展示页面 |
| --- | --- | --- |
| `competition-page.png` | 272 KB | 竞技场/排行榜 |
| `config-ai-exchanges.png` | 264 KB | AI 模型 + 交易所配置 |
| `config-traders-list.png` | 231 KB | Trader 列表（已目视确认：旧暗色、旧导航） |
| `dashboard-market-chart.png` | 1.7 MB | Dashboard 行情图 |
| `dashboard-page.png` | 457 KB | Dashboard 总览（已目视确认：旧暗色、旧导航） |
| `dashboard-position-history.png` | 2.1 MB | 持仓历史 |
| `dashboard-positions.png` | 1.7 MB | 当前持仓 |
| `dashboard-trading-stats.png` | 1.7 MB | 交易统计 |
| `demo-cover.png` | 2.1 MB | 演示封面 |
| `details-page.png` | 466 KB | 详情页 |
| `strategy-indicators.png` | 250 KB | 策略指标 |
| `strategy-studio.png` | 436 KB | 策略工作室（已目视确认：旧暗色、旧导航、AI500 币源） |

### 10.2 关键事实

- `screenshots/` 自 merge-base 起**没有任何提交**（`git log --oneline 961e016d..90c7c1ea -- screenshots` 为空；`git diff --stat 961e016d 90c7c1ea -- screenshots` 为空）。
- 目视 3 张（dashboard、config-traders-list、strategy-studio）均为**旧暗色主题**、旧导航（Live/Config/Dashboard/Strategy/Backtest/FAQ 或实时/配置/看板/策略/Backtest/常见问题）、旧功能（AI500 币种池、Hyperliquid trader）。
- 因此：**上游截图不能作为新 UI 的视觉基线**，只能作为「改版前」的历史参考。新 UI 的验收基线需要重新截图。

---

## 11. 风险与冲突点

### R1. Tailwind v4 是「全有或全无」（高）

上游删除 `tailwind.config.js`、改用 `@theme`、业务组件使用 `border-(--x)`/`z-9999`/`bg-size-[...]`/`outline-hidden`。本地仍是 v3。若只拷部分组件，这些类在 v3 下静默失效；若整体升 v4，本地 48 个文件、320 处暗色硬编码与 v3 写法需要逐个回归。

### R2. 暗色 → 浅色不是换 token 就结束（高）

本地 `web/src` 有 **320 处** 暗色 hex（`#0B0E11/#0E1217/#1A1D23/#1E2329/#2B3139` 等），分布在 **48 个文件**；上游对应位置已改为 `#f6f8fc/#192434/#295be8` 等。只改 `index.css` 会得到「浅色页面 + 深色卡片/输入框/下拉」的破碎界面。

### R3. 上游删除了本地核心功能（高）

- Agent 对话：上游 `24f6421a` 整目录删除；本地 923 行页面 + 9 组件 + store + 后端 `/api/agent/*`。
- Telegram：上游 `9308f14b` 删除 `api/telegram.ts`、`TelegramConfigModal`；本地仍在 Settings 与 Trader 页使用。
- 策略编辑器：上游删除 7 个编辑器；本地 `StrategyStudioPage` 依赖 `CoinSourceEditor/GridConfigEditor/IndicatorEditor/RiskControlEditor/MarketContextEditor/TokenEstimateBar`。
- 本地 Data 看板：上游改成外部 iframe；本地 `components/data/*` 8 个文件 + `/api/market/*`。
- **直接覆盖会丢功能。**

### R4. 本地已明确删除上游的核心技术栈（高）

`f5c8da16`（2026-11-19）提交说明：「前端彻底删除 Hyperliquid/claw402 与新手老手模式体系」，删除 `lib/api/wallet.ts`、`lib/onboarding.ts`、`BeginnerOnboardingPage`、`ChartTabs` 的 xyz 市场、`StrategyMarketPage` 等，51 文件 -4323 行。上游的新 UI 恰好以 Hyperliquid/Claw402/Frontier 为核心。**这不是「上游有、本地没有」，而是「本地有意不要」。**

### R5. 20+ 个上游接口本地不存在（高）

见第 6 节。影响面不止 Frontier：顶栏 `HyperliquidWalletConnect` 在登录态会自动调用 `getExchangeConfigs()` + `getHyperliquidAgent()`（`web/src/components/common/HyperliquidWalletConnect.tsx:318-327 @90c7c1ea`），本地会 404；`AutopilotLaunchPanel` 会引导用户进入不存在的 Claw402/Hyperliquid 配置；`TerminalDashboard` 的 `getFlowMarkets/getDirectionChangeLeaderboard` 会 404。

### R6. setup token 能力不对等（中）

上游 UI 按 `/api/config.setup_token_required` 动态显示 token 输入；本地不返回该字段，因此不会显示、也不会阻断注册。但本地后端未实现上游 H2 的「首个账号需 setup token」加固，属于**安全能力差异**，而非 UI 阻断。若后续本地加字段但不实现校验，会出现「UI 要求 token、后端不校验」的假安全。

### R7. Data 页的外部依赖（中）

上游 Data 是 `https://vergex.trade/explore` iframe，需要外网、受第三方 CSP/可用性影响、内容不可控；本地是原生 Gate 看板。若采用上游实现，等于把本地数据页下线。

### R8. 语言策略冲突（中）

上游 English-only，本地三语。采用上游 UI 会丢中文/印尼语；保留三语则要补上游新增文案（Frontier/Terminal/Config 等）的 zh/id 翻译，工作量不小。

### R9. 构建链变化（中）

上游 `prebuild/predev` 依赖 `web/vendor/charting` submodule；本地没有 `.gitmodules`。直接采用上游 `package.json` 会在 dev/build 第一步失败。`vite.config.ts` 还会在配置阶段读取 `public/planning/chart.js`，该文件本地不存在。

### R10. 截图基线失效（中）

上游 `screenshots/` 是旧暗色 UI，不能用于验收新 UI；需要重新定义视觉基线。

### R11. 接口契约差异（中）

- 本地 `start/stop` 返回 warnings，上游 UI 不展示。
- 本地 `ModelConfigModal` 有 `reasoningEffort/contextWindow/maxOutputTokens`，`SettingsPage` 有 409 冲突重试；上游没有。
- 本地 `TraderConfigModal` 有 `initial_balance` 与轮询防护，上游没有。
- 本地 `PositionHistory` 展示 `entry_time_source` 等字段，上游类型已改（`entry_time` string→number，但本地后端实际返回 int64 毫秒，运行时兼容）。
- 本地 `getAIUsage` 调 `/api/ai-usage`，上游改用 `/api/statistics/full`。

### R12. 上游自身的死代码/残留（低但会误导）

- `pages/TraderDashboardPage.tsx` 上游已不引用（路由走 `TerminalDashboard`）。
- `components/auth/OnboardingModeSelector.tsx`、`components/common/LanguageSwitcher.tsx` 上游已不引用。
- `index.css` 仍保留 `.btn-outline/.btn-danger` 的暗色 hex（`web/src/index.css:515-532 @90c7c1ea`），虽未被组件使用，但说明「浅色化」并未清理干净。
- `getPromptTemplates()` 无调用点。

### R13. 路由兜底与入口差异（低）

上游 `*` → 首页，本地 `*` → `PageNotFound`；上游 `/traders` 未登录显示 `TraderLaunchGuestPage`，本地跳 Landing；上游 `/welcome` 存在，本地已删。

---

## 12. 待决策（供 grilling，只列事实性问题）

1. **视觉目标**：最终要浅色「NOFX Flow」，还是保留本地暗色 Neo-Gold？若是浅色，是否接受全站重做 320 处硬编码？
2. **Tailwind 版本**：是否整体升级到 v4？若不升级，上游组件需要回退多少 v4 专有类？
3. **语言**：英文单语，还是保留中/英/印尼三语？若三语，上游新增文案的翻译由谁补？
4. **Agent 对话**：是否保留 `/agent` 与 NOFXi 助手？若保留，它在上游导航中放在哪一级？
5. **Telegram**：是否保留 Telegram 配置（Settings tab + Trader 页入口）？上游已删除。
6. **Data 页**：保留本地 Gate 原生看板，还是采用上游 Vergex iframe？两者数据源与运维依赖完全不同。
7. **Strategy Studio**：保留本地「配置编辑器 + 市场环境上下文 + token 估算」，还是采用上游「Claw402 方向榜 + Autopilot」？后者依赖本地没有的 `/api/vergex/*`。
8. **Frontier / Autopilot / Claw402 / Hyperliquid**：是否纳入本次范围？若纳入，后端是否同步实现 20+ 接口？若不纳入，上游这些入口如何隐藏/降级？
9. **品牌资产**：是否替换为 `nofx-flow.svg` + 小写 `nofx` 字标 + 新标题/favicon？本地 `index.html` 仍是旧标题与旧 favicon。
10. **setup token**：是否要求本地后端实现 `setup_token_required` 与 token 校验？当前上游 UI 在本地不会显示该字段，但安全加固缺失。
11. **Dashboard**：采用上游 `TerminalDashboard`（依赖 Vergex）还是本地 `TraderDashboardPage`（依赖 `/api/ai-usage`、GridRisk、ModelUsage）？混合的话，哪些面板保留？
12. **图表**：是否引入 `web/vendor/charting` submodule 与 `prebuild` 拷贝步骤？若只保留 lightweight-charts，Frontier 计划图如何处理？
13. **本地修复**：`TraderConfigModal` 的轮询/初始化防护、`ModelConfigModal` 的能力字段与 409 处理、`start/stop` warnings、`initial_balance`、`positionDisplay`、`scanCadence` 是否必须保留？
14. **视觉基线**：上游 `screenshots/` 已失效，是否需要先定一套新的截图/设计基线再开工？
15. **死代码**：上游保留但不引用的 `TraderDashboardPage`、`OnboardingModeSelector`、`LanguageSwitcher` 是否一并清理？

---

## 附录 A：只上游有的 97 个文件

<details>
<summary>展开</summary>

```
components/auth/BeginnerOnlyExperience.test.tsx
components/auth/InsecureOriginWarning.tsx
components/auth/OnboardingModeSelector.tsx
components/charts/ChartWithOrders.tsx
components/charts/ChartWithOrdersSimple.tsx
components/charts/TradingViewChart.tsx
components/common/AIWalletBackup.css
components/common/AIWalletBackup.test.tsx
components/common/AIWalletBackup.tsx
components/common/BrandLogo.tsx
components/common/CommunityLinks.test.tsx
components/common/HyperliquidFundsPanel.tsx
components/common/HyperliquidWalletConnect.test.tsx
components/common/HyperliquidWalletConnect.tsx
components/landing/FlowLanding.tsx
components/modals/SetupPage.test.tsx
components/planning/ExecutionSchedule.tsx
components/planning/FrontierAccount.test.tsx
components/planning/FrontierAccount.tsx
components/planning/FrontierMarkets.test.tsx
components/planning/FrontierMarkets.tsx
components/planning/FrontierOrderBlocker.test.tsx
components/planning/FrontierOrderBlocker.tsx
components/planning/FrontierSetup.test.tsx
components/planning/FrontierSetup.tsx
components/planning/PlanFunding.test.tsx
components/planning/PlanFunding.tsx
components/planning/PlanStructures.tsx
components/planning/PlanningAI500.test.tsx
components/planning/PlanningAI500.tsx
components/planning/PlanningActivity.tsx
components/planning/PlanningDataPanel.test.tsx
components/planning/PlanningDataPanel.tsx
components/planning/PlanningExperience.test.tsx
components/terminal/Candles.tsx
components/terminal/EdgeProfile.tsx
components/terminal/ExecutionLog.tsx
components/terminal/FlowMarkets.tsx
components/terminal/KlineChart.tsx
components/terminal/LiquidationMap.tsx
components/terminal/OrchestrationTopology.tsx
components/terminal/OrderBook.tsx
components/terminal/RiskRadar.tsx
components/terminal/SignalMatrix.tsx
components/terminal/TerminalDashboard.tsx
components/terminal/WinrateMatrix.test.tsx
components/terminal/WinrateMatrix.tsx
components/terminal/runtimeSafety.test.tsx
components/terminal/terminal.css
components/trader/AutopilotLaunchPanel.tsx
components/trader/BeginnerGuideCards.tsx
components/trader/Claw402ConfigForm.css
components/trader/Claw402ConfigForm.test.tsx
components/trader/Claw402ConfigForm.tsx
components/trader/ConfigPage.css
components/trader/TraderLaunchGuestPage.tsx
components/trader/model-constants.test.ts
contexts/AuthContext.test.tsx
contexts/LanguageContext.test.tsx
lib/api/wallet.ts
lib/demo/demoUniverse.ts
lib/demo/useDemoEngine.ts
lib/frontierAccount.test.ts
lib/frontierAccount.ts
lib/frontierAccounts.test.ts
lib/frontierAccounts.ts
lib/frontierWorkspace.test.ts
lib/frontierWorkspace.ts
lib/hyperliquidWallet.test.ts
lib/hyperliquidWallet.ts
lib/insecureOrigin.test.ts
lib/insecureOrigin.ts
lib/launch/launch.test.ts
lib/launch/launchAutopilot.test.ts
lib/launch/launchAutopilot.ts
lib/launch/preflight.ts
lib/launch/resolve.ts
lib/launch/types.ts
lib/onboarding.ts
lib/planning.request.test.ts
lib/planning.stream.test.ts
lib/planning.ts
lib/planningChart.test.ts
lib/planningPresentation.test.ts
lib/planningPresentation.ts
lib/requestErrors.test.ts
lib/requestErrors.ts
lib/vergexWinrateQuality.test.ts
lib/vergexWinrateQuality.ts
pages/BeginnerOnboardingPage.tsx
pages/SettingsPage.test.tsx
pages/StrategyMarketPage.tsx
pages/TradingPlanningPage.css
pages/TradingPlanningPage.test.tsx
pages/TradingPlanningPage.tsx
styles/brand.css
utils/format.test.ts
```
</details>

## 附录 B：只本地有的 61 个文件

<details>
<summary>展开</summary>

```
components/agent/AgentStepPanel.tsx
components/agent/ChatInput.tsx
components/agent/ChatMessages.tsx
components/agent/MarketTicker.tsx
components/agent/MessageRenderer.tsx
components/agent/PositionsPanel.tsx
components/agent/TraderStatusPanel.tsx
components/agent/UserPreferencesPanel.tsx
components/agent/WelcomeScreen.tsx
components/data/BoardTable.test.tsx
components/data/BoardTable.tsx
components/data/Boards.tsx
components/data/DataCards.tsx
components/data/HelpTip.test.tsx
components/data/HelpTip.tsx
components/data/boardUtils.test.ts
components/data/boardUtils.ts
components/landing/AboutSection.tsx
components/landing/AnimatedSection.tsx
components/landing/CommunitySection.tsx
components/landing/FeaturesSection.tsx
components/landing/HeroSection.tsx
components/landing/HowItWorksSection.tsx
components/strategy/CoinSourceEditor.tsx
components/strategy/GridConfigEditor.tsx
components/strategy/IndicatorEditor.test.tsx
components/strategy/IndicatorEditor.tsx
components/strategy/MarketContextEditor.test.tsx
components/strategy/MarketContextEditor.tsx
components/strategy/PromptSectionsEditor.tsx
components/strategy/RiskControlEditor.test.tsx
components/strategy/RiskControlEditor.tsx
components/strategy/TokenEstimateBar.test.tsx
components/strategy/TokenEstimateBar.tsx
components/trader/DecisionCard.test.tsx
components/trader/ModelConfigModal.test.tsx
components/trader/ModelUsagePanel.test.tsx
components/trader/ModelUsagePanel.tsx
components/trader/PositionHistory.test.tsx
components/trader/TelegramConfigModal.tsx
components/trader/TraderConfigModal.test.tsx
components/trader/TradersList.test.tsx
components/trader/positionDisplay.test.ts
components/trader/positionDisplay.ts
components/trader/scanCadence.test.ts
components/trader/scanCadence.ts
components/trader/traderUpdateRequest.test.ts
components/trader/traderUpdateRequest.ts
constants/timeframes.ts
i18n/translations.test.ts
lib/agentChatStorage.test.ts
lib/agentChatStorage.ts
lib/api/telegram.ts
lib/modelConfigErrors.test.ts
lib/modelConfigErrors.ts
lib/modelConfigPayload.test.ts
lib/modelConfigPayload.ts
lib/tokenLimits.ts
pages/AgentChatPage.tsx
stores/agentChatStore.ts
types/agent.ts
```
</details>

## 附录 C：双边都碰过的 66 个文件

**M/M（43）**

```
components/auth/LoginPage.tsx
components/charts/AdvancedChart.tsx
components/charts/ChartTabs.tsx
components/common/ExchangeIcons.tsx
components/common/HeaderBar.tsx
components/common/ModelIcons.tsx
components/common/SiteFooter.tsx
components/common/WhitelistFullPage.tsx
components/landing/FooterSection.tsx
components/landing/brand/AgentTerminal.tsx
components/landing/core/AgentGrid.tsx
components/landing/core/TerminalHero.tsx
components/modals/SetupPage.tsx
components/trader/AITradersPage.tsx
components/trader/ConfigStatusGrid.tsx
components/trader/DecisionCard.tsx
components/trader/ExchangeConfigModal.tsx
components/trader/ModelConfigModal.tsx
components/trader/PositionHistory.tsx
components/trader/TraderConfigModal.tsx
components/trader/TradersList.tsx
components/trader/model-constants.ts
constants/branding.ts
contexts/AuthContext.tsx
data/faqData.ts
i18n/translations.ts
lib/api/config.ts
lib/api/data.ts
lib/api/index.ts
lib/api/traders.ts
lib/httpClient.ts
pages/DataPage.tsx
pages/SettingsPage.tsx
pages/StrategyStudioPage.tsx
pages/TraderDashboardPage.tsx
router/AppRoutes.tsx
router/paths.test.ts
router/paths.ts
stores/tradersConfigStore.ts
types/config.ts
types/strategy.ts
types/trading.ts
utils/indicators.ts
```

**M/D（9，上游改、本地删）**

```
components/auth/OnboardingModeSelector.tsx
components/charts/ChartWithOrders.tsx
components/charts/ChartWithOrdersSimple.tsx
components/charts/TradingViewChart.tsx
components/common/HyperliquidWalletConnect.tsx
components/trader/BeginnerGuideCards.tsx
lib/api/wallet.ts
pages/BeginnerOnboardingPage.tsx
pages/StrategyMarketPage.tsx
```

**D/M（9，上游删、本地改）**

```
components/agent/MarketTicker.tsx
components/agent/WelcomeScreen.tsx
components/landing/CommunitySection.tsx
components/landing/FeaturesSection.tsx
components/strategy/CoinSourceEditor.tsx
components/strategy/IndicatorEditor.tsx
components/strategy/RiskControlEditor.tsx
components/strategy/TokenEstimateBar.tsx
pages/AgentChatPage.tsx
```

**D/D（4）**

```
components/agent/AI500Panel.tsx
components/agent/HyperliquidSymbolsPanel.tsx
components/strategy/PublishSettingsEditor.tsx
lib/hyperliquidQuickTrade.ts
```

**A/A（1）**

```
components/trader/AITradersPage.test.tsx
```

## 附录 D：双边都未改的 12 个文件

```
App.tsx
components/common/PunkAvatar.tsx
components/landing/brand/Marquee.tsx
hooks/useGitHubStats.ts
hooks/useSystemConfig.ts
lib/api/helpers.ts
lib/clipboard.ts
lib/cn.ts
lib/registrationToggle.test.ts
stores/index.ts
test/setup.ts
types/index.ts
```

---

## 附录 E：上游 `components` 逐文件状态（相对 merge-base）

> `A` = 新增，`M` = 修改，`D` = 删除。另有 2 个未变：`common/PunkAvatar.tsx`、`landing/brand/Marquee.tsx`。

### agent
- D `agent/AI500Panel.tsx`
- D `agent/AgentStepPanel.tsx`
- D `agent/ChatInput.tsx`
- D `agent/ChatMessages.tsx`
- D `agent/HyperliquidSymbolsPanel.tsx`
- D `agent/MarketTicker.tsx`
- D `agent/MessageRenderer.tsx`
- D `agent/PositionsPanel.tsx`
- D `agent/TraderStatusPanel.tsx`
- D `agent/UserPreferencesPanel.tsx`
- D `agent/WelcomeScreen.tsx`

### auth
- A `auth/BeginnerOnlyExperience.test.tsx`
- A `auth/InsecureOriginWarning.tsx`
- M `auth/LoginPage.tsx`
- M `auth/LoginRequiredOverlay.tsx`
- M `auth/OnboardingModeSelector.tsx`
- M `auth/RegisterPage.test.tsx`
- M `auth/RegisterPage.tsx`
- M `auth/RegistrationDisabled.test.tsx`
- M `auth/RegistrationDisabled.tsx`
- M `auth/ResetPasswordPage.tsx`

### charts
- M `charts/AdvancedChart.tsx`
- M `charts/ChartTabs.tsx`
- M `charts/ChartWithOrders.tsx`
- M `charts/ChartWithOrdersSimple.tsx`
- M `charts/ComparisonChart.tsx`
- M `charts/EquityChart.tsx`
- M `charts/TradingViewChart.tsx`

### common
- A `common/AIWalletBackup.css`
- A `common/AIWalletBackup.test.tsx`
- A `common/AIWalletBackup.tsx`
- A `common/BrandLogo.tsx`
- A `common/CommunityLinks.test.tsx`
- M `common/ConfirmDialog.tsx`
- M `common/Container.tsx`
- M `common/DeepVoidBackground.tsx`
- M `common/ExchangeIcons.tsx`
- M `common/Header.tsx`
- M `common/HeaderBar.tsx`
- A `common/HyperliquidFundsPanel.tsx`
- A `common/HyperliquidWalletConnect.test.tsx`
- M `common/HyperliquidWalletConnect.tsx`
- M `common/LanguageSwitcher.tsx`
- M `common/MetricTooltip.tsx`
- M `common/ModelIcons.tsx`
- M `common/SiteFooter.tsx`
- M `common/WebCryptoEnvironmentCheck.tsx`
- M `common/WhitelistFullPage.tsx`

### faq
- M `faq/FAQContent.tsx`
- M `faq/FAQLayout.tsx`
- M `faq/FAQSearchBar.tsx`
- M `faq/FAQSidebar.tsx`

### landing
- D `landing/AboutSection.tsx`
- D `landing/AnimatedSection.tsx`
- D `landing/CommunitySection.tsx`
- D `landing/FeaturesSection.tsx`
- A `landing/FlowLanding.tsx`
- M `landing/FooterSection.tsx`
- D `landing/HeroSection.tsx`
- D `landing/HowItWorksSection.tsx`
- M `landing/LoginModal.tsx`
- M `landing/brand/AgentTerminal.tsx`
- M `landing/brand/BrandFeatures.tsx`
- M `landing/brand/BrandHero.tsx`
- M `landing/brand/BrandStats.tsx`
- M `landing/core/AgentGrid.tsx`
- M `landing/core/DeploymentHub.tsx`
- M `landing/core/LiveFeed.tsx`
- M `landing/core/TerminalHero.tsx`

### modals
- A `modals/SetupPage.test.tsx`
- M `modals/SetupPage.tsx`
- M `modals/TwoStageKeyModal.tsx`

### planning
- A `planning/ExecutionSchedule.tsx`
- A `planning/FrontierAccount.test.tsx`
- A `planning/FrontierAccount.tsx`
- A `planning/FrontierMarkets.test.tsx`
- A `planning/FrontierMarkets.tsx`
- A `planning/FrontierOrderBlocker.test.tsx`
- A `planning/FrontierOrderBlocker.tsx`
- A `planning/FrontierSetup.test.tsx`
- A `planning/FrontierSetup.tsx`
- A `planning/PlanFunding.test.tsx`
- A `planning/PlanFunding.tsx`
- A `planning/PlanStructures.tsx`
- A `planning/PlanningAI500.test.tsx`
- A `planning/PlanningAI500.tsx`
- A `planning/PlanningActivity.tsx`
- A `planning/PlanningDataPanel.test.tsx`
- A `planning/PlanningDataPanel.tsx`
- A `planning/PlanningExperience.test.tsx`

### strategy
- D `strategy/CoinSourceEditor.tsx`
- D `strategy/GridConfigEditor.tsx`
- M `strategy/GridRiskPanel.tsx`
- D `strategy/IndicatorEditor.tsx`
- D `strategy/PromptSectionsEditor.tsx`
- D `strategy/PublishSettingsEditor.tsx`
- D `strategy/RiskControlEditor.tsx`
- D `strategy/TokenEstimateBar.tsx`

### terminal
- A `terminal/Candles.tsx`
- A `terminal/EdgeProfile.tsx`
- A `terminal/ExecutionLog.tsx`
- A `terminal/FlowMarkets.tsx`
- A `terminal/KlineChart.tsx`
- A `terminal/LiquidationMap.tsx`
- A `terminal/OrchestrationTopology.tsx`
- A `terminal/OrderBook.tsx`
- A `terminal/RiskRadar.tsx`
- A `terminal/SignalMatrix.tsx`
- A `terminal/TerminalDashboard.tsx`
- A `terminal/WinrateMatrix.test.tsx`
- A `terminal/WinrateMatrix.tsx`
- A `terminal/runtimeSafety.test.tsx`
- A `terminal/terminal.css`

### trader
- A `trader/AITradersPage.test.tsx`
- M `trader/AITradersPage.tsx`
- A `trader/AutopilotLaunchPanel.tsx`
- M `trader/BeginnerGuideCards.tsx`
- A `trader/Claw402ConfigForm.css`
- A `trader/Claw402ConfigForm.test.tsx`
- A `trader/Claw402ConfigForm.tsx`
- M `trader/CompetitionPage.test.tsx`
- M `trader/CompetitionPage.tsx`
- A `trader/ConfigPage.css`
- M `trader/ConfigStatusGrid.tsx`
- M `trader/DecisionCard.tsx`
- M `trader/ExchangeConfigModal.tsx`
- M `trader/ModelCard.tsx`
- M `trader/ModelConfigModal.tsx`
- M `trader/ModelStepIndicator.tsx`
- M `trader/PositionHistory.tsx`
- D `trader/TelegramConfigModal.tsx`
- M `trader/Tooltip.tsx`
- M `trader/TraderConfigModal.tsx`
- M `trader/TraderConfigViewModal.tsx`
- A `trader/TraderLaunchGuestPage.tsx`
- M `trader/TradersList.tsx`
- A `trader/model-constants.test.ts`
- M `trader/model-constants.ts`
- M `trader/utils.ts`

### ui
- M `ui/alert-dialog.tsx`
- M `ui/input.tsx`
- M `ui/select.tsx`

---

## 附：关键提交索引

| SHA | 日期 | 说明 |
| --- | --- | --- |
| `24f6421a` | 2026-06-27 | 上游删除 Agent 对话、策略编辑器、Hyperliquid quick trade |
| `110bf529` | 2026-06-30 | cream terminal redesign, English-only UI, autopilot launch fixes |
| `d6d689f3` | 2026-10-15 | 简化配置页、删除 Telegram setup |
| `97426a72` | 2026-10-15 | Data 首页改为 Vergex 策略发现 |
| `bcd8fd57` | 2026-10-18 | 品牌与桌面交易工作台刷新（新增 brand.css 1534 行） |
| `9308f14b` | 2026-11-04 | 安全加固、删除 Telegram API |
| `db178165` | 2026-12-14 | 首次注册要求 setup token、登录限流、明文访问警告 |
| `f5c8da16` | 2026-11-19（本地） | 前端彻底删除 Hyperliquid/claw402 与新手老手模式体系 |
| `53718f77` | 2026-11-19（本地） | Data 页 Gate 行情看板重建 |
| `866b9c2c` | 2026-11-19（本地） | 删除策略市场路由/页面/发布编辑器 |
