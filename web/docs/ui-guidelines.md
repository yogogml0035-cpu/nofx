# Web UI 与文案规范

适用范围：`web/` 下新增或迁移的组件、页面和卡片。T01–T13 已完成 shadcn/ui 与 tokens.css 语义令牌迁移，旧颜色别名和遗留组件已删除，不再保留分阶段双轨样式。

## 导入与基础约定

- 组件从 `@/components/ui/<name>` 导入。`cn` 只从 `@/lib/cn` 导入，禁止创建或导入 `@/lib/utils`，禁止安装 `cn` 或 `radix-ui` 汇总包；Radix 依赖用 `@radix-ui/react-*`。
- 配置入口是 `components.json`（`"utils": "@/lib/cn"`）。用官方 shadcn CLI 增补原语后逐行审阅生成的 diff，删掉 Vite 用不到的 `"use client"`，保留 React 18 兼容依赖。
- `web/postcss.config.js` 只保留 `@tailwindcss/postcss`。不要加 `@tailwindcss/vite`，不要改 `--radius-*` 默认值；旧 `--color-nofx-*` 与 `--nofx-*` 颜色别名已删除，组件一律使用 `src/styles/tokens.css` 的语义令牌，不再新增或引用旧 `nofx-*` 颜色变量。
- 一个组件只保留一份实现。`ui/*` 里不放业务请求、SWR 缓存或路由跳转；业务状态留在调用方。

## 组件选用

| 场景 | 选用 | 规则 |
| --- | --- | --- |
| 明确命令（保存、启动、平仓） | `Button` | 一个区域一个主按钮（`variant="default"`）。加载中用 `disabled` + `aria-busy="true"` + 短状态词，防止重复提交 |
| 单行文本、数值、凭证 | `Input` | 配 `Label htmlFor` 或 `aria-label`。API Key/Secret/Passphrase 用 `type="password"`，只经受保护的配置表单提交，不在对话或卡片里回显明文 |
| 多行备注、规则说明输入 | `Textarea` | 配 `Label`；聊天输入的 Enter 发送先检查 `isComposing`，避免中文输入法候选词误发 |
| 字段名称 | `Label` | 用 `htmlFor` 绑定控件 `id`，保证读屏能读出字段名 |
| 只读代码或 JSON | `pre` + `mono` 类 | 不用 `Textarea` 做只读代码块 |
| 普通单选（少量固定选项） | T02 统一后的普通选择器（替换 `ui/select.tsx` 中的 `NofxSelect`） | 保留键盘选取（方向键、`Enter`、`Escape`）和读屏角色 |
| 可搜索单选（长币种或交易员列表） | T02 统一后的可搜索选择器 | 保留输入过滤（`role="combobox"` 加输入框筛选）和选中标记，同时保留键盘导航 |
| 编辑设置、查看详情 | `Dialog` | 用 `DialogTitle`、`DialogDescription` 提供名称和说明 |
| 停止、删除、共用策略覆盖、不可逆交易确认 | `AlertDialog` | 标题写对象与动作；正文写不可逆后果与安全警示；用 `AlertDialogCancel` 和 `AlertDialogAction` 分开取消与确认 |
| 窄屏（`<1024px`）侧边抽屉，如 NOFXi 面板 | `Sheet` | 必须有 `SheetTitle` 和焦点管理；宽屏 `>=1024px` 用桌面分栏 |
| 锚定的小块非模态设置、筛选或说明卡 | `Popover` | 放交互控件（按钮、链接、输入框）时用 `Popover`，不要用 `Tooltip` |
| 行级或卡片级次要动作收纳（“…”菜单） | `DropdownMenu` | 表格行主操作（如平仓）保持直接可见，次要动作放 `DropdownMenu`；不可点项传 `disabled` |
| 文本型补充提示 | `Tooltip` | 见下文 Tooltip 非悬停限制 |
| 工具调用行、长错误详情、技术参数折叠 | `Collapsible` | 触发器保持可键盘聚焦并暴露展开状态；安全错误码可展示，内部原始堆栈不外泄 |
| 同级视图切换（如设置分组标签） | `Tabs` | 每个触发器写清业务名，选中态不只靠颜色 |
| 桌面可调宽分栏（如工作台与 NOFXi 分栏） | `Resizable` | `ResizableHandle` 支持键盘聚焦与方向键调整，宽度和位置随容器重排 |
| 持仓、历史、账户等二维数据 | `Table` | 配 `TableHead` 列名；空态或加载态写在 `TableBody` 单元格内并给加载容器加 `aria-busy="true"`；窄屏允许局部横向滚动 |
| 信息分组面板 | `Card` | 标题、说明、正文、底部动作分别用 `CardTitle`、`CardDescription`、`CardContent`、`CardFooter` |
| 短状态标记 | `Badge` | 文字写清状态（如“仅止损”），不要用纯色块表达保护或盈亏结论 |

## Tooltip 非悬停限制

