import { ConfirmDialogProvider } from './components/common/ConfirmDialog'
import { AuthProvider } from './contexts/AuthContext'
import { LanguageProvider } from './contexts/LanguageContext'
import { TooltipProvider } from './components/ui/tooltip'
import { AppRoutes } from './router/AppRoutes'

export default function App() {
  return (
    <LanguageProvider>
      <AuthProvider>
        <ConfirmDialogProvider>
          <TooltipProvider delayDuration={300}>
            <AppRoutes />
          </TooltipProvider>
        </ConfirmDialogProvider>
      </AuthProvider>
    </LanguageProvider>
  )
}
