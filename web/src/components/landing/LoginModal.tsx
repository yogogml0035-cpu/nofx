import { X } from 'lucide-react'
import { useNavigate } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import { t, type Language } from '../../i18n/translations'
import { ROUTES } from '../../router/paths'

interface LoginModalProps {
  onClose: () => void
  language: Language
}

export default function LoginModal({ onClose, language }: LoginModalProps) {
  const navigate = useNavigate()

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
    >
      <DialogContent className="max-w-md [&>button:last-of-type]:hidden">
        <div className="flex items-start justify-between gap-4 pr-2">
          <DialogTitle>{t('accessNofxPlatform', language)}</DialogTitle>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label={t('cancel', language)}
            onClick={onClose}
          >
            <X size={16} aria-hidden="true" />
          </Button>
        </div>
        <DialogDescription>
          {t('loginRegisterPrompt', language)}
        </DialogDescription>
        <Button
          type="button"
          className="mt-2 w-full"
          onClick={() => {
            onClose()
            navigate(ROUTES.login)
          }}
        >
          {t('signIn', language)}
        </Button>
      </DialogContent>
    </Dialog>
  )
}