- 关键信息不得只在 `Tooltip` 里出现。错误原因、保护缺口、时效、风险警示、仓位数量与价格必须在页面正文、警告条或可聚焦弹层中直接可读。
- 触屏没有悬停。需要触屏点按查看的说明用可见文字或 `Popover`，不能依赖 `onMouseEnter`。
- `Tooltip` 只放纯文本，不放按钮或链接。在应用外层挂一次 `TooltipProvider`，`TooltipContent` 里的内容保持简短。
- 图标按钮必须有本地化 `aria-label`，长名称被截断时在附近或详情入口可查全文，不能只靠鼠标悬停。

## 颜色令牌

新组件只用语义令牌类，不写硬编码色值（禁止 `bg-[#295be8]`、`text-[var(--text-secondary)]`、`bg-[var(--panel-bg)]`）。令牌定义在 `src/styles/tokens.css` 的 `@theme` 中。

| 用途 | Tailwind 类 | 变量值 | 对比度（WCAG 2.x 相对亮度法） |
| --- | --- | --- | --- |
| 主色（主按钮、主强调） | `bg-primary`、`text-primary`、`border-primary` | `#295be8` | 配 `text-primary-foreground`（`#ffffff`）为 5.59:1 |
| 画布与正文 | `bg-background`、`text-foreground` | `#f6f8fc`、`#192434` | 正文在画布上 14.70:1 |
| 卡片、弹窗、输入框表面 | `bg-card`、`text-card-foreground` | `#ffffff`、`#192434` | 15.63:1 |
| 浮层菜单、Popover 表面 | `bg-popover`、`text-popover-foreground` | `#ffffff`、`#192434` | 15.63:1 |
| 次要说明文字 | `text-muted-foreground` | `#637087` | 在 `#f6f8fc` 上 4.70:1，在 `#ffffff` 上 5.00:1 |
| 弱背景轨道、分隔底色 | `bg-muted` | `#f3f5fa` | 配 `text-muted-foreground` 为 4.59:1 |
| 悬停/选中浅蓝底与文字 | `bg-accent`、`text-accent-foreground` | `#edf2ff`、`#295be8` | 4.99:1 |
| 次级按钮底色与文字 | `bg-secondary`、`text-secondary-foreground` | `#edf1f7`、`#192434` | 13.79:1 |
| 边框、输入框边框、焦点环 | `border-border`、`border-input`、`ring-ring` | `#e3e8f1`、`#e3e8f1`、`#295be8` | 焦点环保留可见轮廓，不用 `outline-none` 去掉焦点 |
| 弹窗遮罩 | `bg-foreground/45` | `#192434` 45% 透明 | 不写 `rgba(...)` 字面量 |
| 盈利/保护有效填充 | `bg-success`、`text-success-foreground` | `#2e8b57`、`#000000` | 4.95:1 |
| 亏损/危险填充 | `bg-destructive`、`text-destructive-foreground` | `#d6433a`、`#000000` | 4.72:1 |

注意 `#ffffff` 配 `#d6433a` 只有 4.45:1，因此 `destructive-foreground` 固定用 `#000000`，不要在 `Button variant="destructive"` 上手动改成 `text-white`。

### 盈亏与细字颜色

- 盈利对应 `success`（`#2e8b57`），亏损对应 `destructive`（`#d6433a`）。
- 在白色或画布底色上，`#2e8b57` 文字对比度是 4.25:1，`#d6433a` 是 4.45:1，都不够 4.5:1 细字标准。细字金额、百分比和错误正文用 `text-foreground`（`#192434`），靠正负号、图标和文字标签表达方向，例如 `+12.50 USDT`、`−3.20%`、`止盈不足` 配警示图标。只有大号粗体字（不小于 18.66px 且粗体，或 24px 以上常规字）才直接用 `text-success` / `text-destructive`，且仍必须带 `+`/`−` 号或文字。
- 盈亏信息不得只靠红绿颜色区分（U2）。正数写 `+`，负数写 `−`，未知或未采集写 `未采集` / `未知`，不要写成 `0`。
- 不要在 `@theme` 新增 `--color-profit` 或 `--color-loss`：旧 `index.css` 的 `.bg-profit`、`.text-profit` 等非分层规则和 `--binance-*` 旧变量已删除。新代码盈亏细字用上表的 `text-foreground` 配正负号与文字标签，填充用上表的语义令牌。
- 新组件不要读取旧变量 `--muted`（`brand.css` 里它是 `#637087` 文字色）或 `--accent`。

桌面悬浮分栏参考外距 12px（`m-3`）、圆角 16px（`rounded-2xl`）、轻描边 `border-border` 和浅阴影 `shadow`。

## 键盘与焦点要求

- 所有可点操作都能用键盘完成并有可见焦点态。不要用可点 `div` 冒充按钮，优先用 `Button` 或原生 `button`。
- `Dialog`、`AlertDialog`、`Sheet` 打开时焦点进入弹层并限制在内部；按 `Escape` 关闭后焦点回到触发按钮（`DialogTrigger`、`AlertDialogTrigger`、`SheetTrigger`）。打开期间不要卸载或禁用触发按钮导致焦点丢失。
- 不可点击的触发器传 `disabled`，让读屏识别禁用状态，不靠降低透明度伪装。
- `Popover` 和 `DropdownMenu` 按 `Escape` 关闭后焦点回到触发器。`DropdownMenu` 支持方向键移动、回车选中，`disabled` 菜单项不可被选中。
- `Tabs` 支持方向键切换并自动跳过 `disabled` 标签页。
- `Tooltip` 在触发器获得键盘焦点时也能打开，按 `Escape` 关闭且焦点留在触发器上。
- `Collapsible` 展开状态由触发器的 `aria-expanded` 表达；装饰图标加 `aria-hidden="true"`，不干扰按钮名称。

