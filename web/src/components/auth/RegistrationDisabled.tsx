import { useNavigate } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { useLanguage } from '../../contexts/LanguageContext'
import { t } from '../../i18n/translations'

export function RegistrationDisabled({
  onRetry,
}: { onRetry?: () => void } = {}) {
  const { language } = useLanguage()
  const navigate = useNavigate()

  const handleBackToLogin = () => {
    navigate('/login')
  }

  return (
    <div
      data-testid="registration-closed"
      className="min-h-screen flex items-center justify-center bg-background text-foreground"
    >
      <div className="text-center max-w-md px-6">
        <img
          src="/icons/nofx-flow.svg"
          alt="NoFx Logo"
          className="w-16 h-16 mx-auto mb-4"
        />
        <h1 className="text-2xl font-semibold mb-3 text-foreground">
          {t('registrationClosed', language)}
        </h1>
        <p className="text-sm text-muted-foreground">
          {t('registrationClosedMessage', language)}
        </p>
        {onRetry && (
          <Button
            type="button"
            variant="outline"
            className="mt-6 mr-3"
            onClick={onRetry}
          >
            {t('setupConfigRetry', language)}
          </Button>
        )}
        <Button
          type="button"
          className="mt-6"
          onClick={handleBackToLogin}
        >
          {t('backToLogin', language)}
        </Button>
      </div>
    </div>
  )
}
