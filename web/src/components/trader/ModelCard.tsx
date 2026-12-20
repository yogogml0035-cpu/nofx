import { Check } from 'lucide-react'
import type { AIModel } from '../../types'
import { cn } from '../../lib/cn'
import { getModelIcon } from '../common/ModelIcons'
import { getShortName } from './model-constants'

interface ModelCardProps {
  model: AIModel
  selected: boolean
  onClick: () => void
  configured?: boolean
}

export function ModelCard({
  model,
  selected,
  onClick,
  configured,
}: ModelCardProps) {
  return (
    <button
      type="button"
      onClick={onClick}
      className={cn(
        'flex flex-col items-center gap-2 p-4 rounded-xl border-2 transition-all hover:scale-105',
        selected
          ? 'bg-nofx-gold/12 border-nofx-gold'
          : 'bg-nofx-bg-lighter border-[rgba(25,36,52,0.14)]'
      )}
    >
      <div className="relative">
        <div className="w-12 h-12 rounded-xl flex items-center justify-center bg-nofx-bg-deeper border border-[rgba(25,36,52,0.14)]">
          {getModelIcon(model.provider || model.id, {
            width: 32,
            height: 32,
          }) || (
            <span className="text-lg font-bold text-nofx-gold">
              {model.name[0]}
            </span>
          )}
        </div>
        {selected && (
          <div className="absolute -top-1 -right-1 w-5 h-5 rounded-full flex items-center justify-center bg-nofx-success">
            <Check className="w-3 h-3 text-white" />
          </div>
        )}
        {configured && !selected && (
          <div className="absolute -top-1 -right-1 w-4 h-4 rounded-full flex items-center justify-center bg-nofx-gold">
            <Check className="w-2.5 h-2.5 text-white" />
          </div>
        )}
      </div>
      <span className="text-sm font-semibold text-nofx-text">
        {getShortName(model.name)}
      </span>
      <span className="text-[10px] px-2 py-0.5 rounded-full uppercase tracking-wide bg-nofx-gold/18 text-nofx-gold">
        {model.provider}
      </span>
    </button>
  )
}