## 双语与无状语简洁文案

### 必须保留的信息

精简文案时删掉的是修饰和重复解释，下面七类信息不能省：

1. 对象：写清是哪个交易员、哪个交易对或哪张策略模板；同名交易员补充可辨业务属性（如绑定交易所账户或策略名称），不显示短 ID 前缀。
2. 单位：`USDT`、`%`、`倍`、`秒`、张数或币数；价格与数量精度与业务一致。
3. 时效与采集时刻：快照回读时间、提案过期时限（如 `5 分钟内有效`）、区间口径。
4. 不可逆后果：市价单提交后不可撤销、停止不平仓等真实后果。
5. 安全警示：如 `已提交委托仍可能成交`、`持仓保留`。警示说一次即可，不在相邻卡片和标题里重复。
6. 状态边界：`已提交` 不等于 `已成交`，`已停止决策` 不等于 `已平仓`，`读取成功` 不等于 `保护有效`。
7. 可访问名称：按钮 `aria-label`、输入框 `Label`、弹窗 `DialogTitle` 同步双语本地化，与可见文字含义一致。

### 写法规则

- 应用页、认证页、设置页、状态、错误和卡片文案用名词短语或短句。去掉副标题复读和修饰状语，直接给结果与对象。
- 中文少用“非常、极、轻松、无缝、高效、完美、请放心、智能地、一键帮您”这类修饰；能用确定动词就用确定动词（`已提交`、`已成交`、`已拒绝`、`加载中`）。
- 英文去掉 `seamlessly`、`effortlessly`、`easily`、`quickly`、`simply`、`just`、`successfully` 等修饰。写 `Order filled`，不写 `Successfully filled order for you`。
- 结果状态用短状态词：`平仓已成交` / `Position closed` 优于 `已成功为您执行平仓操作`。
- 例外范围：产品介绍、帮助页问答与“关于与声明”、NOFXi 自由对话正文允许必要的完整说明句，不硬套固定句数，也不改写历史自由回答的原文。
- 双语同步：`zh` 与 `en` 词典同键同步维护，语义等价、长度各自自然；不把英文枚举、UUID、`operation_id` 或内部原始错误直接摆上卡片。
- 切语言只重绘系统文案、按钮、状态和卡片字段。不得重发模型请求、不得改写自由回答原文，也不得重置未保存的表单编辑（含策略页脏状态与 `config.language`）。

### 对照示例

| 场景 | 不好（状语/含糊/丢后果） | 好（中文） | 好（英文） |
| --- | --- | --- | --- |
| 停止交易员确认 | 确定要快速停止 Alpha 吗？这不会影响您的持仓哦 | 停止交易员 Alpha 的自动决策？持仓保留，已提交委托仍可能成交。 | Stop Alpha's automatic trading? Positions remain; submitted orders can still fill. |
| 部分止盈状态 | 止盈保护正常（只覆盖了一部分） | 止盈不足 0.64 / 1.285 · 回读 14:02:11 | TP shortfall 0.64 / 1.285 · read 14:02:11 |
| 提案有效期 | 请尽快确认，卡片很快就失效啦 | 确认有效期剩余 4 分 30 秒 | Expires in 4 min 30 s |
| 加载按钮 | 正在非常努力地提交... | 提交中 | Submitting |
| 平仓结果 | 已经成功帮您平掉仓位了！ | ETHUSDT 平仓已成交 +125.40 USDT | ETHUSDT position closed +125.40 USDT |
| 图标按钮 | `<button><X /></button>` | `aria-label="关闭"`（英文 `"Close"`） | `aria-label="Close"` |

## 改版前视觉基线（Q6）

- 改版前基线截图统一保存在仓库根目录下的 `scratch/q6-baseline/`（`gitignore` 忽略，位于父交付工作树，不随临时子工作树清理而丢失）。
- 基线由主协调者从锁定基线提交 `cf0b6b35bb65a86b1c77a6649a80bbd935ca99b5` 的干净 `dist/` 抓取，覆盖 `390x844`、`1023x900`、`1024x900`、`1506x1580` 四种视口和 `zh`、`en` 两种语言，使用同一套数据夹具。
- T14 验收时用 `scripts/shots/capture.mjs`（`npm --prefix web run shots -- ...`）在相同视口、语言和数据夹具下抓改版后截图，逐张对照 `scratch/q6-baseline/`。对比重点是主色、画布、面板与文字颜色没有漂移，以及规定的布局迁移已生效。
- 截图脚本与测试不得指向常驻的 `1188`（dev-offline）或 `8888`（main）栈，验收使用隔离环境地址。
