export type Language = 'en' | 'zh'

export function normalizeLanguage(value: unknown): Language {
  return value === 'en' || value === 'zh' ? value : 'en'
}

export const translations = {
  en: {
    // Header
    subtitle: 'Multi-AI Model Trading Platform',
    details: 'Details',
    competition: 'Competition',
    running: 'RUNNING',
    stopped: 'STOPPED',
    logout: 'Logout',
    view: 'View',
    viewConfig: 'View Config',

    // Navigation
    workspaceNav: 'Workspace',
    configNav: 'Config',
    strategyNav: 'Strategy',
    faqNav: 'Help',

    // Footer
    footerTitle: 'NOFX - AI Trading System',
    footerWarning: '⚠️ Trading involves risk. Use at your own discretion.',

    // Stats Cards
    totalEquity: 'Total Equity',
    availableBalance: 'Available Balance',
    totalPnL: 'Total P&L',
    positions: 'Positions',
    margin: 'Margin',
    free: 'Free',

    // Positions Table
    currentPositions: 'Current Positions',
    active: 'Active',
    symbol: 'Symbol',
    side: 'Side',
    entryPrice: 'Entry Price',
    stopLoss: 'Stop Loss',
    takeProfit: 'Take Profit',
    riskReward: 'Risk/Reward',
    markPrice: 'Mark Price',
    quantity: 'Quantity',
    positionValue: 'Position Value',
    leverage: 'Leverage',
    unrealizedPnL: 'Unrealized P&L',
    liqPrice: 'Liq. Price',
    long: 'LONG',
    short: 'SHORT',
    noPositions: 'No Positions',
    noActivePositions: 'No active trading positions',

    // Recent Decisions
    recentDecisions: 'Recent Decisions',
    lastCycles: 'Last {count} trading cycles',
    noDecisionsYet: 'No Decisions Yet',
    aiDecisionsWillAppear: 'AI trading decisions will appear here',
    cycle: 'Cycle',
    success: 'Success',
    failed: 'Failed',
    inputPrompt: 'Input Prompt',
    aiThinking: 'AI Chain of Thought',
    collapse: 'Collapse',
    expand: 'Expand',

    // Equity Chart
    accountEquityCurve: 'Account Equity Curve',
    noHistoricalData: 'No Historical Data',
    dataWillAppear: 'Equity curve will appear after running a few cycles',
    initialBalance: 'Initial Balance',
    currentEquity: 'Current Equity',
    historicalCycles: 'Historical Cycles',
    displayRange: 'Display Range',
    recent: 'Recent',
    allData: 'All Data',
    cycles: 'Cycles',

    // Comparison Chart
    comparisonMode: 'Comparison Mode',
    dataPoints: 'Data Points',
    currentGap: 'Current Gap',
    count: '{count} pts',

    // TradingView Chart
    marketChart: 'Market Chart',
    viewChart: 'Click to view chart',

    // Competition Page
    traders: 'traders',
    live: 'LIVE',
    equity: 'Equity',
    pnl: 'P&L',
    pos: 'Pos',

    // AI Traders Management
    manageAITraders: 'Manage your AI trading bots',
    aiModels: 'AI Models',
    exchanges: 'Exchanges',
    createTrader: 'Create Trader',
    modelConfiguration: 'Model Configuration',
    configured: 'Configured',
    notConfigured: 'Not Configured',
    currentTraders: 'Current Traders',
    noTraders: 'No AI Traders',
    createFirstTrader: 'Create your first AI trader to get started',
    dashboardEmptyTitle: "Let's Get Started!",
    dashboardEmptyDescription:
      'Create your first AI trader to automate your trading strategy. Connect an exchange, choose an AI model, and start trading in minutes!',
    goToTradersPage: 'Create Your First Trader',
    configureModelsFirst: 'Please configure AI models first',
    configureExchangesFirst: 'Please configure exchanges first',
    configureModelsAndExchangesFirst:
      'Please configure AI models and exchanges first',
    modelNotConfigured: 'Selected model is not configured',
    exchangeNotConfigured: 'Selected exchange is not configured',
    confirmDeleteTrader: 'Are you sure you want to delete this trader?',
    status: 'Status',
    start: 'Start',
    stop: 'Stop',
    createNewTrader: 'Create New AI Trader',
    selectAIModel: 'Select AI Model',
    selectExchange: 'Select Exchange',
    traderName: 'Trader Name',
    enterTraderName: 'Enter trader name',
    cancel: 'Cancel',
    create: 'Create',
    configureAIModels: 'Configure AI Models',
    configureExchanges: 'Configure Exchanges',
    aiScanInterval: 'Scan interval (minutes)',
    scanIntervalRecommend:
      'Decisions run at this interval. When it matches a K-line period (5/15/30/60 minutes), a decision starts 5 seconds after that candle closes; otherwise the next decision waits this interval after the previous round finishes.',
    scanCadence: 'Effective cadence: 5s after each {timeframe} candle close',
    scanCadenceUnaligned:
      'Effective cadence: {minutes} minutes after each round (not aligned to a candle close)',
    scanCadenceGridCap:
      'Grid cycles, including breakout, drawdown and daily-loss checks, stay capped at 5 minutes; longer intervals do not take effect.',
    useTestnet: 'Use Testnet',
    enabled: 'Enabled',
    save: 'Save',

    // TraderConfigModal - New keys for hardcoded Chinese strings
    fetchBalanceEditModeOnly: 'Only can fetch current balance in edit mode',
    balanceFetched: 'Current balance fetched',
    balanceFetchFailed: 'Failed to fetch balance',
    balanceFetchNetworkError:
      'Failed to fetch balance, please check network connection',
    saving: 'Saving...',
    saveSuccess: 'Saved successfully',
    saveFailed: 'Save failed',
    editTraderConfig: 'Edit Trader Configuration',
    selectStrategyAndConfigParams:
      'Select Strategy and Configure Basic Parameters',
    basicConfig: 'Basic Configuration',
    traderNameRequired: 'Trader Name *',
    enterTraderNamePlaceholder: 'Enter trader name',
    aiModelRequired: 'AI Model *',
    exchangeRequired: 'Exchange *',
    noExchangeAccount: "Don't have an exchange account? Click to register",
    discount: 'Discount',
    selectTradingStrategy: 'Select Trading Strategy',
    useStrategy: 'Use Strategy',
    noStrategyManual: '-- No Strategy (Manual Configuration) --',
    strategyDefault: ' [Built-in Template]',
    noStrategyHint: 'No strategies yet, please create in Strategy Studio first',
    strategyDetails: 'Strategy Details',
    coinSource: 'Coin Source',
    marginLimit: 'Margin Limit',
    tradingParams: 'Trading Parameters',
    marginMode: 'Margin Mode',
    crossMargin: 'Cross Margin',
    isolatedMargin: 'Isolated Margin',
    show: 'Show',
    hide: 'Hide',
    initialBalanceLabel: 'Initial Balance ($)',
    fetching: 'Fetching...',
    fetchCurrentBalance: 'Fetch Current Balance',
    balanceUpdateHint:
      'Used to manually update the initial balance baseline (e.g., after deposit/withdrawal)',
    autoFetchBalanceInfo:
      "The exchange account's current principal (balance excluding unrealized P&L) is recorded as the initial balance at creation; you can change it later when editing the trader",
    initialBalanceInvalid: 'Initial balance must be greater than 0',
    fetchingBalance: 'Fetching balance...',
    editTrader: 'Save Changes',
    createTraderButton: 'Create Trader',

    // AI Model Configuration
    officialAPI: 'Official API',
    customAPI: 'Custom API',
    apiKey: 'API Key',
    customAPIURL: 'Custom API URL',
    enterAPIKey: 'Enter API Key',
    enterCustomAPIURL: 'Enter custom API endpoint URL',
    useOfficialAPI: 'Use official API service',
    useCustomAPI: 'Use custom API endpoint',

    // Exchange Configuration
    secretKey: 'Secret Key',
    privateKey: 'Private Key',
    walletAddress: 'Wallet Address',
    user: 'User',
    signer: 'Signer',
    passphrase: 'Passphrase',
    enterPrivateKey: 'Enter Private Key',
    enterWalletAddress: 'Enter Wallet Address',
    enterUser: 'Enter User',
    enterSigner: 'Enter Signer Address',
    enterSecretKey: 'Enter Secret Key',
    enterPassphrase: 'Enter Passphrase',
    // Aster API Pro Configuration
    asterApiProTitle: 'Aster API Pro Wallet Configuration',
    asterApiProDesc:
      'Use API Pro wallet for secure trading: API wallet signs transactions, main wallet holds funds (never expose main wallet private key)',
    asterUserDesc:
      'Main wallet address - The EVM wallet address you use to log in to Aster (Note: Only EVM wallets are supported)',
    asterSignerDesc:
      'API Pro wallet address (0x...) - Generate from https://www.asterdex.com/en/api-wallet',
    asterPrivateKeyDesc:
      'API Pro wallet private key - Get from https://www.asterdex.com/en/api-wallet (only used locally for signing, never transmitted)',
    asterUsdtWarning:
      'Important: Aster only tracks USDT balance. Please ensure you use USDT as margin currency to avoid P&L calculation errors caused by price fluctuations of other assets (BNB, ETH, etc.)',
    asterUserLabel: 'Main Wallet Address',
    asterSignerLabel: 'API Pro Wallet Address',
    asterPrivateKeyLabel: 'API Pro Wallet Private Key',
    enterAsterUser: 'Enter main wallet address (0x...)',
    enterAsterSigner: 'Enter API Pro wallet address (0x...)',
    enterAsterPrivateKey: 'Enter API Pro wallet private key',

    // LIGHTER Configuration
    lighterWalletAddress: 'L1 Wallet Address',
    lighterPrivateKey: 'L1 Private Key',
    lighterApiKeyPrivateKey: 'API Key Private Key',
    enterLighterWalletAddress: 'Enter Ethereum wallet address (0x...)',
    enterLighterPrivateKey: 'Enter L1 private key (32 bytes)',
    enterLighterApiKeyPrivateKey:
      'Enter API Key private key (40 bytes, optional)',
    lighterWalletAddressDesc:
      'Your Ethereum wallet address for account identification',
    lighterPrivateKeyDesc:
      'L1 private key for account identification (32-byte ECDSA key)',
    lighterApiKeyPrivateKeyDesc:
      'API Key private key for transaction signing (40-byte Poseidon2 key)',
    lighterApiKeyOptionalNote:
      'Without API Key, system will use limited V1 mode',
    lighterV1Description:
      'Basic Mode - Limited functionality, testing framework only',
    lighterV2Description:
      'Full Mode - Supports Poseidon2 signing and real trading',
    lighterPrivateKeyImported: 'LIGHTER private key imported',
    lighterApiKeyImported: 'LIGHTER API key imported',

    // Exchange names
    asterExchangeName: 'Aster DEX',

    // Secure input
    secureInputButton: 'Secure Input',
    secureInputReenter: 'Re-enter Securely',
    secureInputClear: 'Clear',
    secureInputHint:
      'Captured via secure two-step input. Use "Re-enter Securely" to update this value.',

    // Two Stage Key Modal
    twoStageModalTitle: 'Secure Key Input',
    twoStageModalDescription:
      'Use a two-step flow to enter your {length}-character private key safely.',
    twoStageStage1Title: 'Step 1 · Enter the first half',
    twoStageStage1Placeholder: 'First 32 characters (include 0x if present)',
    twoStageStage1Hint:
      'Continuing copies an obfuscation string to your clipboard as a diversion.',
    twoStageStage1Error: 'Please enter the first part before continuing.',
    twoStageNext: 'Next',
    twoStageProcessing: 'Processing…',
    twoStageCancel: 'Cancel',
    twoStageStage2Title: 'Step 2 · Enter the rest',
    twoStageStage2Placeholder: 'Remaining characters of your private key',
    twoStageStage2Hint:
      'Paste the obfuscation string somewhere neutral, then finish entering your key.',
    twoStageClipboardSuccess:
      'Obfuscation string copied. Paste it into any text field once before completing.',
    twoStageClipboardReminder:
      'Remember to paste the obfuscation string before submitting to avoid clipboard leaks.',
    twoStageClipboardManual:
      'Automatic copy failed. Copy the obfuscation string below manually.',
    twoStageBack: 'Back',
    twoStageSubmit: 'Confirm',
    twoStageInvalidFormat:
      'Invalid private key format. Expected {length} hexadecimal characters (optional 0x prefix).',
    testnetDescription:
      'Enable to connect to exchange test environment for simulated trading',
    securityWarning: 'Security Warning',
    saveConfiguration: 'Save Configuration',

    // Trader Configuration
    positionMode: 'Position Mode',
    crossMarginMode: 'Cross Margin',
    isolatedMarginMode: 'Isolated Margin',
    crossMarginDescription:
      'Cross margin: All positions share account balance as collateral',
    isolatedMarginDescription:
      'Isolated margin: Each position manages collateral independently, risk isolation',
    leverageConfiguration: 'Leverage Configuration',
    btcEthLeverage: 'BTC/ETH Leverage',
    altcoinLeverage: 'Altcoin Leverage',
    leverageRecommendation:
      'Recommended: BTC/ETH 5-10x, Altcoins 3-5x for risk control',
    tradingSymbols: 'Trading Symbols',
    tradingSymbolsPlaceholder:
      'Enter symbols, comma separated (e.g., BTCUSDT,ETHUSDT,SOLUSDT)',
    selectSymbols: 'Select Symbols',
    selectTradingSymbols: 'Select Trading Symbols',
    selectedSymbolsCount: 'Selected {count} symbols',
    clearSelection: 'Clear All',
    confirmSelection: 'Confirm',
    btcEthLeverageValidation: 'BTC/ETH leverage must be between 1-50x',
    altcoinLeverageValidation: 'Altcoin leverage must be between 1-20x',
    invalidSymbolFormat: 'Invalid symbol format: {symbol}, use USDT perps',

    // System Prompt Templates
    systemPromptTemplate: 'System Prompt Template',
    promptTemplateDefault: 'Default Stable',
    promptTemplateAdaptive: 'Conservative Strategy',
    promptTemplateAdaptiveRelaxed: 'Aggressive Strategy',
    promptTemplateHansen: 'Hansen Strategy',
    promptTemplateNof1: 'NoF1 English Framework',
    promptTemplateTaroLong: 'Taro Long Position',
    promptDescDefault: '📊 Default Stable Strategy',
    promptDescDefaultContent:
      'Maximize Sharpe ratio, balanced risk-reward, suitable for beginners and stable long-term trading',
    promptDescAdaptive: '🛡️ Conservative Strategy (v6.0.0)',
    promptDescAdaptiveContent:
      'Strict risk control, BTC mandatory confirmation, high win rate priority, suitable for conservative traders',
    promptDescAdaptiveRelaxed: '⚡ Aggressive Strategy (v6.0.0)',
    promptDescAdaptiveRelaxedContent:
      'High-frequency trading, BTC optional confirmation, pursue trading opportunities, suitable for volatile markets',
    promptDescHansen: '🎯 Hansen Strategy',
    promptDescHansenContent:
      'Hansen custom strategy, maximize Sharpe ratio, for professional traders',
    promptDescNof1: '🌐 NoF1 English Framework',
    promptDescTaroLong: '📈 Taro Long Position Strategy',
    promptDescTaroLongContent:
      'Data-driven decisions, multi-dimensional validation, continuous learning evolution, long position specialist',

    // Loading & Error
    loading: 'Loading...',

    // AI Traders Page - Additional
    inUse: 'In Use',
    noModelsConfigured: 'No configured AI models',
    noExchangesConfigured: 'No configured exchanges',
    information: 'Information',
    editAIModel: 'Edit AI Model',
    addAIModel: 'Add AI Model',
    confirmDeleteModel:
      'Are you sure you want to delete this AI model configuration?',
    cannotDeleteModelInUse:
      'Cannot delete this AI model because it is being used by traders',
    tradersUsing: 'Traders using this configuration',
    pleaseDeleteTradersFirst:
      'Please delete or reconfigure these traders first',
    selectModel: 'Select AI Model',
    pleaseSelectModel: 'Please select a model',
    customBaseURL: 'Base URL (Optional)',
    customBaseURLPlaceholder:
      'Custom API base URL, e.g.: https://api.openai.com/v1',
    leaveBlankForDefault: 'Leave blank to use default API address',
    modelConfigInfo1:
      '• For official API, only API Key is required, leave other fields blank',
    modelConfigInfo2:
      '• Custom Base URL and Model Name only needed for third-party proxies',
    modelConfigInfo3: '• API Key is encrypted and stored securely',
    defaultModel: 'Default model',
    applyApiKey: 'Apply API Key',
    kimiApiNote:
      'Kimi requires API Key from international site (moonshot.ai), China region keys are not compatible',
    leaveBlankForDefaultModel: 'Leave blank to use default model',
    customModelName: 'Model Name (Optional)',
    customModelNamePlaceholder: 'e.g.: deepseek-chat, qwen3-max, gpt-4o',
    reasoningEffort: 'Thinking Effort',
    reasoningEffortHint:
      'Higher effort lets the model reason longer before answering; reasoning and the reply share the same output-token budget.',
    effortLow: 'Low',
    effortMedium: 'Medium',
    effortHigh: 'High',
    effortXHigh: 'Extra High',
    effortMax: 'Max',
    saveConfig: 'Save Configuration',
    editExchange: 'Edit Exchange',
    addExchange: 'Add Exchange',
    confirmDeleteExchange:
      'Are you sure you want to delete this exchange configuration?',
    cannotDeleteExchangeInUse:
      'Cannot delete this exchange because it is being used by traders',
    pleaseSelectExchange: 'Please select an exchange',
    exchangeConfigWarning1:
      '• API keys will be encrypted, recommend using read-only or futures trading permissions',
    exchangeConfigWarning2:
      '• Do not grant withdrawal permissions to ensure fund security',
    exchangeConfigWarning3:
      '• After deleting configuration, related traders will not be able to trade',
    edit: 'Edit',
    viewGuide: 'View Guide',
    binanceSetupGuide: 'Binance Setup Guide',
    closeGuide: 'Close',
    whitelistIP: 'Whitelist IP',
    whitelistIPDesc: 'Binance requires adding server IP to API whitelist',
    serverIPAddresses: 'Server IP Addresses',
    copyIP: 'Copy',
    ipCopied: 'IP Copied',
    copyIPFailed: 'Failed to copy IP address. Please copy manually',
    loadingServerIP: 'Loading server IP...',

    // Error Messages
    createTraderFailed: 'Failed to create trader',
    getTraderConfigFailed: 'Failed to get trader configuration',
    modelConfigNotExist: 'Model configuration does not exist or is not enabled',
    exchangeConfigNotExist:
      'Exchange configuration does not exist or is not enabled',
    updateTraderFailed: 'Failed to update trader',
    modelCapability: {
      forceTitle: 'Model change affects running traders',
      forceMessage:
        'This model change would exceed the context budget of {count} running trader(s): {traders}. Continuing stops them and they must be started manually. Continue?',
      forceOk: 'Force apply and stop traders',
      forceCancel: 'Cancel',
      forceSuccess:
        'Model config saved; {count} affected trader(s) were stopped and must be started manually. Runtime hot reload continues in the background.',
      writeFailedAfterStop:
        'Model config was not saved; {count} affected trader(s) were already stopped and must be started manually.',
      stopFailed:
        'Some affected traders could not be stopped, so the model config was not saved.',
      conflict:
        'Model config changed in another operation. Reload and try again.',
      affectsRunning:
        'This model change would exceed running trader budgets and requires confirmation before stopping them.',
      forceApplyFailed: 'Failed to force-apply model config',
      startBlocked:
        'Trader config saved, but the current configuration was blocked by the start gate and persisted as stopped: {reason}',
      affectedGeneric: 'affected traders',
    },
    modelError: {
      reasoningEffortUnsupported:
        'The model does not support the selected thinking effort. The request was not downgraded or retried.',
      modelRequestRejected:
        'The model service rejected this request. No parameters were changed automatically and no retry was attempted.',
      modelAuthFailed: 'Model service authentication failed.',
      modelRateLimited: 'The model service is rate-limiting requests.',
      modelUpstreamTimeout: 'The model service timed out before replying.',
      modelUpstreamUnavailable: 'The model service is temporarily unavailable.',
    },
    deleteTraderFailed: 'Failed to delete trader',
    operationFailed: 'Operation failed',
    deleteConfigFailed: 'Failed to delete configuration',
    modelNotExist: 'Model does not exist',
    saveConfigFailed: 'Failed to save configuration',
    exchangeNotExist: 'Exchange does not exist',
    deleteExchangeConfigFailed: 'Failed to delete exchange configuration',
    saveSignalSourceFailed: 'Failed to save signal source configuration',
    encryptionFailed: 'Failed to encrypt sensitive data',

    // Login & Register
    login: 'Sign In',
    register: 'Sign Up',
    email: 'Email',
    password: 'Password',
    confirmPassword: 'Confirm Password',
    passwordPlaceholder: 'Enter your password',
    passwordRequirements: 'Password requirements',
    passwordRuleMinLength: 'Minimum 8 characters',
    passwordRuleUppercase: 'At least 1 uppercase letter',
    passwordRuleLowercase: 'At least 1 lowercase letter',
    passwordRuleNumber: 'At least 1 number',
    passwordRuleSpecial: 'At least 1 special character (@#$%!&*?)',
    passwordRuleMatch: 'Passwords match',
    passwordNotMeetRequirements:
      'Password does not meet the security requirements',
    back: 'Back',
    hasAccount: 'Already have an account?',
    forgotPassword: 'Forgot password?',
    forgotAccount: 'Forgot account?',
    resetPassword: 'Reset Password',
    resetPasswordTitle: 'Reset your password',
    newPassword: 'New Password',
    backToLogin: 'Back to Login',
    resetPasswordCliIntro:
      'For security, password recovery is no longer available from the browser. Run this command on the server where NOFX is installed:',
    resetPasswordCliSecurityNote:
      'This requires shell access to the server, which keeps your account safe even when NOFX is exposed to the internet.',
    resetAccountCliIntro:
      'To wipe everything and start over, run this command on the server where NOFX is installed:',
    copy: 'Copy',
    loginFailed: 'Login failed. Please check your email and password.',
    registrationFailed: 'Registration failed. Please try again.',
    sessionExpired: 'Session expired, please login again',
    medium: 'Medium',
    strong: 'Strong',
    passwordTooShort: 'Password must be at least 6 characters',

    // Landing Page
    features: 'Features',
    language: 'Language',
    loggedInAs: 'Logged in as',
    exitLogin: 'Sign Out',
    signIn: 'Sign In',
    registrationClosed: 'Registration Closed',
    registrationClosedMessage:
      'User registration is currently disabled. Please contact the administrator for access.',

    // Hero Section
    heroDescription:
      'NOFX is the future standard for AI trading — an open, community-driven agentic trading OS. Supporting Binance, Aster DEX and other exchanges, self-hosted, multi-agent competition, let AI automatically make decisions, execute and optimize trades for you.',

    // Landing Page CTA
    readyToDefine: 'Ready to define the future of AI trading?',
    startWithCrypto:
      'Starting with crypto markets, expanding to TradFi. NOFX is the infrastructure of AgentFi.',
    getStartedNow: 'Get Started Now',

    // Features Section
    coreFeatures: 'Core Features',
    openCommunityDriven:
      'Open source, transparent, community-driven AI trading OS',
    openSourceSelfHosted: '100% Open Source & Self-Hosted',
    openSourceDesc:
      'Your framework, your rules. Non-black box, supports custom prompts and multi-models.',
    openSourceFeatures1: 'Fully open source code',
    openSourceFeatures2: 'Self-hosting deployment support',
    openSourceFeatures3: 'Custom AI prompts',
    openSourceFeatures4: 'Multi-model support (DeepSeek, Qwen)',
    multiAgentCompetition: 'Multi-Agent Intelligent Competition',
    multiAgentDesc:
      'AI strategies battle at high speed in sandbox, survival of the fittest, achieving strategy evolution.',
    multiAgentFeatures1: 'Multiple AI agents running in parallel',
    multiAgentFeatures2: 'Automatic strategy optimization',
    multiAgentFeatures3: 'Sandbox security testing',
    multiAgentFeatures4: 'Cross-market strategy porting',
    secureReliableTrading: 'Secure and Reliable Trading',
    secureDesc:
      'Enterprise-grade security, complete control over your funds and trading strategies.',
    secureFeatures1: 'Local private key management',
    secureFeatures2: 'Fine-grained API permission control',
    secureFeatures3: 'Real-time risk monitoring',
    secureFeatures4: 'Trading log auditing',

    // About Section
    nofxNotAnotherBot:
      "NOFX is not another trading bot, but the 'Linux' of AI trading —",
    nofxDescription1:
      'a transparent, trustworthy open source OS that provides a unified',
    nofxDescription2:
      "'decision-risk-execution' layer, supporting all asset classes.",
    nofxDescription3:
      'Starting with crypto markets (24/7, high volatility perfect testing ground), future expansion to stocks, futures, forex. Core: open architecture, AI',
    nofxDescription4:
      'Darwinism (multi-agent self-competition, strategy evolution), CodeFi',
    nofxDescription5:
      'flywheel (developers get point rewards for PR contributions).',
    youFullControl: 'You 100% Control',
    fullControlDesc: 'Complete control over AI prompts and funds',

    // How It Works Section
    fourSimpleSteps:
      'Four simple steps to start your AI automated trading journey',
    step1Title: 'Clone GitHub Repository',
    step1Desc:
      'git clone https://github.com/NoFxAiOS/nofx and switch to dev branch to test new features.',
    step2Title: 'Configure Environment',
    step2Desc:
      'Frontend setup for exchange APIs (like Binance, Gate), AI models and custom prompts.',
    step3Title: 'Deploy & Run',
    step3Desc:
      'One-click Docker deployment, start AI agents. Note: High-risk market, only test with money you can afford to lose.',
    step4Title: 'Optimize & Contribute',
    step4Desc:
      'Monitor trading, submit PRs to improve framework. Join Telegram to share strategies.',

    // Community Section (testimonials are kept as-is since they are quotes)

    // Footer Section
    futureStandardAI: 'The future standard of AI trading',
    links: 'Links',
    resources: 'Resources',
    documentation: 'Documentation',
    supporters: 'Supporters',

    // Login Modal
    accessNofxPlatform: 'Access NOFX Platform',
    loginRegisterPrompt:
      'Please login or register to access the full AI trading platform',

    // FAQ Page
    faqStillHaveQuestions: 'Still Have Questions?',

    // FAQ Categories
    faqCategoryGettingStarted: 'Getting Started',
    faqCategoryInstallation: 'Installation',
    faqCategoryConfiguration: 'Configuration',
    faqCategoryTrading: 'Trading',
    faqCategoryTechnicalIssues: 'Technical Issues',
    faqCategorySecurity: 'Security',
    faqCategoryFeatures: 'Features',
    faqCategoryAIModels: 'AI Models',
    faqCategoryContributing: 'Contributing',

    // ===== GETTING STARTED =====
    faqWhatIsNOFX: 'What is NOFX?',
    faqWhatIsNOFXAnswer:
      'NOFX is an open-source AI-powered trading operating system for cryptocurrency and US stock markets. It uses large language models (LLMs) like DeepSeek, GPT, Claude, Gemini to analyze market data and make autonomous trading decisions. Key features include: multi-AI model support, multi-exchange trading, and visual strategy builder.',

    faqHowDoesItWork: 'How does NOFX work?',
    faqHowDoesItWorkAnswer:
      'NOFX works in 5 steps: 1) Configure AI models and exchange API credentials; 2) Create a trading strategy (coin selection, indicators, risk controls); 3) Create a "Trader" combining AI model + Exchange + Strategy; 4) Start the trader - it will analyze market data at regular intervals and make buy/sell/hold decisions; 5) Monitor performance on the dashboard. The AI uses Chain of Thought reasoning to explain each decision.',

    faqIsProfitable: 'Is NOFX profitable?',
    faqIsProfitableAnswer:
      'AI trading is experimental and NOT guaranteed to be profitable. Cryptocurrency futures are highly volatile and risky. NOFX is designed for educational and research purposes. We strongly recommend: starting with small amounts (10-50 USDT), never investing more than you can afford to lose, thoroughly testing before live trading, and understanding that past performance does not guarantee future results.',

    faqSupportedExchanges: 'Which exchanges are supported?',
    faqSupportedExchangesAnswer:
      'CEX (Centralized): Binance Futures, Bybit, OKX, Bitget, Gate, KuCoin, Indodax. DEX (Decentralized): Aster DEX, Lighter. Each exchange has different features - Binance has the most liquidity, Aster and Lighter are fully on-chain. Check the documentation for setup guides for each exchange.',

    faqSupportedAIModels: 'Which AI models are supported?',
    faqSupportedAIModelsAnswer:
      'NOFX supports 7+ AI models: DeepSeek (recommended for cost/performance), Alibaba Qwen, OpenAI (GPT-5.2), Anthropic Claude, Google Gemini, xAI Grok, and Kimi (Moonshot). You can also use any OpenAI-compatible API endpoint. Each model has different strengths - DeepSeek is cost-effective, OpenAI models are powerful but expensive, Claude excels at reasoning.',

    faqSystemRequirements: 'What are the system requirements?',
    faqSystemRequirementsAnswer:
      'Minimum: 2 CPU cores, 2GB RAM, 1GB disk space, stable internet. Recommended: 4GB RAM for running multiple traders. Supported OS: Linux, macOS, or Windows (via Docker or WSL2). Docker is the easiest installation method. For manual installation, you need Go 1.21+, Node.js 18+, and TA-Lib library.',

    // ===== INSTALLATION =====
    faqHowToInstall: 'How do I install NOFX?',
    faqHowToInstallAnswer:
      'Easiest method (Linux/macOS): Run "curl -fsSL https://raw.githubusercontent.com/NoFxAiOS/nofx/main/install.sh | bash" - this installs Docker containers automatically. Then open http://127.0.0.1:3000 in your browser. For manual installation or development, clone the repository and follow the README instructions.',

    faqWindowsInstallation: 'How do I install on Windows?',
    faqWindowsInstallationAnswer:
      'Three options: 1) Docker Desktop (Recommended) - Install Docker Desktop, then run "docker compose -f docker-compose.prod.yml up -d" in PowerShell; 2) WSL2 - Install Windows Subsystem for Linux, then follow Linux installation; 3) Docker in WSL2 - Best of both worlds, run the install script in WSL2 terminal. Access via http://127.0.0.1:3000',

    faqDockerDeployment: 'Docker deployment keeps failing',
    faqDockerDeploymentAnswer:
      'Common solutions: 1) Check Docker is running: "docker info"; 2) Ensure sufficient memory (2GB minimum); 3) If stuck on "go build", try: "docker compose down && docker compose build --no-cache && docker compose up -d"; 4) Check logs: "docker compose logs -f"; 5) For slow pulls, configure a Docker mirror in daemon.json.',

    faqManualInstallation: 'How do I install manually for development?',
    faqManualInstallationAnswer:
      'Prerequisites: Go 1.21+, Node.js 18+, TA-Lib. Steps: 1) Clone repo: "git clone https://github.com/NoFxAiOS/nofx.git"; 2) Install backend deps: "go mod download"; 3) Install frontend deps: "cd web && npm install"; 4) Build backend: "go build -o nofx"; 5) Run backend: "./nofx"; 6) Run frontend (new terminal): "cd web && npm run dev". Access at http://127.0.0.1:3000',

    faqServerDeployment: 'How do I deploy to a remote server?',
    faqServerDeploymentAnswer:
      'Run the install script on your server - it auto-detects the server IP. Access via http://YOUR_SERVER_IP:3000. For HTTPS: 1) Use Cloudflare (free) - add domain, create A record pointing to server IP, set SSL to "Flexible"; 2) Enable TRANSPORT_ENCRYPTION=true in .env for browser-side encryption; 3) Access via https://your-domain.com',

    faqUpdateNOFX: 'How do I update NOFX?',
    faqUpdateNOFXAnswer:
      'For Docker: Run "docker compose pull && docker compose up -d" to pull latest images and restart. For manual installation: "git pull && go build -o nofx" for backend, "cd web && npm install && npm run build" for frontend. Your configurations in data.db are preserved during updates.',

    // ===== CONFIGURATION =====
    faqConfigureAIModels: 'How do I configure AI models?',
    faqConfigureAIModelsAnswer:
      'Go to Config page → AI Models section. For each model: 1) Get API key from the provider (links provided in UI); 2) Enter API key; 3) Optionally customize base URL and model name; 4) Save. API keys are encrypted before storage. Test the connection after saving to verify it works.',

    faqConfigureExchanges: 'How do I configure exchange connections?',
    faqConfigureExchangesAnswer:
      'Go to Config page → Exchanges section. Click "Add Exchange", select exchange type, and enter credentials. For CEX (Binance/Bybit/OKX): Need API Key + Secret Key (+ Passphrase for OKX). For DEX (Aster/Lighter): Need wallet address and API key private key. Always enable only necessary permissions (Futures Trading) and consider IP whitelisting.',

    faqBinanceAPISetup: 'How do I set up Binance API correctly?',
    faqBinanceAPISetupAnswer:
      'Important steps: 1) Create API key in Binance → API Management; 2) Enable ONLY "Enable Futures" permission; 3) Consider adding IP whitelist for security; 4) CRITICAL: Switch to Hedge Mode (双向持仓) in Futures settings → Preferences → Position Mode; 5) Ensure funds are in Futures wallet (not Spot). Common error -4061 means you need Hedge Mode.',

    faqCreateStrategy: 'How do I create a trading strategy?',
    faqCreateStrategyAnswer:
      'Go to Strategy Studio: 1) Coin Source - select which coins to trade (hand-picked Gate perpetual list); 2) Indicators - enable technical indicators (EMA, MACD, RSI, ATR, Volume, OI, Funding Rate); 3) Risk Controls - set leverage limits, max positions, margin usage cap, position size limits; 4) Custom Prompt (optional) - add specific instructions for the AI. Save and assign to a trader.',

    faqCreateTrader: 'How do I create and start a trader?',
    faqCreateTraderAnswer:
      'Go to Traders page: 1) Click "Create Trader"; 2) Select AI Model (must be configured first); 3) Select Exchange (must be configured first); 4) Select Strategy (or use default); 5) Set decision interval (e.g., 5 minutes); 6) Save, then click "Start" to begin trading. Monitor performance on Dashboard page.',

    // ===== TRADING =====
    faqHowAIDecides: 'How does the AI make trading decisions?',
    faqHowAIDecidesAnswer:
      'The AI uses Chain of Thought (CoT) reasoning in 4 steps: 1) Position Analysis - reviews current holdings and P/L; 2) Risk Assessment - checks account margin, available balance; 3) Opportunity Evaluation - analyzes market data, indicators, candidate coins; 4) Final Decision - outputs specific action (buy/sell/hold) with reasoning. You can view the full reasoning in decision logs.',

    faqDecisionFrequency: 'How often does the AI make decisions?',
    faqDecisionFrequencyAnswer:
      'The AI decides at the trader scan interval (3-60 minutes). When the interval matches a K-line period (5/15/30/60 minutes), the decision starts 5 seconds after that candle closes; other intervals use a fixed timer. A shorter interval calls the model more often (higher fees, more noise), so 15-60 minutes suit swing trading. The AI may decide to "hold" (no action) in many cycles.',

    faqNoTradesExecuting: "Why isn't my trader executing any trades?",
    faqNoTradesExecutingAnswer:
      'Common causes: 1) AI decided to wait (check decision logs for reasoning); 2) Insufficient balance in futures account; 3) Max positions limit reached (default: 3); 4) Exchange API issues (check error messages); 5) Strategy constraints too restrictive. Check Dashboard → Decision Logs for detailed AI reasoning each cycle.',

    faqOnlyShortPositions: 'Why is the AI only opening short positions?',
    faqOnlyShortPositionsAnswer:
      'This is usually due to Binance Position Mode. Solution: Switch to Hedge Mode (双向持仓) in Binance Futures → Preferences → Position Mode. You must close all positions first. After switching, the AI can open both long and short positions independently.',

    faqLeverageSettings: 'How do leverage settings work?',
    faqLeverageSettingsAnswer:
      'Leverage is set in Strategy → Risk Controls: BTC/ETH leverage (typically 5-20x) and Altcoin leverage (typically 3-10x). Higher leverage = higher risk and potential returns. Subaccounts may have restrictions (e.g., Binance subaccounts limited to 5x). The AI respects these limits when placing orders.',

    faqStopLossTakeProfit: 'Does NOFX support stop-loss and take-profit?',
    faqStopLossTakeProfitAnswer:
      'The AI can suggest stop-loss/take-profit levels in its decisions, but these are guidance-based rather than hard-coded exchange orders. The AI monitors positions each cycle and may decide to close based on P/L. For guaranteed stop-loss, you can set exchange-level orders manually or adjust the strategy prompt to be more conservative.',

    faqMultipleTraders: 'Can I run multiple traders?',
    faqMultipleTradersAnswer:
      'Yes! NOFX supports running 20+ concurrent traders. Each trader can have different: AI model, exchange account, strategy, decision interval. Use this to A/B test strategies, compare AI models, or diversify across exchanges. Monitor all traders in the workspace overview.',

    faqAICosts: 'How much do AI API calls cost?',
    faqAICostsAnswer:
      'Approximate daily costs per trader (at a 5-minute scan interval): DeepSeek: $0.10-0.50; Qwen: $0.20-0.80; OpenAI: $2-5; Claude: $1-3. Costs depend on prompt length and response tokens. DeepSeek offers the best cost/performance ratio. Longer scan intervals reduce costs.',

    // ===== TECHNICAL ISSUES =====
    faqPortInUse: 'Port 8080 or 3000 already in use',
    faqPortInUseAnswer:
      'Check what\'s using the port: "lsof -i :8080" (macOS/Linux) or "netstat -ano | findstr 8080" (Windows). Kill the process or change ports in .env: NOFX_BACKEND_PORT=8081, NOFX_FRONTEND_PORT=3001. Restart with "docker compose down && docker compose up -d".',

    faqFrontendNotLoading: 'Frontend shows "Loading..." forever',
    faqFrontendNotLoadingAnswer:
      'Backend may not be running or reachable. Check: 1) "curl http://127.0.0.1:8080/api/health" should return {"status":"ok"}; 2) "docker compose ps" to verify containers are running; 3) Check backend logs: "docker compose logs nofx-backend"; 4) Ensure firewall allows port 8080.',

    faqDatabaseLocked: 'Database locked error',
    faqDatabaseLockedAnswer:
      'Multiple processes accessing SQLite simultaneously. Solution: 1) Stop all processes: "docker compose down" or "pkill nofx"; 2) Remove lock files if present: "rm -f data/data.db-wal data/data.db-shm"; 3) Restart: "docker compose up -d". Only one backend instance should access the database.',

    faqTALibNotFound: 'TA-Lib not found during build',
    faqTALibNotFoundAnswer:
      'TA-Lib is required for technical indicators. Install: macOS: "brew install ta-lib"; Ubuntu/Debian: "sudo apt-get install libta-lib0-dev"; CentOS: "yum install ta-lib-devel". After installing, rebuild: "go build -o nofx". Docker images include TA-Lib pre-installed.',

    faqAIAPITimeout: 'AI API timeout or connection refused',
    faqAIAPITimeoutAnswer:
      'Check: 1) API key is valid (test with curl); 2) Network can reach API endpoint (ping/curl); 3) API provider is not down (check status page); 4) VPN/firewall not blocking; 5) Rate limits not exceeded. Default timeout is 120 seconds.',

    faqBinancePositionMode: 'Binance error code -4061 (Position Mode)',
    faqBinancePositionModeAnswer:
      'Error: "Order\'s position side does not match user\'s setting". You\'re in One-way Mode but NOFX requires Hedge Mode. Fix: 1) Close ALL positions first; 2) Binance Futures → Settings (gear icon) → Preferences → Position Mode → Switch to "Hedge Mode" (双向持仓); 3) Restart your trader.',

    faqBalanceShowsZero: 'Account balance shows 0',
    faqBalanceShowsZeroAnswer:
      'Funds are likely in Spot wallet, not Futures wallet. Solution: 1) In Binance, go to Wallet → Futures → Transfer; 2) Transfer USDT from Spot to Futures; 3) Refresh NOFX dashboard. Also check: funds not locked in savings/staking products.',

    faqDockerPullFailed: 'Docker image pull failed or slow',
    faqDockerPullFailedAnswer:
      'Docker Hub can be slow in some regions. Solutions: 1) Configure a Docker mirror in /etc/docker/daemon.json: {"registry-mirrors": ["https://mirror.gcr.io"]}; 2) Restart Docker; 3) Retry pull. Alternatively, use GitHub Container Registry (ghcr.io) which may have better connectivity in your region.',

    // ===== SECURITY =====
    faqAPIKeyStorage: 'How are API keys stored?',
    faqAPIKeyStorageAnswer:
      'API keys are encrypted using AES-256-GCM before storage in the local SQLite database. The encryption key (DATA_ENCRYPTION_KEY) is stored in your .env file. Keys are decrypted only in memory when needed for API calls. Never share your data.db or .env files.',

    faqEncryptionDetails: 'What encryption does NOFX use?',
    faqEncryptionDetailsAnswer:
      'NOFX uses multiple encryption layers: 1) AES-256-GCM for database storage (API keys, secrets); 2) RSA-2048 for optional transport encryption (browser to server); 3) JWT for authentication tokens. Keys are generated during installation. Enable TRANSPORT_ENCRYPTION=true for HTTPS environments.',

    faqSecurityBestPractices: 'What are security best practices?',
    faqSecurityBestPracticesAnswer:
      'Recommended: 1) Use exchange API keys with IP whitelist and minimal permissions (Futures Trading only); 2) Use dedicated subaccount for NOFX; 3) Enable TRANSPORT_ENCRYPTION for remote deployments; 4) Never share .env or data.db files; 5) Use HTTPS with valid certificates; 6) Regularly rotate API keys; 7) Monitor account activity.',

    faqCanNOFXStealFunds: 'Can NOFX steal my funds?',
    faqCanNOFXStealFundsAnswer:
      'NOFX is open-source (AGPL-3.0 license) - you can audit all code on GitHub. API keys are stored locally on YOUR machine, never sent to external servers. NOFX only has the permissions you grant via API keys. For maximum safety: use API keys with trading-only permissions (no withdrawal), enable IP whitelist, use a dedicated subaccount.',

    // ===== FEATURES =====
    faqStrategyStudio: 'What is Strategy Studio?',
    faqStrategyStudioAnswer:
      'Strategy Studio is a visual strategy builder where you configure: 1) Coin Sources - which cryptocurrencies to trade (hand-picked Gate perpetual list); 2) Technical Indicators - EMA, MACD, RSI, ATR, Volume, Open Interest, Funding Rate; 3) Risk Controls - leverage limits, position sizing, margin caps; 4) Custom Prompts - specific instructions for AI. No coding required.',

    faqChainOfThought: 'What is Chain of Thought (CoT)?',
    faqChainOfThoughtAnswer:
      "Chain of Thought is the AI's reasoning process, visible in decision logs. The AI explains its thinking in 4 steps: 1) Current position analysis; 2) Account risk assessment; 3) Market opportunity evaluation; 4) Final decision rationale. This transparency helps you understand WHY the AI made each decision, useful for improving strategies.",

    // ===== AI MODELS =====
    faqWhichAIModelBest: 'Which AI model should I use?',
    faqWhichAIModelBestAnswer:
      'Recommended: DeepSeek for best cost/performance ratio ($0.10-0.50/day). Alternatives: OpenAI for best reasoning but expensive ($2-5/day); Claude for nuanced analysis; Qwen for competitive pricing. You can run multiple traders with different models to compare. Compare their performance in the workspace overview to see which fits your strategy.',

    faqCustomAIAPI: 'Can I use a custom AI API?',
    faqCustomAIAPIAnswer:
      'Yes! NOFX supports any OpenAI-compatible API. In Config → AI Models → Custom API: 1) Enter your API endpoint URL (e.g., https://your-api.com/v1); 2) Enter API key; 3) Specify model name. This works with self-hosted models, alternative providers, or Claude via third-party proxies.',

    faqAIHallucinations: 'What about AI hallucinations?',
    faqAIHallucinationsAnswer:
      'AI models can sometimes produce incorrect or fabricated information ("hallucinations"). NOFX mitigates this by: 1) Providing structured prompts with real market data; 2) Enforcing JSON output format for decisions; 3) Validating orders before execution. However, AI trading is experimental - always monitor decisions and don\'t rely solely on AI judgment.',

    faqCompareAIModels: 'How do I compare different AI models?',
    faqCompareAIModelsAnswer:
      'Create multiple traders with different AI models but same strategy/exchange. Run them simultaneously and compare their overview metrics. Metrics to watch: ROI, win rate, Sharpe ratio, max drawdown.',

    // ===== CONTRIBUTING =====
    faqHowToContribute: 'How can I contribute to NOFX?',
    faqHowToContributeAnswer:
      'NOFX is open-source and welcomes contributions! Ways to contribute: 1) Code - fix bugs, add features (check GitHub Issues); 2) Documentation - improve guides, translate; 3) Bug Reports - report issues with details; 4) Feature Ideas - suggest improvements. Start with issues labeled "good first issue". All contributors may receive airdrop rewards.',

    faqPRGuidelines: 'What are the PR guidelines?',
    faqPRGuidelinesAnswer:
      'PR Process: 1) Fork repo to your account; 2) Create feature branch from dev: "git checkout -b feat/your-feature"; 3) Make changes, run lint: "npm --prefix web run lint"; 4) Commit with Conventional Commits format; 5) Push and create PR to NoFxAiOS/nofx:dev; 6) Reference related issue (Closes #123); 7) Wait for review. Keep PRs small and focused.',

    faqBountyProgram: 'Is there a bounty program?',
    faqBountyProgramAnswer:
      'Yes! Contributors receive airdrop rewards based on contributions: Code commits (highest weight), bug fixes, feature suggestions, documentation. Issues with "bounty" label have cash rewards. After completing work, submit a Bounty Claim. Check CONTRIBUTING.md for details on the reward structure.',

    faqReportBugs: 'How do I report bugs?',
    faqReportBugsAnswer:
      'For bugs: Open a GitHub Issue with: 1) Clear description of the problem; 2) Steps to reproduce; 3) Expected vs actual behavior; 4) System info (OS, Docker version, browser); 5) Relevant logs. For SECURITY vulnerabilities: Do NOT open public issues - DM @Web3Tinkle on Twitter instead.',

    // Web Crypto Environment Check
    environmentCheck: {
      button: 'Check Secure Environment',
      checking: 'Checking...',
      description:
        'Automatically verifying whether this browser context allows Web Crypto before entering sensitive keys.',
      secureTitle: 'Secure context detected',
      secureDesc:
        'Web Crypto API is available. You can continue entering secrets with encryption enabled.',
      insecureTitle: 'Insecure context detected',
      insecureDesc:
        'This page is not running over HTTPS or a trusted localhost origin, so browsers block Web Crypto calls.',
      tipsTitle: 'How to fix:',
      tipHTTPS:
        'Serve the dashboard over HTTPS with a valid certificate (IP origins also need TLS).',
      tipLocalhost:
        'During development, open the app via http://localhost or 127.0.0.1.',
      tipIframe:
        'Avoid embedding the app in insecure HTTP iframes or reverse proxies that strip HTTPS.',
      unsupportedTitle: 'Browser does not expose Web Crypto',
      unsupportedDesc:
        'Open NOFX over HTTPS (or http://localhost during development) and avoid insecure iframes/reverse proxies so the browser can enable Web Crypto.',
      summary: 'Current origin: {origin} • Protocol: {protocol}',
      disabledTitle: 'Transport encryption disabled',
      disabledDesc:
        'Server-side transport encryption is disabled. API keys will be transmitted in plaintext. Enable TRANSPORT_ENCRYPTION=true for enhanced security.',
    },

    environmentSteps: {
      checkTitle: '1. Environment check',
      selectTitle: '2. Select exchange',
    },

    // Two-Stage Key Modal
    twoStageKey: {
      title: 'Two-Stage Private Key Input',
      stage1Description:
        'Enter the first {length} characters of your private key',
      stage2Description:
        'Enter the remaining {length} characters of your private key',
      stage1InputLabel: 'First Part',
      stage2InputLabel: 'Second Part',
      characters: 'characters',
      processing: 'Processing...',
      nextButton: 'Next',
      cancelButton: 'Cancel',
      backButton: 'Back',
      encryptButton: 'Encrypt & Submit',
      obfuscationCopied: 'Obfuscation data copied to clipboard',
      obfuscationInstruction:
        'Paste something else to clear clipboard, then continue',
      obfuscationManual: 'Manual obfuscation required',
    },

    // Error Messages
    errors: {
      privatekeyIncomplete: 'Please enter at least {expected} characters',
      privatekeyInvalidFormat:
        'Invalid private key format (should be 64 hex characters)',
      privatekeyObfuscationFailed: 'Clipboard obfuscation failed',
    },

    // Position History
    positionHistory: {
      title: 'Position History',
      loading: 'Loading position history...',
      noHistory: 'No Position History',
      noHistoryDesc: 'Closed positions will appear here after trading.',
      showingPositions: 'Showing {count} of {total} positions',
      totalPnL: 'Total P&L',
      // Stats
      totalTrades: 'Total Trades',
      winLoss: 'Win: {win} / Loss: {loss}',
      winRate: 'Win Rate',
      profitFactor: 'Profit Factor',
      profitFactorDesc: 'Total Profit / Total Loss',
      plRatio: 'P/L Ratio',
      plRatioDesc: 'Avg Win / Avg Loss',
      sharpeRatio: 'Sharpe Ratio',
      sharpeRatioDesc: 'Risk-adjusted Return',
      maxDrawdown: 'Max Drawdown',
      avgWin: 'Avg Win',
      avgLoss: 'Avg Loss',
      netPnL: 'Net P&L',
      netPnLDesc: 'After Fees',
      grossPnL: 'Gross P&L',
      grossPnLDesc: 'Before Fees and Funding',
      zeroTrades: 'Flat: {count}',
      fee: 'Fee',
      // Direction Stats
      trades: 'Trades',
      avgPnL: 'Avg P&L',
      // Symbol Performance
      symbolPerformance: 'Symbol Performance',
      // Filters
      symbol: 'Symbol',
      allSymbols: 'All Symbols',
      side: 'Side',
      all: 'All',
      sort: 'Sort',
      latestFirst: 'Latest First',
      oldestFirst: 'Oldest First',
      highestPnL: 'Highest P&L',
      lowestPnL: 'Lowest P&L',
      // Table Headers
      entry: 'Entry',
      exit: 'Exit',
      qty: 'Qty',
      value: 'Value',
      lev: 'Lev',
      pnl: 'P&L',
      duration: 'Duration',
      closedAt: 'Closed At',
    },

    // Item #31 / C2.1 R5：来源分类与当前仓位字段
    positionSources: {
      model: 'Model decision',
      exchangeStop: 'Exchange stop',
      importedLegacy: 'Imported legacy',
      devValidation: 'Dev validation',
      unattributed: 'Unattributed',
      callerPending: 'Caller pending',
      unknown: 'Unknown source',
    },
    currentPositionFields: {
      fees: 'Paid fees',
      entryFee: 'E',
      exitFee: 'X',
      fundingFee: 'F',
      protection: 'SL / TP',
      stopLoss: 'SL',
      takeProfit: 'TP',
      status: 'Status',
      capturedAt: 'captured',
      bothActive: 'both active',
      slOnly: 'SL only (no TP)',
      tpOnly: 'TP only (no SL)',
      stale: 'stale snapshot',
      missing: 'missing',
      unreadable: 'unreadable',
      notCaptured: 'not captured yet',
      margin: 'Margin',
      estimated: 'estimated',
      firstSeen: 'First seen',
      entrySource: 'Entry source',
      sourceRuntime: 'runtime',
      sourceDb: 'position record',
      decisions: 'Decisions',
      orders: 'Links',
      stopOrder: 'Stop order',
      open: 'open',
      close: 'close',
      fundingNote: 'Funding window',
      source: 'Source',
      decisionsShort: 'Decisions',
      ordersShort: 'Orders',
      entryLink: 'Entry trade',
      exitLink: 'Exit order',
      baseline: 'Baseline',
      fundingRecorded: 'funding ledger',
      fundingUnavailable: 'funding unavailable',
      allRuns: 'all runs',
      run: 'run',
      none: '—',
    },
    modelUsage: {
      unavailable: 'Unavailable',
    },

    // Data Page
    dataPage: {
      refresh: 'Refresh',
      loading: 'Loading…',
      fetchFailed: 'Data fetch failed',
      lastOk: 'last ok',
      noData: 'No data',
      noItems: 'No items',
      symbol: 'Symbol',
      lastPrice: 'Last',
      volume: 'Volume',
      noSymbolData: 'No symbol data',
      gainers: 'Gainers',
      losers: 'Losers',
      tabBoards: 'Market Boards',
      tabSentiment: 'Indices Sentiment',
      helpChangesDesc:
        'Ranked by 24h price change, switchable between top gainers and losers, to locate the most extreme moves in the market at a glance.',
      helpChangesSignal:
        'Moves confirmed by rising volume are more reliable; leveraged ETFs and low-liquidity pairs naturally amplify swings. Several entries from the same sector hint at strengthening momentum.',
      helpVolumeDesc:
        'Ranked by 24h trading volume (turnover), showing where capital is most concentrated and which markets are deepest.',
      helpVolumeSignal:
        'High-volume pairs have low slippage and are easy to enter or exit; a sudden multiple jump in volume often marks trend initiation or major position turnover, a sign of capital divergence.',
      helpFundingDesc:
        'Perpetual funding rate per 8h: a positive rate means longs pay shorts, a negative rate means shorts pay longs, reflecting the cost of leveraged positioning.',
      helpFundingSignal:
        'An extremely high positive rate signals crowded longs and pullback risk; an extreme negative rate signals crowded shorts and a possible short squeeze. Cross-check with the gainers board to spot overstretched positions.',
      helpLiquidationDesc:
        'Forced-liquidation amounts concentrated per symbol within a recent window; the bar shows the long vs short share of liquidations.',
      helpLiquidationSignal:
        'Large liquidations mean forced closing accelerates price moves (long cascades or short cascades); dense liquidation zones often act as short-term support or resistance, and clustered liquidations imply liquidity is drying up fast.',
      gainersTop20: 'Top Gainers (20)',
      losersTop20: 'Top Losers (20)',
      volumeTop20: 'Top Volume (20)',
      positive: 'Positive',
      negative: 'Negative',
      fundingPositiveTop20: 'Funding Rates (Positive · Longs Pay) Top 20',
      fundingNegativeTop20: 'Funding Rates (Negative · Shorts Pay) Top 20',
      fundingPer8h: 'Funding / 8h',
      noRateInDirection: 'No funding rates in this direction',
      marketOverview: 'Market Overview',
      totalMarketCap: 'Total Market Cap',
      totalVolume: '24h Volume',
      activeCoins: 'Active Coins',
      altcoinSeason: 'Altcoin Season',
      fearGreed: 'Fear & Greed Index',
      change24hAccumulating: '24h change: — (accumulating)',
      updatedAt: 'Updated',
      newsAnnouncements: 'News & Announcements',
      btcNews: 'BTC News',
      marketAnnouncements: 'Announcements',
      socialSentiment: 'Social Sentiment',
      mentions: 'mentions',
      liquidationHotspots: 'Liquidation Hotspots',
      noLiquidationsInWindow: 'No liquidations in window',
      longLiquidation: 'Longs',
      shortLiquidation: 'Shorts',
      ordersSuffix: ' orders',
    },

    // Strategy Studio Page
    strategyStudio: {
      title: 'Strategy Studio',
      subtitle: 'Configure and test trading strategies',
      strategies: 'Strategies',
      newStrategy: 'New',
      strategyType: 'Strategy Type',
      aiTrading: 'AI Trading',
      aiTradingDesc: 'AI analyzes market and makes trading decisions',
      gridTrading: 'AI Grid Trading',
      gridTradingDesc: 'AI-controlled grid strategy for ranging markets',
      gridConfig: 'Grid Configuration',
      coinSource: 'Coin Source',
      indicators: 'Indicators',
      riskControl: 'Risk Control',
      promptSections: 'Prompt Editor',
      customPrompt: 'Extra Prompt',
      save: 'Save',
      saving: 'Saving...',
      default: 'Built-in Template',
      promptPreview: 'Prompt Preview',
      aiTestRun: 'AI Test',
      systemPrompt: 'System Prompt',
      userPrompt: 'User Prompt',
      loadPrompt: 'Generate Prompt',
      refreshPrompt: 'Refresh',
      promptVariant: 'Style',
      balanced: 'Balanced',
      aggressive: 'Aggressive',
      conservative: 'Conservative',
      selectModel: 'Select AI Model',
      runTest: 'Run AI Test',
      running: 'Running...',
      aiOutput: 'AI Output',
      reasoning: 'Reasoning',
      decisions: 'Decisions',
      duration: 'Duration',
      noModel: 'Please configure AI model first',
      testNote: 'Test with real AI, no trading',
      newStrategyName: 'New Strategy',
      strategyCopy: 'Strategy Copy',
      strategyDeleted: 'Strategy deleted',
      confirmDeleteStrategy: 'Delete this strategy?',
      confirmDelete: 'Confirm Delete',
      delete: 'Delete',
      cancel: 'Cancel',
      strategyExported: 'Strategy exported',
      invalidStrategyFile: 'Invalid strategy file',
      imported: 'Imported',
      strategyImported: 'Strategy imported',
      strategySaved: 'Strategy saved',
      importStrategy: 'Import Strategy',
      newStrategyTooltip: 'New Strategy',
      export: 'Export',
      duplicate: 'Duplicate',
      deleteTooltip: 'Delete',
      addDescription: 'Add strategy description...',
      unsaved: 'Unsaved',
      discardChanges: 'Discard',
      selectOrCreate: 'Select or create a strategy',
      customPromptDesc:
        'Extra prompt appended to System Prompt for personalized trading style',
      customPromptPlaceholder: 'Enter custom prompt...',
      generatePromptPreview: 'Click to generate prompt preview',
      runAiTestHint: 'Click to run AI test',
      tokenEstimate: 'Token Estimate',
      tokenEstimating: 'Estimating...',
      tokenTooltip: 'Compared with the model context window in effect',
      outputCapped: 'output capped at max output',
      renderedPromptNote: 'rendered prompt estimate (conservative tokenizer)',
      upperBoundNote:
        'conservative upper bound: no trader is bound yet (includes max positions)',
      observedPromptNote: 'based on the last real runtime prompt observation',
      observedPromptNotice:
        'Basis: the last real runtime prompt input, which is larger than the configuration estimate.',
      upperBoundNotice:
        'No bound trader: showing the conservative upper bound, not the current live estimate.',
      configLanguage: 'Strategy language',
      sharedSaveTitle: 'Save shared strategy',
      sharedSaveMessage:
        'Traders: {traders}. Saving creates v{next}; running traders keep their current running versions until the next explicit start.',
      sharedBadge: 'Shared strategy · {count} traders',
      inUseBy: 'Strategy in use by {names}',
      closeError: 'Dismiss error',
    },

    // Metric Tooltip
    metricTooltip: {
      formula: 'Formula',
    },

    // Login Required Overlay
    loginRequired: {
      title: 'Sign in required',
      subtitleWithFeature: 'Sign in to use {featureName}',
      subtitleDefault: 'Sign in to continue',
      loginButton: 'Sign in',
      registerButton: 'Create account',
    },

    // Advanced Chart
    advancedChart: {
      updating: 'Updating...',
      indicators: 'Indicators',
      orderMarkers: 'Order Markers',
      technicalIndicators: 'Technical Indicators',
      clickToToggle: 'Click to toggle indicators',
      protectionUnreadable:
        'Protection orders unreadable (overlay may be incomplete)',
      slShort: 'SL',
      tpShort: 'TP',
    },

    // Comparison Chart
    comparisonChart: {
      '1d': '1D',
      '3d': '3D',
      '7d': '7D',
      '30d': '30D',
      all: 'All',
    },

    traderDashboard: {
      connectionFailed: 'Connection Failed',
      connectionFailedDesc: 'Please check if the backend service is running.',
      retry: 'Retry',
      confirmClosePosition:
        'Are you sure you want to close {symbol} {side} position?',
      confirmClose: 'Confirm Close',
      confirm: 'Confirm',
      cancel: 'Cancel',
      positionClosed: 'Position closed successfully',
      closePending: 'The close was sent; its fill is still being verified',
      closeFailed: 'Failed to close position',
      closeNeedsRefresh:
        'The position changed; refresh the positions and try again',
      hideAddress: 'Hide address',
      showFullAddress: 'Show full address',
      copyAddress: 'Copy address',
      noAddressConfigured: 'No address configured',
      action: 'Action',
      entry: 'Entry',
      mark: 'Mark',
      qty: 'Qty',
      value: 'Value',
      lev: 'Lev.',
      uPnL: 'uPnL',
      liq: 'Liq.',
      closePosition: 'Close Position',
      close: 'Close',
      showingPositions: 'Showing {shown} of {total} positions',
      perPage: 'Per page',
      accountFetchFailed:
        'DATA_FETCH::FAILED — Account data unavailable, check connection',
      positionsFetchFailed: 'Position data unavailable',
      decisionsFetchFailed: 'Decision data unavailable',
    },

    // AITradersPage toast messages
    aiTradersToast: {
      creating: 'Creating...',
      created: 'Created successfully',
      createFailed: 'Creation failed',
      saving: 'Saving...',
      saved: 'Saved successfully',
      saveFailed: 'Save failed',
      deleting: 'Deleting...',
      deleted: 'Deleted successfully',
      deleteFailed: 'Deletion failed',
      stopping: 'Stopping...',
      stopped: 'Stopped',
      stopFailed: 'Stop failed',
      starting: 'Starting...',
      started: 'Started',
      startFailed: 'Start failed',
      updating: 'Updating...',
      updatingConfig: 'Updating config...',
      configUpdated: 'Config updated',
      configUpdateFailed: 'Config update failed',
      updateFailed: 'Update failed',
      updatingModelConfig: 'Updating model config...',
      modelConfigUpdated: 'Model config updated',
      modelConfigUpdateFailed: 'Model config update failed',
      deletingExchange: 'Deleting exchange account...',
      exchangeDeleted: 'Exchange account deleted',
      exchangeDeleteFailed: 'Failed to delete exchange account',
      updatingExchangeConfig: 'Updating exchange config...',
      exchangeConfigUpdated: 'Exchange config updated',
      exchangeConfigUpdateFailed: 'Failed to update exchange config',
      creatingExchange: 'Creating exchange account...',
      exchangeCreated: 'Exchange account created',
      exchangeCreateFailed: 'Failed to create exchange account',
    },

    // ModelConfigModal
    modelConfig: {
      selectModel: 'Select Model',
      configure: 'Configure',
      configureApi: 'Configure API',
      chooseProvider: 'Choose Your AI Provider',
      otherApiEntry: 'Other API Providers',
      otherApiEntryDesc:
        'Use your own API key for OpenAI, Claude, Gemini, DeepSeek, and more.',
      recommended: 'Best',
      selectAiModel: 'Choose AI Model',
      back: 'Back',
      startTrading: 'Start Trading',
      modelsConfigured: 'Models with a blue badge are already configured',
      getApiKey: 'Get API Key',
      testConnection: 'Test Connection',
      testingConnection: 'Testing...',
      contextWindow: 'Context Window',
      contextWindowHint:
        'Model context window in tokens (prompt + completion). A new model defaults to 1,000,000 (1M); an existing model keeps its saved value. Set the actual window for small-context or relay models.',
      maxOutputTokens: 'Max Output Tokens (incl. thinking)',
      maxOutputTokensHint:
        'Per-request output cap in tokens, including hidden thinking. When AI_MAX_TOKENS is set, the request sends the smaller of it and this value; the effort budget is also capped here. Defaults to 65,536; must not exceed the context window.',
      capabilityPositive:
        'Context window and max output tokens must be positive integers.',
      capabilityExceedsWindow:
        'Max output tokens cannot exceed the context window.',
    },

    // ExchangeConfigModal
    exchangeConfig: {
      selectExchange: 'Select Exchange',
      configure: 'Configure',
      chooseExchange: 'Choose Your Exchange',
      centralizedExchanges: 'Centralized Exchanges',
      decentralizedExchanges: 'Decentralized Exchanges',
      register: 'Register',
      bonus: 'Bonus',
      accountName: 'Account Name',
      accountNamePlaceholder: 'e.g., Main Account',
      pleaseEnterAccountName: 'Please enter account name',
      useBinanceFuturesApi: 'Use "Spot & Futures Trading" API',
      viewTutorial: 'View Tutorial',
      lighterApiKeySetup: 'Lighter API Key Setup',
      lighterApiKeyDesc: 'Generate an API Key on Lighter website',
      apiKeyIndex: 'API Key Index',
      apiKeyIndexTooltip: 'API Key index starts from 0',
      back: 'Back',
    },

    // TelegramConfigModal
    telegram: {
      botSetup: 'Telegram Bot Setup',
      createBot: 'Create Bot',
      bindAccount: 'Bind Account',
      done: 'Done',
      invalidTokenFormat:
        'Invalid Bot Token format. Expected "numbers:alphanumeric"',
      tokenSaved: 'Bot Token saved, waiting for binding',
      saveFailed: 'Save failed, please verify the token',
      unbound: 'Telegram account unbound',
      unbindFailed: 'Unbind failed',
      step1Title: 'Step 1: Create your Bot in Telegram',
      step1Desc1: 'Open Telegram, search for',
      step1Desc2: 'Send',
      step1Desc2Suffix: 'command',
      step1Desc3: 'Follow prompts to set bot name and username',
      step1Desc4: 'BotFather will return a Token, copy it',
      openBotFather: 'Open @BotFather',
      pasteToken: 'Paste Bot Token',
      tokenFormat: 'Format: numbers:alphanumeric, e.g. 123456789:ABCdef...',
      selectAiModel: 'Select AI Model (optional)',
      noEnabledModels: 'No enabled models. Configure one in AI Models first.',
      autoSelect: '— Auto-select (recommended)',
      autoUseEnabled: 'Leave blank to auto-use any enabled model',
      savingToken: 'Saving...',
      saveAndContinue: 'Save & Continue',
      step2Title: 'Step 2: Bind with a one-time token',
      step2Desc1: 'Search for your newly created Bot in Telegram',
      step2Desc2: 'Generate a bind token below and copy the command',
      step2Desc3: 'Send the command in a private chat with your Bot',
      currentToken: 'Current Token',
      waitingForStart:
        'Waiting for you to send /start... Refresh page after sending',
      reconfigureToken: 'Reconfigure Token',
      bindSuccess: 'Bound successfully!',
      generateBindToken: 'Generate bind token',
      generatingBindToken: 'Generating...',
      bindTokenHint:
        'Send this command in a private chat with your Bot. Single-use and expires quickly.',
      bindTokenExpires: 'Expires at',
      bindTokenFailed: 'Failed to generate bind token',
      noStartReceived:
        'No /start received yet. Please send /start to your Bot first',
      checkFailed: 'Check failed',
      checkStatus: 'Check Status',
      botActive: 'Telegram Bot is Active!',
      botActiveDesc:
        'You can now control the trading system via natural language in Telegram',
      supportedCommands: 'Supported Commands',
      cmdHelp: 'Show all commands',
      cmdStatus: 'Show trader status',
      cmdNaturalLang: 'Natural language',
      cmdStartStop: 'Start/stop trader',
      cmdControl: 'Natural language control',
      cmdPositions: 'View positions',
      cmdPositionsDesc: 'Real-time position query',
      cmdStrategy: 'Configure strategy',
      cmdStrategyDesc: 'Modify trading strategy',
      unbinding: 'Unbinding...',
      unbindAccount: 'Unbind Account',
      aiModelLabel: 'AI Model (for natural language)',
      aiModelAutoSelect: '— Auto-select',
      modelUpdated: 'AI model updated',
      modelUpdateFailed: 'Update failed',
      save: 'Save',
      loading: 'Loading...',
    },

    traderConfigView: {
      traderConfig: 'Trader Configuration',
      configInfo: '{name} configuration details',
      running: 'Running',
      stopped: 'Stopped',
      basicInfo: 'Basic Information',
      traderName: 'Trader Name',
      aiModel: 'AI Model',
      exchange: 'Exchange',
      initialBalance: 'Initial Balance',
      marginMode: 'Margin Mode',
      crossMargin: 'Cross',
      isolatedMargin: 'Isolated',
      scanInterval: '{minutes} minutes',
      scanIntervalLabel: 'Scan Interval',
      strategyUsed: 'Strategy Used',
      strategyName: 'Strategy Name',
      close: 'Close',
      runningReadOnly:
        'This trader is running. Configuration is read-only until it is stopped.',
      yes: 'Yes',
      no: 'No',
    },
    candidateCoins: 'Candidate Coins',
    accountSettings: 'Account settings',
    systemPrompt: 'System Prompt',
    userPrompt: 'User Prompt',
    protectionResult: 'Protection update',
    protectionApplied: 'Applied (read back)',
    protectionUnchanged: 'No change needed',
    protectionPending: 'Pending confirmation',
    protectionRejected: 'Rejected',
    protectionOrderId: 'Order ID',
    protectionConfirmSource: 'Confirmed by',
    orderTradeId: 'order/trade id',
    exchangeSavedReenter: 'Saved. Re-enter to replace.',
    exchangeCredentialStatus: 'Saved credential status',
    exchangeCredentialConfigured: 'configured',
    exchangeCredentialNotConfigured: 'not configured',
    exchangeDeleteLabel: 'Delete exchange',
    twoStageToastCopied: 'Obfuscation string copied to clipboard',
    twoStageToastCopyFailed:
      'Copy failed, please copy the obfuscation string manually',
    twoStageToastClipboardUnavailable:
      'This browser does not support automatic copy, please copy manually',
    modelConfigModal: {
      keyStatus: 'Current model key status: ',
      keyConfigured: 'API Key configured',
      keyMissing: 'API Key not configured',
      savedKeyPlaceholder: 'Saved. Re-enter to replace.',
      close: 'Close',
      delete: 'Delete',
      errorDetails: 'Details',
      errorCodeLabel: 'Error code',
      operationIdLabel: 'Operation ID',
    },
    positionHistoryPanel: {
      tradesCount: '{count} trades',
      netSuffix: 'net',
      grossSuffix: 'gross',
      marginReturn: 'margin return',
    },
    tradersWorkbench: {
      title: 'Configuration',
      eyebrow: 'YOUR WORKSPACE',
      subtitle: 'Connect your AI. Link your accounts. Choose how you trade.',
      yourTraders: 'Your traders',
      yourTradersHint: 'Create, edit, start and stop your traders.',
      checkingTraders: 'Checking traders…',
      noTraderRunning: 'No trader is running',
      oneTraderRunning: '1 trader is running',
      tradersRunning: '{count} traders running',
      connectionsSummary:
        'AI models: {models} · Exchange accounts: {exchanges}',
      addModel: 'Add Model',
      notifications: 'NOTIFICATIONS',
      telegram: 'Telegram Bot',
      telegramHint: 'Trading notifications',
      refresh: 'Refresh',
      refreshing: 'Refreshing…',
    },
    dashboardPage: {
      switchTrader: 'Switch trader',
      title: 'Dashboard',
      subtitle: 'Performance, positions and your AI’s latest decisions.',
      model: 'model',
      exchange: 'exchange',
      strategy: 'strategy',
      noStrategy: 'No strategy',
      cycles: 'cycles',
      runtime: 'runtime',
      minutes: 'min',
      wallet: 'wallet',
      updated: 'updated',
      entryPending: 'Entry time pending',
      entryOpened: 'opened {time} ({source})',
    },
    settings: {
      title: 'Settings',
      tabAccount: 'Account',
      tabModels: 'AI Models',
      tabExchanges: 'Exchanges',
      tabTelegram: 'Telegram',
      email: 'Email',
      changePassword: 'Change Password',
      newPassword: 'New Password',
      passwordPlaceholder: 'At least 8 characters',
      updating: 'Updating...',
      updatePassword: 'Update Password',
      passwordTooShort: 'Password must be at least 8 characters',
      passwordUpdated: 'Password updated',
      passwordUpdateFailed: 'Failed to update password',
      modelsConfiguredOne: '{count} model configured',
      modelsConfiguredOther: '{count} models configured',
      addModel: 'Add Model',
      noModels: 'No AI models configured yet',
      badgeApiKey: 'API Key',
      badgeCustomModel: 'Custom Model',
      badgeBaseUrl: 'Base URL',
      modelApiProtocol: 'API Protocol',
      modelProtocolResponses: 'Responses API',
      modelProtocolChatCompletions: 'Chat Completions',
      modelProtocolBadgeResponses: 'Responses',
      modelProtocolBadgeChatCompletions: 'Chat Completions',
      modelProtocolBadgeMessages: 'Messages',
      modelMissingCredentials: 'Missing credentials',
      capabilitySummary: '{context} context · {output} max output',
      active: 'Active',
      inactive: 'Inactive',
      exchangesConnectedOne: '{count} account connected',
      exchangesConnectedOther: '{count} accounts connected',
      refreshing: 'Refreshing…',
      refreshBalances: 'Refresh Balances',
      addExchange: 'Add Exchange',
      noExchanges: 'No exchange accounts connected yet',
      badgeSecret: 'Secret',
      badgePassphrase: 'Passphrase',
      badgeAsterKey: 'Aster Key',
      badgeLighterKey: 'Lighter Key',
      balance: 'Balance',
      available: 'Available',
      balanceUnavailable: 'Balance unavailable:',
      exchangeUpdated: 'Exchange config updated',
      exchangeCreated: 'Exchange account created',
      exchangeSaveFailed: 'Failed to save exchange config',
      exchangeDeleted: 'Exchange account deleted',
      exchangeDeleteFailed: 'Failed to delete exchange account',
      modelSaved: 'Model config saved',
      modelSaveFailed: 'Failed to save model config',
      modelRemoved: 'Model config removed',
      modelRemoveFailed: 'Failed to remove model config',
      modelNotFound: 'Model not found',
      loadModelsFailed: 'Failed to load AI models',
      loadExchangesFailed: 'Failed to load exchanges',
      loadBalancesFailed: 'Failed to load exchange balances',
      telegramIntro:
        'Connect a Telegram bot to receive trading notifications and interact with your traders.',
      configureTelegram: 'Configure Telegram Bot',
      aboutAndNotices: 'About & notices',
      exchangeKeyKeepHint: 'Saved. Leave blank to keep unchanged',
    },

    loggingIn: 'Signing in...',
    authWorkspaceBadge: 'Your trading workspace',
    authHeadlineTop: 'AI-Powered',
    authHeadlineBottom: 'Trading Terminal',
    authIntro:
      'Plug into 9 exchanges including Binance, OKX, Gate, and 7 LLM models. Deploy 24/7 automated strategies with natural language.',
    authContinueEmail: 'Continue with your email',
    authStatExchanges: 'Exchanges',
    authStatModels: 'AI Models',
    authStatAlwaysOn: 'Always On',
    authLocalWorkspace: 'Local workspace',
    authShowPassword: 'Show password',
    authHidePassword: 'Hide password',
    authBackToHome: 'Back to home',
    registerHeading: 'Create your account',
    registerSubtitle:
      'Set up your local NOFX workspace. Connect your exchanges and models when you are ready.',
    registrationServerError: 'Registration failed due to server error',
    setupTokenLabel: 'Setup token',
    setupTokenPlaceholder: 'Printed in the server log at startup',
    setupTokenHelp:
      'Only the person who runs this server can create its owner account. Find the token with docker compose logs nofx | grep "Setup token", in the console of a native install, or use the NOFX_SETUP_TOKEN value you configured.',
    setupTokenRequiredError: 'Enter the setup token from the server log',
    betaCodeRequired:
      'A beta code is required to register during the closed beta',
    priorityAccessCode: 'Priority Access Code',
    betaCodeHelp: 'Enter your six-character access code.',
    creatingAccount: 'Creating account…',
    createAccount: 'Create account',
    setupWelcome: 'Welcome to NOFX',
    setupSubtitle: 'Create your account to get started',
    setupEmail: 'Email',
    setupEmailPlaceholder: 'you@example.com',
    setupPassword: 'Password',
    setupPasswordPlaceholder: 'At least 8 characters',
    setupPasswordError: 'Password must be at least 8 characters',
    setupSubmit: 'Get Started',
    setupSubmitting: 'Creating account...',
    setupFailed: 'Setup failed, please try again',
    setupSingleUser: 'Single-user system — this is the only account',
    insecureOriginTitle: 'This connection is not encrypted.',
    insecureOriginBody:
      'Your password, session and exchange API keys can be read by anyone on the network between you and this server. Use an SSH tunnel and open http://127.0.0.1:3000, or put NOFX behind HTTPS before signing in.',
    faqHelpTitle: 'Help & guides',
    faqHelpSubtitle:
      '{total} answers · getting started · trading · security · contributing',
    faqSearchPlaceholder: 'Search FAQ...',
    faqNoMatches: 'No matching questions for “{search}”.',
    faqClearSearch: 'Clear search',
    faqEntry: 'entry',
    faqEntries: 'entries',
    faqCommunityPrompt:
      'Ask in the community or open an issue — both are answered by the people building NOFX.',
    faqTelegramCommunity: 'Telegram community',
    setupConfigUnavailable:
      'Unable to verify system status. Registration is closed until verified.',
    setupConfigRetry: 'Retry',
    faqAboutChartLabel: 'Chart attribution and license',
    faqAboutCreatorText: 'Product creator: TradingView',
    faqAboutApacheText: 'Licensed under Apache License 2.0:',
    faqAboutTslibText:
      'Incorporates parts of tslib (Microsoft Corporation) under BSD Zero Clause License.',
    faqAboutCommunityTitle: 'Community links',
    faqAboutCommunityNote:
      'Community links point to external channels and do not by themselves identify this deployment source version.',
    faqAboutLicenseTitle: 'Project license and source',
    faqAboutLicenseText:
      'Project source is licensed under AGPL-3.0 (see LICENSE in the repository). Before offering a modified version as a public network service, the operator must verify applicable license terms and corresponding source availability.',
    faqAboutRiskTitle: 'Trading risk notice',
    faqAboutRiskText:
      'Digital asset and derivatives trading carries risk of principal loss. AI decisions and past performance do not guarantee returns. Check positions, protection orders, and open orders before trading.',
    faqClearInput: 'Clear input',
    leadPnL: 'Lead P&L',
    decisionCard: {
      copyToClipboard: 'Copy to clipboard',
      downloadAsFile: 'Download as file',
      copied: '{label} copied!',
      details: 'Details',
      closeDrawer: 'Close details',
      waitDone: 'Wait',
      executed: 'Executed',
      partialFailed: 'Partial failure',
      failed: 'Failed',
      toolTrace: 'Tool Evidence Trace',
      rawResponse: 'Raw Response',
      executionLog: 'Execution Log',
      harnessSummary: 'Loop Summary',
      copy: 'Copy',
      save: 'Save',
    },
    dashboardStatus: {
      running: 'RUNNING',
      stopped: 'STOPPED',
      protMonitor: 'PROT',
      opensBlocked: 'OPENS BLOCKED',
      reconcile: 'RECONCILE',
      safeMode: 'SAFE MODE',
      updated: 'UPDATED',
    },
    agent: {
      composer: {
        placeholder: 'Ask NOFXi anything...  ⌘K',
        send: 'Send',
        stop: 'Stop current response',
      },
    },
    agentChat: {
      loginToViewPositions: 'Login to view positions',
      noOpenPositions: 'No open positions',
      loginToViewTraders: 'Login to view traders',
      noTradersConfigured: 'No traders configured',
      running: 'RUNNING',
      stopped: 'STOPPED',
      traders: 'Traders',
      hideSidebar: 'Hide sidebar',
      showSidebar: 'Show sidebar',
      shares: 'Shares',
      qty: 'Qty',
      entry: 'Entry',
      hold: 'HOLD',
    },
    copilotShell: {
      resizeHandle: 'Resize assistant panel',
      draftTargetLabel: 'Target: {target}',
      clearTargetAria: 'Clear position target and keep draft',
      clearTarget: 'Clear target',
      targetFallbackLabel: 'Original trader',
      sideLong: 'Long',
      sideShort: 'Short',
      conflictTitle: 'Composer already has a draft',
      conflictDesc:
        'Keep the current draft, or replace it and its target with the new prompt.',
      keepDraft: 'Keep current draft',
      replaceDraft: 'Replace with new prompt',
      positionStaleTitle: 'The position changed. Your draft is kept.',
      positionMissingTitle:
        'The position is closed or not bindable yet. Your draft is kept.',
      positionInvalidTitle:
        'The position reference is invalid. Your draft is kept.',
      rebindTarget: 'Re-bind target',
      rebindingTarget: 'Checking…',
      sendFailed: 'Message was not sent. Your draft is kept. Please retry.',
    },
    workspace: {
      allOverview: 'All Overview',
      quickCreateTrader: 'Create trader',
      openCopilot: 'Open NOFXi',
      closeCopilot: 'Close NOFXi',
      copilotTitle: 'NOFXi',
      copilotSubtitle: 'Context-bound trading copilot',
      copilotReady: 'NOFXi panel ready for current workspace focus.',
      copilotFocusLabel: 'Focus',
      copilotPendingPrompt: 'Queued question for NOFXi',
      copilotClearPrompt: 'Clear',
      copilotScopeOverview: 'All Overview',
      copilotScopeTrader: 'Trader',
      askNofxi: 'Ask NOFXi',
      askPositionPrompt:
        'Analyze my current {side} position on {symbol}: entry, PnL, protection orders, and risk.',
      askDecisionPrompt:
        'Explain cycle #{cycle} decision reasoning, execution outcome, and whether any parameter needs attention.',
      askOnboardingPrompt:
        'Help me set up my first trader: choose an exchange, model, and strategy.',
      emptyTitle: 'Create your first trader',
      emptyDescription:
        'Connect an AI model, exchange account, and strategy to start monitoring equity, positions, and decisions in one workspace.',
      createFirstTrader: 'Create first trader',
      goToConfig: 'Configure models & exchanges',
      overviewTitle: 'Portfolio Overview',
      overviewSubtitle:
        'Live equity comparison, trader health, and open positions across your account.',
      overviewAccounts: 'Based on {accounts} account(s) · {traders} trader(s)',
      overviewAccountsPartial:
        'Based on {accounts} account(s) with data ({total} total) · {traders} trader(s)',
      overviewSharedAccount: 'Shared account',
      activePositionsCard: 'Active Positions',
      runningSummary: '{running} / {total} running',
      alertingTradersCard: 'Alerts',
      allHealthy: 'All healthy',
      alertsAttention: '{count} need attention',
      equityComparison: 'Multi-Trader Equity Comparison',
      allTradersTitle: 'All Traders',
      aggregatedPositionsTitle: 'Aggregated Open Positions',
      noAggregatedPositions: 'No open positions across your traders',
      colStatus: 'Status',
      colTrader: 'Trader',
      colStrategy: 'Strategy',
      colEquity: 'Equity',
      colPnl: 'P&L',
      colPositions: 'Positions',
      colMargin: 'Margin',
      colAlerts: 'Alerts',
      colProtection: 'Protection',
      alertSafeMode: 'Safe Mode',
      alertOpensBlocked: 'Opens Blocked',
      alertCritical: 'Critical',
      alertWarning: 'Warning',
      alertHealthy: 'OK',
      tabPositions: 'Current Positions',
      tabDecisions: 'Recent Decisions',
      tabHistory: 'Position History',
      confirmStopTitle: 'Stop running trader?',
      confirmStopMessage:
        'Stopping "{name}" halts new decision cycles. Existing positions and exchange orders remain open, and in-flight orders already sent to the exchange cannot be recalled.',
      confirmStopOk: 'Stop Trader',
      noProtectionSnapshot: 'Not captured',
      copilotPreferences: 'Preferences',
      copilotClearChat: 'Clear chat',
      copilotEmptyTitle: 'Ask NOFXi about this workspace',
      copilotEmptyDesc:
        'Reads your current focus, inspects live protection & decisions, and asks confirmation before any write.',
      copilotDetachFocus: 'Detach focus',
      copilotFocusDetached: 'Global scope (no focus bound)',
      copilotRestoreFocus: 'Restore focus',
      copilotStopped: 'Stopped the current response.',
      copilotNoResponse: 'No response received.',
      copilotClosePreferences: 'Close preferences',
      copilotNoUsableModel: 'No usable model configured',
      copilotModelsLoading: 'Loading models...',
      copilotModelsLoadFailed: "Couldn't load models",
      copilotModelLockHint:
        'NOFXi is locked until you enable a model with valid credentials.',
      copilotModelUnavailableHint:
        'The backend rejected the selected model. Check the list again or configure another model.',
      copilotModelsErrorHint:
        "The model list didn't load, so NOFXi can't send yet.",
      copilotGoConfigureModels: 'Configure models',
      copilotRecheckModels: 'Check again',
      copilotRetry: 'Retry',
      copilotClearFailed:
        "Couldn't clear the conversation on the server: {message}",
      copilotReconnecting: 'Reconnecting to task stream...',
      copilotInterrupted: 'Response interrupted before completion.',
      copilotTaskFailed: 'Task failed: {reason}',
      copilotCancelPending:
        'Stop requested; waiting for server confirmation...',
      copilotCancelOffline:
        'Could not reach server to confirm stop; still pending confirmation.',
      copilotReasonDeadline: 'Task exceeded the 10-minute deadline.',
      copilotReasonRetentionAge: 'Task event history exceeded 24 hours.',
      copilotReasonRetentionBytes: 'Task event history exceeded 16 MiB.',
      copilotReasonStreamIncomplete: 'Stream ended before a terminal event.',
      copilotReasonAcceptanceUnknown: 'Upstream request acceptance is unknown.',
      copilotModelList: 'Available models',
      quickPromptAnalyzeLabel: 'Analyze setup',
      quickPromptAnalyzePrompt:
        "Analyze this trader's current status, open positions, and latest decisions.",
      quickPromptWhyNoOrderLabel: 'Why no entries?',
      quickPromptWhyNoOrderPrompt:
        'Inspect recent decisions, protection gates, and trader memory to explain why no orders were opened recently.',
      quickPromptProtectionLabel: 'Check protection',
      quickPromptProtectionPrompt:
        "Check this trader's open positions, effective protection snapshots, and protection monitor health.",
      quickPromptTuneStrategyLabel: 'Tune strategy / risk',
      quickPromptTuneStrategyPrompt:
        'Review the bound strategy configuration and recent results, and suggest parameter or risk adjustments.',
      quickPromptCompareLabel: 'Compare traders',
      quickPromptComparePrompt:
        'Summarize and compare equity, PnL, runtime status, and strategy performance across all traders.',
      quickPromptAlertsLabel: 'Check all alerts',
      quickPromptAlertsPrompt:
        'Check safe mode, open-block reasons, and protection alerts across all traders and prioritize fixes.',
      quickPromptExposureLabel: 'Portfolio exposure',
      quickPromptExposurePrompt:
        'Summarize total open exposure, leverage, and stop-loss/take-profit protection coverage across all positions.',
      quickPromptOptimizeLabel: 'Optimize setup',
      quickPromptOptimizePrompt:
        'Review current models, exchanges, strategies, and traders to flag risks or optimization opportunities.',
      quickPromptOnboardSetupLabel: 'Set up first trader',
      quickPromptOnboardSetupPrompt:
        'Help me set up my first trader: choose an exchange, AI model, and strategy.',
      quickPromptOnboardConfigLabel: 'Check exchanges & models',
      quickPromptOnboardConfigPrompt:
        'Check which exchange accounts and AI models are configured and ready to use.',
      quickPromptOnboardStrategyLabel: 'Pick a strategy',
      quickPromptOnboardStrategyPrompt:
        'Review my available strategies and recommend one suitable for getting started.',
      toolTraceRunning: 'Checking ({count})...',
      toolTraceDone: '{count} checks completed',
      toolTraceOneDone: '1 check completed',
      toolTraceToggle: 'Toggle tool trace',
      proposalV2: {
        notRecorded: 'Not recorded',
        unknownField: 'Setting',
        unknownWarning:
          'Review the risk and impact notes on this card before confirming.',
        unknownError:
          'The action could not be completed as requested. Check the current state before trying again.',
        statusUnknown: 'Unknown status',
        resentLabel: 'Resent',
        remainingSuffixLabel: 'Remaining quantity',
        reasonPrefixLabel: 'Reason',
        orderIdsLabel: 'Orders',
        titles: {
          strategyCreate: 'Confirm creating strategy: {name}',
          strategyUpdate: 'Confirm updating strategy: {name}',
          strategyDelete: 'Confirm deleting strategy: {name}',
          traderCreate: 'Confirm creating trader (stopped by default): {name}',
          traderUpdate: 'Confirm updating trader: {name}',
          traderStart: 'Confirm starting trader: {name}',
          traderStop: 'Confirm stopping trader: {name}',
          traderDelete: 'Confirm deleting trader: {name}',
          tradeExecute: 'Confirm trade: {name}',
          tradeExecuteLarge: 'Confirm large trade: {name}',
          generic: 'Confirm action: {name}',
        },
        confirmed: {
          strategyCreate: 'Strategy created.',
          strategyUpdate: 'Strategy updated.',
          strategyDelete: 'Strategy deleted.',
          traderCreate: 'Trader created in the stopped state.',
          traderUpdate: 'Trader configuration updated.',
          traderStart: 'Trader started.',
          traderStop: 'Trader stopped.',
          traderDelete: 'Trader deleted.',
          tradeExecute: 'Trade submitted.',
          generic: 'Change applied.',
        },
        diffFields: {
          manual: {
            account: 'Account',
            action: 'Action',
            symbol: 'Symbol',
            position_side: 'Position side',
            position_quantity: 'Position quantity',
            revision: 'Position revision',
            quantity: 'Quantity',
            notional: 'Estimated notional',
            leverage: 'Leverage',
            equity: 'Account equity',
            risk_source: 'Risk basis',
            stop_loss: 'Stop loss',
            take_profit: 'Take profit',
            target_price: 'Target trigger price',
            observed_take_profit_price: 'Observed take-profit price',
            observed_take_profit_quantity: 'Observed TP covered qty',
            observed_stop_loss_price: 'Observed stop-loss price',
            environment: 'Environment',
            protection_impact: 'Protection impact',
            trailing_offset_pct: 'Trailing callback',
            trailing_activation_price: 'Trailing activation',
            max_loss_at_stop: 'Max loss at stop',
            est_liq_price: 'Est. liquidation price',
            strategy_version: 'Strategy version',
            is_running: 'Status',
            desired_state: 'Desired state',
            config: 'Strategy config',
            trader: 'Trader',
            strategy: 'Strategy',
            name: 'Name',
            initial_balance: 'Initial balance',
            is_cross_margin: 'Margin mode',
            scan_interval_minutes: 'Scan interval',
            ai_model_id: 'AI model',
            exchange_id: 'Exchange',
            strategy_id: 'Strategy',
            description: 'Description',
            strategy_type: 'Strategy type',
          },
          strategy: {
            name: 'Strategy Name',
            description: 'Description',
            strategy_type: 'Strategy Type',
            'risk_control.btc_eth_max_leverage': 'BTC/ETH Max Leverage',
            'risk_control.altcoin_max_leverage': 'Altcoin Max Leverage',
            'risk_control.position_percent': 'Position Percent (%)',
            'risk_control.max_positions': 'Max Positions',
            'risk_control.min_risk_reward_ratio': 'Min Risk/Reward Ratio',
            'risk_control.max_margin_usage': 'Max Margin Usage',
            'risk_control.min_confidence': 'Min Confidence',
            'coin_source.static_coins': 'Static Coins',
            'coin_source.excluded_coins': 'Excluded Coins',
            'indicators.klines.primary_timeframe': 'Primary Timeframe',
            'indicators.klines.primary_count': 'Primary Kline Count',
            'indicators.klines.selected_timeframes': 'Selected Timeframes',
            custom_prompt: 'Custom Prompt',
            symbol: 'Symbol',
            grid_count: 'Grid Count',
            total_investment: 'Total Investment',
            leverage: 'Leverage',
            upper_price: 'Upper Price',
            lower_price: 'Lower Price',
            stop_loss_pct: 'Stop Loss (%)',
            max_drawdown_pct: 'Max Drawdown (%)',
          },
        },
        diffValues: {
          stopped: 'stopped',
          running: 'running',
          testnet: 'testnet',
          live: 'live',
          cross: 'Cross',
          isolated: 'Isolated',
          ai_trading: 'AI trading',
          grid_trading: 'Grid trading',
          modified: 'Updated fields',
          long: 'Long',
          short: 'Short',
          true: 'Yes',
          false: 'No',
          deleted: 'Deleted',
          default: 'Default risk limits',
          running_trader: 'Running trader limits',
          cancel_all_partial_and_replace_full:
            'Cancel partial protection orders first, then replace at full position size',
          open_long: 'Open long',
          open_short: 'Open short',
          close_long: 'Close long',
          close_short: 'Close short',
          close_all: 'Close all',
          close_long_partial: 'Partial close long',
          close_short_partial: 'Partial close short',
          update_stop_loss: 'Update stop loss',
          update_take_profit: 'Update take profit',
          set_trailing_stop: 'Set trailing stop',
          cancel_trailing_stop: 'Cancel trailing stop',
        },
        warnings: {
          account_occupied_running:
            'Trader "{name}" is currently occupying this exchange account. Only one trader may run on the same account.',
          account_occupied_opaque:
            'This exchange account is currently occupied. Only one trader may run per account; starting while occupied is refused and never stops the occupant.',
          account_start_card_mutex:
            'Another pending start card for "{other}" targets the same account. Only one of these start cards can run; confirm at most one.',
          initial_balance_reset:
            'Rebinding the exchange resets the initial balance, which is re-derived from the new account.',
          strategy_shared_scope:
            'This strategy is shared by {count} traders; applying to all updates every bound trader.',
          strategy_running_version_hold:
            'Trader "{name}" is running and keeps its current strategy version until its next explicit start.',
          trader_running_reload:
            'Trader "{name}" is running and will reload the new configuration after confirmation.',
          large_order_review:
            'Large-order review triggered (estimated notional {notional} USDT); explicit large confirmation is required.',
          manual_protection_tag:
            'Protected manual open uses order tag {tag}; stop-loss and take-profit are verified after fill.',
          protection_replace_full:
            'Existing partial protection orders will be cancelled first and replaced with full-position protection orders.',
          strategy_clamp_field: '{field} clamped from {before} to {after}.',
          token_budget_notice:
            'Estimated prompt tokens plus output budget exceed a bound model context window.',
          token_budget_notice_observed:
            'Recent observed prompt tokens plus output budget exceed a bound model context window.',
          in_flight_order_stop:
            'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.',
          positions_protection_retained:
            'Existing positions and protective stop-loss/take-profit orders are retained.',
          grid_cancel_scope:
            "Grid stop cancels only this grid's own unfilled risk-increasing orders (count {count}); manual, other-trader and protective orders are untouched.",
          emergency_action_notice:
            'Authorized emergency protection actions may still execute where required by protection rules.',
          cancel_confirmation_noop:
            'Cancelling this confirmation changes nothing and sends zero cancel requests.',
          create_does_not_start:
            'The trader is created stopped and never starts automatically; starting requires a separate confirmation card.',
          trader_update_start_blocked:
            'Configuration was updated, but the start gate was not passed and the trader remained stopped.',
          irreversible_delete_trader:
            'Deleting a trader is permanent and cannot be undone.',
          irreversible_delete_strategy:
            'Deleting a strategy template is permanent and cannot be undone.',
        },
        options: {
          labels: {
            confirm: 'Confirm',
            confirm_large: 'Confirm large trade',
            apply_shared: 'Apply to all {count} traders',
            fork_for_trader: 'Fork independent strategy for {name}',
            fork_for_trader_generic: 'Fork independent strategy',
            cancel: 'Cancel',
            generic: 'Action',
          },
          descriptions: {
            confirm: 'Execute once with the parameters shown on this card.',
            confirm_large:
              'Large-order review threshold reached; submits the shown large order once.',
            apply_shared:
              'Update the shared strategy itself, affecting all {count} bound traders.',
            fork_for_trader:
              'Copy an independent strategy and bind only the target trader; other traders stay unchanged.',
            cancel:
              'Cancel this confirmation without making changes or sending cancellations.',
          },
        },
        stages: {
          prepared: 'Prepared, not sent',
          dispatching: 'Dispatching',
          not_sent: 'Not sent',
          pending_verification: 'Pending verification (not resent)',
          close_incomplete: 'Close accepted, incomplete',
          protection_unverified: 'Protection unverified',
          protection_unprotected: 'Protection insufficient',
          sent: 'Submitted',
          confirmed: 'Filled',
          committed: 'Committed',
          saved: 'Saved',
          created: 'Created',
          forked: 'Forked',
          running: 'Running',
          failed: 'Failed',
          cancelled: 'Cancelled',
          expired: 'Expired',
          superseded: 'Superseded',
          pending: 'Pending',
          executing: 'Executing',
          delivery_unconfirmed: 'Delivery unconfirmed',
          rejected: 'Rejected',
          not_needed_no_position: 'Not needed (no position)',
          succeeded: 'Succeeded',
          severe: 'Severe attention required',
          unknown: 'Unrecorded stage',
        },
        reasons: {
          ACCOUNT_BUSY:
            'This exchange account is currently occupied. Only one trader may run per account; nothing new was started.',
          delivery_unconfirmed:
            'Card delivery was not confirmed and no action took effect. Please request a new card.',
          HANDOVER_REQUIRED:
            'This exchange account has open positions that require handover review in the Web Workspace before starting. Nothing was started.',
          ACCOUNT_HANDOFF_REQUIRED:
            'This exchange account is assigned to another environment. Complete explicit handoff there before starting here.',
          ACCOUNT_IDENTITY_UNVERIFIED:
            'The exchange could not confirm account identity, so autonomous start was refused. Check API key permissions and try again.',
          ACCOUNT_IDENTITY_UNSUPPORTED:
            'This exchange adapter cannot prove account identity, so autonomous start is unavailable.',
          ACCOUNT_LOCK_UNAVAILABLE:
            'The account execution lock is unavailable, so start was refused to protect account exclusivity. Try again later.',
          ACCOUNT_STATE_UNAVAILABLE:
            'Account positions and state could not be checked right now, so autonomous start was refused. Try again later.',
          PROPOSAL_ALREADY_RESOLVED:
            'This proposal has already been resolved or is executing.',
          PROPOSAL_EXPIRED: 'This proposal has expired. Please propose again.',
          PROPOSAL_STALE:
            'Proposal target, version or session changed. Review the refreshed card and confirm again.',
          PROPOSAL_INVALID_OPTION: 'Invalid proposal option for this card.',
          PROPOSAL_VALIDATION_FAILED:
            'Invalid request parameters for this action.',
          PROPOSAL_NOT_FOUND:
            'Proposal not found or not accessible on this channel. Please propose again.',
          PROPOSAL_FORBIDDEN:
            'This account is not permitted to execute this proposal.',
          PROPOSAL_TARGET_REQUIRED:
            'Use the confirm or cancel buttons on a specific proposal card.',
          POSITION_REF_STALE:
            'Target position changed; rebind to the current position revision before submitting.',
          PROPOSAL_EXECUTION_FAILED:
            'Action execution failed and did not take effect. Check current state before retrying.',
          PROPOSAL_INTERNAL_ERROR:
            'An internal error occurred while processing the proposal; the action is not confirmed as effective.',
          SESSION_EXPIRED:
            'The session generation expired or changed. Refresh the session and try again.',
          SESSION_VERSION_REQUIRED:
            'Session version is missing or invalid. Refresh the session and try again.',
          TASK_NOT_FOUND: 'Task not found or not accessible.',
          INVALID_CURSOR:
            'Event cursor is invalid. Resync from the latest session state.',
          EVENT_RETENTION_BYTES:
            'Events exceeded retention size. Resync from the latest task snapshot.',
          AGENT_TASK_FAILED: 'The assistant task failed before completing.',
          MODEL_NOT_CONFIGURED:
            'No usable AI model is configured. Enable a model with valid credentials first.',
          MODEL_UNAVAILABLE:
            'The selected AI model is unavailable. Check the model list or configure another model.',
          CREDENTIAL_INPUT:
            'Input contains credential-shaped content and was rejected for safety.',
          MIGRATION_INCOMPLETE:
            'Database upgrade is still completing. Please retry shortly.',
          INVALID_PROPOSAL_STATUS:
            'The server returned an invalid proposal status. Refresh the session to verify.',
          REQUEST_CONFLICT:
            'This request conflicts with an in-flight operation. Check current state before retrying.',
          PROPOSAL_INVALID:
            'Proposal parameters are invalid. Please propose again.',
          INVALID_TASK_REQUEST:
            'The request format is invalid. Check and retry.',
        },
        busy: {
          withPositionsNamed:
            'This exchange account is currently run autonomously by "{name}" and has open positions requiring handover review. Only one trader may run on an account; nothing new was started.',
          named:
            'This exchange account is currently occupied by "{name}". Only one trader may run on an account; nothing new was started and no occupant was stopped.',
          generic:
            'This exchange account is currently in use by another occupant. Only one trader may run on an account; nothing new was started and no occupant was stopped.',
        },
        reasonKeys: {
          model_disabled:
            'The bound AI model is disabled, so start did not take effect. Enable the model first and propose start again.',
          exchange_disabled:
            'The bound exchange configuration is missing or disabled, so start did not take effect.',
          token_over_limit:
            'Start pre-check exceeded the model context budget; nothing was started.',
          not_sent: 'The trade was not sent because the pre-send check failed.',
          loss_at_stop_cap: 'The trade was not executed.',
          trade_failed: 'The trade was not executed.',
          trade_cancelled: 'The trade was cancelled before execution.',
          start_failed:
            'Starting the trader failed and nothing was started. Check model, account and backend state, or ask NOFXi to prepare a new start card.',
          handover_required:
            'This exchange account has open positions that require handover review in the Web Workspace before starting. Nothing was started.',
          account_handoff_required:
            'This exchange account is assigned to another environment. Complete explicit handoff there before starting here.',
          identity_unverified:
            'The exchange could not confirm account identity, so autonomous start was refused. Check API key permissions and try again.',
          identity_unsupported:
            'This exchange adapter cannot prove account identity, so autonomous start is unavailable.',
          lock_unavailable:
            'The account execution lock is unavailable, so start was refused to protect account exclusivity. Try again later.',
          state_unavailable:
            'Account positions and state could not be checked right now, so autonomous start was refused. Try again later.',
        },
        tradeStages: {
          sent: 'Trade submitted once through the deterministic execution boundary.',
          confirmed:
            'Trade submitted once through the deterministic execution boundary.',
          pending_verification:
            'The exchange outcome is pending verification. Real orders and positions were checked and the request was not resent.',
          close_incomplete:
            'The close order was accepted but the position was not fully closed. The system did not resend automatically.',
          protection_unverified:
            'The open order was accepted but attached protection could not be verified; manual follow-up is required.',
          protection_unprotected:
            'The protection update left the position unprotected; the result is reported for immediate handling.',
          not_sent: 'The trade was not sent because the pre-send check failed.',
          failed: 'The trade was not executed.',
          cancelled:
            'The trade was cancelled before execution and no new order was sent.',
          rejected:
            'The trade was rejected by pre-execution checks and not sent.',
          processing: 'The trade is still being processed.',
        },
        toolKinds: {
          preferences: 'Preferences',
          preferences_write: 'Update preferences',
          backend_logs: 'Backend logs',
          workspace_summary: 'Workspace summary',
          trader_evidence: 'Trader activity records',
          protection_status: 'Protection status',
          trader_memory: 'Trader memory',
          decisions: 'AI decisions',
          exchange_query: 'Exchange settings',
          exchange_write: 'Update exchange settings',
          model_query: 'Model settings',
          model_write: 'Update model settings',
          strategy_query: 'Strategies',
          strategy_write: 'Strategy changes',
          trader_write: 'Trader management',
          stock_search: 'Symbol search',
          trade_execute: 'Trade execution check',
          trade_draft: 'Trade plan draft',
          trade_analysis: 'Trade setup analysis',
          order_book_flow: 'Order book & flow',
          trade_simulation: 'Trade plan simulation',
          market_reference: 'Market reference',
          market_intelligence: 'Market intelligence',
          watchpoints_write: 'Update watchpoints',
          watchlist_write: 'Update watchlist',
          positions: 'Positions',
          balance: 'Account balance',
          market_price: 'Market price',
          market_snapshot: 'Market snapshot',
          kline: 'Kline data',
          trade_history: 'Trade history',
          candidate_coins: 'Candidate coins',
          watchlist: 'Watchlist',
          other: 'Other checks',
        },
        toolTraceWithFailures: '{count} checks ({failed} failed)',
        toolTraceFailedCount: '{count} failed',
        toolTraceUnknownCount: '{count} unconfirmed',
        toolTraceSummary: '{count} tool checks',
      },
      proposalStatusPending: 'Pending confirmation',
      proposalStatusConfirmed: 'Confirmed',
      proposalStatusCancelled: 'Cancelled',
      proposalStatusExpired: 'Expired',
      proposalStatusResolved: 'Resolved',
      proposalDiffTitle: 'Proposed changes',
      proposalAffectedTraders: 'Affected traders',
      proposalExpiresAt: 'Expires at {time}',
      proposalForkTargetLabel: 'Target trader to fork for',
      proposalForkTargetPlaceholder: 'Select trader',
      proposalSubmitting: 'Applying...',
      proposalExpiredError:
        'This confirmation proposal has expired. Ask NOFXi again to create a new one.',
      proposalAlreadyResolvedError:
        'This confirmation proposal has already been resolved.',
      proposalStaleError:
        'This proposal no longer matches the current object. Review the refreshed card and confirm again.',
      proposalForbiddenError:
        'You do not have permission to act on this proposal.',
      proposalNotFoundError:
        'This confirmation proposal was not found or has expired.',
      proposalConfirmedFallback: 'Change applied.',
      proposalCancelledFallback: 'Action cancelled.',
      proposalEmptyBefore: 'None',
      positions: {
        modalTitle: 'Confirm Position Handover Before Start',
        modalSubtitle:
          'Review every open position, protection state, pending order, and account risk before starting {trader}.',
        runningWarning:
          'This trader is already running. Confirming through the start handover endpoint will reload and may restart the run batch.',
        strategyVersion: 'Pending strategy',
        contextId: 'Snapshot',
        expiresAt: 'Expires at {time}',
        secondsLeft: '{seconds}s left',
        expiredBanner:
          'This start snapshot has expired. Refresh it before confirming.',
        refreshContext: 'Refresh snapshot',
        refreshingContext: 'Refreshing...',
        riskSummary: 'Account risk summary',
        exposureKnown: 'Exposure known',
        exposureUnknown: 'Exposure unknown',
        exposureUnknownReason:
          'Worst-case exposure cannot be bounded; new risk is blocked account-wide.',
        addRiskAllowed: 'New risk allowed',
        addRiskBlocked: 'New risk blocked',
        positionNotional: 'Position notional',
        pendingNotional: 'Pending worst-case',
        totalNotional: 'Total notional',
        bySymbol: 'By symbol',
        allPositionsTitle: 'Open positions ({count})',
        originSelf: 'Owned by this trader',
        originPredecessor: 'Predecessor ({id})',
        originExternal: 'External / manual',
        originUnknown: 'Unknown origin',
        markPrice: 'Mark',
        entryPrice: 'Entry',
        quantity: 'Qty',
        protectionLabel: 'Protection',
        protectionReadable: 'Readable',
        protectionUnreadable: 'Unreadable',
        protectionCovered: 'Stop covers full position',
        protectionUncovered: 'Insufficient stop coverage',
        pendingOrdersLabel: 'Pending orders ({count})',
        noPendingOrders: 'None',
        conflictPending: 'Pending order conflict',
        reduceOnly: 'Reduce-only',
        worstCase: 'Worst case',
        permissionsLabel: 'Permissions',
        permVisible: 'Visible',
        permManage: 'Manage',
        permManageBlocked: 'Cannot manage',
        permAddRisk: 'Can add risk',
        permAddRiskBlocked: 'No new risk',
        restrictionNone: 'No restriction',
        restrictionManualOnly: 'Manual only (permanent)',
        restrictionNoTouchActive: 'No-touch until {time}',
        restrictionNoTouchExpired: 'No-touch expired ({time})',
        restrictionKeepHint:
          'Timed no-touch stays in effect unless you explicitly switch to permanent manual-only.',
        pendingChoiceLabel:
          'Action required: choose how to handle this position',
        choiceKeepRestriction: 'Keep timed no-touch (until {time})',
        choiceTakeOver: 'Take over',
        choiceManualOnly: 'Manual only (permanent)',
        choiceAddProtection: 'Add protection & take over',
        choiceClose: 'Close position',
        stopLossInputLabel: 'Stop-loss price',
        stopLossPlaceholder: 'Enter positive stop-loss price',
        stopLossRequired: 'Enter a positive stop-loss price before confirming.',
        confirmStart: 'Confirm & Start',
        submitting: 'Submitting...',
        cancel: 'Cancel',
        stateChangedTitle:
          'State changed — please review the refreshed snapshot',
        driftExpired: 'The 60-second start snapshot expired.',
        driftPositions: 'Open positions changed.',
        driftProtection: 'Protection orders changed.',
        driftPendingOrders: 'Pending orders changed.',
        driftRestriction: 'Position restriction changed.',
        driftVersion: 'The bound strategy version changed.',
        driftAccount: 'The bound exchange account changed.',
        driftScope: 'The handover scope changed.',
        driftRevision: 'The position lifecycle revision changed.',
        driftGeneric:
          'Account state drifted; the previous snapshot was discarded.',
        refreshFailed:
          'Failed to refresh start snapshot. Try again before confirming.',
        outcomeTakenOver: 'Taken over: {count}',
        outcomeManualOnly: 'Manual only: {count}',
        outcomeKeptNoTouch: 'Timed no-touch preserved: {count}',
        outcomeUnattributed:
          'Left unattributed (mark unavailable/stale): {count}',
        outcomeProtectionIssues: 'Protection results: {details}',
        outcomeCloseIssues: 'Close results: {details}',
        badgeManualOnly: 'Manual only',
        badgeNoTouch: 'No-touch until {time}',
        badgeNoTouchExpired: 'No-touch expired',
        badgeNoAddRisk: 'No new risk',
        badgePendingConflict: 'Pending conflict ({count})',
        badgeExposureUnknown: 'Exposure unknown',
        badgePendingProtection: 'Needs stop-loss',
        actionAddProtection: 'Add stop-loss & handover',
        moreActions: 'More actions',
        actionManualOnly: 'Manual only',
        actionNoTouch: 'No-touch',
        actionLiftRestriction: 'Lift restriction',
        confirmManualOnlyTitle: 'Switch position to permanent manual-only?',
        confirmManualOnlyMessage:
          '{symbol} {side} will no longer be managed autonomously across trader rotations. Required protective orders remain intact.',
        confirmLiftTitle: 'Lift position restriction?',
        confirmLiftMessage:
          'Lifting the restriction on {symbol} {side} re-reads the current lifecycle and bumps its revision. Old plans will not revive.',
        noTouchDialogTitle: 'Set timed no-touch for {symbol} {side}',
        noTouchDialogDesc:
          'Blocks autonomous actions until the deadline or manual lift. Does not convert the position to permanent manual-only.',
        noTouchPreset30m: '30 min',
        noTouchPreset1h: '1 hour (default)',
        noTouchPreset4h: '4 hours',
        noTouchCustomLabel: 'Custom minutes',
        noTouchCustomPlaceholder: '1–10080',
        noTouchInvalidMinutes: 'Enter minutes between 1 and 10080.',
        noTouchConfirm: 'Set no-touch',
        managementUpdated: 'Position management updated.',
        managementStateChanged:
          'Position state changed ({reason}). Refreshed latest data; please review and retry.',
        managementUnavailable: 'Lifecycle metadata unavailable.',
        confirmOk: 'Confirm',
        coverage: {
          slFull: 'SL covered',
          tpFull: 'TP covered',
          slShort: 'SL coverage shortfall {covered} / {qty} {unit}',
          tpShort: 'TP coverage shortfall {covered} / {qty} {unit}',
          slShortAlert: 'SL coverage short',
          tpShortAlert: 'TP coverage short',
          slMissing: 'Missing stop-loss',
          tpMissing: 'Missing take-profit',
          slMissingAlert: 'Stop-loss missing',
          slWrongSide: 'Stop-loss trigger wrong side',
          tpWrongSide: 'Take-profit trigger wrong side',
          slUnreadable: 'SL unreadable',
          tpUnreadable: 'TP unreadable',
          partialSlPrice: 'Partial SL price {price}',
          partialTpPrice: 'Partial TP price {price}',
          partialPriceUnknown: 'Partial trigger price not captured',
          remainingQty: '{qty} {unit} remaining',
        },
      },
      keeper: {
        runtimeAbnormal: 'Abnormal',
        keeperActive: 'Keeper active',
        keeperInterrupted: 'Keeper interrupted',
        keeperUnknown: 'Keeper status unknown',
        monitorDegraded: 'Monitor degraded',
        monitorPushDisconnected: 'Monitor push disconnected',
        monitorStatusUnknown: 'Protection status unknown',
        readFailed: 'Protection read failed',
        positionSnapshotUnknown: 'Position snapshot unknown',
        positionCountNonzero: 'Open positions {count}',
        positionCountNonzeroGeneric: 'Open positions',
        pendingIntents: 'Pending intents {count}',
        pendingIntentsGeneric: 'Pending intents',
        pendingStopOps: 'Pending stop operations {count}',
        pendingStopOpsGeneric: 'Pending stop operations',
        activeProtectionReplacements: 'Pending protection replacements {count}',
        activeProtectionReplacementsGeneric: 'Pending protection replacements',
        notCaptured: 'Protection not captured',
        riskToReview: 'Risk to review',
      },
      overview: {
        cutoffMeta: 'Window {hours} · Cutoff {to} · Rev #{revision}',
        windowAll: 'All',
        windowHours: '{hours}h',
        windowDays: '{days}d',
        accountOne: 'account',
        accountOther: 'accounts',
        traderOne: 'trader',
        traderOther: 'traders',
        accountsFull:
          'Based on {accounts} {accountWord} and {traders} {traderWord}',
        accountsPartial:
          'Based on {accounts} {accountWord} with data (coverage {coverage}) · {traders} {traderWord}',
        accountsColdStart:
          'Based on {total} bound {accountWord} (no snapshots) · coverage {coverage} · {traders} {traderWord}',
        accountsUnverified: '{count} unverified',
        sharedAccountBadge: 'Shared account',
        periodPnlCard: 'Period Trader Net P&L',
        periodPnlIncomplete: 'Incomplete',
        periodPnlPendingReview: 'Pending review',
        periodPnlUnknown: 'Unknown',
        knownSubtotal: 'Known subtotal {value}',
        unattributedNote: 'Known unattributed {value}',
        manualOnlyNote: 'Manual-only {value}',
        manualIndependentNote: 'Independent manual {value}',
        actualPositionsCard: 'Actual Positions',
        positionsBreakdown:
          'Managed {managed} · Manual {manual} · Pending {pending}',
        needsAttentionCard: 'Needs Attention',
        needsAttentionCount: '{count} trader(s) need attention',
        noReminders: 'No reminders',
        unmonitored: 'Unmonitored',
        statusUnknown: 'Status unknown',
        colTraderAccount: 'Trader & Account',
        colRuntimeStatus: 'Runtime Status',
        colNetContribution: 'Period Net Contribution',
        colRiskReminders: 'Risk Reminders',
        colManagement: 'Management',
        statusRunning: 'Running',
        statusRecovering: 'Recovering',
        statusRestricted: 'Restricted',
        statusFailed: 'Failed',
        statusStopped: 'Stopped',
        restrictedImpact: 'Impact: {impact}',
        riskSafeMode: 'Safe Mode',
        riskOpensBlocked: 'Opens Blocked',
        riskCritical: 'Protection Critical',
        riskWarning: 'Protection Warning',
        contributionUnknown: 'Unknown amount',
        contributionIncomplete: 'Incomplete',
        contributionPending: 'Pending review',
        mgmtTrader: 'Managed',
        mgmtManual: 'Manual',
        mgmtPending: 'Pending',
        recoveryTitle: 'Restricted Recovery & Conflict Resolution',
        recoverySubtitle:
          'Autonomous writes stay paused until you explicitly choose which runner to keep or stop all candidates.',
        recoveryPausedBadge: 'Autonomous writes paused',
        recoveryConflictMultiple: 'Multiple running flags detected',
        recoveryConflictLegacy: 'Legacy flag conflict',
        recoveryConflictVersion: 'Running strategy version unverified',
        recoveryVersionGuidance:
          'This conflict cannot be resolved by keeping or stopping candidates here. Verify the deployed strategy version and trader audit records before restarting.',
        recoveryVersionLabel: 'Running strategy v{version}',
        recoveryDesiredLabel: 'Desired: {state}',
        recoveryKeepOption: 'Keep {name} and stop others',
        recoveryStopAllOption: 'Stop all candidates',
        recoveryConfirmKeep: 'Confirm keep & stop others',
        recoveryConfirmStopAll: 'Confirm stop all',
        recoverySubmitting: 'Submitting...',
        recoverySelectedNone:
          'Select one runner to keep or choose stop all before confirming.',
        recoveryResolved: 'Selection submitted.',
        recoveryRestrictedActions: 'Blocked actions: {actions}',
      },
      summary: {
        loadFailed: 'Failed to load contribution chart',
        retry: 'Retry',
        incomplete: 'Incomplete evidence',
        unknown: 'Unknown',
        returnRate: 'Return {value}%',
        gapCountOne: '{count} gap',
        gapCount: '{count} gaps',
      },
      chart: {
        restoreAll: 'Show all',
        hideAll: 'Hide all',
        allHiddenTitle: 'All curves are hidden',
        allHiddenHint: 'Overview cards and table totals are unchanged.',
        searchPlaceholder: 'Search trader name or ID...',
        noSearchMatch: 'No matching traders',
        pickerLabel: 'Select traders',
        noData: 'No data',
        noDataInWindow: 'No contribution records in this window',
        noDataUnknown: 'Amount unknown in this window',
        actualRange: 'Range: {start} — {end}',
        unitUsdt: 'Cumulative net P&L (USDT)',
        segmentSplitNote:
          'Split at gaps or account switches; missing ranges are never zero-filled.',
        sharedAccount: 'Shared',
      },
    },
    'traders.stop': {
      confirmTitle: 'Confirm stopping "{name}"',
      confirmSubtitle:
        'Review what happens before confirming. Cancelling sends no stop or cancel request.',
      contextLoadFailed:
        'Could not load live pre-stop details. Standard stop safeguards still apply.',
      inFlightLabel: 'Orders in flight',
      inFlightBody:
        'Requests already sent to the exchange cannot be recalled and may still fill.',
      emergencyLabel: 'Authorized emergency actions',
      emergencyNone: 'No extra emergency actions are listed for this trader.',
      gridLabel: 'Grid order cancellation',
      gridGenericBody:
        'For grid traders, stopping cancels only this grid’s own unfilled risk-increasing orders. Manual orders, other traders’ orders, and protective orders are never cancelled.',
      gridCountBody:
        'Will attempt to cancel {count} unfilled risk-increasing order(s) belonging to this grid only. Manual orders, other traders’ orders, and protective orders are untouched.',
      gridZeroBody:
        'No unfilled risk-increasing grid orders are currently listed for cancellation.',
      gridAnalysisOnly:
        'Grid cancel scope is analysis-only right now; pending orders require verification.',
      positionsLabel: 'Positions & protection',
      positionsBody:
        'Existing positions are not force-closed. Protection monitoring and fill/funding reconciliation remain active.',
      cancelChangesNothing:
        'Cancelling leaves running state, orders, and positions untouched.',
      confirmOk: 'Confirm Stop',
      cancelBtn: 'Cancel',
      submitting: 'Stopping...',
      resultStoppedFallback:
        'Stopped. Any request already sent to the exchange cannot be recalled and may still fill.',
      resultAlreadyStopped: 'Already stopped.',
      resultUnconfirmed:
        'Stop unconfirmed (op {opId}). New risk is blocked on this instance while verifying; do not treat as stopped.',
      resultSevere:
        'Stop did not take effect (op {opId}). Failed to persist stop intent and mark; new risk is blocked on this instance.',
      resultFailed: 'Stop failed: {reason}',
      resultDecisionsStoppedWithCancelPending:
        'Stopped new decisions, but {pending} grid cancel(s) pending{failedPart} (op {opId}). Polling for updates.',
      resultDecisionsStoppedWithCancelFailed:
        'Stopped new decisions, but {failed} grid cancel(s) failed (op {opId}). Check exchange status.',
      resultCancelFailedPart: ', {failed} failed',
      resultCancelSummary:
        'Grid cancels: {cancelled} cancelled, {filled} filled during race.',
      pendingBannerTitle: 'Stop operation pending verification',
      pendingBannerRefresh: 'Check now',
      pendingBannerDismiss: 'Dismiss',
      pendingBannerOp: 'Operation ID: {opId}',
    },
    'workspace.proposal': {
      riskLabel: 'Risk',
      riskLow: 'Low',
      riskMedium: 'Medium',
      riskHigh: 'High',
      reliabilityLabel: 'Data basis',
      statusExecuting: 'Executing',
      statusSuperseded: 'Superseded',
      statusFailed: 'Failed',
      statusInvalidated: 'Invalidated',
      executingFallback:
        'This action is currently executing. Wait for the result before retrying.',
      supersededFallback:
        'This proposal was superseded. Ask NOFXi again to review a fresh card.',
      failedFallback: 'Execution failed. Ask NOFXi again to retry safely.',
      invalidatedFallback:
        'This proposal was invalidated when the conversation was cleared.',
      alreadyProcessedBadge: 'Returned original result',
      invalidOptionError:
        'Selected option is not valid for this proposal ({reason}). Ask NOFXi again to create a new card.',
      reproposeHint: 'Ask NOFXi again to generate a new confirmation card.',
      largeOrderBadge: 'Large order review',
      boundTargetLabel: 'Bound target: {target}',
      resultTitle: 'Execution result',
      resultOperationId: 'Operation ID',
      resultStage: 'Stage',
      resultOrderId: 'Order ID',
      resultProtection: 'Protection',
      resultVerification: 'Verification',
      resultRemaining: 'Remaining',
      resultEmergencyClose: 'Emergency close',
      resultCheckNow: 'Check now',
      resultPolling: 'Checking latest cancel status by operation ID...',
      resultYes: 'Yes',
      resultNo: 'No',
      accountClarificationTitle: 'Select trading account',
      accountClarificationTestnet: 'Testnet',
      accountClarificationLive: 'Live',
    },

    copilotUi: {
      tools: {
        summaryRunning: 'Checking tools ({count})…',
        summaryPending: 'Tool checks: {count}, awaiting confirmation',
        summaryWithFailed: 'Tool checks: {count}, failed: {failed}',
        summaryWithUnknown: 'Tool checks: {count}, unknown: {unknown}',
        summaryOne: '1 tool check completed',
        summaryMany: '{count} tool checks completed',
        failedBadge: '{count} failed',
        unknownBadge: '{count} unknown',
        pendingBadge: '{count} awaiting confirmation',
      },
      card: {
        titles: {
          strategyCreate: 'Confirm creating strategy: {name}',
          strategyUpdate: 'Confirm updating strategy: {name}',
          strategyDelete: 'Confirm deleting strategy: {name}',
          traderCreate: 'Confirm creating trader (stopped by default): {name}',
          traderUpdate: 'Confirm updating trader: {name}',
          traderStart: 'Confirm starting trader: {name}',
          traderStop: 'Confirm stopping trader: {name}',
          traderDelete: 'Confirm deleting trader: {name}',
          tradeExecute: 'Confirm trade: {name}',
          tradeExecuteLarge: 'Confirm large trade: {name}',
          generic: 'Confirm action: {name}',
        },
        status: {
          pending: 'Pending confirmation',
          executing: 'Executing',
          confirmed: 'Confirmed',
          cancelled: 'Cancelled',
          expired: 'Expired',
          superseded: 'Superseded',
          failed: 'Failed',
          invalidated: 'Invalidated',
          resolved: 'Resolved',
          unknown: 'Unknown status',
        },
        riskMedium: 'Medium risk',
        riskHigh: 'High risk',
        largeOrderBadge: 'Large order review',
        notCaptured: 'Not captured',
        accountClarifyTitle: 'Select trading account',
        accountClarifyHint:
          'Multiple trading accounts are available. Specify the account name in your reply.',
        unnamedAccount: 'Unnamed account',
        diffTitle: 'Changes',
        affectedTraders: 'Affected traders',
        forkTargetLabel: 'Target trader to fork for',
        forkPlaceholder: 'Select trader',
        forkSearch: 'Search traders…',
        forkEmpty: 'No matching traders',
        sameNameHint:
          'Traders share a name. Check their runtime state; clarify with account or strategy details if still ambiguous.',
        unnamedTrader: 'Unnamed trader',
        insufficientInfo: 'Insufficient details to confirm',
        expiredShort: 'Expired',
        submitting: 'Submitting…',
        reproposeHint: 'Ask NOFXi again to generate a new confirmation card.',
        alreadyProcessed: 'Original result returned',
        expiresIn: 'Expires in {m} min {s} s',
        details: 'Details',
        accountContext: 'Account',
        testnetBadge: 'Testnet',
        errorCodeLabel: 'Error code',
        operationIdLabel: 'Operation ID',
        recheck: 'Re-check',
        rechecking: 'Checking…',
        recheckStillUnverified:
          'Original card status is not verified yet. Do not resubmit.',
        recheckFailed: 'Re-check failed. Please try again shortly.',
        checkNow: 'Check now',
        emergencyStages: {
          notNeededNoPosition: 'No remaining position for emergency close',
          sent: 'Emergency close submitted',
          confirmed: 'Emergency close filled',
          pendingVerification: 'Emergency close pending verification',
          failed: 'Emergency close failed',
          prepared: 'Emergency close not sent',
          generic: 'Emergency close status unverified',
        },
        protectionStates: {
          verified: 'Protection verified',
          protected: 'Protection active',
          unverified: 'Protection unverified',
          pending: 'Protection pending',
          unprotected: 'Protection insufficient',
          missing: 'Protection missing',
          unknown: 'Protection status unknown',
        },
        outcome: {
          pendingVerificationTitle: 'Outcome pending verification',
          pendingVerificationBodyChecked:
            'Real orders and positions checked. Not resent.',
          pendingVerificationBodyPending:
            'Not resent. Checking the exchange receipt.',
          filledQuantityLabel: 'Confirmed filled quantity',
          filledUnverified: 'Filled quantity unverified',
          toBeVerified: 'Unverified',
          closeIncompleteTitle: 'Position close incomplete',
          closeIncompleteBody:
            'Close order accepted but not fully closed. The system did not resend automatically.',
          filledLabel: 'Filled',
          remainingLabel: 'Remaining quantity',
          remainingUnknown: 'Unknown (unverified)',
          protectionUnverifiedTitle: 'Protection unverified',
          protectionUnprotectedTitle: 'Protection insufficient',
          protectionFailedClosedTitle: 'Protection action needs review',
          protectionBody:
            'Protection is abnormal. Check positions and protective orders now; protection completion is not confirmed.',
          notSentTitle: 'Not sent',
          notSentBody: 'Not sent to the exchange',
          dispatchingTitle: 'Submitting',
          filledTitle: 'Filled',
          submittedTitle: 'Order submitted',
          submittedBody: 'Order submitted. Awaiting fill confirmation.',
          fillPriceLabel: 'Fill price',
          symbolLabel: 'Symbol',
          protectionLabel: 'Protection',
          emergencyLabel: 'Emergency close',
        },
        stopResult: {
          inFlight:
            'Requests already sent to the exchange cannot be recalled and may still fill.',
          cancelled:
            'Action cancelled. No changes were made and zero order cancellations were sent.',
          stopped: 'Stopped trading decisions',
          alreadyStopped: 'Already stopped',
          cancelPendingTitle:
            'Decisions stopped; some cancellations still pending',
          cancelFailedTitle:
            'Decisions stopped; some cancellations unconfirmed',
          pendingCountLabel: 'Cancellations pending',
          failedCountLabel: 'Cancellations failed',
          cancelledCountLabel: 'Cancelled orders',
          filledCountLabel: 'Filled during stop',
        },
        fields: {
          generic: 'Parameter',
          account: 'Account',
          action: 'Action',
          symbol: 'Symbol',
          positionSide: 'Position side',
          positionQuantity: 'Position quantity',
          revision: 'Position revision',
          quantity: 'Quantity',
          notional: 'Estimated notional',
          leverage: 'Leverage',
          equity: 'Account equity',
          riskSource: 'Risk basis',
          stopLoss: 'Stop loss',
          takeProfit: 'Take profit',
          targetPrice: 'Target trigger price',
          observedTakeProfitPrice: 'Observed take-profit price',
          observedTakeProfitQuantity: 'Observed TP covered qty',
          observedStopLossPrice: 'Observed stop-loss price',
          environment: 'Environment',
          protectionImpact: 'Protection impact',
          trailingOffsetPct: 'Trailing callback',
          trailingActivationPrice: 'Trailing activation',
          maxLossAtStop: 'Max loss at stop',
          estLiqPrice: 'Est. liquidation price',
          strategyVersion: 'Strategy version',
          isRunning: 'Status',
          desiredState: 'Desired state',
          config: 'Strategy config',
          trader: 'Trader',
          strategy: 'Strategy',
          name: 'Name',
          initialBalance: 'Initial balance',
          isCrossMargin: 'Margin mode',
          scanIntervalMinutes: 'Scan interval',
          aiModelId: 'AI model',
          exchangeId: 'Exchange',
          strategyId: 'Strategy',
          description: 'Description',
          strategyType: 'Strategy type',
          riskBtcEthMaxLeverage: 'BTC/ETH Max Leverage',
          riskAltcoinMaxLeverage: 'Altcoin Max Leverage',
          riskPositionPercent: 'Position Percent (%)',
          riskMaxPositions: 'Max Positions',
          riskMinRiskRewardRatio: 'Min Risk/Reward Ratio',
          riskMaxMarginUsage: 'Max Margin Usage',
          riskMinConfidence: 'Min Confidence',
          coinStaticCoins: 'Static Coins',
          coinExcludedCoins: 'Excluded Coins',
          indicatorsPrimaryTimeframe: 'Primary Timeframe',
          indicatorsPrimaryCount: 'Primary Kline Count',
          indicatorsSelectedTimeframes: 'Selected Timeframes',
          customPrompt: 'Custom Prompt',
          gridCount: 'Grid Count',
          totalInvestment: 'Total Investment',
          upperPrice: 'Upper Price',
          lowerPrice: 'Lower Price',
          stopLossPct: 'Stop Loss (%)',
          maxDrawdownPct: 'Max Drawdown (%)',
          schemaVersion: 'Config schema version',
          language: 'Language',
          marketReference: 'Market reference items',
          indicatorsLongerTimeframe: 'Secondary timeframe',
          indicatorsLongerCount: 'Secondary kline count',
          indicatorsEnableMultiTimeframe: 'Multi-timeframe analysis',
          indicatorsEnableRawKlines: 'Raw klines',
          indicatorsEnableEma: 'EMA indicator',
          indicatorsEnableMacd: 'MACD indicator',
          indicatorsEnableRsi: 'RSI indicator',
          indicatorsEnableAtr: 'ATR indicator',
          indicatorsEnableBoll: 'Bollinger Bands indicator',
          indicatorsEnableVolume: 'Volume indicator',
          indicatorsEnableOi: 'Open interest indicator',
          indicatorsEnableFundingRate: 'Funding rate',
          indicatorsEmaPeriods: 'EMA periods',
          indicatorsRsiPeriods: 'RSI periods',
          indicatorsAtrPeriods: 'ATR periods',
          indicatorsBollPeriods: 'Bollinger periods',
          indicatorsExternalDataSources: 'External data sources',
          promptRoleDefinition: 'Role definition',
          promptTradingFrequency: 'Trading frequency',
          promptEntryStandards: 'Entry standards',
          promptDecisionProcess: 'Decision process',
          gridUseAtrBounds: 'ATR auto bounds',
          gridAtrMultiplier: 'ATR multiplier',
          gridDistribution: 'Grid distribution',
          gridDailyLossLimitPct: 'Daily loss limit (%)',
          gridUseMakerOnly: 'Maker-only orders',
          gridEnableDirectionAdjust: 'Auto direction adjustment',
          gridDirectionBiasRatio: 'Direction bias ratio',
        },
        values: {
          unknownValue: 'Updated',
          stopped: 'Stopped',
          running: 'Running',
          testnet: 'Testnet',
          live: 'Live',
          cross: 'Cross',
          isolated: 'Isolated',
          aiTrading: 'AI trading',
          gridTrading: 'Grid trading',
          modified: 'Modified',
          long: 'Long',
          short: 'Short',
          yes: 'Yes',
          no: 'No',
          deleted: 'Deleted',
          defaultRisk: 'Default risk limits',
          runningTraderRisk: 'Running trader limits',
          cancelPartialReplaceFull:
            'Cancel partial protection, then replace at full size',
          openLong: 'Open long',
          openShort: 'Open short',
          closeLong: 'Close long',
          closeShort: 'Close short',
          closeAll: 'Close all',
          closeLongPartial: 'Partial close long',
          closeShortPartial: 'Partial close short',
          updateStopLoss: 'Update stop loss',
          updateTakeProfit: 'Update take profit',
          setTrailingStop: 'Set trailing stop',
          cancelTrailingStop: 'Cancel trailing stop',
          manualOrderTag: 'manual',
          uniform: 'Equal spacing',
          gaussian: 'Normal distribution',
          pyramid: 'Weighted grid levels',
          langZh: 'Chinese',
          langEn: 'English',
        },
        runtime: {
          recovering: 'Recovering',
          restricted: 'Restricted',
          failed: 'Failed',
          running: 'Running',
          stopped: 'Stopped',
        },
        warnings: {
          unknown:
            'Review the risk and impact notes on this card before confirming.',
          accountOccupiedRunning:
            'Trader "{name}" is currently occupying this exchange account. Only one trader may run on the same account.',
          accountOccupiedOpaque:
            'This exchange account is currently occupied. Only one trader may run per account; starting while occupied is refused and never stops the occupant.',
          accountStartCardMutex:
            'Another pending start card for "{other}" targets the same account. Only one of these start cards can run; confirm at most one.',
          initialBalanceReset:
            'Rebinding the exchange resets the initial balance, which is re-derived from the new account.',
          strategySharedScope:
            'This strategy is shared by {count} traders; applying to all updates every bound trader.',
          strategyRunningVersionHold:
            'Trader "{name}" is running and keeps its current strategy version until its next explicit start.',
          traderRunningReload:
            'Trader "{name}" is running and will reload the new configuration after confirmation.',
          largeOrderReview:
            'Large-order review triggered (estimated notional {notional} USDT); explicit large confirmation is required.',
          manualProtectionTag:
            'Protected manual open uses order tag {tag}; stop-loss and take-profit are verified after fill.',
          protectionReplaceFull:
            'Existing partial protection orders will be cancelled first and replaced with full-position protection orders.',
          strategyClampField: '{field} clamped from {before} to {after}.',
          tokenBudgetNotice:
            'Estimated prompt tokens plus output budget exceed a bound model context window.',
          tokenBudgetNoticeObserved:
            'Recent observed prompt tokens plus output budget exceed a bound model context window.',
          inFlightOrderStop:
            'Stopped. Requests already sent to the exchange cannot be recalled and may still fill.',
          positionsProtectionRetained:
            'Existing positions and protective stop-loss/take-profit orders are retained.',
          gridCancelScope:
            "Grid stop cancels only this grid's own unfilled risk-increasing orders (count {count}); manual, other-trader and protective orders are untouched.",
          emergencyActionNotice:
            'Authorized emergency protection actions may still execute where required by protection rules.',
          cancelConfirmationNoop:
            'Cancelling this confirmation changes nothing and sends zero cancel requests.',
          createDoesNotStart:
            'The trader is created stopped and never starts automatically; starting requires a separate confirmation card.',
          traderUpdateStartBlocked:
            'Configuration was updated, but the start gate was not passed and the trader remained stopped.',
          irreversibleDeleteTrader:
            'Deleting a trader is permanent and cannot be undone.',
          irreversibleDeleteStrategy:
            'Deleting a strategy template is permanent and cannot be undone.',
        },
        options: {
          labels: {
            confirm: 'Confirm',
            confirmLarge: 'Confirm large trade',
            applyShared: 'Apply to all {count} traders',
            forkForTrader: 'Fork independent strategy for {name}',
            forkForTraderGeneric: 'Fork independent strategy',
            cancel: 'Cancel',
          },
          descriptions: {
            confirm: 'Execute once with the parameters shown on this card.',
            confirmLarge:
              'Large-order review threshold reached; submits the shown large order once.',
            applyShared:
              'Update the shared strategy itself, affecting all {count} bound traders.',
            forkForTrader:
              'Copy an independent strategy and bind only the target trader; other traders stay unchanged.',
            cancel:
              'Cancel this confirmation without making changes or sending cancellations.',
          },
        },
        confirmed: {
          strategyCreate: 'Strategy created.',
          strategyUpdate: 'Strategy updated.',
          strategyDelete: 'Strategy deleted.',
          traderCreate: 'Trader created in the stopped state.',
          traderUpdate: 'Trader configuration updated.',
          traderStart: 'Trader started.',
          traderStop: 'Trader stopped.',
          traderDelete: 'Trader deleted.',
          tradeExecute: 'Trade submitted.',
          generic: 'Applied.',
        },
        messages: {
          executingBody:
            'This action is currently executing. Wait for the result before retrying.',
          cancelledBody:
            'Action cancelled. No changes were made and zero order cancellations were sent.',
          expiredBody: 'This confirmation proposal has expired.',
          supersededBody: 'This proposal was superseded by newer content.',
          invalidatedBody:
            'This proposal was invalidated and can no longer be confirmed.',
          statusUnknownBody:
            'Current status cannot be confirmed. Refresh session state to verify.',
        },
        errors: {
          genericFailure:
            'The action could not be completed as requested. Check the current state before trying again.',
          lockedUnconfirmed:
            'The action outcome is unconfirmed. Re-check the original card before retrying; do not resubmit.',
          localNetworkError:
            'The request result is unconfirmed. Check the original card status before acting.',
          deliveryUnconfirmed:
            'Card delivery was not confirmed and no action took effect. Please request a new card.',
          handoverRequired:
            'This exchange account has open positions that require handover review in the Web Workspace before starting. Nothing was started.',
          accountHandoffRequired:
            'This exchange account is assigned to another environment. Complete explicit handoff there before starting here.',
          accountIdentityUnverified:
            'The exchange could not confirm account identity, so autonomous start was refused. Check API key permissions and try again.',
          accountIdentityUnsupported:
            'This exchange adapter cannot prove account identity, so autonomous start is unavailable.',
          accountLockUnavailable:
            'The account execution lock is unavailable, so start was refused to protect account exclusivity. Try again later.',
          accountStateUnavailable:
            'Account positions and state could not be checked right now, so autonomous start was refused. Try again later.',
          proposalAlreadyResolved:
            'This proposal has already been resolved or is executing.',
          proposalExpired: 'This proposal has expired.',
          proposalStale:
            'Proposal target, version or session changed. Review the refreshed card and confirm again.',
          proposalInvalidOption: 'Invalid proposal option for this card.',
          proposalValidationFailed:
            'Invalid request parameters for this action.',
          proposalNotFound:
            'Proposal not found or not accessible on this channel.',
          proposalForbidden:
            'This account is not permitted to execute this proposal.',
          proposalTargetRequired:
            'Use the confirm or cancel buttons on a specific proposal card.',
          positionRefStale:
            'Target position changed; rebind to the current position revision before submitting.',
          proposalExecutionFailed:
            'Action execution failed and did not take effect. Check current state before retrying.',
          proposalInternalError:
            'An internal error occurred while processing the proposal; the action is not confirmed as effective.',
          sessionExpired:
            'The session generation expired or changed. Refresh the session and try again.',
          sessionVersionRequired:
            'Session version is missing or invalid. Refresh the session and try again.',
          taskNotFound: 'Task not found or not accessible.',
          modelNotConfigured:
            'No usable AI model is configured. Enable a model with valid credentials first.',
          modelUnavailable:
            'The selected AI model is unavailable. Check the model list or configure another model.',
          credentialInput:
            'Input contains credential-shaped content and was rejected for safety.',
          migrationIncomplete:
            'Database upgrade is still completing. Please retry shortly.',
          invalidProposalStatus:
            'The server returned an invalid proposal status. Refresh the session to verify.',
          requestConflict:
            'This request conflicts with an in-flight operation. Check current state before retrying.',
          proposalInvalid:
            'Proposal parameters are invalid. Please propose again.',
          invalidTaskRequest: 'The request format is invalid. Check and retry.',
        },
        busy: {
          withPositionsNamed:
            'This exchange account is currently run autonomously by "{name}" and has open positions requiring handover review. Only one trader may run on an account; nothing new was started.',
          named:
            'This exchange account is currently occupied by "{name}". Only one trader may run on an account; nothing new was started and no occupant was stopped.',
          generic:
            'This exchange account is currently in use by another occupant. Only one trader may run on an account; nothing new was started and no occupant was stopped.',
        },
        reasonKeys: {
          modelDisabled:
            'The bound AI model is disabled, so start did not take effect. Enable the model first and propose start again.',
          exchangeDisabled:
            'The bound exchange configuration is missing or disabled, so start did not take effect.',
          tokenOverLimit:
            'Start pre-check exceeded the model context budget; nothing was started.',
          notSent: 'The trade was not sent because the pre-send check failed.',
          lossAtStopCap: 'The trade was not executed.',
          tradeFailed: 'The trade was not executed.',
          tradeCancelled: 'The trade was cancelled before execution.',
          startFailed:
            'Starting the trader failed and nothing was started. Check model, account and backend state, or ask NOFXi to prepare a new start card.',
          handoverRequired:
            'This exchange account has open positions that require handover review in the Web Workspace before starting. Nothing was started.',
          accountHandoffRequired:
            'This exchange account is assigned to another environment. Complete explicit handoff there before starting here.',
          identityUnverified:
            'The exchange could not confirm account identity, so autonomous start was refused. Check API key permissions and try again.',
          identityUnsupported:
            'This exchange adapter cannot prove account identity, so autonomous start is unavailable.',
          lockUnavailable:
            'The account execution lock is unavailable, so start was refused to protect account exclusivity. Try again later.',
          stateUnavailable:
            'Account positions and state could not be checked right now, so autonomous start was refused. Try again later.',
        },
      },
    },

    strategy: {
      // Strategy version and activation (ticket 08)
      version: {
        savedPending:
          'Saved. {trader} keeps running v{running}; the next explicit start would use v{latest}.',
        startBlocked: '{trader} cannot start on v{latest}: {reasons}',
        refreshRequired:
          'This strategy was saved elsewhere. The latest version has been reloaded; review it and save again.',
      },
      reference: {
        title: 'Market Reference',
        desc: 'Choose market and sentiment inputs for the strategy. Expanding only reads the detail and never changes the config.',
        selected: 'Selected',
        item: {
          gainers: 'Top Gainers',
          losers: 'Top Losers',
          turnover: 'Turnover',
          funding_positive: 'Positive Funding',
          funding_negative: 'Negative Funding',
          liquidations: 'Liquidation Hotspots',
          overview: 'Market Overview',
          fear_greed: 'Fear & Greed',
          btc_social: 'BTC Social',
          btc_news: 'BTC News',
          market_announcements: 'Market Announcements',
          gate_announcements: 'Gate Announcements',
        },
        itemDesc: {
          gainers: 'Top 20 contracts by 24h change, descending.',
          losers: 'Top 20 contracts by 24h change, ascending.',
          turnover: 'Top 20 contracts by 24h turnover.',
          funding_positive: 'Positive funding rates, highest first.',
          funding_negative: 'Negative funding rates, most negative first.',
          liquidations: '30-minute rolling liquidation hotspots.',
          overview: 'Market snapshot, macro calendar and Gate BTC reserve.',
          fear_greed: 'Fear & Greed value, label and 24h change.',
          btc_social: 'BTC sentiment, hot topics and mention anomalies.',
          btc_news: 'BTC news headlines with source and time.',
          market_announcements: 'Market-level announcements.',
          gate_announcements: 'Official Gate announcements.',
        },
        expand: 'Expand',
        collapse: 'Collapse',
        refresh: 'Refresh',
        loading: 'Loading...',
        failed: 'Unavailable',
        loadFailed: 'Failed to load market reference',
        source: 'Source',
        asOf: 'As of',
        unknownTime: 'Unknown',
        extraFailed: 'Sub-source unavailable',
        status: {
          ok: 'OK',
          stale: 'Stale',
          unknown: 'Unknown time',
          failed: 'Failed',
        },
        macroCalendar: 'Macro calendar',
        btcReserve: 'Gate BTC reserve',
        hotTopics: 'Hot topics',
        mentionBurst: 'Mention anomalies',
        noItems: 'No items',
        noHotTopics: 'No hot topics in the window',
        influence: 'Influence',
        posts: 'Posts',
        snapshotTime: 'Snapshot',
        imminent: 'Imminent',
        reserveAmount: 'Reserve',
        currentMentions: 'Current',
        previousMentions: 'Previous',
        growthRate: 'Growth',
        burst: 'Burst',
        yes: 'Yes',
        no: 'No',
      },
    },
    notFound: {
      signalLost: 'SIGNAL_LOST',
      description:
        'The requested coordinates do not exist in the current sector. The page may have been moved, deleted, or never existed in this timeline.',
      returnBase: 'RETURN_BASE',
    },
    loadingChartData: 'Loading chart data...',
    loadingError: 'Failed to load chart data',
  },
  zh: {
    // Header
    subtitle: '多AI模型交易平台',
    details: '详情',
    competition: '竞赛',
    running: '运行中',
    stopped: '已停止',
    logout: '退出',
    view: '查看',
    viewConfig: '查看配置',

    // Navigation
    workspaceNav: '工作台',
    configNav: '配置',
    strategyNav: '策略',
    faqNav: '帮助',

    // Footer
    footerTitle: 'NOFX - AI交易系统',
    footerWarning: '⚠️ 交易有风险，请谨慎使用。',

    // Stats Cards
    totalEquity: '总净值',
    availableBalance: '可用余额',
    totalPnL: '总盈亏',
    positions: '持仓',
    margin: '保证金',
    free: '空闲',

    // Positions Table
    currentPositions: '当前持仓',
    active: '活跃',
    symbol: '币种',
    side: '方向',
    entryPrice: '入场价',
    stopLoss: '止损',
    takeProfit: '止盈',
    riskReward: '风险回报比',
    markPrice: '标记价',
    quantity: '数量',
    positionValue: '仓位价值',
    leverage: '杠杆',
    unrealizedPnL: '未实现盈亏',
    liqPrice: '强平价',
    long: '多头',
    short: '空头',
    noPositions: '无持仓',
    noActivePositions: '当前没有活跃的交易持仓',

    // Recent Decisions
    recentDecisions: '最近决策',
    lastCycles: '最近 {count} 个交易周期',
    noDecisionsYet: '暂无决策',
    aiDecisionsWillAppear: 'AI交易决策将显示在这里',
    cycle: '周期',
    success: '成功',
    failed: '失败',
    inputPrompt: '输入提示',
    aiThinking: '💭 AI思维链分析',
    collapse: '▼ 收起',
    expand: '▶ 展开',

    // Equity Chart
    accountEquityCurve: '账户净值曲线',
    noHistoricalData: '暂无历史数据',
    dataWillAppear: '运行几个周期后将显示收益率曲线',
    initialBalance: '初始余额',
    currentEquity: '当前净值',
    historicalCycles: '历史周期',
    displayRange: '显示范围',
    recent: '最近',
    allData: '全部数据',
    cycles: '个',

    // Comparison Chart
    comparisonMode: '对比模式',
    dataPoints: '数据点数',
    currentGap: '当前差距',
    count: '{count} 个',

    // TradingView Chart
    marketChart: '行情图表',
    viewChart: '点击查看图表',

    // Competition Page
    traders: '交易员',
    live: '实时',
    equity: '权益',
    pnl: '收益',
    pos: '持仓',

    // AI Traders Management
    manageAITraders: '管理您的AI交易机器人',
    aiModels: 'AI模型',
    exchanges: '交易所',
    createTrader: '创建交易员',
    modelConfiguration: '模型配置',
    configured: '已配置',
    notConfigured: '未配置',
    currentTraders: '当前交易员',
    noTraders: '暂无AI交易员',
    createFirstTrader: '创建您的第一个AI交易员开始使用',
    dashboardEmptyTitle: '开始使用吧！',
    dashboardEmptyDescription:
      '创建您的第一个 AI 交易员，自动化您的交易策略。连接交易所、选择 AI 模型，几分钟内即可开始交易！',
    goToTradersPage: '创建您的第一个交易员',
    configureModelsFirst: '请先配置AI模型',
    configureExchangesFirst: '请先配置交易所',
    configureModelsAndExchangesFirst: '请先配置AI模型和交易所',
    modelNotConfigured: '所选模型未配置',
    exchangeNotConfigured: '所选交易所未配置',
    confirmDeleteTrader: '确定要删除这个交易员吗？',
    status: '状态',
    start: '启动',
    stop: '停止',
    createNewTrader: '创建新的AI交易员',
    selectAIModel: '选择AI模型',
    selectExchange: '选择交易所',
    traderName: '交易员名称',
    enterTraderName: '输入交易员名称',
    cancel: '取消',
    create: '创建',
    configureAIModels: '配置AI模型',
    configureExchanges: '配置交易所',
    aiScanInterval: '扫描间隔（分钟）',
    scanIntervalRecommend:
      '决策按此间隔运行；当间隔正好是 5/15/30/60 分钟时，会在对应 K 线收线后 5 秒触发；其他间隔在上一轮结束后再等待该间隔。',
    scanCadence: '实际节奏：每根 {timeframe} K 线收线后 5 秒',
    scanCadenceUnaligned:
      '实际节奏：每轮结束后 {minutes} 分钟（不对齐 K 线收线）',
    scanCadenceGridCap:
      '网格循环（含突破、回撤、日亏检查）固定不超过 5 分钟，更长的扫描间隔不会生效。',
    useTestnet: '使用测试网',
    enabled: '启用',
    save: '保存',

    // TraderConfigModal - New keys for hardcoded Chinese strings
    fetchBalanceEditModeOnly: '只有在编辑模式下才能获取当前余额',
    balanceFetched: '已获取当前余额',
    balanceFetchFailed: '获取余额失败',
    balanceFetchNetworkError: '获取余额失败，请检查网络连接',
    saving: '正在保存…',
    saveSuccess: '保存成功',
    saveFailed: '保存失败',
    editTraderConfig: '修改交易员配置',
    selectStrategyAndConfigParams: '选择策略并配置基础参数',
    basicConfig: '基础配置',
    traderNameRequired: '交易员名称 *',
    enterTraderNamePlaceholder: '请输入交易员名称',
    aiModelRequired: 'AI模型 *',
    exchangeRequired: '交易所 *',
    noExchangeAccount: '还没有交易所账号？点击注册',
    discount: '折扣优惠',
    selectTradingStrategy: '选择交易策略',
    useStrategy: '使用策略',
    noStrategyManual: '-- 不使用策略（手动配置） --',
    strategyDefault: ' [系统内置模板]',
    noStrategyHint: '暂无策略，请先在策略工作室创建策略',
    strategyDetails: '策略详情',
    coinSource: '币种来源',
    marginLimit: '保证金上限',
    tradingParams: '交易参数',
    marginMode: '保证金模式',
    crossMargin: '全仓',
    isolatedMargin: '逐仓',
    show: '显示',
    hide: '隐藏',
    initialBalanceLabel: '初始余额 ($)',
    fetching: '获取中...',
    fetchCurrentBalance: '获取当前余额',
    balanceUpdateHint: '用于手动更新初始余额基准（例如充值/提现后）',
    autoFetchBalanceInfo:
      '创建时自动把交易所账户的当前本金（不含浮动盈亏）记为初始余额，之后可在编辑中修改',
    initialBalanceInvalid: '初始余额必须大于 0',
    fetchingBalance: '正在获取余额…',
    editTrader: '保存修改',
    createTraderButton: '创建交易员',

    // AI Model Configuration
    officialAPI: '官方API',
    customAPI: '自定义API',
    apiKey: 'API密钥',
    customAPIURL: '自定义API地址',
    enterAPIKey: '请输入API密钥',
    enterCustomAPIURL: '请输入自定义API端点地址',
    useOfficialAPI: '使用官方API服务',
    useCustomAPI: '使用自定义API端点',

    // Exchange Configuration
    secretKey: '密钥',
    privateKey: '私钥',
    walletAddress: '钱包地址',
    user: '用户名',
    signer: '签名者',
    passphrase: '口令',
    enterSecretKey: '输入密钥',
    enterPrivateKey: '输入私钥',
    enterWalletAddress: '输入钱包地址',
    enterUser: '输入用户名',
    enterSigner: '输入签名者地址',
    enterPassphrase: '输入Passphrase',
    // Aster API Pro 配置
    asterApiProTitle: 'Aster API Pro 代理钱包配置',
    asterApiProDesc:
      '使用 API Pro 代理钱包安全交易：代理钱包用于签名交易，主钱包持有资金（永不暴露主钱包私钥）',
    asterUserDesc:
      '主钱包地址 - 您用于登录 Aster 的 EVM 钱包地址（仅支持 EVM 钱包）',
    asterSignerDesc:
      'API Pro 代理钱包地址 (0x...) - 从 https://www.asterdex.com/zh-CN/api-wallet 生成',
    asterPrivateKeyDesc:
      'API Pro 代理钱包私钥 - 从 https://www.asterdex.com/zh-CN/api-wallet 获取（仅在本地用于签名，不会被传输）',
    asterUsdtWarning:
      '重要提示：Aster 仅统计 USDT 余额。请确保您使用 USDT 作为保证金币种，避免其他资产（BNB、ETH等）的价格波动导致盈亏统计错误',
    asterUserLabel: '主钱包地址',
    asterSignerLabel: 'API Pro 代理钱包地址',
    asterPrivateKeyLabel: 'API Pro 代理钱包私钥',
    enterAsterUser: '输入主钱包地址 (0x...)',
    enterAsterSigner: '输入 API Pro 代理钱包地址 (0x...)',
    enterAsterPrivateKey: '输入 API Pro 代理钱包私钥',

    // LIGHTER 配置
    lighterWalletAddress: 'L1 錢包地址',
    lighterPrivateKey: 'L1 私鑰',
    lighterApiKeyPrivateKey: 'API Key 私鑰',
    enterLighterWalletAddress: '請輸入以太坊錢包地址（0x...）',
    enterLighterPrivateKey: '請輸入 L1 私鑰（32 字節）',
    enterLighterApiKeyPrivateKey: '請輸入 API Key 私鑰（40 字節，可選）',
    lighterWalletAddressDesc: '您的以太坊錢包地址，用於識別賬戶',
    lighterPrivateKeyDesc: 'L1 私鑰用於賬戶識別（32 字節 ECDSA 私鑰）',
    lighterApiKeyPrivateKeyDesc:
      'API Key 私鑰用於簽名交易（40 字節 Poseidon2 私鑰）',
    lighterApiKeyOptionalNote:
      '如果不提供 API Key，系統將使用功能受限的 V1 模式',
    lighterV1Description: '基本模式 - 功能受限，僅用於測試框架',
    lighterV2Description: '完整模式 - 支持 Poseidon2 簽名和真實交易',
    lighterPrivateKeyImported: 'LIGHTER 私鑰已導入',
    lighterApiKeyImported: 'LIGHTER API 密钥已导入',

    // Exchange names
    asterExchangeName: 'Aster DEX',

    // Secure input
    secureInputButton: '安全输入',
    secureInputReenter: '重新安全输入',
    secureInputClear: '清除',
    secureInputHint:
      '已通过安全双阶段输入设置。若需修改，请点击"重新安全输入"。',

    // Two Stage Key Modal
    twoStageModalTitle: '安全私钥输入',
    twoStageModalDescription: '使用双阶段流程安全输入长度为 {length} 的私钥。',
    twoStageStage1Title: '步骤一 · 输入前半段',
    twoStageStage1Placeholder: '前 32 位字符（若有 0x 前缀请保留）',
    twoStageStage1Hint:
      '继续后会将扰动字符串复制到剪贴板，用于迷惑剪贴板监控。',
    twoStageStage1Error: '请先输入第一段私钥。',
    twoStageNext: '下一步',
    twoStageProcessing: '处理中…',
    twoStageCancel: '取消',
    twoStageStage2Title: '步骤二 · 输入剩余部分',
    twoStageStage2Placeholder: '剩余的私钥字符',
    twoStageStage2Hint: '将扰动字符串粘贴到任意位置后，再完成私钥输入。',
    twoStageClipboardSuccess:
      '扰动字符串已复制。请在完成前在任意文本处粘贴一次以迷惑剪贴板记录。',
    twoStageClipboardReminder:
      '记得在提交前粘贴一次扰动字符串，降低剪贴板泄漏风险。',
    twoStageClipboardManual: '自动复制失败，请手动复制下面的扰动字符串。',
    twoStageBack: '返回',
    twoStageSubmit: '确认',
    twoStageInvalidFormat:
      '私钥格式不正确，应为 {length} 位十六进制字符（可选 0x 前缀）。',
    testnetDescription: '启用后将连接到交易所测试环境,用于模拟交易',
    securityWarning: '安全提示',
    saveConfiguration: '保存配置',

    // Trader Configuration
    positionMode: '仓位模式',
    crossMarginMode: '全仓模式',
    isolatedMarginMode: '逐仓模式',
    crossMarginDescription: '全仓模式：所有仓位共享账户余额作为保证金',
    isolatedMarginDescription: '逐仓模式：每个仓位独立管理保证金，风险隔离',
    leverageConfiguration: '杠杆配置',
    btcEthLeverage: 'BTC/ETH杠杆',
    altcoinLeverage: '山寨币杠杆',
    leverageRecommendation: '推荐：BTC/ETH 5-10倍，山寨币 3-5倍，控制风险',
    tradingSymbols: '交易币种',
    tradingSymbolsPlaceholder:
      '输入币种，逗号分隔（如：BTCUSDT,ETHUSDT,SOLUSDT）',
    selectSymbols: '选择币种',
    selectTradingSymbols: '选择交易币种',
    selectedSymbolsCount: '已选择 {count} 个币种',
    clearSelection: '清空选择',
    confirmSelection: '确认选择',
    btcEthLeverageValidation: 'BTC/ETH杠杆必须在1-50倍之间',
    altcoinLeverageValidation: '山寨币杠杆必须在1-20倍之间',
    invalidSymbolFormat:
      '无效的币种格式：{symbol}，请使用 USDT 合约或 SYMBOL-USDC',

    // System Prompt Templates
    systemPromptTemplate: '系统提示词模板',
    promptTemplateDefault: '默认稳健',
    promptTemplateAdaptive: '保守策略',
    promptTemplateAdaptiveRelaxed: '激进策略',
    promptTemplateHansen: 'Hansen 策略',
    promptTemplateNof1: 'NoF1 英文框架',
    promptTemplateTaroLong: 'Taro 长仓',
    promptDescDefault: '📊 默认稳健策略',
    promptDescDefaultContent:
      '最大化夏普比率，平衡风险收益，适合新手和长期稳定交易',
    promptDescAdaptive: '🛡️ 保守策略 (v6.0.0)',
    promptDescAdaptiveContent:
      '严格风控，BTC 强制确认，高胜率优先，适合保守型交易者',
    promptDescAdaptiveRelaxed: '⚡ 激进策略 (v6.0.0)',
    promptDescAdaptiveRelaxedContent:
      '高频交易，BTC 可选确认，追求交易机会，适合波动市场',
    promptDescHansen: '🎯 Hansen 策略',
    promptDescHansenContent: 'Hansen 定制策略，最大化夏普比率，专业交易者专用',
    promptDescNof1: '🌐 NoF1 英文框架',
    promptDescTaroLong: '📈 Taro 长仓策略',
    promptDescTaroLongContent:
      '数据驱动决策，多维度验证，持续学习进化，长仓专用',

    // Loading & Error
    loading: '加载中...',

    // AI Traders Page - Additional
    inUse: '正在使用',
    noModelsConfigured: '暂无已配置的AI模型',
    noExchangesConfigured: '暂无已配置的交易所',
    information: '说明',
    editAIModel: '编辑AI模型',
    addAIModel: '添加AI模型',
    confirmDeleteModel: '确定要删除此AI模型配置吗？',
    cannotDeleteModelInUse: '无法删除此AI模型，因为有交易员正在使用',
    tradersUsing: '正在使用此配置的交易员',
    pleaseDeleteTradersFirst: '请先删除或重新配置这些交易员',
    selectModel: '选择AI模型',
    pleaseSelectModel: '请选择模型',
    customBaseURL: 'Base URL (可选)',
    customBaseURLPlaceholder: '自定义API基础URL，如: https://api.openai.com/v1',
    leaveBlankForDefault: '留空则使用默认API地址',
    modelConfigInfo1: '• 使用官方 API 时，只需填写 API Key，其他字段留空即可',
    modelConfigInfo2:
      '• 自定义 Base URL 和 Model Name 仅在使用第三方代理时需要填写',
    modelConfigInfo3: '• API Key 加密存储，不会明文展示',
    defaultModel: '默认模型',
    applyApiKey: '申请 API Key',
    kimiApiNote:
      'Kimi 需要从国际站申请 API Key (moonshot.ai)，中国区 Key 不通用',
    leaveBlankForDefaultModel: '留空使用默认模型名称',
    customModelName: 'Model Name (可选)',
    customModelNamePlaceholder: '例如: deepseek-chat, qwen3-max, gpt-4o',
    reasoningEffort: '思考强度',
    reasoningEffortHint:
      '强度越高，模型在回答前思考越久；思考过程与正文共享同一份输出 token 预算。',
    effortLow: '低',
    effortMedium: '中',
    effortHigh: '高',
    effortXHigh: '超高',
    effortMax: '最高',
    saveConfig: '保存配置',
    editExchange: '编辑交易所',
    addExchange: '添加交易所',
    confirmDeleteExchange: '确定要删除此交易所配置吗？',
    cannotDeleteExchangeInUse: '无法删除此交易所，因为有交易员正在使用',
    pleaseSelectExchange: '请选择交易所',
    exchangeConfigWarning1: '• API密钥将被加密存储，建议使用只读或期货交易权限',
    exchangeConfigWarning2: '• 不要授予提现权限，确保资金安全',
    exchangeConfigWarning3: '• 删除配置后，相关交易员将无法正常交易',
    edit: '编辑',
    viewGuide: '查看教程',
    binanceSetupGuide: '币安配置教程',
    closeGuide: '关闭',
    whitelistIP: '白名单IP',
    whitelistIPDesc: '币安交易所需要填写白名单IP',
    serverIPAddresses: '服务器IP地址',
    copyIP: '复制',
    ipCopied: 'IP已复制',
    copyIPFailed: 'IP地址复制失败，请手动复制',
    loadingServerIP: '正在加载服务器IP...',

    // Error Messages
    createTraderFailed: '创建交易员失败',
    getTraderConfigFailed: '获取交易员配置失败',
    modelConfigNotExist: 'AI模型配置不存在或未启用',
    exchangeConfigNotExist: '交易所配置不存在或未启用',
    updateTraderFailed: '更新交易员失败',
    modelCapability: {
      forceTitle: '模型变更会影响运行中的机器人',
      forceMessage:
        '这次模型变更会使 {count} 个运行中的交易员超出上下文预算：{traders}。继续将停止这些交易员，之后需要手动启动。是否继续？',
      forceOk: '强制应用并停止机器人',
      forceCancel: '取消',
      forceSuccess:
        '模型配置已保存；{count} 个受影响的运行中交易员已被停止，需要手动启动。运行时热加载正在后台继续。',
      writeFailedAfterStop:
        '模型配置未保存成功；{count} 个受影响的运行中交易员已被停止，需要手动启动。',
      stopFailed: '部分受影响交易员未能停止，模型配置未保存。',
      conflict: '模型配置已被其他变更修改，请刷新后重试。',
      affectsRunning:
        '模型变更会使运行中的交易员超出上下文预算，需要确认后才能停止并应用。',
      forceApplyFailed: '强制应用模型配置失败',
      startBlocked:
        '机器人配置已保存，但当前配置未通过启动门禁，已持久化为停止状态：{reason}',
      affectedGeneric: '受影响交易员',
    },
    modelError: {
      reasoningEffortUnsupported:
        '当前模型不支持所选思考强度。本次请求未自动降档或重试。',
      modelRequestRejected: '模型服务拒绝了本次请求，未自动修改参数或重试。',
      modelAuthFailed: '模型服务鉴权失败。',
      modelRateLimited: '模型服务当前请求受限。',
      modelUpstreamTimeout: '模型服务响应超时，未获得有效回复。',
      modelUpstreamUnavailable: '模型服务暂时不可用。',
    },
    deleteTraderFailed: '删除交易员失败',
    operationFailed: '操作失败',
    deleteConfigFailed: '删除配置失败',
    modelNotExist: '模型不存在',
    saveConfigFailed: '保存配置失败',
    exchangeNotExist: '交易所不存在',
    deleteExchangeConfigFailed: '删除交易所配置失败',
    saveSignalSourceFailed: '保存信号源配置失败',
    encryptionFailed: '加密敏感数据失败',

    // Login & Register
    login: '登录',
    register: '注册',
    email: '邮箱',
    password: '密码',
    confirmPassword: '确认密码',
    passwordPlaceholder: '请输入密码（至少6位）',
    passwordRequirements: '密码要求',
    passwordRuleMinLength: '至少 8 位',
    passwordRuleUppercase: '至少 1 个大写字母',
    passwordRuleLowercase: '至少 1 个小写字母',
    passwordRuleNumber: '至少 1 个数字',
    passwordRuleSpecial: '至少 1 个特殊字符（@#$%!&*?）',
    passwordRuleMatch: '两次密码一致',
    passwordNotMeetRequirements: '密码不符合安全要求',
    back: '返回',
    hasAccount: '已有账户？',
    forgotPassword: '忘记密码？',
    forgotAccount: '忘记账户？',
    resetPassword: '重置密码',
    resetPasswordTitle: '重置您的密码',
    newPassword: '新密码',
    backToLogin: '返回登录',
    resetPasswordCliIntro:
      '出于安全考虑，密码找回不再通过浏览器进行。请在部署 NOFX 的服务器上运行以下命令：',
    resetPasswordCliSecurityNote:
      '该操作需要服务器的 shell 访问权限，因此即使 NOFX 暴露在公网上，你的账户依然安全。',
    resetAccountCliIntro:
      '如需清空所有数据并重新开始，请在部署 NOFX 的服务器上运行以下命令：',
    copy: '复制',
    loginFailed: '登录失败，请检查您的邮箱和密码。',
    registrationFailed: '注册失败，请重试。',
    sessionExpired: '登录已过期，请重新登录',
    medium: '中',
    strong: '强',
    passwordTooShort: '密码至少需要6个字符',

    // Landing Page
    features: '功能',
    language: '语言',
    loggedInAs: '已登录为',
    exitLogin: '退出登录',
    signIn: '登录',
    registrationClosed: '注册已关闭',
    registrationClosedMessage:
      '平台当前不开放新用户注册，如需访问请联系管理员获取账号。',

    // Hero Section
    heroDescription:
      'NOFX 是 AI 交易的未来标准——一个开放、社区驱动的代理式交易操作系统。支持 Binance、Aster DEX 等交易所，自托管、多代理竞争，让 AI 为你自动决策、执行和优化交易。',

    // Landing Page CTA
    readyToDefine: '准备好定义 AI 交易的未来吗？',
    startWithCrypto:
      '从加密市场起步，扩展到 TradFi。NOFX 是 AgentFi 的基础架构。',
    getStartedNow: '立即开始',

    // Features Section
    coreFeatures: '核心功能',
    openCommunityDriven: '开源、透明、社区驱动的 AI 交易操作系统',
    openSourceSelfHosted: '100% 开源与自托管',
    openSourceDesc: '你的框架，你的规则。非黑箱，支持自定义提示词和多模型。',
    openSourceFeatures1: '完全开源代码',
    openSourceFeatures2: '支持自托管部署',
    openSourceFeatures3: '自定义 AI 提示词',
    openSourceFeatures4: '多模型支持（DeepSeek、Qwen）',
    multiAgentCompetition: '多代理智能竞争',
    multiAgentDesc: 'AI 策略在沙盒中高速战斗，最优者生存，实现策略进化。',
    multiAgentFeatures1: '多 AI 代理并行运行',
    multiAgentFeatures2: '策略自动优化',
    multiAgentFeatures3: '沙盒安全测试',
    multiAgentFeatures4: '跨市场策略移植',
    secureReliableTrading: '安全可靠交易',
    secureDesc: '企业级安全保障，完全掌控你的资金和交易策略。',
    secureFeatures1: '本地私钥管理',
    secureFeatures2: 'API 权限精细控制',
    secureFeatures3: '实时风险监控',
    secureFeatures4: '交易日志审计',

    // About Section
    nofxNotAnotherBot: "NOFX 不是另一个交易机器人，而是 AI 交易的 'Linux' ——",
    nofxDescription1: "一个透明、可信任的开源 OS，提供统一的 '决策-风险-执行'",
    nofxDescription2: '层，支持所有资产类别。',
    nofxDescription3:
      '从加密市场起步（24/7、高波动性完美测试场），未来扩展到股票、期货、外汇。核心：开放架构、AI',
    nofxDescription4:
      '达尔文主义（多代理自竞争、策略进化）、CodeFi 飞轮（开发者 PR',
    nofxDescription5: '贡献获积分奖励）。',
    youFullControl: '你 100% 掌控',
    fullControlDesc: '完全掌控 AI 提示词和资金',

    // How It Works Section
    fourSimpleSteps: '四个简单步骤，开启 AI 自动交易之旅',
    step1Title: '拉取 GitHub 仓库',
    step1Desc:
      'git clone https://github.com/NoFxAiOS/nofx 并切换到 dev 分支测试新功能。',
    step2Title: '配置环境',
    step2Desc:
      '前端设置交易所 API（如 Binance、Gate）、AI 模型和自定义提示词。',
    step3Title: '部署与运行',
    step3Desc:
      '一键 Docker 部署，启动 AI 代理。注意：高风险市场，仅用闲钱测试。',
    step4Title: '优化与贡献',
    step4Desc: '监控交易，提交 PR 改进框架。加入 Telegram 分享策略。',

    // Community Section (testimonials are kept as-is since they are quotes)

    // Footer Section
    futureStandardAI: 'AI 交易的未来标准',
    links: '链接',
    resources: '资源',
    documentation: '文档',
    supporters: '支持方',

    // Login Modal
    accessNofxPlatform: '访问 NOFX 平台',
    loginRegisterPrompt: '请选择登录或注册以访问完整的 AI 交易平台',

    // Candidate Coins Warnings
    candidateCoins: '候选币种',

    // FAQ Page
    faqStillHaveQuestions: '还有其他问题？',

    // FAQ Categories
    faqCategoryGettingStarted: '入门指南',
    faqCategoryInstallation: '安装部署',
    faqCategoryConfiguration: '配置设置',
    faqCategoryTrading: '交易相关',
    faqCategoryTechnicalIssues: '技术问题',
    faqCategorySecurity: '安全相关',
    faqCategoryFeatures: '功能介绍',
    faqCategoryAIModels: 'AI 模型',
    faqCategoryContributing: '参与贡献',

    // ===== 入门指南 =====
    faqWhatIsNOFX: 'NOFX 是什么？',
    faqWhatIsNOFXAnswer:
      'NOFX 是一个开源的 AI 驱动交易操作系统，支持加密货币和美股市场。它使用大语言模型（LLM）如 DeepSeek、GPT、Claude、Gemini 来分析市场数据，进行自主交易决策。核心功能包括：多 AI 模型支持、多交易所交易、可视化策略构建器、回测系统。',

    faqHowDoesItWork: 'NOFX 是如何工作的？',
    faqHowDoesItWorkAnswer:
      'NOFX 分 5 步工作：1）配置 AI 模型和交易所 API 凭证；2）创建交易策略（币种选择、指标、风控）；3）创建"交易员"，组合 AI 模型 + 交易所 + 策略；4）启动交易员 - 它会定期分析市场数据并做出买入/卖出/持有决策；5）在仪表板上监控表现。AI 使用思维链（Chain of Thought）推理来解释每个决策。',

    faqIsProfitable: 'NOFX 能盈利吗？',
    faqIsProfitableAnswer:
      'AI 交易是实验性的，不保证盈利。加密货币期货波动性大、风险高。NOFX 仅用于教育和研究目的。我们强烈建议：从小额开始（10-50 USDT），不要投入超过承受能力的资金，在实盘交易前充分回测，并理解过去的表现不代表未来的结果。',

    faqSupportedExchanges: '支持哪些交易所？',
    faqSupportedExchangesAnswer:
      'CEX（中心化）：币安合约、Bybit、OKX、Bitget、Gate、KuCoin、Indodax。DEX（去中心化）：Aster DEX、Lighter。每个交易所有不同特点 - 币安流动性最好，Aster 与 Lighter 完全链上。查看文档获取各交易所的设置指南。',

    faqSupportedAIModels: '支持哪些 AI 模型？',
    faqSupportedAIModelsAnswer:
      'NOFX 支持 7+ 种 AI 模型：DeepSeek（推荐性价比）、阿里云通义千问、OpenAI（GPT-5.2）、Anthropic Claude、Google Gemini、xAI Grok、Kimi（月之暗面）。您也可以使用任何 OpenAI 兼容的 API 端点。每个模型各有优势 - DeepSeek 性价比高，OpenAI 能力强但贵，Claude 擅长推理。',

    faqSystemRequirements: '系统要求是什么？',
    faqSystemRequirementsAnswer:
      '最低配置：2 核 CPU，2GB 内存，1GB 硬盘，稳定网络。推荐：4GB 内存用于运行多个交易员。支持系统：Linux、macOS 或 Windows（通过 Docker 或 WSL2）。Docker 是最简单的安装方式。手动安装需要 Go 1.21+、Node.js 18+ 和 TA-Lib 库。',

    // ===== 安装部署 =====
    faqHowToInstall: '如何安装 NOFX？',
    faqHowToInstallAnswer:
      '最简单的方法（Linux/macOS）：运行 "curl -fsSL https://raw.githubusercontent.com/NoFxAiOS/nofx/main/install.sh | bash" - 这会自动安装 Docker 容器。然后在浏览器中打开 http://127.0.0.1:3000。手动安装或开发请克隆仓库并按照 README 说明操作。',

    faqWindowsInstallation: 'Windows 如何安装？',
    faqWindowsInstallationAnswer:
      '三种方式：1）Docker Desktop（推荐）- 安装 Docker Desktop，然后在 PowerShell 中运行 "docker compose -f docker-compose.prod.yml up -d"；2）WSL2 - 安装 Windows 子系统 Linux，然后按 Linux 方式安装；3）WSL2 + Docker - 两全其美，在 WSL2 终端运行安装脚本。通过 http://127.0.0.1:3000 访问。',

    faqDockerDeployment: 'Docker 部署一直失败',
    faqDockerDeploymentAnswer:
      '常见解决方案：1）检查 Docker 是否运行："docker info"；2）确保足够内存（最少 2GB）；3）如果卡在 "go build"，尝试："docker compose down && docker compose build --no-cache && docker compose up -d"；4）查看日志："docker compose logs -f"；5）拉取较慢时，在 daemon.json 配置 Docker 镜像。',

    faqManualInstallation: '如何手动安装用于开发？',
    faqManualInstallationAnswer:
      '前置条件：Go 1.21+、Node.js 18+、TA-Lib。步骤：1）克隆仓库："git clone https://github.com/NoFxAiOS/nofx.git"；2）安装后端依赖："go mod download"；3）安装前端依赖："cd web && npm install"；4）构建后端："go build -o nofx"；5）运行后端："./nofx"；6）运行前端（新终端）："cd web && npm run dev"。访问 http://127.0.0.1:3000',

    faqServerDeployment: '如何部署到远程服务器？',
    faqServerDeploymentAnswer:
      '在服务器上运行安装脚本 - 它会自动检测服务器 IP。通过 http://服务器IP:3000 访问。配置 HTTPS：1）使用 Cloudflare（免费）- 添加域名，创建 A 记录指向服务器 IP，SSL 设为"灵活"；2）在 .env 中启用 TRANSPORT_ENCRYPTION=true 进行浏览器端加密；3）通过 https://你的域名.com 访问。',

    faqUpdateNOFX: '如何更新 NOFX？',
    faqUpdateNOFXAnswer:
      'Docker 方式：运行 "docker compose pull && docker compose up -d" 拉取最新镜像并重启。手动安装：后端 "git pull && go build -o nofx"，前端 "cd web && npm install && npm run build"。data.db 中的配置在更新时会保留。',

    // ===== 配置设置 =====
    faqConfigureAIModels: '如何配置 AI 模型？',
    faqConfigureAIModelsAnswer:
      '进入配置页面 → AI 模型部分。对于每个模型：1）从提供商获取 API 密钥（界面提供链接）；2）输入 API 密钥；3）可选自定义基础 URL 和模型名称；4）保存。API 密钥在存储前会加密。保存后测试连接以验证。',

    faqConfigureExchanges: '如何配置交易所连接？',
    faqConfigureExchangesAnswer:
      '进入配置页面 → 交易所部分。点击"添加交易所"，选择类型并输入凭证。CEX（币安/Bybit/OKX）：需要 API Key + Secret Key（OKX 还需要 Passphrase）。DEX（Aster/Lighter）：需要钱包地址和 API Key 私钥。务必只启用必要权限（合约交易）并考虑 IP 白名单。',

    faqBinanceAPISetup: '如何正确设置币安 API？',
    faqBinanceAPISetupAnswer:
      '重要步骤：1）在币安 → API 管理中创建 API 密钥；2）仅启用"启用合约"权限；3）考虑添加 IP 白名单增强安全；4）关键：在合约设置 → 偏好设置 → 持仓模式中切换为双向持仓模式；5）确保资金在合约钱包（不是现货）。-4061 错误表示需要双向持仓模式。',

    faqCreateStrategy: '如何创建交易策略？',
    faqCreateStrategyAnswer:
      '进入策略工作室：1）币种来源 - 选择交易哪些币（手工挑选的 Gate 永续清单）；2）指标 - 启用技术指标（EMA、MACD、RSI、ATR、成交量、OI、资金费率）；3）风控 - 设置杠杆限制、最大持仓数、保证金使用上限、仓位大小限制；4）自定义提示词（可选）- 为 AI 添加特定指令。保存后分配给交易员。',

    faqCreateTrader: '如何创建并启动交易员？',
    faqCreateTraderAnswer:
      '进入交易员页面：1）点击"创建交易员"；2）选择 AI 模型（需先配置）；3）选择交易所（需先配置）；4）选择策略（或使用默认）；5）设置决策间隔（如 5 分钟）；6）保存，然后点击"启动"开始交易。在仪表板页面监控表现。',

    // ===== 交易相关 =====
    faqHowAIDecides: 'AI 如何做出交易决策？',
    faqHowAIDecidesAnswer:
      'AI 使用思维链（CoT）推理分 4 步：1）持仓分析 - 审查当前持仓和盈亏；2）风险评估 - 检查账户保证金、可用余额；3）机会评估 - 分析市场数据、指标、候选币种；4）最终决策 - 输出具体操作（买入/卖出/持有）及理由。您可以在决策日志中查看完整推理过程。',

    faqDecisionFrequency: 'AI 多久做一次决策？',
    faqDecisionFrequencyAnswer:
      'AI 按交易员的扫描间隔决策（3–60 分钟）。间隔正好是 5/15/30/60 分钟时，在对应 K 线收线后 5 秒触发；其他间隔按固定计时器运行。间隔越短调用模型越频繁（费用高、噪声多），15–60 分钟更适合波段。AI 在很多周期可能决定"持有"（不操作）。',

    faqNoTradesExecuting: '为什么交易员不执行任何交易？',
    faqNoTradesExecutingAnswer:
      '常见原因：1）AI 决定等待（查看决策日志了解原因）；2）合约账户余额不足；3）达到最大持仓数限制（默认：3）；4）交易所 API 问题（检查错误信息）；5）策略约束太严格。查看仪表板 → 决策日志了解每个周期的 AI 推理详情。',

    faqOnlyShortPositions: '为什么 AI 只开空单？',
    faqOnlyShortPositionsAnswer:
      '通常是因为币安持仓模式问题。解决方案：在币安合约 → 偏好设置 → 持仓模式中切换为双向持仓。必须先平掉所有持仓。切换后，AI 可以独立开多单和空单。',

    faqLeverageSettings: '杠杆设置如何工作？',
    faqLeverageSettingsAnswer:
      '杠杆在策略 → 风控中设置：BTC/ETH 杠杆（通常 5-20 倍）和山寨币杠杆（通常 3-10 倍）。更高杠杆 = 更高风险和潜在收益。子账户可能有限制（如币安子账户限制 5 倍）。AI 下单时会遵守这些限制。',

    faqStopLossTakeProfit: 'NOFX 支持止损止盈吗？',
    faqStopLossTakeProfitAnswer:
      'AI 可以在决策中建议止损/止盈价位，但这是基于指导而非交易所硬编码订单。AI 每个周期监控持仓，可能根据盈亏决定平仓。如需保证止损，可以手动在交易所设置订单，或调整策略提示词使其更保守。',

    faqMultipleTraders: '可以运行多个交易员吗？',
    faqMultipleTradersAnswer:
      '可以！NOFX 支持运行 20+ 个并发交易员。每个交易员可以有不同的：AI 模型、交易所账户、策略、决策间隔。用于 A/B 测试策略、比较 AI 模型或跨交易所分散风险。在工作台总览中监控所有交易员。',

    faqAICosts: 'AI API 调用费用是多少？',
    faqAICostsAnswer:
      '每个交易员每天大约费用（扫描间隔 5 分钟）：DeepSeek：$0.10-0.50；Qwen：$0.20-0.80；OpenAI：$2-5；Claude：$1-3。费用取决于提示词长度和响应 token 数。DeepSeek 性价比最高。扫描间隔越长，调用越少、费用越低。',

    // ===== 技术问题 =====
    faqPortInUse: '端口 8080 或 3000 被占用',
    faqPortInUseAnswer:
      '查看占用端口的进程：macOS/Linux 用 "lsof -i :8080"，Windows 用 "netstat -ano | findstr 8080"。终止进程或在 .env 中修改端口：NOFX_BACKEND_PORT=8081、NOFX_FRONTEND_PORT=3001。然后 "docker compose down && docker compose up -d" 重启。',

    faqFrontendNotLoading: '前端一直显示"加载中..."',
    faqFrontendNotLoadingAnswer:
      '后端可能未运行或无法访问。检查：1）"curl http://127.0.0.1:8080/api/health" 应返回 {"status":"ok"}；2）"docker compose ps" 验证容器运行中；3）查看后端日志："docker compose logs nofx-backend"；4）确保防火墙允许 8080 端口。',

    faqDatabaseLocked: '数据库锁定错误',
    faqDatabaseLockedAnswer:
      '多个进程同时访问 SQLite 导致。解决方案：1）停止所有进程："docker compose down" 或 "pkill nofx"；2）如有锁文件删除："rm -f data/data.db-wal data/data.db-shm"；3）重启："docker compose up -d"。只能有一个后端实例访问数据库。',

    faqTALibNotFound: '构建时找不到 TA-Lib',
    faqTALibNotFoundAnswer:
      'TA-Lib 是技术指标所需。安装：macOS："brew install ta-lib"；Ubuntu/Debian："sudo apt-get install libta-lib0-dev"；CentOS："yum install ta-lib-devel"。安装后重新构建："go build -o nofx"。Docker 镜像已预装 TA-Lib。',

    faqAIAPITimeout: 'AI API 超时或连接被拒绝',
    faqAIAPITimeoutAnswer:
      '检查：1）API 密钥有效（用 curl 测试）；2）网络能访问 API 端点（ping/curl）；3）API 提供商未宕机（查看状态页）；4）VPN/防火墙未阻止；5）未超过速率限制。默认超时 120 秒。',

    faqBinancePositionMode: '币安错误代码 -4061（持仓模式）',
    faqBinancePositionModeAnswer:
      '错误："Order\'s position side does not match user\'s setting"。您处于单向持仓模式，但 NOFX 需要双向持仓模式。修复：1）先平掉所有持仓；2）币安合约 → 设置（齿轮图标）→ 偏好设置 → 持仓模式 → 切换为"双向持仓"；3）重启交易员。',

    faqBalanceShowsZero: '账户余额显示 0',
    faqBalanceShowsZeroAnswer:
      '资金可能在现货钱包而非合约钱包。解决方案：1）在币安进入钱包 → 合约 → 划转；2）将 USDT 从现货划转到合约；3）刷新 NOFX 仪表板。也检查：资金未被理财/质押产品锁定。',

    faqDockerPullFailed: 'Docker 镜像拉取失败或缓慢',
    faqDockerPullFailedAnswer:
      'Docker Hub 在某些地区可能较慢。解决方案：1）在 /etc/docker/daemon.json 配置 Docker 镜像：{"registry-mirrors": ["https://mirror.gcr.io"]}；2）重启 Docker；3）重试拉取。或使用 GitHub Container Registry（ghcr.io）在您的地区可能连接更好。',

    // ===== 安全相关 =====
    faqAPIKeyStorage: 'API 密钥如何存储？',
    faqAPIKeyStorageAnswer:
      'API 密钥使用 AES-256-GCM 加密后存储在本地 SQLite 数据库中。加密密钥（DATA_ENCRYPTION_KEY）存储在您的 .env 文件中。密钥仅在 API 调用需要时在内存中解密。切勿分享您的 data.db 或 .env 文件。',

    faqEncryptionDetails: 'NOFX 使用什么加密？',
    faqEncryptionDetailsAnswer:
      'NOFX 使用多层加密：1）AES-256-GCM 用于数据库存储（API 密钥、密钥）；2）RSA-2048 用于可选的传输加密（浏览器到服务器）；3）JWT 用于认证令牌。密钥在安装时生成。HTTPS 环境启用 TRANSPORT_ENCRYPTION=true。',

    faqSecurityBestPractices: '安全最佳实践是什么？',
    faqSecurityBestPracticesAnswer:
      '建议：1）使用带 IP 白名单和最小权限（仅合约交易）的交易所 API 密钥；2）为 NOFX 使用专用子账户；3）远程部署启用 TRANSPORT_ENCRYPTION；4）切勿分享 .env 或 data.db 文件；5）使用有效证书的 HTTPS；6）定期轮换 API 密钥；7）监控账户活动。',

    faqCanNOFXStealFunds: 'NOFX 会盗取我的资金吗？',
    faqCanNOFXStealFundsAnswer:
      'NOFX 是开源的（AGPL-3.0 许可）- 您可以在 GitHub 审计所有代码。API 密钥存储在您的机器本地，从不发送到外部服务器。NOFX 只有您通过 API 密钥授予的权限。为最大安全：使用仅交易权限（无提现）的 API 密钥，启用 IP 白名单，使用专用子账户。',

    // ===== 功能介绍 =====
    faqStrategyStudio: '什么是策略工作室？',
    faqStrategyStudioAnswer:
      '策略工作室是可视化策略构建器，您可以配置：1）币种来源 - 交易哪些加密货币（手工挑选的 Gate 永续清单）；2）技术指标 - EMA、MACD、RSI、ATR、成交量、持仓量、资金费率；3）风控 - 杠杆限制、仓位大小、保证金上限；4）自定义提示词 - AI 的特定指令。无需编程。',

    faqChainOfThought: '什么是思维链（CoT）？',
    faqChainOfThoughtAnswer:
      '思维链是 AI 的推理过程，可在决策日志中查看。AI 分 4 步解释思考：1）当前持仓分析；2）账户风险评估；3）市场机会评估；4）最终决策理由。这种透明度帮助您理解 AI 为什么做出每个决策，有助于改进策略。',

    // ===== AI 模型 =====
    faqWhichAIModelBest: '应该使用哪个 AI 模型？',
    faqWhichAIModelBestAnswer:
      '推荐：DeepSeek 性价比最高（每天 $0.10-0.50）。备选：OpenAI 推理能力最强但贵（每天 $2-5）；Claude 适合细致分析；Qwen 价格有竞争力。您可以运行多个交易员使用不同模型进行比较。在工作台总览中比较表现，找出最适合您策略的模型。',

    faqCustomAIAPI: '可以使用自定义 AI API 吗？',
    faqCustomAIAPIAnswer:
      '可以！NOFX 支持任何 OpenAI 兼容的 API。在配置 → AI 模型 → 自定义 API 中：1）输入 API 端点 URL（如 https://your-api.com/v1）；2）输入 API 密钥；3）指定模型名称。适用于自托管模型、替代提供商或通过第三方代理的 Claude。',

    faqAIHallucinations: 'AI 幻觉问题怎么办？',
    faqAIHallucinationsAnswer:
      'AI 模型有时会产生不正确或虚构的信息（"幻觉"）。NOFX 通过以下方式缓解：1）提供带真实市场数据的结构化提示词；2）强制 JSON 输出格式；3）执行前验证订单。但 AI 交易是实验性的 - 始终监控决策，不要完全依赖 AI 判断。',

    faqCompareAIModels: '如何比较不同 AI 模型？',
    faqCompareAIModelsAnswer:
      '创建多个交易员，使用不同 AI 模型但相同策略/交易所。同时运行并在工作台总览中比较。关注指标：ROI、胜率、夏普比率、最大回撤。',

    // ===== 参与贡献 =====
    faqHowToContribute: '如何为 NOFX 做贡献？',
    faqHowToContributeAnswer:
      'NOFX 是开源项目，欢迎贡献！贡献方式：1）代码 - 修复 bug、添加功能（查看 GitHub Issues）；2）文档 - 改进指南、翻译；3）Bug 报告 - 详细报告问题；4）功能建议 - 提出改进意见。从标记为"good first issue"的问题开始。所有贡献者可能获得空投奖励。',

    faqPRGuidelines: 'PR 指南是什么？',
    faqPRGuidelinesAnswer:
      'PR 流程：1）Fork 仓库到您的账户；2）从 dev 创建功能分支："git checkout -b feat/your-feature"；3）修改代码，运行 lint："npm --prefix web run lint"；4）使用 Conventional Commits 格式提交；5）推送并创建 PR 到 NoFxAiOS/nofx:dev；6）关联相关 issue（Closes #123）；7）等待审核。保持 PR 小而聚焦。',

    faqBountyProgram: '有赏金计划吗？',
    faqBountyProgramAnswer:
      '有！贡献者根据贡献获得空投奖励：代码提交（权重最高）、bug 修复、功能建议、文档。带"bounty"标签的 issue 有现金奖励。完成工作后提交 Bounty Claim。查看 CONTRIBUTING.md 了解奖励结构详情。',

    faqReportBugs: '如何报告 bug？',
    faqReportBugsAnswer:
      'Bug 报告：在 GitHub 开 Issue，包含：1）问题清晰描述；2）复现步骤；3）预期 vs 实际行为；4）系统信息（OS、Docker 版本、浏览器）；5）相关日志。安全漏洞：不要开公开 issue - 请在 Twitter 私信 @Web3Tinkle。',

    // Web Crypto Environment Check
    environmentCheck: {
      button: '一键检测环境',
      checking: '正在检测...',
      description: '系统将自动检测当前浏览器是否允许使用 Web Crypto。',
      secureTitle: '环境安全，已启用 Web Crypto',
      secureDesc: '页面处于安全上下文，可继续输入敏感信息并使用加密传输。',
      insecureTitle: '检测到非安全环境',
      insecureDesc:
        '当前访问未通过 HTTPS 或可信 localhost，浏览器会阻止 Web Crypto 调用。',
      tipsTitle: '修改建议：',
      tipHTTPS:
        '通过 HTTPS 访问（即使是 IP 也需证书），或部署到支持 TLS 的域名。',
      tipLocalhost: '开发阶段请使用 http://localhost 或 127.0.0.1。',
      tipIframe:
        '避免把应用嵌入在不安全的 HTTP iframe 或会降级协议的反向代理中。',
      unsupportedTitle: '浏览器未提供 Web Crypto',
      unsupportedDesc:
        '请通过 HTTPS 或本机 localhost 访问 NOFX，并避免嵌入不安全 iframe/反向代理，以符合浏览器的 Web Crypto 规则。',
      summary: '当前来源：{origin} · 协议：{protocol}',
      disabledTitle: '传输加密已禁用',
      disabledDesc:
        '服务端传输加密已关闭，API 密钥将以明文传输。如需增强安全性，请设置 TRANSPORT_ENCRYPTION=true。',
    },

    environmentSteps: {
      checkTitle: '1. 环境检测',
      selectTitle: '2. 选择交易所',
    },

    // Two-Stage Key Modal
    twoStageKey: {
      title: '两阶段私钥输入',
      stage1Description: '请输入私钥的前 {length} 位字符',
      stage2Description: '请输入私钥的后 {length} 位字符',
      stage1InputLabel: '第一部分',
      stage2InputLabel: '第二部分',
      characters: '位字符',
      processing: '处理中...',
      nextButton: '下一步',
      cancelButton: '取消',
      backButton: '返回',
      encryptButton: '加密并提交',
      obfuscationCopied: '混淆数据已复制到剪贴板',
      obfuscationInstruction: '请粘贴其他内容清空剪贴板，然后继续',
      obfuscationManual: '需要手动混淆',
    },

    // Error Messages
    errors: {
      privatekeyIncomplete: '请输入至少 {expected} 位字符',
      privatekeyInvalidFormat: '私钥格式无效（应为64位十六进制字符）',
      privatekeyObfuscationFailed: '剪贴板混淆失败',
    },

    // Position History
    positionHistory: {
      title: '历史仓位',
      loading: '加载历史仓位...',
      noHistory: '暂无历史仓位',
      noHistoryDesc: '平仓后的仓位记录将显示在此处',
      showingPositions: '显示 {count} / {total} 条记录',
      totalPnL: '总盈亏',
      // Stats
      totalTrades: '总交易次数',
      winLoss: '盈利: {win} / 亏损: {loss}',
      winRate: '胜率',
      profitFactor: '盈利因子',
      profitFactorDesc: '总盈利 / 总亏损',
      plRatio: '盈亏比',
      plRatioDesc: '平均盈利 / 平均亏损',
      sharpeRatio: '夏普比率',
      sharpeRatioDesc: '风险调整收益',
      maxDrawdown: '最大回撤',
      avgWin: '平均盈利',
      avgLoss: '平均亏损',
      netPnL: '净盈亏',
      netPnLDesc: '扣除手续费后',
      grossPnL: '毛盈亏',
      grossPnLDesc: '未扣手续费与资金费',
      zeroTrades: '零收益: {count}',
      fee: '手续费',
      // Direction Stats
      trades: '交易次数',
      avgPnL: '平均盈亏',
      // Symbol Performance
      symbolPerformance: '品种表现',
      // Filters
      symbol: '交易对',
      allSymbols: '全部交易对',
      side: '方向',
      all: '全部',
      sort: '排序',
      latestFirst: '最新优先',
      oldestFirst: '最早优先',
      highestPnL: '盈利最高',
      lowestPnL: '亏损最多',
      // Table Headers
      entry: '开仓价',
      exit: '平仓价',
      qty: '数量',
      value: '仓位价值',
      lev: '杠杆',
      pnl: '盈亏',
      duration: '持仓时长',
      closedAt: '平仓时间',
    },

    // Item #31 / C2.1 R5：来源分类与当前仓位字段
    positionSources: {
      model: '模型决策',
      exchangeStop: '交易所止损',
      importedLegacy: '导入历史',
      devValidation: '开发验证',
      unattributed: '未归因',
      callerPending: '调用方待定位',
      unknown: '来源未知',
    },
    currentPositionFields: {
      fees: '已付费用',
      entryFee: '入',
      exitFee: '平',
      fundingFee: '资',
      protection: 'SL / TP',
      stopLoss: '止损',
      takeProfit: '止盈',
      status: '状态',
      capturedAt: '采集于',
      bothActive: '双边有效',
      slOnly: '仅止损（缺止盈）',
      tpOnly: '仅止盈（缺止损）',
      stale: '快照已过期',
      missing: '保护缺失',
      unreadable: '不可读',
      notCaptured: '尚未采集',
      margin: '保证金',
      estimated: '估算',
      firstSeen: '首见时间',
      entrySource: '入场来源',
      sourceRuntime: '运行时',
      sourceDb: '仓位记录',
      decisions: '决策',
      orders: '关联',
      stopOrder: '条件单',
      open: '开',
      close: '平',
      fundingNote: '资金费窗口',
      source: '来源',
      decisionsShort: '决策',
      ordersShort: '订单',
      entryLink: '入场成交',
      exitLink: '出场订单',
      baseline: '资金基线',
      fundingRecorded: '资金费流水',
      fundingUnavailable: '资金费不可用',
      allRuns: '全部运行',
      run: '运行段',
      none: '—',
    },
    modelUsage: {
      unavailable: '不可用',
    },

    // Data Page
    dataPage: {
      refresh: '刷新',
      loading: '加载中…',
      fetchFailed: '数据获取失败',
      lastOk: '上次成功',
      noData: '暂无数据',
      noItems: '暂无内容',
      symbol: '标的',
      lastPrice: '最新价',
      volume: '成交额',
      noSymbolData: '无标的数据',
      gainers: '涨幅榜',
      tabBoards: '行情榜单',
      tabSentiment: '指数情绪',
      helpChangesDesc:
        '按 24h 涨跌幅排序，可在涨幅榜与跌幅榜间切换，用于快速定位当前市场最极端的涨跌动向。',
      helpChangesSignal:
        '放量配合的涨跌更可信；杠杆 ETF 与低流动性标的波动天然放大，需自行甄别；多个同板块标的集中上榜，提示板块动量正在增强。',
      helpVolumeDesc:
        '按 24h 成交额（成交金额）排序，反映资金最集中、流动性最好的市场。',
      helpVolumeSignal:
        '成交额大的标的滑点小、进出容易；成交额骤然放大数倍往往伴随趋势启动或大户换手，是资金分歧的信号。',
      helpFundingDesc:
        '永续合约每 8 小时的资金费率：正费率代表多头付费给空头，负费率代表空头付费给多头，反映杠杆多空持仓的资金成本。',
      helpFundingSignal:
        '正费率极高提示多头拥挤，注意回调风险；负费率极端提示空头拥挤，可能出现轧空反弹；可与涨幅榜交叉印证，寻找过热方向。',
      helpLiquidationDesc:
        '统计近期时间窗口内各标的集中的强制平仓金额；比例条展示多单与空单被清算的占比。',
      helpLiquidationSignal:
        '大额清算意味着强制平仓正在加速价格运动（多杀多/空杀空）；清算密集区常构成短线支撑或阻力；清算集中出现也暗示市场流动性快速退潮。',
      losers: '跌幅榜',
      gainersTop20: '涨幅榜 Top 20',
      losersTop20: '跌幅榜 Top 20',
      volumeTop20: '成交额榜 Top 20',
      positive: '正费率',
      negative: '负费率',
      fundingPositiveTop20: '资金费率榜（正·多头付费）Top 20',
      fundingNegativeTop20: '资金费率榜（负·空头付费）Top 20',
      fundingPer8h: '资金费率 / 8h',
      noRateInDirection: '无符合方向的费率数据',
      marketOverview: '市场总览',
      totalMarketCap: '总市值',
      totalVolume: '24h 总成交',
      activeCoins: '活跃币数',
      altcoinSeason: '山寨季指数',
      fearGreed: '恐惧贪婪指数',
      change24hAccumulating: '24h变化：—（数据积累中）',
      updatedAt: '更新于',
      newsAnnouncements: '新闻与公告',
      btcNews: 'BTC 新闻',
      marketAnnouncements: '市场公告',
      socialSentiment: '社交情绪',
      mentions: '提及',
      liquidationHotspots: '清算热点',
      noLiquidationsInWindow: '窗口内暂无清算',
      longLiquidation: '多单',
      shortLiquidation: '空单',
      ordersSuffix: ' 单',
    },

    // Strategy Studio Page
    strategyStudio: {
      title: '策略工作室',
      subtitle: '可视化配置和测试交易策略',
      strategies: '策略',
      newStrategy: '新建',
      strategyType: '策略类型',
      aiTrading: 'AI 智能交易',
      aiTradingDesc: 'AI 分析市场并自主决策买卖',
      gridTrading: 'AI 网格交易',
      gridTradingDesc: 'AI 控制网格策略，在震荡市场获利',
      gridConfig: '网格配置',
      coinSource: '币种来源',
      indicators: '技术指标',
      riskControl: '风控参数',
      promptSections: 'Prompt 编辑',
      customPrompt: '附加提示',
      save: '保存',
      saving: '保存中...',
      default: '系统内置模板',
      promptPreview: 'Prompt 预览',
      aiTestRun: 'AI 测试',
      systemPrompt: 'System Prompt',
      userPrompt: 'User Prompt',
      loadPrompt: '生成 Prompt',
      refreshPrompt: '刷新',
      promptVariant: '风格',
      balanced: '平衡',
      aggressive: '激进',
      conservative: '保守',
      selectModel: '选择 AI 模型',
      runTest: '运行 AI 测试',
      running: '运行中...',
      aiOutput: 'AI 输出',
      reasoning: '思维链',
      decisions: '决策',
      duration: '耗时',
      noModel: '请先配置 AI 模型',
      testNote: '使用真实 AI 模型测试，不执行交易',
      newStrategyName: '新策略',
      strategyCopy: '策略副本',
      strategyDeleted: '策略已删除',
      confirmDeleteStrategy: '确定删除此策略？',
      confirmDelete: '确认删除',
      delete: '删除',
      cancel: '取消',
      strategyExported: '策略已导出',
      invalidStrategyFile: '无效的策略文件',
      imported: '导入',
      strategyImported: '策略已导入',
      strategySaved: '策略已保存',
      importStrategy: '导入策略',
      newStrategyTooltip: '新建策略',
      export: '导出',
      duplicate: '复制',
      deleteTooltip: '删除',
      addDescription: '添加策略简介...',
      unsaved: '未保存',
      discardChanges: '撤销',
      selectOrCreate: '选择或创建策略',
      customPromptDesc:
        '附加在 System Prompt 末尾的额外提示，用于补充个性化交易风格',
      customPromptPlaceholder: '输入自定义提示词...',
      generatePromptPreview: '点击生成 Prompt 预览',
      runAiTestHint: '点击运行 AI 测试',
      tokenEstimate: 'Token 预估',
      tokenEstimating: '预估中...',
      tokenTooltip: '按实际生效的模型上下文窗口计算',
      outputCapped: '输出按最大输出截断',
      renderedPromptNote: '按渲染 prompt 估算（保守 tokenizer）',
      upperBoundNote: '保守上界：尚未绑定机器人（按最大持仓数估算）',
      observedPromptNote: '按最近一次真实运行时观测',
      observedPromptNotice:
        '当前基数来自最近一次真实运行时 prompt 输入，大于配置估算。',
      upperBoundNotice:
        '尚未绑定机器人：这里显示的是保守上界，不是当前实时估算。',
      configLanguage: '策略语言',
      sharedSaveTitle: '保存共享策略',
      sharedSaveMessage:
        '影响交易员：{traders}。保存后版本升至 v{next}，运行中的交易员仍使用当前运行版本，下次手动启动时采用新版本。',
      sharedBadge: '共享策略 · {count} 个交易员',
      inUseBy: '策略使用中：{names}',
      closeError: '关闭错误提示',
    },

    // Metric Tooltip
    metricTooltip: {
      formula: '计算公式',
    },

    // Login Required Overlay
    loginRequired: {
      title: '需要登录',
      subtitleWithFeature: '登录后使用 {featureName}',
      subtitleDefault: '登录后继续',
      loginButton: '登录',
      registerButton: '注册',
    },

    // Advanced Chart
    advancedChart: {
      updating: '更新中...',
      indicators: '指标',
      orderMarkers: '订单标记',
      technicalIndicators: '技术指标',
      clickToToggle: '点击选择需要显示的指标',
      protectionUnreadable: '保护单不可读，图中止盈止损线可能不完整',
      slShort: '止损',
      tpShort: '止盈',
    },

    // Comparison Chart
    comparisonChart: {
      '1d': '1天',
      '3d': '3天',
      '7d': '7天',
      '30d': '30天',
      all: '全部',
    },

    traderDashboard: {
      connectionFailed: '无法连接到服务器',
      connectionFailedDesc: '请确认后端服务已启动。',
      retry: '重试',
      confirmClosePosition: '确定要平仓 {symbol} {side} 吗？',
      confirmClose: '确认平仓',
      confirm: '确认',
      cancel: '取消',
      positionClosed: '平仓成功',
      closePending: '平仓已发出，成交仍在核对',
      closeFailed: '平仓失败',
      closeNeedsRefresh: '仓位已变化，请刷新持仓后重试',
      hideAddress: '隐藏地址',
      showFullAddress: '显示完整地址',
      copyAddress: '复制地址',
      noAddressConfigured: '未配置地址',
      action: '操作',
      entry: '入场价',
      mark: '标记价',
      qty: '数量',
      value: '价值',
      lev: '杠杆',
      uPnL: '未实现盈亏',
      liq: '强平价',
      closePosition: '平仓',
      close: '平仓',
      showingPositions: '显示 {shown} / {total} 个持仓',
      perPage: '每页',
      accountFetchFailed: 'DATA_FETCH::FAILED — 账户数据请求失败，请检查连接',
      positionsFetchFailed: '持仓数据请求失败',
      decisionsFetchFailed: '决策记录请求失败',
    },

    aiTradersToast: {
      creating: '正在创建…',
      created: '创建成功',
      createFailed: '创建失败',
      saving: '正在保存…',
      saved: '保存成功',
      saveFailed: '保存失败',
      deleting: '正在删除…',
      deleted: '删除成功',
      deleteFailed: '删除失败',
      stopping: '正在停止…',
      stopped: '已停止',
      stopFailed: '停止失败',
      starting: '正在启动…',
      started: '已启动',
      startFailed: '启动失败',
      updating: '正在更新…',
      updatingConfig: '正在更新配置…',
      configUpdated: '配置已更新',
      configUpdateFailed: '更新配置失败',
      updateFailed: '更新失败',
      updatingModelConfig: '正在更新模型配置…',
      modelConfigUpdated: '模型配置已更新',
      modelConfigUpdateFailed: '更新模型配置失败',
      deletingExchange: '正在删除交易所账户…',
      exchangeDeleted: '交易所账户已删除',
      exchangeDeleteFailed: '删除交易所账户失败',
      updatingExchangeConfig: '正在更新交易所配置…',
      exchangeConfigUpdated: '交易所配置已更新',
      exchangeConfigUpdateFailed: '更新交易所配置失败',
      creatingExchange: '正在创建交易所账户…',
      exchangeCreated: '交易所账户已创建',
      exchangeCreateFailed: '创建交易所账户失败',
    },

    modelConfig: {
      selectModel: '选择模型',
      configure: '配置',
      configureApi: '配置 API',
      chooseProvider: '选择 AI 模型提供商',
      otherApiEntry: '其他 API 模型',
      otherApiEntryDesc:
        '如果你已经有自己的 OpenAI、Claude、Gemini、DeepSeek 等 API Key，再从这里进入。',
      recommended: '推荐',
      selectAiModel: '① 选择 AI 模型',
      back: '返回',
      startTrading: '开始交易',
      modelsConfigured: '带蓝色标记的模型已配置',
      getApiKey: '获取 API Key',
      testConnection: '测试连接',
      testingConnection: '测试中...',
      contextWindow: '上下文窗口长度',
      contextWindowHint:
        '模型可用的上下文 token 数（提示词 + 输出共享）。新模型默认 1,000,000（1M），已有模型保留已保存值；小上下文模型或第三方 relay 请按实际能力填写。',
      maxOutputTokens: '最大输出 Token（含思考）',
      maxOutputTokensHint:
        '单次请求的输出上限（token，含隐藏思考）。设置 AI_MAX_TOKENS 时，请求取它与本值的较小者；思考强度预算也会被本值截断。默认 65,536，且不能超过上下文窗口长度。',
      capabilityPositive: '上下文窗口长度和最大输出 Token 必须是正整数。',
      capabilityExceedsWindow: '最大输出 Token 不能超过上下文窗口长度。',
    },

    exchangeConfig: {
      selectExchange: '选择交易所',
      configure: '配置账户',
      chooseExchange: '选择您的交易所',
      centralizedExchanges: '中心化交易所 (CEX)',
      decentralizedExchanges: '去中心化交易所 (DEX)',
      register: '注册',
      bonus: '优惠',
      accountName: '账户名称',
      accountNamePlaceholder: '例如：主账户、套利账户',
      pleaseEnterAccountName: '请输入账户名称',
      useBinanceFuturesApi: '币安用户必读：使用「现货与合约交易」API',
      viewTutorial: '查看官方教程',
      lighterApiKeySetup: 'Lighter API Key 配置',
      lighterApiKeyDesc: '请在 Lighter 网站生成 API Key',
      apiKeyIndex: 'API Key 索引',
      apiKeyIndexTooltip: 'API Key 索引从0开始',
      back: '返回',
    },

    telegram: {
      botSetup: 'Telegram Bot 配置',
      createBot: '创建 Bot',
      bindAccount: '绑定账号',
      done: '完成',
      invalidTokenFormat: 'Bot Token 格式不正确，应为 "数字:字母数字串"',
      tokenSaved: 'Bot Token 已保存，等待绑定',
      saveFailed: '保存失败，请检查 Token 是否正确',
      unbound: '已解绑 Telegram 账号',
      unbindFailed: '解绑失败',
      step1Title: '第一步：在 Telegram 创建你的 Bot',
      step1Desc1: '打开 Telegram，搜索',
      step1Desc2: '发送',
      step1Desc2Suffix: '命令',
      step1Desc3: '按提示输入 Bot 名称和用户名',
      step1Desc4: 'BotFather 会返回一个 Token，复制它',
      openBotFather: '打开 @BotFather',
      pasteToken: '粘贴 Bot Token',
      tokenFormat: 'Token 格式：数字:字母数字串，如 123456789:ABCdef...',
      selectAiModel: '选择 AI 模型（可选）',
      noEnabledModels: '暂无启用的模型，请先在「AI 模型」中配置',
      autoSelect: '— 自动选择（推荐）',
      autoUseEnabled: '不选则自动使用已启用的模型',
      savingToken: '保存中...',
      saveAndContinue: '保存并继续',
      step2Title: '第二步：使用一次性令牌绑定',
      step2Desc1: '在 Telegram 中搜索你刚创建的 Bot',
      step2Desc2: '点击下方生成绑定令牌并复制命令',
      step2Desc3: '在与机器人的私聊中发送该命令完成绑定',
      currentToken: '当前 Token',
      waitingForStart: '⏳ 等待你发送 /start... 发送后刷新页面查看状态',
      reconfigureToken: '重新配置 Token',
      bindSuccess: '绑定成功！',
      generateBindToken: '生成绑定令牌',
      generatingBindToken: '生成中...',
      bindTokenHint:
        '请在与机器人的私聊中发送此命令完成绑定。一次性有效，过期即失效。',
      bindTokenExpires: '过期时间',
      bindTokenFailed: '生成绑定令牌失败',
      noStartReceived: '尚未收到 /start，请先向 Bot 发送 /start',
      checkFailed: '检查失败',
      checkStatus: '检查绑定状态',
      botActive: 'Telegram Bot 已绑定！',
      botActiveDesc: '你现在可以通过 Telegram 用自然语言控制交易系统',
      supportedCommands: '支持的命令',
      cmdHelp: '查看所有命令',
      cmdStatus: '查看交易员状态',
      cmdNaturalLang: '自然语言查询',
      cmdStartStop: '启动/停止交易员',
      cmdControl: '自然语言控制',
      cmdPositions: '查看持仓',
      cmdPositionsDesc: '实时持仓查询',
      cmdStrategy: '配置策略',
      cmdStrategyDesc: '修改交易策略',
      unbinding: '解绑中...',
      unbindAccount: '解绑账号',
      aiModelLabel: 'AI 模型（用于自然语言解析）',
      aiModelAutoSelect: '— 自动选择',
      modelUpdated: 'AI 模型已更新',
      modelUpdateFailed: '更新失败',
      save: '保存',
      loading: '加载中...',
    },

    traderConfigView: {
      traderConfig: '交易员配置',
      configInfo: '{name} 的配置信息',
      running: '运行中',
      stopped: '已停止',
      basicInfo: '基础信息',
      traderName: '交易员名称',
      aiModel: 'AI模型',
      exchange: '交易所',
      initialBalance: '初始余额',
      marginMode: '保证金模式',
      crossMargin: '全仓',
      isolatedMargin: '逐仓',
      scanInterval: '{minutes} 分钟',
      scanIntervalLabel: '扫描间隔',
      strategyUsed: '使用策略',
      strategyName: '策略名称',
      close: '关闭',
      runningReadOnly: '该交易员正在运行，配置仅可查看；停止后可修改。',
      yes: '是',
      no: '否',
    },
    accountSettings: '账号设置',
    systemPrompt: '系统提示词',
    userPrompt: '用户提示词',
    protectionResult: '保护更新结果',
    protectionApplied: '已回读确认生效',
    protectionUnchanged: '无需修改',
    protectionPending: '状态待确认',
    protectionRejected: '已拒绝',
    protectionOrderId: '生效单号',
    protectionConfirmSource: '确认来源',
    orderTradeId: '订单/成交编号',
    exchangeSavedReenter: '已保存，如需更换请重新输入',
    exchangeCredentialStatus: '已保存的凭证状态',
    exchangeCredentialConfigured: '已配置',
    exchangeCredentialNotConfigured: '未配置',
    exchangeDeleteLabel: '删除交易所',
    twoStageToastCopied: '已复制混淆字符串到剪贴板',
    twoStageToastCopyFailed: '复制失败，请手动复制混淆字符串',
    twoStageToastClipboardUnavailable: '当前浏览器不支持自动复制，请手动复制',
    modelConfigModal: {
      keyStatus: '当前模型密钥状态：',
      keyConfigured: '已配置 API Key',
      keyMissing: '未配置 API Key',
      savedKeyPlaceholder: '已保存，如需更换请重新输入',
      close: '关闭',
      delete: '删除',
      errorDetails: '详情',
      errorCodeLabel: '错误码',
      operationIdLabel: '操作号',
    },
    positionHistoryPanel: {
      tradesCount: '{count} 笔',
      netSuffix: '净额',
      grossSuffix: '毛额',
      marginReturn: '保证金收益',
    },
    tradersWorkbench: {
      title: '配置',
      eyebrow: '你的工作区',
      subtitle: '连接你的 AI，绑定你的账户，选择你的交易方式。',
      yourTraders: '你的交易员',
      yourTradersHint: '创建、编辑、启动和停止你的交易员。',
      checkingTraders: '正在检查交易员…',
      noTraderRunning: '当前没有运行中的交易员',
      oneTraderRunning: '1 个交易员运行中',
      tradersRunning: '{count} 个交易员运行中',
      connectionsSummary: 'AI 模型 {models} 个 · 交易所账户 {exchanges} 个',
      addModel: '添加模型',
      notifications: '通知',
      telegram: 'Telegram 机器人',
      telegramHint: '交易通知',
      refresh: '刷新',
      refreshing: '刷新中…',
    },
    dashboardPage: {
      switchTrader: '切换交易员',
      title: '仪表盘',
      subtitle: '表现、持仓与 AI 的最新决策。',
      model: '模型',
      exchange: '交易所',
      strategy: '策略',
      noStrategy: '未绑定策略',
      cycles: '周期',
      runtime: '运行',
      minutes: '分钟',
      wallet: '钱包',
      updated: '更新于',
      entryPending: '入场时间待确认',
      entryOpened: '开仓于 {time}（来源：{source}）',
    },
    settings: {
      title: '设置',
      tabAccount: '账号',
      tabModels: 'AI 模型',
      tabExchanges: '交易所',
      tabTelegram: 'Telegram',
      email: '邮箱',
      changePassword: '修改密码',
      newPassword: '新密码',
      passwordPlaceholder: '至少 8 个字符',
      updating: '更新中...',
      updatePassword: '更新密码',
      passwordTooShort: '密码至少需要 8 个字符',
      passwordUpdated: '密码已更新',
      passwordUpdateFailed: '密码更新失败',
      modelsConfiguredOne: '已配置 {count} 个模型',
      modelsConfiguredOther: '已配置 {count} 个模型',
      addModel: '添加模型',
      noModels: '尚未配置 AI 模型',
      badgeApiKey: 'API Key',
      badgeCustomModel: '自定义模型',
      badgeBaseUrl: 'Base URL',
      modelApiProtocol: 'API 协议',
      modelProtocolResponses: 'Responses API',
      modelProtocolChatCompletions: 'Chat Completions',
      modelProtocolBadgeResponses: 'Responses',
      modelProtocolBadgeChatCompletions: 'Chat Completions',
      modelProtocolBadgeMessages: 'Messages',
      modelMissingCredentials: '缺少凭证',
      capabilitySummary: '{context} 上下文 · {output} 最大输出',
      active: '已启用',
      inactive: '未启用',
      exchangesConnectedOne: '已连接 {count} 个账户',
      exchangesConnectedOther: '已连接 {count} 个账户',
      refreshing: '刷新中…',
      refreshBalances: '刷新余额',
      addExchange: '添加交易所',
      noExchanges: '尚未连接交易所账户',
      badgeSecret: 'Secret',
      badgePassphrase: 'Passphrase',
      badgeAsterKey: 'Aster Key',
      badgeLighterKey: 'Lighter Key',
      balance: '余额',
      available: '可用',
      balanceUnavailable: '余额不可用：',
      exchangeUpdated: '交易所配置已更新',
      exchangeCreated: '交易所账户已创建',
      exchangeSaveFailed: '交易所配置保存失败',
      exchangeDeleted: '交易所账户已删除',
      exchangeDeleteFailed: '交易所账户删除失败',
      modelSaved: '模型配置已保存',
      modelSaveFailed: '模型配置保存失败',
      modelRemoved: '模型配置已移除',
      modelRemoveFailed: '模型配置移除失败',
      modelNotFound: '未找到模型',
      loadModelsFailed: 'AI 模型加载失败',
      loadExchangesFailed: '交易所加载失败',
      loadBalancesFailed: '交易所余额加载失败',
      telegramIntro: '连接 Telegram 机器人，接收交易通知并与你的 trader 互动。',
      configureTelegram: '配置 Telegram 机器人',
      aboutAndNotices: '关于与声明',
      exchangeKeyKeepHint: '已保存，留空保持不变',
    },

    loggingIn: '登录中...',
    authWorkspaceBadge: '您的交易工作区',
    authHeadlineTop: 'AI 驱动的',
    authHeadlineBottom: '多市场交易终端',
    authIntro:
      '一键接入 Binance、OKX、Gate 等 9 家交易所与 7 个 LLM 模型，用自然语言部署 24/7 自动化策略。',
    authContinueEmail: '使用您的邮箱继续',
    authStatExchanges: '交易所',
    authStatModels: 'AI 模型',
    authStatAlwaysOn: '全天候',
    authLocalWorkspace: '本地工作区',
    authShowPassword: '显示密码',
    authHidePassword: '隐藏密码',
    authBackToHome: '返回首页',
    registerHeading: '创建您的账户',
    registerSubtitle: '搭建你的本地 NOFX 工作区，准备好后接入交易所与模型。',
    registrationServerError: '注册失败：服务器错误',
    setupTokenLabel: '设置令牌',
    setupTokenPlaceholder: '服务启动时打印在服务器日志中',
    setupTokenHelp:
      '只有运行本服务器的人才能创建所有者账户。可通过 docker compose logs nofx | grep "Setup token" 查看，原生安装查看控制台，或使用你配置的 NOFX_SETUP_TOKEN。',
    setupTokenRequiredError: '请输入服务器日志中的设置令牌',
    betaCodeRequired: '内测期间，注册需要提供内测码',
    priorityAccessCode: '优先访问码',
    betaCodeHelp: '请输入 6 位访问码。',
    creatingAccount: '正在创建账户…',
    createAccount: '创建账户',
    setupWelcome: '欢迎使用 NOFX',
    setupSubtitle: '创建账号开始使用',
    setupEmail: '邮箱',
    setupEmailPlaceholder: 'you@example.com',
    setupPassword: '密码',
    setupPasswordPlaceholder: '至少 8 个字符',
    setupPasswordError: '密码至少需要 8 个字符',
    setupSubmit: '开始使用',
    setupSubmitting: '创建中...',
    setupFailed: '创建失败，请重试',
    setupSingleUser: '单用户系统 — 这是唯一的账号',
    insecureOriginTitle: '当前连接未加密。',
    insecureOriginBody:
      '你输入的密码、会话和交易所 API Key 可能被本机与服务器之间的任何设备读取。请使用 SSH 隧道并打开 http://127.0.0.1:3000，或在登录前为 NOFX 启用 HTTPS。',
    faqHelpTitle: '帮助与指南',
    faqHelpSubtitle: '{total} 条解答 · 入门 · 交易 · 安全 · 贡献',
    faqSearchPlaceholder: '搜索常见问题...',
    faqNoMatches: '没有找到与“{search}”相关的问题。',
    faqClearSearch: '清除搜索',
    faqEntry: '条',
    faqEntries: '条',
    faqCommunityPrompt: '在社区提问或提交 issue，都会由 NOFX 的开发者回复。',
    faqTelegramCommunity: 'Telegram 社区',
    setupConfigUnavailable: '无法核实系统状态，核实前不开放注册。',
    setupConfigRetry: '重试',
    faqAboutChartLabel: '图表归属与许可',
    faqAboutCreatorText: '产品创作者：TradingView',
    faqAboutApacheText: '基于 Apache License 2.0 许可：',
    faqAboutTslibText:
      '包含部分 tslib（Microsoft Corporation）代码，遵循 BSD Zero Clause License。',
    faqAboutCommunityTitle: '社区入口',
    faqAboutCommunityNote: '社区链接指向外部渠道，不代表本部署对应的源码版本。',
    faqAboutLicenseTitle: '项目许可与源码说明',
    faqAboutLicenseText:
      '项目源码遵循 AGPL-3.0（见仓库 LICENSE）。将修改版作为公开网络服务提供前，运营方须核实适用许可条款与对应源码获取方式。',
    faqAboutRiskTitle: '交易风险提示',
    faqAboutRiskText:
      '数字资产及合约交易存在本金损失风险。AI 决策与历史表现不构成收益承诺。交易前请核对仓位、保护单和未成交委托。',
    faqClearInput: '清除输入',
    leadPnL: '领先收益',
    decisionCard: {
      copyToClipboard: '复制到剪贴板',
      downloadAsFile: '下载为文件',
      copied: '{label} 已复制！',
      details: '详情',
      closeDrawer: '关闭详情',
      waitDone: '观望完成',
      executed: '已执行',
      partialFailed: '部分失败',
      failed: '执行失败',
      toolTrace: '工具取证轨迹',
      rawResponse: '原始返回',
      executionLog: '执行日志',
      harnessSummary: '循环摘要',
      copy: '复制',
      save: '保存',
    },
    dashboardStatus: {
      running: '运行中',
      stopped: '已停止',
      protMonitor: '保护监控',
      opensBlocked: '新开仓已阻断',
      reconcile: '对账',
      safeMode: '安全模式',
      updated: '更新于',
    },
    agent: {
      composer: {
        placeholder: '跟 NOFXi 聊点什么...  ⌘K',
        send: '发送',
        stop: '停止当前回复',
      },
    },
    agentChat: {
      loginToViewPositions: '登录后查看持仓',
      noOpenPositions: '暂无持仓',
      loginToViewTraders: '登录后查看交易员',
      noTradersConfigured: '尚未配置交易员',
      running: '运行中',
      stopped: '已停止',
      traders: '交易员',
      hideSidebar: '隐藏侧栏',
      showSidebar: '显示侧栏',
      shares: '股数',
      qty: '数量',
      entry: '入场价',
      hold: '持有',
    },
    copilotShell: {
      resizeHandle: '调整助手面板宽度',
      draftTargetLabel: '提问对象：{target}',
      clearTargetAria: '清除持仓目标并保留草稿',
      clearTarget: '清除目标',
      targetFallbackLabel: '原交易员',
      sideLong: '多头',
      sideShort: '空头',
      conflictTitle: '输入框已有草稿',
      conflictDesc: '保留现有草稿，或用新的预填问题替换草稿及其绑定目标。',
      keepDraft: '保留现有草稿',
      replaceDraft: '替换为新问题',
      positionStaleTitle: '原持仓已变更，草稿已保留。',
      positionMissingTitle: '原持仓已关闭或暂不可绑定，草稿已保留。',
      positionInvalidTitle: '持仓绑定信息已失效，草稿已保留。',
      rebindTarget: '重新绑定目标',
      rebindingTarget: '正在核对…',
      sendFailed: '发送失败，草稿已保留，请重试。',
    },
    workspace: {
      allOverview: '全部总览',
      quickCreateTrader: '新建交易员',
      openCopilot: '展开 NOFXi',
      closeCopilot: '收起 NOFXi',
      copilotTitle: 'NOFXi',
      copilotSubtitle: '上下文绑定的交易副驾驶',
      copilotReady: 'NOFXi 已同步当前工作台焦点。',
      copilotFocusLabel: '当前焦点',
      copilotPendingPrompt: '待发送给 NOFXi 的问题',
      copilotClearPrompt: '清除',
      copilotScopeOverview: '全部总览',
      copilotScopeTrader: '交易员',
      askNofxi: '问 NOFXi',
      askPositionPrompt:
        '帮我分析当前 {symbol} {side} 持仓的入场位、盈亏、保护单状态与风险。',
      askDecisionPrompt:
        '请解释第 #{cycle} 周期的决策理由、执行结果，以及是否有需要调整的参数。',
      askOnboardingPrompt:
        '帮我完成第一个交易员的创建：检查模型、交易所与策略配置。',
      emptyTitle: '创建你的第一个交易员',
      emptyDescription:
        '绑定模型、交易所账户与策略模板，在同一工作台查看净值、持仓与 AI 决策。',
      createFirstTrader: '创建第一个交易员',
      goToConfig: '去配置模型与交易所',
      overviewTitle: '多交易员总览',
      overviewSubtitle: '查看名下交易员的净值对比、运行告警与汇总持仓。',
      overviewAccounts: '基于 {accounts} 个账户 · {traders} 个交易员',
      overviewAccountsPartial:
        '基于 {accounts} 个有数据账户（共 {total} 个账户）· {traders} 个交易员',
      overviewSharedAccount: '共用账户',
      activePositionsCard: '当前持仓数',
      runningSummary: '{running} / {total} 运行中',
      alertingTradersCard: '运行告警',
      allHealthy: '全部正常',
      alertsAttention: '{count} 个需关注',
      equityComparison: '多交易员净值曲线对比',
      allTradersTitle: '全部交易员状态',
      aggregatedPositionsTitle: '汇总当前持仓',
      noAggregatedPositions: '当前所有交易员均无活跃持仓',
      colStatus: '状态',
      colTrader: '交易员',
      colStrategy: '策略',
      colEquity: '净值',
      colPnl: '盈亏',
      colPositions: '持仓数',
      colMargin: '保证金',
      colAlerts: '告警',
      colProtection: '保护状态',
      alertSafeMode: '安全模式',
      alertOpensBlocked: '禁开仓',
      alertCritical: '严重告警',
      alertWarning: '警告',
      alertHealthy: '正常',
      tabPositions: '当前持仓',
      tabDecisions: '最近决策',
      tabHistory: '历史仓位',
      confirmStopTitle: '确认停止运行中的交易员？',
      confirmStopMessage:
        '停止「{name}」将终止后续决策周期。已有持仓与交易所挂单不会自动平仓，且已发往交易所的在途订单无法撤回。',
      confirmStopOk: '确认停止',
      noProtectionSnapshot: '未采集',
      copilotPreferences: '长期偏好',
      copilotClearChat: '清空对话',
      copilotEmptyTitle: '围绕当前工作台向 NOFXi 提问',
      copilotEmptyDesc:
        '自动读取当前焦点，排查持仓、保护与决策问题，所有写操作均先生成确认卡片。',
      copilotDetachFocus: '解除焦点绑定',
      copilotFocusDetached: '全局视角（未绑定焦点）',
      copilotRestoreFocus: '恢复焦点',
      copilotStopped: '已中止当前回复。',
      copilotNoResponse: '未收到回复。',
      copilotClosePreferences: '关闭偏好面板',
      copilotNoUsableModel: '未配置可用模型',
      copilotModelsLoading: '正在加载模型...',
      copilotModelsLoadFailed: '模型列表加载失败',
      copilotModelLockHint:
        '未配置可用模型，NOFXi 已锁定。请先启用一个带有效凭证的模型。',
      copilotModelUnavailableHint:
        '后端拒绝了当前选中的模型，请重新检查列表或配置其他模型。',
      copilotModelsErrorHint: '模型列表加载失败，暂时无法发起对话。',
      copilotGoConfigureModels: '去配置模型',
      copilotRecheckModels: '重新检查',
      copilotRetry: '重试',
      copilotClearFailed: '清空对话失败：{message}',
      copilotReconnecting: '正在重连任务事件流...',
      copilotInterrupted: '回复在完成前中断。',
      copilotTaskFailed: '任务失败：{reason}',
      copilotCancelPending: '已请求停止，等待服务端确认...',
      copilotCancelOffline: '当前网络不可达，停止请求尚未收到服务端确认。',
      copilotReasonDeadline: '任务已超过 10 分钟期限。',
      copilotReasonRetentionAge: '单任务事件保留已超过 24 小时。',
      copilotReasonRetentionBytes: '单任务事件保留已超过 16 MiB。',
      copilotReasonStreamIncomplete: '事件流在收到终态前断开。',
      copilotReasonAcceptanceUnknown: '上游受理状态未知，未自动重发。',
      copilotModelList: '可用模型',
      quickPromptAnalyzeLabel: '分析当前局势',
      quickPromptAnalyzePrompt:
        '结合当前交易员的状态、持仓与最新决策，分析当前局势并给出建议。',
      quickPromptWhyNoOrderLabel: '为什么最近没开单',
      quickPromptWhyNoOrderPrompt:
        '检查当前交易员最近决策日志、保护门禁与交易记忆，分析为什么最近没有开单。',
      quickPromptProtectionLabel: '检查持仓与保护',
      quickPromptProtectionPrompt:
        '检查当前交易员的持仓、有效保护快照与保护监控状态，确认止盈止损是否完整。',
      quickPromptTuneStrategyLabel: '调整策略/风控',
      quickPromptTuneStrategyPrompt:
        '结合当前策略配置与近期表现，提出可调整的风控或策略参数建议。',
      quickPromptCompareLabel: '对比交易员表现',
      quickPromptComparePrompt:
        '汇总并对比名下所有交易员的净值、盈亏、运行状态与策略表现。',
      quickPromptAlertsLabel: '检查全部告警',
      quickPromptAlertsPrompt:
        '检查所有交易员的安全模式、禁开仓原因与保护监控告警，列出优先处理项。',
      quickPromptExposureLabel: '汇总敞口与风控',
      quickPromptExposurePrompt:
        '汇总当前所有活跃持仓的敞口分布、杠杆与止盈止损保护覆盖情况。',
      quickPromptOptimizeLabel: '优化当前配置',
      quickPromptOptimizePrompt:
        '检查现有模型、交易所、策略与交易员配置，指出可优化项或风险点。',
      quickPromptOnboardSetupLabel: '创建首个交易员',
      quickPromptOnboardSetupPrompt:
        '帮我配置第一个交易员：选择合适的交易所、AI 模型和策略。',
      quickPromptOnboardConfigLabel: '检查交易所与模型',
      quickPromptOnboardConfigPrompt:
        '检查当前已配置的交易所账户和 AI 模型是否可用，指出还缺哪一项。',
      quickPromptOnboardStrategyLabel: '推荐入门策略',
      quickPromptOnboardStrategyPrompt:
        '查看当前可用策略，推荐一个适合新手起步的策略并说明关键风控参数。',
      toolTraceRunning: '正在取证（{count} 步）...',
      toolTraceDone: '已取证 {count} 步',
      toolTraceOneDone: '已取证 1 步',
      toolTraceToggle: '展开或收起取证步骤',
      proposalV2: {
        notRecorded: '未记录',
        unknownField: '配置项',
        unknownWarning: '确认前请核对本卡的风险与影响提示。',
        unknownError: '本次操作未完成，未确认生效。请核对当前状态后再重试。',
        statusUnknown: '状态未知',
        resentLabel: '是否重发',
        remainingSuffixLabel: '剩余数量',
        reasonPrefixLabel: '原因',
        orderIdsLabel: '订单',
        titles: {
          strategyCreate: '确认创建策略「{name}」',
          strategyUpdate: '确认修改策略「{name}」',
          strategyDelete: '确认删除策略「{name}」',
          traderCreate: '确认创建交易员「{name}」（默认停止）',
          traderUpdate: '确认修改交易员「{name}」',
          traderStart: '确认启动交易员「{name}」',
          traderStop: '确认停止交易员「{name}」',
          traderDelete: '确认删除交易员「{name}」',
          tradeExecute: '确认交易 {name}',
          tradeExecuteLarge: '确认大额交易 {name}',
          generic: '确认操作「{name}」',
        },
        confirmed: {
          strategyCreate: '策略已创建。',
          strategyUpdate: '策略已更新。',
          strategyDelete: '策略已删除。',
          traderCreate: '交易员已创建，默认保持停止。',
          traderUpdate: '交易员配置已更新。',
          traderStart: '交易员已启动。',
          traderStop: '交易员已停止。',
          traderDelete: '交易员已删除。',
          tradeExecute: '交易已提交。',
          generic: '操作已生效。',
        },
        diffFields: {
          manual: {
            account: '交易账户',
            action: '动作',
            symbol: '合约',
            position_side: '持仓方向',
            position_quantity: '原仓数量',
            revision: '持仓修订',
            quantity: '数量',
            notional: '预估名义金额',
            leverage: '杠杆',
            equity: '账户权益',
            risk_source: '风控口径',
            stop_loss: '止损价',
            take_profit: '止盈价',
            target_price: '目标触发价',
            observed_take_profit_price: '已观测止盈价',
            observed_take_profit_quantity: '已观测止盈覆盖量',
            observed_stop_loss_price: '已观测止损价',
            environment: '交易环境',
            protection_impact: '保护单替换影响',
            trailing_offset_pct: '追踪回调比例',
            trailing_activation_price: '追踪激活价',
            max_loss_at_stop: '止损最大亏损',
            est_liq_price: '估算强平价',
            strategy_version: '策略版本',
            is_running: '运行状态',
            desired_state: '运行状态',
            config: '策略配置',
            trader: '交易员',
            strategy: '策略',
            name: '名称',
            initial_balance: '初始余额',
            is_cross_margin: '保证金模式',
            scan_interval_minutes: '扫描间隔',
            ai_model_id: '绑定模型',
            exchange_id: '绑定交易所',
            strategy_id: '绑定策略',
            description: '描述',
            strategy_type: '策略类型',
          },
          strategy: {
            name: '策略名称',
            description: '策略描述',
            strategy_type: '策略类型',
            'risk_control.btc_eth_max_leverage': 'BTC/ETH 最大杠杆',
            'risk_control.altcoin_max_leverage': '山寨币最大杠杆',
            'risk_control.position_percent': '单仓占比(%)',
            'risk_control.max_positions': '最大持仓数',
            'risk_control.min_risk_reward_ratio': '最小盈亏比',
            'risk_control.max_margin_usage': '最大保证金使用率',
            'risk_control.min_confidence': '最低置信度',
            'coin_source.static_coins': '交易币种',
            'coin_source.excluded_coins': '排除币种',
            'indicators.klines.primary_timeframe': '主周期',
            'indicators.klines.primary_count': '主周期 K 线数量',
            'indicators.klines.selected_timeframes': '多周期列表',
            custom_prompt: '自定义提示词',
            symbol: '交易币种',
            grid_count: '网格数量',
            total_investment: '总投入金额',
            leverage: '杠杆倍数',
            upper_price: '网格上限',
            lower_price: '网格下限',
            stop_loss_pct: '止损比例(%)',
            max_drawdown_pct: '最大回撤(%)',
          },
        },
        diffValues: {
          stopped: '已停止',
          running: '运行中',
          testnet: '模拟/测试网',
          live: '实盘',
          cross: '全仓',
          isolated: '逐仓',
          ai_trading: 'AI 自主交易',
          grid_trading: '网格交易',
          modified: '已修改配置项',
          long: '做多',
          short: '做空',
          true: '是',
          false: '否',
          deleted: '已删除',
          default: '默认风控与硬限额',
          running_trader: '运行中交易员风控',
          cancel_all_partial_and_replace_full: '先撤部分保护单再按全仓替换',
          open_long: '开多',
          open_short: '开空',
          close_long: '平多',
          close_short: '平空',
          close_all: '全部平仓',
          close_long_partial: '部分平多',
          close_short_partial: '部分平空',
          update_stop_loss: '调整止损',
          update_take_profit: '调整止盈',
          set_trailing_stop: '设置追踪止损',
          cancel_trailing_stop: '取消追踪止损',
        },
        warnings: {
          account_occupied_running:
            '交易员「{name}」正在占用该交易所账户，同一账户只能运行一名交易员。',
          account_occupied_opaque:
            '该交易所账户当前已被占用，同一账户只能运行一名交易员；占用期间确认启动会被拒绝且不会停止占用方。',
          account_start_card_mutex:
            '同一账户已有「{other}」的待确认启动卡，同一账户只能运行一名交易员；这些同账户启动卡互斥，只能确认其一。',
          initial_balance_reset:
            '换绑交易所将重置初始余额，并按新账户重新计算。',
          strategy_shared_scope:
            '该策略被 {count} 个交易员共用，全部修改会同步影响所有绑定交易员。',
          strategy_running_version_hold:
            '交易员「{name}」正在运行，本次保存不影响当前运行版本，将在下次主动启动时生效。',
          trader_running_reload: '交易员「{name}」正在运行，确认后将重载配置。',
          large_order_review:
            '已触发大额复核（预估名义 {notional} USDT），需明确选择大额确认。',
          manual_protection_tag:
            '受保护手动开仓使用订单备注 {tag}，成交后核对止损止盈。',
          protection_replace_full:
            '已有部分保护单将先撤销，再按全仓数量放置替换保护单。',
          strategy_clamp_field: '{field}已从 {before} 夹紧调整为 {after}。',
          token_budget_notice:
            '预估 prompt 输入加上输出预算超过绑定模型上下文上限。',
          token_budget_notice_observed:
            '最近实测 prompt 输入加上输出预算超过绑定模型上下文上限。',
          in_flight_order_stop:
            '已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。',
          positions_protection_retained:
            '保留持仓与保护单（止损/止盈保护单不会被撤销）。',
          grid_cancel_scope:
            '网格撤单范围：只撤本人增险单（本网格未成交增险单共 {count} 笔），不撤人工单、他人挂单或保护单。',
          emergency_action_notice: '已授权应急动作仍可能按保护规则执行。',
          cancel_confirmation_noop: '取消本次确认不会改变状态，零撤单。',
          create_does_not_start:
            '交易员创建后默认保持停止，不会自动启动；启动需要另行确认。',
          trader_update_start_blocked:
            '配置已更新，但未通过启动门禁，交易员已保持停止状态。',
          irreversible_delete_trader:
            '删除交易员不可撤销，配置与运行记录将不再显示。',
          irreversible_delete_strategy:
            '删除策略模板不可恢复，请确认不再需要该模板。',
        },
        options: {
          labels: {
            confirm: '确认执行',
            confirm_large: '确认大额执行',
            apply_shared: '全部修改（影响 {count} 个交易员）',
            fork_for_trader: '复制独立策略仅改「{name}」',
            fork_for_trader_generic: '复制独立策略',
            cancel: '取消',
            generic: '操作',
          },
          descriptions: {
            confirm: '按本卡所示参数执行一次。',
            confirm_large: '已触发大额复核，确认后按所示大额计划提交一次。',
            apply_shared:
              '更新共用策略本身，会同步影响全部 {count} 个绑定交易员。',
            fork_for_trader:
              '复制一份独立策略并只切绑目标交易员，其他交易员不变。',
            cancel: '取消本次确认，不执行修改，零撤单。',
          },
        },
        stages: {
          prepared: '已准备未发送',
          dispatching: '正在提交交易所',
          not_sent: '未发出',
          pending_verification: '结果待核（未重发）',
          close_incomplete: '已受理未平完',
          protection_unverified: '保护待核',
          protection_unprotected: '保护不足',
          sent: '已提交',
          confirmed: '已成交',
          committed: '已生效',
          saved: '已保存',
          created: '已创建',
          forked: '已复制独立策略',
          running: '运行中',
          failed: '失败',
          cancelled: '已取消',
          expired: '已过期',
          superseded: '已失效',
          pending: '待确认',
          executing: '执行中',
          delivery_unconfirmed: '投递未确认',
          rejected: '已拒绝',
          not_needed_no_position: '无需应急处理（无持仓）',
          succeeded: '已完成',
          severe: '需立即处理',
          unknown: '未记录阶段',
        },
        reasons: {
          ACCOUNT_BUSY:
            '该交易所账户当前已被占用，同一账户只能运行一名交易员，本次未启动新交易员。',
          delivery_unconfirmed:
            '卡片投递未确认，本次操作未生效，请重新发起新卡。',
          HANDOVER_REQUIRED:
            '该交易所账户当前存在持仓，需要先前往 Web 工作台确认持仓交接后才能启动；本次启动未生效。',
          ACCOUNT_HANDOFF_REQUIRED:
            '该交易所账户当前归属另一个运行环境，需先在原环境停止并完成显式交接后再启动；本次启动未生效。',
          ACCOUNT_IDENTITY_UNVERIFIED:
            '暂时无法通过交易所确认账户真实身份，未授予自主运行资格；请检查密钥权限后重试。',
          ACCOUNT_IDENTITY_UNSUPPORTED:
            '该交易所适配器暂不支持核验真实账户身份，无法授予自主运行资格。',
          ACCOUNT_LOCK_UNAVAILABLE:
            '账户运行锁目录暂不可用，为避免同一账户被重复运行已拒绝启动；请稍后重试。',
          ACCOUNT_STATE_UNAVAILABLE:
            '暂时无法核对账户持仓与状态，未授予自主运行资格；请稍后重试。',
          PROPOSAL_ALREADY_RESOLVED: '该提案已处理或正在处理中，不能重复操作。',
          PROPOSAL_EXPIRED: '该提案已过期，请重新发起。',
          PROPOSAL_STALE:
            '提案绑定的对象、版本或会话已变化，请核对最新卡片后重新授权。',
          PROPOSAL_INVALID_OPTION: '确认选项无效或不在原卡可选项内。',
          PROPOSAL_VALIDATION_FAILED:
            '请求参数不合法或包含该操作不接受的字段。',
          PROPOSAL_NOT_FOUND: '未找到该提案或无权在当前渠道访问，请重新发起。',
          PROPOSAL_FORBIDDEN: '当前账号无权执行该提案。',
          PROPOSAL_TARGET_REQUIRED:
            '请通过具体原卡上的确认或取消按钮操作，不支持单独文字确认。',
          POSITION_REF_STALE:
            '目标持仓已变化（版本已更新），请重新绑定最新仓位后再提交。',
          PROPOSAL_EXECUTION_FAILED:
            '操作执行失败，本次操作未生效。请核对当前状态后再重试。',
          PROPOSAL_INTERNAL_ERROR:
            '处理提案时出现内部错误，本次操作未确认生效。',
          SESSION_EXPIRED: '会话代已过期或已变化，请刷新会话后再重试。',
          SESSION_VERSION_REQUIRED: '缺少或非法的会话版本，请刷新会话后重试。',
          TASK_NOT_FOUND: '未找到该任务或无权访问。',
          INVALID_CURSOR: '事件游标已失效，请按最新会话状态重新同步。',
          EVENT_RETENTION_BYTES:
            '事件超出保留大小上限，请从最新任务快照重新同步。',
          AGENT_TASK_FAILED: '助手任务在完成前失败。',
          MODEL_NOT_CONFIGURED:
            '未配置可用的 AI 模型，请先启用一个带有效凭证的模型。',
          MODEL_UNAVAILABLE:
            '当前选中的 AI 模型不可用，请检查模型列表或配置其他模型。',
          CREDENTIAL_INPUT: '输入包含凭证样式内容，为保障安全已拒绝提交。',
          MIGRATION_INCOMPLETE: '数据库升级尚未完成，请稍后重试。',
          INVALID_PROPOSAL_STATUS:
            '服务端返回了无效的提案状态，请刷新会话核对。',
          REQUEST_CONFLICT:
            '该请求与正在进行的操作冲突，请核对当前状态后再重试。',
          PROPOSAL_INVALID: '提案参数无效，请重新发起。',
          INVALID_TASK_REQUEST: '请求格式不正确，请检查后重试。',
        },
        busy: {
          withPositionsNamed:
            '该交易所账户当前由「{name}」自主运行且账户存在持仓需交接核对，同一账户只能运行一名交易员；本次启动未生效。',
          named:
            '该交易所账户当前由「{name}」占用，同一账户同时只能运行一名交易员；本次启动未生效，未停止任何占用方。',
          generic:
            '该交易所账户当前被其他占用方使用，同一账户只能运行一名交易员；本次启动未生效，未停止任何占用方。',
        },
        reasonKeys: {
          model_disabled:
            '绑定的 AI 模型当前已停用，启动未生效；请先启用模型后重新发起启动。',
          exchange_disabled:
            '绑定的交易所配置不存在或未启用，启动未生效；请检查交易所配置。',
          token_over_limit:
            '启动预检超出模型上下文容量限制，本次启动未生效；请检查策略提示词或模型配置。',
          not_sent: '提交前校验未通过，交易未发送。',
          loss_at_stop_cap: '交易执行失败。',
          trade_failed: '交易执行失败。',
          trade_cancelled: '交易在执行前已取消，未发送新订单。',
          start_failed:
            '启动交易员失败，本次启动未生效。请检查模型、账户配置与后端运行状态后重试。',
          handover_required:
            '该交易所账户当前存在持仓，需要先前往 Web 工作台确认持仓交接后才能启动；本次启动未生效。',
          account_handoff_required:
            '该交易所账户当前归属另一个运行环境，需先在原环境停止并完成显式交接后再启动；本次启动未生效。',
          identity_unverified:
            '暂时无法通过交易所确认账户真实身份，未授予自主运行资格；请检查密钥权限后重试。',
          identity_unsupported:
            '该交易所适配器暂不支持核验真实账户身份，无法授予自主运行资格。',
          lock_unavailable:
            '账户运行锁目录暂不可用，为避免同一账户被重复运行已拒绝启动；请稍后重试。',
          state_unavailable:
            '暂时无法核对账户持仓与状态，未授予自主运行资格；请稍后重试。',
        },
        tradeStages: {
          sent: '交易已通过确定性执行边界提交一次。',
          confirmed: '交易已通过确定性执行边界提交一次。',
          pending_verification:
            '交易结果待核：已先查证真实委托与持仓，未盲目重发或误平。',
          close_incomplete: '平仓单已受理但未完全平仓；系统未自动重发。',
          protection_unverified:
            '开仓单已受理，但随单保护未能核实；需要人工跟进。',
          protection_unprotected:
            '保护修改后仓位保护不足；结果已如实反馈，需要立即处理。',
          not_sent: '提交前校验未通过，交易未发送。',
          failed: '交易执行失败。',
          cancelled: '交易在执行前已取消，未发出新委托。',
          rejected: '交易被提交前校验拒绝，未发出委托。',
          processing: '交易仍在处理中。',
        },
        toolKinds: {
          preferences: '长期偏好',
          preferences_write: '更新偏好',
          backend_logs: '后台运行日志',
          workspace_summary: '工作台总览',
          trader_evidence: '交易员运行记录',
          protection_status: '保护监控状态',
          trader_memory: '跨周期交易记忆',
          decisions: 'AI 决策记录',
          exchange_query: '交易所配置',
          exchange_write: '更新交易所配置',
          model_query: '模型配置',
          model_write: '更新模型配置',
          strategy_query: '策略列表',
          strategy_write: '策略变更',
          trader_write: '交易员管理',
          stock_search: '标的搜索',
          trade_execute: '交易执行检查',
          trade_draft: '交易计划草稿',
          trade_analysis: '交易机会分析',
          order_book_flow: '盘口与成交微结构',
          trade_simulation: '下单计划模拟',
          market_reference: '市场参考',
          market_intelligence: '市场情报',
          watchpoints_write: '更新观察点位',
          watchlist_write: '更新关注列表',
          positions: '当前持仓',
          balance: '账户余额',
          market_price: '实时价格',
          market_snapshot: '市场快照',
          kline: 'K 线数据',
          trade_history: '成交历史',
          candidate_coins: '候选标的池',
          watchlist: '关注列表',
          other: '其他工具',
        },
        toolTraceWithFailures: '已取证 {count} 步（{failed} 项失败）',
        toolTraceFailedCount: '{count} 项失败',
        toolTraceUnknownCount: '{count} 项未确认',
        toolTraceSummary: '共 {count} 项取证',
      },
      proposalStatusPending: '待确认',
      proposalStatusConfirmed: '已执行',
      proposalStatusCancelled: '已取消',
      proposalStatusExpired: '已过期',
      proposalStatusResolved: '已处理',
      proposalDiffTitle: '变更明细',
      proposalAffectedTraders: '受影响交易员',
      proposalExpiresAt: '有效期至 {time}',
      proposalForkTargetLabel: '选择要独立复制的目标交易员',
      proposalForkTargetPlaceholder: '选择交易员',
      proposalSubmitting: '执行中...',
      proposalExpiredError: '该确认提案已过期，请重新向 NOFXi 发起修改请求。',
      proposalAlreadyResolvedError: '该确认提案已处理，无需重复操作。',
      proposalStaleError: '该提案内容已变化，请查看刷新后的卡片并重新确认。',
      proposalForbiddenError: '无权操作该确认提案。',
      proposalNotFoundError: '未找到该确认提案或已过期。',
      proposalConfirmedFallback: '操作已生效。',
      proposalCancelledFallback: '已取消该操作。',
      proposalEmptyBefore: '无',
      positions: {
        modalTitle: '启动前持仓交接确认',
        modalSubtitle:
          '启动「{trader}」前，请核对全部持仓、保护状态、未决委托与账户风险。',
        runningWarning:
          '该交易员当前正在运行；通过启动确认接口执行补保护会重新加载并可能重启当前运行批次。',
        strategyVersion: '待用策略',
        contextId: '快照',
        expiresAt: '有效期至 {time}',
        secondsLeft: '剩余 {seconds} 秒',
        expiredBanner: '启动快照已过期，请重新拉取后再确认。',
        refreshContext: '重新拉取快照',
        refreshingContext: '正在刷新...',
        riskSummary: '账户风险汇总',
        exposureKnown: '敞口可界定',
        exposureUnknown: '敞口未知',
        exposureUnknownReason: '最坏敞口无法界定，全账户禁止新增风险。',
        addRiskAllowed: '允许新增风险',
        addRiskBlocked: '禁止新增风险',
        positionNotional: '持仓名义额',
        pendingNotional: '未决最坏敞口',
        totalNotional: '总名义额',
        bySymbol: '分品种',
        allPositionsTitle: '全部持仓（{count}）',
        originSelf: '本交易员持有',
        originPredecessor: '前任交易员（{id}）',
        originExternal: '外部 / 人工',
        originUnknown: '来源未知',
        markPrice: '标记价',
        entryPrice: '入场价',
        quantity: '数量',
        protectionLabel: '保护状态',
        protectionReadable: '可读',
        protectionUnreadable: '不可读',
        protectionCovered: '止损覆盖整仓',
        protectionUncovered: '止损覆盖不足',
        pendingOrdersLabel: '未决委托（{count}）',
        noPendingOrders: '无',
        conflictPending: '未决委托冲突',
        reduceOnly: '只减仓',
        worstCase: '最坏敞口',
        permissionsLabel: '权限',
        permVisible: '可见',
        permManage: '可管理',
        permManageBlocked: '不可管理',
        permAddRisk: '可增险',
        permAddRiskBlocked: '不可增险',
        restrictionNone: '无限制',
        restrictionManualOnly: '仅人工（永久）',
        restrictionNoTouchActive: '限时禁动（至 {time}）',
        restrictionNoTouchExpired: '限时禁动已到期（{time}）',
        restrictionKeepHint:
          '未显式改为永久仅人工时，将继续保留限时禁动及其到期时间。',
        pendingChoiceLabel: '待处理：请选择该仓位的处理方式',
        choiceKeepRestriction: '保持限时禁动（至 {time}）',
        choiceTakeOver: '接管',
        choiceManualOnly: '仅人工（永久）',
        choiceAddProtection: '补保护并接管',
        choiceClose: '确认平仓',
        stopLossInputLabel: '止损价格',
        stopLossPlaceholder: '请输入大于 0 的止损价格',
        stopLossRequired: '请先填写大于 0 的止损价格。',
        confirmStart: '确认并启动',
        submitting: '提交中...',
        cancel: '取消',
        stateChangedTitle: '状态已变化，请重新核对最新快照',
        driftExpired: '60 秒启动快照已过期。',
        driftPositions: '持仓已发生变化。',
        driftProtection: '保护单状态已发生变化。',
        driftPendingOrders: '未决委托已发生变化。',
        driftRestriction: '持仓人工限制已发生变化。',
        driftVersion: '待用策略版本已发生变化。',
        driftAccount: '绑定的交易所账户已发生变化。',
        driftScope: '交接范围已发生变化。',
        driftRevision: '持仓生命周期修订号已发生变化。',
        driftGeneric: '账户状态已漂移，已放弃旧快照。',
        refreshFailed: '重新拉取启动快照失败，请重试后再确认。',
        outcomeTakenOver: '已接管：{count}',
        outcomeManualOnly: '已设为仅人工：{count}',
        outcomeKeptNoTouch: '已保留限时禁动：{count}',
        outcomeUnattributed: '保留未归属（标记价缺失或过期）：{count}',
        outcomeProtectionIssues: '补保护结果：{details}',
        outcomeCloseIssues: '平仓结果：{details}',
        badgeManualOnly: '仅人工',
        badgeNoTouch: '禁动至 {time}',
        badgeNoTouchExpired: '禁动已到期',
        badgeNoAddRisk: '不可增险',
        badgePendingConflict: '未决冲突（{count}）',
        badgeExposureUnknown: '敞口未知',
        badgePendingProtection: '待补止损',
        actionAddProtection: '补止损并接管',
        moreActions: '更多操作',
        actionManualOnly: '仅人工',
        actionNoTouch: '限时禁动',
        actionLiftRestriction: '解除限制',
        confirmManualOnlyTitle: '确认转为永久仅人工？',
        confirmManualOnlyMessage:
          '{symbol} {side} 将在换人与重连后保持仅人工，停止自动管理，必要保护单仍会保留。',
        confirmLiftTitle: '确认解除持仓限制？',
        confirmLiftMessage:
          '解除 {symbol} {side} 的限制会重读当前生命周期并递增修订号，旧计划不会复活。',
        noTouchDialogTitle: '设置 {symbol} {side} 限时禁动',
        noTouchDialogDesc:
          '在截止时间前或手动解除前冻结自动动作，不会把该仓改为永久仅人工。',
        noTouchPreset30m: '30 分钟',
        noTouchPreset1h: '1 小时（默认）',
        noTouchPreset4h: '4 小时',
        noTouchCustomLabel: '自定义分钟数',
        noTouchCustomPlaceholder: '1–10080',
        noTouchInvalidMinutes: '请输入 1 到 10080 之间的分钟数。',
        noTouchConfirm: '确认设置禁动',
        managementUpdated: '持仓管理状态已更新。',
        managementStateChanged:
          '持仓状态已变化（{reason}），已刷新最新数据，请核对后重试。',
        managementUnavailable: '暂无生命周期信息。',
        confirmOk: '确认',
        coverage: {
          slFull: '止损足额',
          tpFull: '止盈足额',
          slShort: '止损覆盖不足 {covered} / {qty} {unit}',
          tpShort: '止盈覆盖不足 {covered} / {qty} {unit}',
          slShortAlert: '止损覆盖不足',
          tpShortAlert: '止盈覆盖不足',
          slMissing: '待补止损',
          tpMissing: '止盈缺失',
          slMissingAlert: '止损缺失',
          slWrongSide: '止损触发价方向错误',
          tpWrongSide: '止盈触发价方向错误',
          slUnreadable: '止损不可读',
          tpUnreadable: '止盈不可读',
          partialSlPrice: '部分止损价 {price}',
          partialTpPrice: '部分止盈价 {price}',
          partialPriceUnknown: '部分保护价未采集',
          remainingQty: '剩余 {qty} {unit}',
        },
      },
      keeper: {
        runtimeAbnormal: '运行异常',
        keeperActive: '守护中',
        keeperInterrupted: '守护中断',
        keeperUnknown: '守护状态未知',
        monitorDegraded: '监控降级',
        monitorPushDisconnected: '监控推送断开',
        monitorStatusUnknown: '保护状态未知',
        readFailed: '保护读取失败',
        positionSnapshotUnknown: '持仓快照状态未知',
        positionCountNonzero: '持仓未平 {count}',
        positionCountNonzeroGeneric: '持仓未平',
        pendingIntents: '未决委托 {count}',
        pendingIntentsGeneric: '未决委托',
        pendingStopOps: '未完成停止操作 {count}',
        pendingStopOpsGeneric: '未完成停止操作',
        activeProtectionReplacements: '保护替换未决 {count}',
        activeProtectionReplacementsGeneric: '保护替换未决',
        notCaptured: '保护尚未采集',
        riskToReview: '待核风险',
      },
      overview: {
        cutoffMeta: '区间 {hours} · 截止 {to} · 修订 #{revision}',
        windowAll: '全部',
        windowHours: '{hours} 小时',
        windowDays: '{days} 天',
        accountOne: '账户',
        accountOther: '账户',
        traderOne: '交易员',
        traderOther: '交易员',
        accountsFull: '基于 {accounts} 个账户与 {traders} 个交易员',
        accountsPartial:
          '基于 {accounts} 个有数据账户（覆盖 {coverage}）· {traders} 个交易员',
        accountsColdStart:
          '基于 {total} 个绑定账户（暂无快照）· 覆盖 {coverage} · {traders} 个交易员',
        accountsUnverified: '{count} 个身份待核',
        sharedAccountBadge: '共用账户',
        periodPnlCard: '区间交易员净盈亏',
        periodPnlIncomplete: '不完整',
        periodPnlPendingReview: '待复核',
        periodPnlUnknown: '未知',
        knownSubtotal: '已证小计 {value}',
        unattributedNote: '已知未归属 {value}',
        manualOnlyNote: '仅人工 {value}',
        manualIndependentNote: '独立人工 {value}',
        actualPositionsCard: '实际持仓数',
        positionsBreakdown: '托管 {managed} · 人工 {manual} · 待定 {pending}',
        needsAttentionCard: '需关注',
        needsAttentionCount: '{count} 人需关注',
        noReminders: '无提醒',
        unmonitored: '未监测',
        statusUnknown: '状态未知',
        colTraderAccount: '交易员与账户',
        colRuntimeStatus: '运行状态',
        colNetContribution: '区间净贡献',
        colRiskReminders: '风控提醒',
        colManagement: '管理关系',
        statusRunning: '运行中',
        statusRecovering: '恢复中',
        statusRestricted: '受限',
        statusFailed: '异常失败',
        statusStopped: '已停止',
        restrictedImpact: '受限影响：{impact}',
        riskSafeMode: '安全模式',
        riskOpensBlocked: '禁开仓',
        riskCritical: '保护严重告警',
        riskWarning: '保护警告',
        contributionUnknown: '金额未知',
        contributionIncomplete: '不完整',
        contributionPending: '待核',
        mgmtTrader: '交易员托管',
        mgmtManual: '人工仓',
        mgmtPending: '待定',
        recoveryTitle: '受限恢复与运行冲突处理',
        recoverySubtitle:
          '在您明确选择保留一个运行者或停止全部候选前，系统保持零自主写入。',
        recoveryPausedBadge: '自主写入已暂停',
        recoveryConflictMultiple: '检测到多个运行标志冲突',
        recoveryConflictLegacy: '旧标志与停止证据冲突',
        recoveryConflictVersion: '运行策略版本待核',
        recoveryVersionGuidance:
          '此类版本待核冲突无法通过此处保留或停止候选解决。请在重启前先核验已部署的策略版本与交易员审计记录。',
        recoveryVersionLabel: '运行策略 v{version}',
        recoveryDesiredLabel: '意愿：{state}',
        recoveryKeepOption: '保留「{name}」并停止其余',
        recoveryStopAllOption: '停止全部候选',
        recoveryConfirmKeep: '确认保留并停止其余',
        recoveryConfirmStopAll: '确认停止全部候选',
        recoverySubmitting: '提交中...',
        recoverySelectedNone:
          '请先明确选择要保留的运行者，或选择停止全部候选。',
        recoveryResolved: '已提交处理选择。',
        recoveryRestrictedActions: '受限动作：{actions}',
      },
      summary: {
        loadFailed: '贡献图表加载失败',
        retry: '重试',
        incomplete: '证据不完整',
        unknown: '未知',
        returnRate: '收益率 {value}%',
        gapCountOne: '{count} 个缺口',
        gapCount: '{count} 个缺口',
      },
      chart: {
        restoreAll: '恢复全显',
        hideAll: '全部隐藏',
        allHiddenTitle: '当前已隐藏全部曲线',
        allHiddenHint: '顶部汇总与表格数据不受影响。',
        searchPlaceholder: '搜索交易员名称或 ID…',
        noSearchMatch: '没有匹配的交易员',
        pickerLabel: '选择曲线',
        noData: '暂无数据',
        noDataInWindow: '所选区间内暂无贡献记录',
        noDataUnknown: '所选区间内金额未知',
        actualRange: '实际范围：{start} — {end}',
        unitUsdt: '区间累计净盈亏 (USDT)',
        segmentSplitNote: '断档或换账户处分段显示，缺口不填零、不连线。',
        sharedAccount: '共用',
      },
    },
    'traders.stop': {
      confirmTitle: '确认停止「{name}」',
      confirmSubtitle: '确认前请核对以下影响；取消不会发起停止或撤单请求。',
      contextLoadFailed: '暂时无法读取实时停止前详情，仍按标准安全边界执行。',
      inFlightLabel: '在途订单',
      inFlightBody: '若已有请求送达交易所，停止无法撤回，仍可能成交。',
      emergencyLabel: '已授权应急动作',
      emergencyNone: '当前未列出额外已授权的应急动作。',
      gridLabel: '网格挂单撤销范围',
      gridGenericBody:
        '若为网格交易员，停止只撤销该网格本人未成交的增险挂单，不会撤销人工挂单、其他交易员挂单或已有持仓保护单。',
      gridCountBody:
        '将仅尝试撤销属于该网格本人的 {count} 笔未成交增险挂单；人工挂单、其他交易员挂单及保护单均保留。',
      gridZeroBody: '当前无可撤销的该网格本人未成交增险挂单。',
      gridAnalysisOnly: '当前网格撤单范围仅可读分析，待核挂单需继续确认。',
      positionsLabel: '持仓与保护',
      positionsBody:
        '不会自动平仓；已有持仓与保护单保持原状，对账与保护监控继续保留。',
      cancelChangesNothing:
        '取消操作不会改变运行状态，也不会发送停止或撤单请求。',
      confirmOk: '确认停止',
      cancelBtn: '取消',
      submitting: '正在停止…',
      resultStoppedFallback:
        '已停止。若已有请求送达交易所，无法撤回，仍可能成交。',
      resultAlreadyStopped: '当前已处于停止状态。',
      resultUnconfirmed:
        '停止尚未确证（操作 {opId}）。本实例已禁止新增风险，核对完成前请勿视为已停止。',
      resultSevere:
        '停止未生效（操作 {opId}）。未能写入停止意愿或标记，本实例已禁止新增风险。',
      resultFailed: '停止失败：{reason}',
      resultDecisionsStoppedWithCancelPending:
        '已停止新增决策，但仍有 {pending} 笔网格撤单未决{failedPart}（操作 {opId}），正在回查更新。',
      resultDecisionsStoppedWithCancelFailed:
        '已停止新增决策，但有 {failed} 笔网格撤单失败（操作 {opId}），请核查交易所状态。',
      resultCancelFailedPart: '、{failed} 笔失败',
      resultCancelSummary:
        '网格撤单结果：已撤 {cancelled} 笔，竞态成交 {filled} 笔。',
      pendingBannerTitle: '停止操作待核查',
      pendingBannerRefresh: '立即回查',
      pendingBannerDismiss: '收起',
      pendingBannerOp: '操作 ID：{opId}',
    },
    'workspace.proposal': {
      riskLabel: '风险级别',
      riskLow: '低',
      riskMedium: '中',
      riskHigh: '高',
      reliabilityLabel: '数据依据',
      statusExecuting: '执行中',
      statusSuperseded: '已失效',
      statusFailed: '失败',
      statusInvalidated: '已作废',
      executingFallback: '该操作正在执行中，请等待结果返回后再试。',
      supersededFallback: '该提案已被新内容替代，请重新向 NOFXi 发起确认。',
      failedFallback: '执行失败，请重新向 NOFXi 发起请求。',
      invalidatedFallback: '会话已清空，该待确认提案已作废不可执行。',
      alreadyProcessedBadge: '已返回原结果',
      invalidOptionError:
        '所选选项对该提案无效（{reason}），请重新向 NOFXi 发起提案。',
      reproposeHint: '如需继续，请重新向 NOFXi 发起以生成新确认卡。',
      largeOrderBadge: '大额复核',
      boundTargetLabel: '绑定对象：{target}',
      resultTitle: '执行结果',
      resultOperationId: '操作 ID',
      resultStage: '阶段',
      resultOrderId: '委托 ID',
      resultProtection: '保护状态',
      resultVerification: '回查核验',
      resultRemaining: '剩余数量',
      resultEmergencyClose: '应急平仓',
      resultCheckNow: '立即回查',
      resultPolling: '正在按操作 ID 回查最新撤单状态…',
      resultYes: '是',
      resultNo: '否',
      accountClarificationTitle: '请选择交易账户',
      accountClarificationTestnet: '测试网',
      accountClarificationLive: '实盘',
    },

    copilotUi: {
      tools: {
        summaryRunning: '正在查询（{count}）…',
        summaryPending: '已查询 {count} 项 · 待确认',
        summaryWithFailed: '已查询 {count} 项 · 失败 {failed}',
        summaryWithUnknown: '已查询 {count} 项 · 未知 {unknown}',
        summaryOne: '已完成 1 项查询',
        summaryMany: '已完成 {count} 项查询',
        failedBadge: '失败 {count}',
        unknownBadge: '未知 {count}',
        pendingBadge: '待确认 {count}',
      },
      card: {
        titles: {
          strategyCreate: '确认创建策略「{name}」',
          strategyUpdate: '确认修改策略「{name}」',
          strategyDelete: '确认删除策略「{name}」',
          traderCreate: '确认创建交易员「{name}」（默认停止）',
          traderUpdate: '确认修改交易员「{name}」',
          traderStart: '确认启动交易员「{name}」',
          traderStop: '确认停止交易员「{name}」',
          traderDelete: '确认删除交易员「{name}」',
          tradeExecute: '确认交易 {name}',
          tradeExecuteLarge: '确认大额交易 {name}',
          generic: '确认操作「{name}」',
        },
        status: {
          pending: '待确认',
          executing: '执行中',
          confirmed: '已确认',
          cancelled: '已取消',
          expired: '已过期',
          superseded: '已替代',
          failed: '失败',
          invalidated: '已作废',
          resolved: '已处理',
          unknown: '状态未知',
        },
        riskMedium: '中风险',
        riskHigh: '高风险',
        largeOrderBadge: '大额复核',
        notCaptured: '未采集',
        accountClarifyTitle: '请选择交易账户',
        accountClarifyHint: '找到多个可用交易账户，请在回复中写明账户名称。',
        unnamedAccount: '未命名账户',
        diffTitle: '变更明细',
        affectedTraders: '受影响交易员',
        forkTargetLabel: '选择要独立复制的目标交易员',
        forkPlaceholder: '请选择交易员',
        forkSearch: '搜索交易员…',
        forkEmpty: '无匹配交易员',
        sameNameHint:
          '存在同名交易员，请按运行状态辨认；仍无法区分时请补充账户或策略说明。',
        unnamedTrader: '未命名交易员',
        insufficientInfo: '信息不足，无法确认',
        expiredShort: '已过期',
        submitting: '提交中…',
        reproposeHint: '如需继续，请重新向 NOFXi 发起以生成新确认卡。',
        alreadyProcessed: '已返回原结果',
        expiresIn: '确认有效期剩余 {m} 分 {s} 秒',
        details: '详情',
        accountContext: '账户',
        testnetBadge: '测试网',
        errorCodeLabel: '错误码',
        operationIdLabel: '操作号',
        recheck: '重新核对',
        rechecking: '核对中…',
        recheckStillUnverified:
          '暂未核实到原卡状态，请核对后再操作，勿重复提交。',
        recheckFailed: '重新核对失败，请稍后重试。',
        checkNow: '立即回查',
        emergencyStages: {
          notNeededNoPosition: '无剩余持仓需应急平仓',
          sent: '应急平仓已提交',
          confirmed: '应急平仓已成交',
          pendingVerification: '应急平仓待核实',
          failed: '应急平仓失败',
          prepared: '应急平仓未发出',
          generic: '应急平仓状态待核实',
        },
        protectionStates: {
          verified: '保护已核实',
          protected: '保护有效',
          unverified: '保护待核',
          pending: '保护待核',
          unprotected: '保护不足',
          missing: '保护缺失',
          unknown: '保护状态待核',
        },
        outcome: {
          pendingVerificationTitle: '结果待核实',
          pendingVerificationBodyChecked: '已核对真实委托与持仓，未自动重发。',
          pendingVerificationBodyPending: '未自动重发，正在核对交易所回执。',
          filledQuantityLabel: '已确认成交量',
          filledUnverified: '成交量待核实',
          toBeVerified: '待核实',
          closeIncompleteTitle: '平仓未完成',
          closeIncompleteBody: '平仓委托已受理但未完全平仓，系统未自动重发。',
          filledLabel: '已成交',
          remainingLabel: '剩余数量',
          remainingUnknown: '未知（待回读）',
          protectionUnverifiedTitle: '保护未核实',
          protectionUnprotectedTitle: '保护不足',
          protectionFailedClosedTitle: '保护异常待核查',
          protectionBody:
            '保护状态异常，请立即核对持仓与保护单。本次结果未确认保护完成。',
          notSentTitle: '未发出',
          notSentBody: '未送达交易所',
          dispatchingTitle: '提交中',
          filledTitle: '已成交',
          submittedTitle: '已提交委托',
          submittedBody: '委托已提交，成交结果待确认。',
          fillPriceLabel: '成交价',
          symbolLabel: '合约',
          protectionLabel: '保护状态',
          emergencyLabel: '应急平仓',
        },
        stopResult: {
          inFlight: '已送达交易所的请求无法撤回，仍可能成交。',
          cancelled: '已取消该操作，未执行任何修改，零撤单。',
          stopped: '已停止自动决策',
          alreadyStopped: '已处于停止状态',
          cancelPendingTitle: '决策已停止，部分撤单仍待确认',
          cancelFailedTitle: '决策已停止，部分撤单未确认',
          pendingCountLabel: '撤单待确认',
          failedCountLabel: '撤单失败',
          cancelledCountLabel: '已撤单',
          filledCountLabel: '撤单窗口成交',
        },
        fields: {
          generic: '配置项',
          account: '交易账户',
          action: '动作',
          symbol: '合约',
          positionSide: '持仓方向',
          positionQuantity: '原仓数量',
          revision: '持仓修订',
          quantity: '数量',
          notional: '预估名义金额',
          leverage: '杠杆',
          equity: '账户权益',
          riskSource: '风控口径',
          stopLoss: '止损价',
          takeProfit: '止盈价',
          targetPrice: '目标触发价',
          observedTakeProfitPrice: '已观测止盈价',
          observedTakeProfitQuantity: '已观测止盈覆盖量',
          observedStopLossPrice: '已观测止损价',
          environment: '交易环境',
          protectionImpact: '保护单替换影响',
          trailingOffsetPct: '追踪回调比例',
          trailingActivationPrice: '追踪激活价',
          maxLossAtStop: '止损最大亏损',
          estLiqPrice: '估算强平价',
          strategyVersion: '策略版本',
          isRunning: '运行状态',
          desiredState: '运行状态',
          config: '策略配置',
          trader: '交易员',
          strategy: '策略',
          name: '名称',
          initialBalance: '初始余额',
          isCrossMargin: '保证金模式',
          scanIntervalMinutes: '扫描间隔',
          aiModelId: '绑定模型',
          exchangeId: '绑定交易所',
          strategyId: '绑定策略',
          description: '描述',
          strategyType: '策略类型',
          riskBtcEthMaxLeverage: 'BTC/ETH 最大杠杆',
          riskAltcoinMaxLeverage: '山寨币最大杠杆',
          riskPositionPercent: '单仓占比(%)',
          riskMaxPositions: '最大持仓数',
          riskMinRiskRewardRatio: '最小盈亏比',
          riskMaxMarginUsage: '最大保证金使用率',
          riskMinConfidence: '最低置信度',
          coinStaticCoins: '交易币种',
          coinExcludedCoins: '排除币种',
          indicatorsPrimaryTimeframe: '主周期',
          indicatorsPrimaryCount: '主周期 K 线数量',
          indicatorsSelectedTimeframes: '多周期列表',
          customPrompt: '自定义提示词',
          gridCount: '网格数量',
          totalInvestment: '总投入金额',
          upperPrice: '网格上限',
          lowerPrice: '网格下限',
          stopLossPct: '止损比例(%)',
          maxDrawdownPct: '最大回撤(%)',
          schemaVersion: '配置格式版本',
          language: '语言',
          marketReference: '市场参考项',
          indicatorsLongerTimeframe: '辅助周期',
          indicatorsLongerCount: '辅助周期 K 线数量',
          indicatorsEnableMultiTimeframe: '启用多周期分析',
          indicatorsEnableRawKlines: '启用原始 K 线',
          indicatorsEnableEma: '启用 EMA 指标',
          indicatorsEnableMacd: '启用 MACD 指标',
          indicatorsEnableRsi: '启用 RSI 指标',
          indicatorsEnableAtr: '启用 ATR 指标',
          indicatorsEnableBoll: '启用布林带指标',
          indicatorsEnableVolume: '启用成交量指标',
          indicatorsEnableOi: '启用持仓量指标',
          indicatorsEnableFundingRate: '启用资金费率',
          indicatorsEmaPeriods: 'EMA 周期参数',
          indicatorsRsiPeriods: 'RSI 周期参数',
          indicatorsAtrPeriods: 'ATR 周期参数',
          indicatorsBollPeriods: '布林带周期参数',
          indicatorsExternalDataSources: '外部数据源',
          promptRoleDefinition: '角色定义',
          promptTradingFrequency: '交易频率说明',
          promptEntryStandards: '开仓标准',
          promptDecisionProcess: '决策流程',
          gridUseAtrBounds: 'ATR 自动区间',
          gridAtrMultiplier: 'ATR 倍数',
          gridDistribution: '网格分布方式',
          gridDailyLossLimitPct: '日亏损上限(%)',
          gridUseMakerOnly: '仅挂单(Maker)',
          gridEnableDirectionAdjust: '自动方向调整',
          gridDirectionBiasRatio: '方向偏向比例',
        },
        values: {
          unknownValue: '已更新',
          stopped: '已停止',
          running: '运行中',
          testnet: '测试网',
          live: '实盘',
          cross: '全仓',
          isolated: '逐仓',
          aiTrading: 'AI 自主交易',
          gridTrading: '网格交易',
          modified: '已修改配置项',
          long: '多头',
          short: '空头',
          yes: '是',
          no: '否',
          deleted: '已删除',
          defaultRisk: '默认风控与硬限额',
          runningTraderRisk: '运行中交易员风控',
          cancelPartialReplaceFull: '先撤部分保护单再按全仓替换',
          openLong: '开多',
          openShort: '开空',
          closeLong: '平多',
          closeShort: '平空',
          closeAll: '全部平仓',
          closeLongPartial: '部分平多',
          closeShortPartial: '部分平空',
          updateStopLoss: '调整止损',
          updateTakeProfit: '调整止盈',
          setTrailingStop: '设置追踪止损',
          cancelTrailingStop: '取消追踪止损',
          manualOrderTag: '人工单',
          uniform: '均匀分布',
          gaussian: '正态分布',
          pyramid: '金字塔分布',
          langZh: '中文',
          langEn: '英文',
        },
        runtime: {
          recovering: '恢复中',
          restricted: '受限',
          failed: '异常',
          running: '运行中',
          stopped: '已停止',
        },
        warnings: {
          unknown: '确认前请核对本卡的风险与影响提示。',
          accountOccupiedRunning:
            '交易员「{name}」正在占用该交易所账户，同一账户只能运行一名交易员。',
          accountOccupiedOpaque:
            '该交易所账户当前已被占用，同一账户只能运行一名交易员；占用期间确认启动会被拒绝且不会停止占用方。',
          accountStartCardMutex:
            '同一账户已有「{other}」的待确认启动卡，同一账户只能运行一名交易员；这些同账户启动卡互斥，只能确认其一。',
          initialBalanceReset: '换绑交易所将重置初始余额，并按新账户重新计算。',
          strategySharedScope:
            '该策略被 {count} 个交易员共用，全部修改会同步影响所有绑定交易员。',
          strategyRunningVersionHold:
            '交易员「{name}」正在运行，本次保存不影响当前运行版本，将在下次主动启动时生效。',
          traderRunningReload: '交易员「{name}」正在运行，确认后将重载配置。',
          largeOrderReview:
            '已触发大额复核（预估名义 {notional} USDT），需明确选择大额确认。',
          manualProtectionTag:
            '受保护手动开仓使用订单备注 {tag}，成交后核对止损止盈。',
          protectionReplaceFull:
            '已有部分保护单将先撤销，再按全仓数量放置替换保护单。',
          strategyClampField: '{field}已从 {before} 夹紧调整为 {after}。',
          tokenBudgetNotice:
            '预估 prompt 输入加上输出预算超过绑定模型上下文上限。',
          tokenBudgetNoticeObserved:
            '最近实测 prompt 输入加上输出预算超过绑定模型上下文上限。',
          inFlightOrderStop:
            '已停止。检查点之后已经送达交易所的订单/请求无法撤回，可能仍会成交。',
          positionsProtectionRetained:
            '保留持仓与保护单（止损/止盈保护单不会被撤销）。',
          gridCancelScope:
            '网格撤单范围：只撤本人增险单（本网格未成交增险单共 {count} 笔），不撤人工单、他人挂单或保护单。',
          emergencyActionNotice: '已授权应急动作仍可能按保护规则执行。',
          cancelConfirmationNoop: '取消本次确认不会改变状态，零撤单。',
          createDoesNotStart:
            '交易员创建后默认保持停止，不会自动启动；启动需要另行确认。',
          traderUpdateStartBlocked:
            '配置已更新，但未通过启动门禁，交易员已保持停止状态。',
          irreversibleDeleteTrader:
            '删除交易员不可撤销，配置与运行记录将不再显示。',
          irreversibleDeleteStrategy:
            '删除策略模板不可恢复，请确认不再需要该模板。',
        },
        options: {
          labels: {
            confirm: '确认执行',
            confirmLarge: '确认大额交易',
            applyShared: '全部修改（影响 {count} 个交易员）',
            forkForTrader: '复制独立策略仅改「{name}」',
            forkForTraderGeneric: '复制独立策略',
            cancel: '取消',
          },
          descriptions: {
            confirm: '按本卡所示参数执行一次。',
            confirmLarge: '已触发大额复核，确认后按所示大额计划提交一次。',
            applyShared:
              '更新共用策略本身，会同步影响全部 {count} 个绑定交易员。',
            forkForTrader:
              '复制一份独立策略并只切绑目标交易员，其他交易员不变。',
            cancel: '取消本次确认，不执行修改，零撤单。',
          },
        },
        confirmed: {
          strategyCreate: '策略已创建。',
          strategyUpdate: '策略已更新。',
          strategyDelete: '策略已删除。',
          traderCreate: '交易员已创建，默认保持停止。',
          traderUpdate: '交易员配置已更新。',
          traderStart: '交易员已启动。',
          traderStop: '交易员已停止。',
          traderDelete: '交易员已删除。',
          tradeExecute: '交易已提交。',
          generic: '操作已生效。',
        },
        messages: {
          executingBody: '该操作正在执行中，请等待结果返回后再试。',
          cancelledBody: '已取消该操作，未执行任何修改，零撤单。',
          expiredBody: '该确认提案已过期。',
          supersededBody: '该提案已被新内容替代。',
          invalidatedBody: '会话已清空或提案已作废，不可再确认。',
          statusUnknownBody: '当前状态不可确认，请刷新会话核对。',
        },
        errors: {
          genericFailure:
            '本次操作未完成，未确认生效。请核对当前状态后再重试。',
          lockedUnconfirmed: '操作未确认完成，请核对原卡状态，勿重复提交。',
          localNetworkError: '请求结果未确认，请核对原卡状态后再操作。',
          deliveryUnconfirmed:
            '卡片投递未确认，本次操作未生效，请重新发起新卡。',
          handoverRequired:
            '该交易所账户当前存在持仓，需要先前往 Web 工作台确认持仓交接后才能启动；本次启动未生效。',
          accountHandoffRequired:
            '该交易所账户当前归属另一个运行环境，需先在原环境停止并完成显式交接后再启动；本次启动未生效。',
          accountIdentityUnverified:
            '暂时无法通过交易所确认账户真实身份，未授予自主运行资格；请检查密钥权限后重试。',
          accountIdentityUnsupported:
            '该交易所适配器暂不支持核验真实账户身份，无法授予自主运行资格。',
          accountLockUnavailable:
            '账户运行锁目录暂不可用，为避免同一账户被重复运行已拒绝启动；请稍后重试。',
          accountStateUnavailable:
            '暂时无法核对账户持仓与状态，未授予自主运行资格；请稍后重试。',
          proposalAlreadyResolved: '该提案已处理或正在处理中，不能重复操作。',
          proposalExpired: '该确认提案已过期。',
          proposalStale:
            '提案绑定的对象、版本或会话已变化，请核对最新卡片后重新授权。',
          proposalInvalidOption: '确认选项无效或不在原卡可选项内。',
          proposalValidationFailed: '请求参数不合法或包含该操作不接受的字段。',
          proposalNotFound: '未找到该提案或无权在当前渠道访问。',
          proposalForbidden: '当前账号无权执行该提案。',
          proposalTargetRequired:
            '请通过具体原卡上的确认或取消按钮操作，不支持单独文字确认。',
          positionRefStale:
            '目标持仓已变化（版本已更新），请重新绑定最新仓位后再提交。',
          proposalExecutionFailed:
            '操作执行失败，本次操作未生效。请核对当前状态后再重试。',
          proposalInternalError: '处理提案时出现内部错误，本次操作未确认生效。',
          sessionExpired: '会话代已过期或已变化，请刷新会话后再重试。',
          sessionVersionRequired: '缺少或非法的会话版本，请刷新会话后重试。',
          taskNotFound: '未找到该任务或无权访问。',
          modelNotConfigured:
            '未配置可用的 AI 模型，请先启用一个带有效凭证的模型。',
          modelUnavailable:
            '当前选中的 AI 模型不可用，请检查模型列表或配置其他模型。',
          credentialInput: '输入包含凭证样式内容，为保障安全已拒绝提交。',
          migrationIncomplete: '数据库升级尚未完成，请稍后重试。',
          invalidProposalStatus: '服务端返回了无效的提案状态，请刷新会话核对。',
          requestConflict:
            '该请求与正在进行的操作冲突，请核对当前状态后再重试。',
          proposalInvalid: '提案参数无效，请重新发起。',
          invalidTaskRequest: '请求格式不正确，请检查后重试。',
        },
        busy: {
          withPositionsNamed:
            '该交易所账户当前由「{name}」自主运行且账户存在持仓需交接核对，同一账户只能运行一名交易员；本次启动未生效。',
          named:
            '该交易所账户当前由「{name}」占用，同一账户同时只能运行一名交易员；本次启动未生效，未停止任何占用方。',
          generic:
            '该交易所账户当前被其他占用方使用，同一账户只能运行一名交易员；本次启动未生效，未停止任何占用方。',
        },
        reasonKeys: {
          modelDisabled:
            '绑定的 AI 模型当前已停用，启动未生效；请先启用模型后重新发起启动。',
          exchangeDisabled:
            '绑定的交易所配置不存在或未启用，启动未生效；请检查交易所配置。',
          tokenOverLimit:
            '启动预检超出模型上下文容量限制，本次启动未生效；请检查策略提示词或模型配置。',
          notSent: '提交前校验未通过，交易未发送。',
          lossAtStopCap: '交易执行失败。',
          tradeFailed: '交易执行失败。',
          tradeCancelled: '交易在执行前已取消，未发送新订单。',
          startFailed:
            '启动交易员失败，本次启动未生效。请检查模型、账户配置与后端运行状态后重试。',
          handoverRequired:
            '该交易所账户当前存在持仓，需要先前往 Web 工作台确认持仓交接后才能启动；本次启动未生效。',
          accountHandoffRequired:
            '该交易所账户当前归属另一个运行环境，需先在原环境停止并完成显式交接后再启动；本次启动未生效。',
          identityUnverified:
            '暂时无法通过交易所确认账户真实身份，未授予自主运行资格；请检查密钥权限后重试。',
          identityUnsupported:
            '该交易所适配器暂不支持核验真实账户身份，无法授予自主运行资格。',
          lockUnavailable:
            '账户运行锁目录暂不可用，为避免同一账户被重复运行已拒绝启动；请稍后重试。',
          stateUnavailable:
            '暂时无法核对账户持仓与状态，未授予自主运行资格；请稍后重试。',
        },
      },
    },

    strategy: {
      // 策略版本与主动启动生效（工单 08）
      version: {
        savedPending:
          '已保存。{trader} 仍按 v{running} 运行，下次主动启动才使用 v{latest}。',
        startBlocked: '{trader} 下次无法在 v{latest} 上启动：{reasons}',
        refreshRequired:
          '这份策略已在别处保存，已重新加载最新版本；请核对后再保存。',
      },
      reference: {
        title: '市场参考',
        desc: '勾选要附加到策略输入的行情与情绪资料；展开只查看，不会修改配置。',
        selected: '已选',
        item: {
          gainers: '涨幅榜',
          losers: '跌幅榜',
          turnover: '成交额榜',
          funding_positive: '正资金费率',
          funding_negative: '负资金费率',
          liquidations: '清算热点',
          overview: '市场总览',
          fear_greed: '恐惧贪婪',
          btc_social: 'BTC 社交情绪',
          btc_news: 'BTC 新闻',
          market_announcements: '市场公告',
          gate_announcements: 'Gate 官方公告',
        },
        itemDesc: {
          gainers: '24 小时涨幅前 20，降序。',
          losers: '24 小时跌幅前 20，升序。',
          turnover: '24 小时成交额前 20。',
          funding_positive: '正资金费率，从高到低。',
          funding_negative: '负资金费率，从低到高。',
          liquidations: '30 分钟滚动清算热点。',
          overview: '市场快照、宏观日历与 Gate BTC 储备。',
          fear_greed: '恐惧贪婪数值、标签与 24 小时变化。',
          btc_social: 'BTC 情绪、热点与提及异动。',
          btc_news: 'BTC 新闻标题、来源与时间。',
          market_announcements: '市场级公告。',
          gate_announcements: 'Gate 官方公告。',
        },
        expand: '展开',
        collapse: '收起',
        refresh: '刷新',
        loading: '加载中...',
        failed: '不可用',
        loadFailed: '市场参考加载失败',
        source: '来源',
        asOf: '时点',
        unknownTime: '未知',
        extraFailed: '子来源不可用',
        status: {
          ok: '正常',
          stale: '已过期',
          unknown: '时点未知',
          failed: '失败',
        },
        macroCalendar: '宏观日历',
        btcReserve: 'Gate BTC 储备',
        hotTopics: '热点',
        mentionBurst: '提及异动',
        noItems: '暂无内容',
        noHotTopics: '窗口内无热点',
        influence: '影响力',
        posts: '帖子数',
        snapshotTime: '快照',
        imminent: '临近',
        reserveAmount: '储备',
        currentMentions: '当前提及',
        previousMentions: '之前提及',
        growthRate: '增长',
        burst: '异动',
        yes: '是',
        no: '否',
      },
    },
    notFound: {
      signalLost: '信号中断',
      description: '请求的页面不存在，可能已移动、删除，或从未存在过。',
      returnBase: '返回首页',
    },
    loadingChartData: '正在加载图表数据...',
    loadingError: '图表数据加载失败',
  },
}

export function t(
  key: string,
  lang: Language,
  params?: Record<string, string | number>
): string {
  // Handle nested keys like 'twoStageKey.title'
  const keys = key.split('.')
  let value: any = translations[lang]

  for (const k of keys) {
    value = value?.[k]
  }

  // Allow dotted top-level namespaces (e.g. 'traders.stop.*') when the base key
  // already holds a standalone string (translations[lang].traders).
  if (typeof value !== 'string' && keys.length >= 2) {
    const prefix = `${keys[0]}.${keys[1]}`
    let alt: any = (translations[lang] as Record<string, unknown>)[prefix]
    for (const k of keys.slice(2)) {
      alt = alt?.[k]
    }
    value = alt
  }

  let text = typeof value === 'string' ? value : key

  // Replace parameters like {count}, {gap}, etc.
  if (params) {
    Object.entries(params).forEach(([param, value]) => {
      text = text.replace(`{${param}}`, String(value))
    })
  }

  return text
}
