import { motion } from 'framer-motion'
import { Zap, Lightbulb, Bot } from 'lucide-react'

interface SuggestionCard {
  icon: JSX.Element
  title: string
  subtitle: string
  cmd: string
}

interface WelcomeScreenProps {
  language: string
  onSend: (cmd: string) => void
}

export function WelcomeScreen({ language, onSend }: WelcomeScreenProps) {
  const suggestions: SuggestionCard[] =
    language === 'zh'
      ? [
          {
            icon: <Bot size={18} />,
            title: '创建加密 Agent',
            subtitle: '强势标的 + 严格风控',
            cmd: '创建一个加密货币趋势交易 Agent，默认选择强势标的，严格风控',
          },
          {
            icon: <Zap size={18} />,
            title: '一句话建策略',
            subtitle: '从想法到 Agent',
            cmd: '我想做 BTC 强趋势突破，帮我生成策略和Agent',
          },
          {
            icon: <Lightbulb size={18} />,
            title: '行情策略建议',
            subtitle: 'BTC/ETH/主流币',
            cmd: '当前 BTC、ETH 行情适合什么策略？',
          },
        ]
      : [
          {
            icon: <Bot size={18} />,
            title: 'Create Crypto Agent',
            subtitle: 'Strong symbols + strict risk',
            cmd: 'Create a crypto trend-following agent with strong symbols and strict risk control',
          },
          {
            icon: <Zap size={18} />,
            title: 'One-line strategy',
            subtitle: 'Idea to agent',
            cmd: 'I want a BTC breakout strategy; build the strategy and agent',
          },
          {
            icon: <Lightbulb size={18} />,
            title: 'Market strategy',
            subtitle: 'BTC/ETH/majors',
            cmd: 'What strategy fits BTC and ETH now?',
          },
        ]

  return (
    <div className="mx-auto flex h-full min-h-[400px] max-w-[640px] flex-col items-center justify-center px-5">
      {/* Logo / greeting */}
      <motion.div
        initial={{ opacity: 0, y: 12 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 0.5, ease: 'easeOut' }}
        className="mb-10 text-center"
      >
        <div className="mx-auto mb-4 grid h-14 w-14 place-items-center rounded-2xl border border-[#dae4ff] bg-[#edf2ff] text-2xl">
          ⚡
        </div>
        <h1 className="mb-2 text-[22px] font-bold tracking-tight text-nofx-text">
          {language === 'zh'
            ? '快速创建你的交易 Agent'
            : 'Create your trading agent'}
        </h1>
        <p className="m-0 text-[13.5px] leading-relaxed text-nofx-text-muted">
          {language === 'zh'
            ? '加密货币永续合约 — 用自然语言描述策略即可'
            : 'Crypto perpetual futures — describe the strategy in plain English'}
        </p>
      </motion.div>

      {/* Suggestion cards grid */}
      <motion.div
        initial={{ opacity: 0, y: 16 }}
        animate={{ opacity: 1, y: 0 }}
        transition={{ duration: 0.5, delay: 0.1, ease: 'easeOut' }}
        className="grid w-full max-w-[520px] grid-cols-2 gap-2.5"
      >
        {suggestions.map((s, i) => (
          <button
            key={i}
            onClick={() => onSend(s.cmd)}
            className="flex cursor-pointer flex-col items-start gap-1.5 rounded-2xl border border-[var(--line)] bg-white px-3.5 py-4 text-left transition hover:border-[#c9d6f5] hover:bg-[#f8faff]"
          >
            <div className="text-nofx-gold opacity-80">{s.icon}</div>
            <div>
              <div className="mb-0.5 text-[13px] font-semibold text-nofx-text">
                {s.title}
              </div>
              <div className="text-[11.5px] text-nofx-text-muted">
                {s.subtitle}
              </div>
            </div>
          </button>
        ))}
      </motion.div>
    </div>
  )
}
