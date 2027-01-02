import { LogIn, UserPlus, X } from 'lucide-react'
import { Link } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogTitle,
} from '@/components/ui/dialog'
import { useLanguage } from '../../contexts/LanguageContext'
import { useAuth } from '../../contexts/AuthContext'
import { useSystemConfig } from '../../hooks/useSystemConfig'
import { t } from '../../i18n/translations'
import { ROUTES } from '../../router/paths'

interface LoginRequiredOverlayProps {
  isOpen: boolean
  onClose: () => void
  featureName?: string
}

export function LoginRequiredOverlay({
  isOpen,
  onClose,
  featureName,
}: LoginRequiredOverlayProps) {
  return (
    <Dialog
      open={isOpen}
      onOpenChange={(open) => {
        if (!open) onClose()
      }}
    >
      <DialogContent className="max-w-md [&>button:last-of-type]:hidden">
        <LoginRequiredDialogBody
          featureName={featureName}
          onClose={onClose}
        />
      </DialogContent>
    </Dialog>
  )
}

function LoginRequiredDialogBody({
  featureName,
  onClose,
}: {
  featureName?: string
  onClose: () => void
}) {
  const { language } = useLanguage()
  const { user } = useAuth()
  const { config } = useSystemConfig()
  const subtitle = featureName
    ? t('loginRequired.subtitleWithFeature', language, { featureName })
    : t('loginRequired.subtitleDefault', language)

  return (
    <>
      <div className="flex items-start justify-between gap-4 pr-2">
        <DialogTitle>{t('loginRequired.title', language)}</DialogTitle>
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
      <DialogDescription>{subtitle}</DialogDescription>
      <div className="mt-4 space-y-3">
        <Button asChild className="w-full">
          <Link to={ROUTES.login} onClick={onClose}>
            <LogIn size={16} aria-hidden="true" />
            <span>{t('loginRequired.loginButton', language)}</span>
          </Link>
        </Button>
        {config?.initialized === false && !user && (
          <Button asChild variant="outline" className="w-full">
            <Link to={ROUTES.register} onClick={onClose}>
              <UserPlus size={16} aria-hidden="true" />
              <span>{t('loginRequired.registerButton', language)}</span>
            </Link>
          </Button>
        )}
      </div>
    </>
  )
}
