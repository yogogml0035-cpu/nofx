import React from 'react'

interface DeepVoidBackgroundProps extends React.HTMLAttributes<HTMLDivElement> {
  children?: React.ReactNode
  className?: string
  disableAnimation?: boolean
}

/**
 * Retain the shared surface API while keeping workspace backgrounds quiet.
 * `className` lands on the root node, so callers' centering or layout classes
 * reach their content directly; do not add an inner wrapper.
 */
export function DeepVoidBackground({
  children,
  className = '',
  disableAnimation: _disableAnimation,
  ...props
}: DeepVoidBackgroundProps) {
  return (
    <div
      className={`relative w-full min-h-screen bg-nofx-bg text-nofx-text overflow-hidden flex flex-col ${className}`}
      {...props}
    >
      {children}
    </div>
  )
}
