import React from 'react'
import { Check } from 'lucide-react'

interface ModelStepIndicatorProps {
  currentStep: number
  labels: string[]
}

export function ModelStepIndicator({
  currentStep,
  labels,
}: ModelStepIndicatorProps) {
  return (
    <div className="mb-4 flex items-center justify-center gap-2">
      {labels.map((label, index) => (
        <React.Fragment key={index}>
          <div className="flex items-center gap-2">
            <div
              aria-current={index === currentStep ? 'step' : undefined}
              className={`flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-xs font-semibold ${
                index < currentStep
                  ? 'bg-primary text-primary-foreground'
                  : index === currentStep
                    ? 'bg-primary text-primary-foreground ring-2 ring-ring/30'
                    : 'bg-muted text-muted-foreground'
              }`}
            >
              {index < currentStep ? <Check className="w-4 h-4" /> : index + 1}
            </div>
            <span
              className={`text-xs font-medium ${
                index === currentStep
                  ? 'font-semibold text-foreground'
                  : 'text-muted-foreground'
              }`}
            >
              {label}
            </span>
          </div>
          {index < labels.length - 1 && (
            <div
              className={`mx-1 h-0.5 w-5 ${
                index < currentStep ? 'bg-primary' : 'bg-border'
              }`}
            />
          )}
        </React.Fragment>
      ))}
    </div>
  )
}
