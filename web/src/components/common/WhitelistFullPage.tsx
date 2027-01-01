import { ShieldAlert, ArrowLeft, Send, Lock } from 'lucide-react'
import { useNavigate } from 'react-router-dom'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { OFFICIAL_LINKS } from '../../constants/branding'

interface WhitelistFullPageProps {
  onBack?: () => void
}

export function WhitelistFullPage({ onBack }: WhitelistFullPageProps) {
  const navigate = useNavigate()

  const handleBackToLogin = () => {
    if (onBack) {
      onBack()
    } else {
      navigate('/login')
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-background px-4 py-12 text-foreground">
      <Card className="w-full max-w-lg border-border bg-card p-8 text-center shadow-sm">
        <div className="mx-auto mb-6 flex h-16 w-16 items-center justify-center rounded-full bg-accent">
          <ShieldAlert className="h-8 w-8 text-primary" aria-hidden="true" />
        </div>

        <h1 className="mb-3 text-2xl font-bold text-foreground">RESTRICTED ACCESS</h1>

        <p className="mb-6 text-sm leading-relaxed text-muted-foreground">
          YOUR IDENTIFIER IS NOT ON THE ACTIVE WHITELIST.
          <br />
          <br />
          Platform capacity limits have been reached for the current beta
          phase. Prioritized access is currently reserved for authorized
          operators only.
        </p>

        <div className="mb-8 rounded-md border border-border bg-muted p-4 text-left">
          <div className="flex items-start gap-3">
            <Lock className="mt-0.5 h-4 w-4 shrink-0 text-foreground" aria-hidden="true" />
            <div>
              <h3 className="mb-1 text-xs font-bold text-foreground">
                Authorization Protocol
              </h3>
              <p className="text-xs leading-relaxed text-muted-foreground">
                Access is rolled out in batches. If you believe this is an
                error, please verify your credentials or contact system
                administrators.
              </p>
            </div>
          </div>
        </div>

        <div className="space-y-3">
          <Button
            type="button"
            variant="outline"
            onClick={handleBackToLogin}
            className="w-full"
          >
            <ArrowLeft size={16} aria-hidden="true" />
            RETURN TO LOGIN
          </Button>
          <Button asChild variant="ghost" className="w-full">
            <a
              href={OFFICIAL_LINKS.telegram}
              target="_blank"
              rel="noopener noreferrer"
            >
              <Send size={16} aria-hidden="true" />
              Support
            </a>
          </Button>
        </div>
      </Card>
    </div>
  )
}
