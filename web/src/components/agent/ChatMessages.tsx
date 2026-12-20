import { forwardRef } from 'react'
import { motion } from 'framer-motion'
import { AgentStepPanel } from './AgentStepPanel'
import { renderMessageContent } from './MessageRenderer'
import type { AgentMessage as Message, AgentStep } from '../../types/agent'

interface ChatMessagesProps {
  messages: Message[]
}

function hasMeaningfulExecutionSteps(steps?: AgentStep[]) {
  if (!steps || steps.length === 0) return false
  // Tool steps (label "tool:get_positions" etc.) ARE meaningful — they're the
  // visible signal that the agent is actually doing something. Only drop the
  // internal routing chatter (central_brain) and pure-planning placeholders.
  return steps.some((step) => {
    const detail = (step.detail || '').trim().toLowerCase()
    if (detail === 'central_brain') return false
    return step.status !== 'planning'
  })
}

export const ChatMessages = forwardRef<HTMLDivElement, ChatMessagesProps>(
  function ChatMessages({ messages }, ref) {
    return (
      <div className="mx-auto max-w-[720px] px-5">
        {messages.map((m) => (
          <motion.div
            key={m.id}
            initial={{ opacity: 0, y: 6 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.2 }}
            className={`mb-6 flex gap-3 ${
              m.role === 'user' ? 'flex-row-reverse' : ''
            }`}
          >
            {/* Avatar */}
            <div
              className={`mt-0.5 grid h-[30px] w-[30px] shrink-0 place-items-center rounded-[10px] border text-sm ${
                m.role === 'user'
                  ? 'border-[#dae4ff] bg-[#edf2ff]'
                  : 'border-[var(--line)] bg-white'
              }`}
            >
              {m.role === 'user' ? '👤' : '⚡'}
            </div>

            {/* Message content */}
            <div
              className={`min-w-0 ${
                m.role === 'user' ? 'max-w-[78%]' : 'w-full max-w-[78%]'
              }`}
            >
              {m.role === 'user' ? (
                <div className="whitespace-pre-wrap break-words rounded-xl rounded-tr-sm border border-[#dae4ff] bg-[#edf2ff] px-4 py-2.5 text-[13.5px] leading-7 text-[#324b76]">
                  {m.text}
                </div>
              ) : (
                <div className="text-[13.5px] leading-7 text-nofx-text">
                  <AgentStepPanel
                    steps={m.steps}
                    visible={hasMeaningfulExecutionSteps(m.steps)}
                  />
                  {renderMessageContent(m.text)}
                  {m.streaming && m.text === '' && (
                    <div className="flex gap-1 py-1">
                      <span className="agent-typing-dot animate-bounce" />
                      <span
                        className="agent-typing-dot animate-bounce"
                        style={{ animationDelay: '150ms' }}
                      />
                      <span
                        className="agent-typing-dot animate-bounce"
                        style={{ animationDelay: '300ms' }}
                      />
                    </div>
                  )}
                  {m.streaming && m.text !== '' && (
                    <span className="ml-px inline-block h-[15px] w-0.5 animate-pulse rounded-sm bg-nofx-gold align-text-bottom" />
                  )}
                </div>
              )}
              {m.time && !m.streaming && (
                <div
                  className={`mt-1 text-[10px] text-nofx-text-muted ${
                    m.role === 'user' ? 'pr-1 text-right' : 'pl-1 text-left'
                  }`}
                >
                  {m.role === 'bot' && 'NOFXi · '}
                  {m.time}
                </div>
              )}
            </div>
          </motion.div>
        ))}
        <div ref={ref} />
      </div>
    )
  }
)
