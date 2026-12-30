import React, {
  createContext,
  useContext,
  useState,
  useCallback,
  useEffect,
  useRef,
} from 'react'
import { ShieldAlert } from 'lucide-react'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { buttonVariants } from '@/components/ui/button'
import { cn } from '@/lib/cn'
import { setGlobalConfirm } from '../../lib/notify'
import { normalizeLanguage } from '../../i18n/translations'

export interface ConfirmOptions {
  title?: string
  message: string
  okText?: string
  cancelText?: string
  danger?: boolean
  busy?: boolean
  confirmDisabled?: boolean
}

interface ConfirmDialogContextType {
  confirm: (options: ConfirmOptions) => Promise<boolean>
}

const ConfirmDialogContext = createContext<
  ConfirmDialogContextType | undefined
>(undefined)

export function useConfirmDialog() {
  const context = useContext(ConfirmDialogContext)
  if (!context) {
    throw new Error(
      'useConfirmDialog must be used within ConfirmDialogProvider'
    )
  }
  return context
}

interface ConfirmState {
  isOpen: boolean
  title?: string
  message: string
  okText: string
  cancelText: string
  danger: boolean
  dangerHint: string
  busy: boolean
  confirmDisabled: boolean
}

const INITIAL_STATE: ConfirmState = {
  isOpen: false,
  message: '',
  okText: 'Confirm',
  cancelText: 'Cancel',
  danger: false,
  dangerHint: 'Dangerous action',
  busy: false,
  confirmDisabled: false,
}

export function ConfirmDialogProvider({
  children,
}: {
  children: React.ReactNode
}) {
  const [state, setState] = useState<ConfirmState>(INITIAL_STATE)
  const resolveRef = useRef<((value: boolean) => void) | undefined>(undefined)
  const openRef = useRef(false)
  const returnFocusRef = useRef<HTMLElement | null>(null)

  const confirm = useCallback((options: ConfirmOptions): Promise<boolean> => {
    return new Promise((resolve) => {
      resolveRef.current?.(false)
      resolveRef.current = resolve
      if (!openRef.current) {
        returnFocusRef.current =
          document.activeElement instanceof HTMLElement
            ? document.activeElement
            : null
        openRef.current = true
      }
      const isZh = normalizeLanguage(localStorage.getItem('language')) === 'zh'
      setState({
        isOpen: true,
        title: options.title,
        message: options.message,
        okText: options.okText || (isZh ? '确认' : 'Confirm'),
        cancelText: options.cancelText || (isZh ? '取消' : 'Cancel'),
        danger: Boolean(options.danger),
        dangerHint: isZh ? '危险操作' : 'Dangerous action',
        busy: Boolean(options.busy),
        confirmDisabled: Boolean(options.confirmDisabled),
      })
    })
  }, [])

  useEffect(() => {
    setGlobalConfirm(confirm)
  }, [confirm])

  useEffect(() => {
    return () => {
      resolveRef.current?.(false)
      resolveRef.current = undefined
      openRef.current = false
    }
  }, [])

  const handleClose = useCallback((result: boolean) => {
    openRef.current = false
    const resolve = resolveRef.current
    resolveRef.current = undefined
    setState((prev) => ({ ...prev, isOpen: false }))
    resolve?.(result)
  }, [])

  return (
    <ConfirmDialogContext.Provider value={{ confirm }}>
      {children}
      <AlertDialog
        open={state.isOpen}
        onOpenChange={(open) => {
          if (!open && !state.busy) handleClose(false)
        }}
      >
        <AlertDialogContent
          aria-busy={state.busy || undefined}
          onCloseAutoFocus={(event) => {
            event.preventDefault()
            returnFocusRef.current?.focus()
            returnFocusRef.current = null
          }}
          onKeyDownCapture={(event) => {
            if (state.busy && event.key === 'Escape') event.preventDefault()
          }}
        >
          <div className="flex flex-col items-center gap-3 text-center">
            {state.title ? (
              <AlertDialogTitle className="text-lg">
                {state.title}
              </AlertDialogTitle>
            ) : (
              <AlertDialogTitle className="sr-only">
                {state.okText}
              </AlertDialogTitle>
            )}
            <AlertDialogDescription className="text-base font-medium text-foreground">
              {state.message}
            </AlertDialogDescription>
          </div>
          {state.danger && (
            <div
              data-danger-cue
              className="flex items-center justify-center gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-sm font-medium text-foreground"
            >
              <ShieldAlert
                className="h-4 w-4 shrink-0 text-destructive"
                aria-hidden="true"
              />
              <span>{state.dangerHint}</span>
            </div>
          )}
          <AlertDialogFooter>
            <AlertDialogCancel
              disabled={state.busy}
              onClick={() => handleClose(false)}
            >
              {state.cancelText}
            </AlertDialogCancel>
            <AlertDialogAction
              disabled={state.busy || state.confirmDisabled}
              onClick={() => {
                if (state.busy || state.confirmDisabled) return
                handleClose(true)
              }}
              className={cn(
                state.danger && buttonVariants({ variant: 'destructive' })
              )}
            >
              {state.okText}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </ConfirmDialogContext.Provider>
  )
}
