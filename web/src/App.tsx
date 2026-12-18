import { useCallback, useEffect, useState } from 'react'
import { Loader2Icon, RefreshCwIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { AuthPanel } from '@/components/AuthPanel'
import { Dashboard } from '@/components/Dashboard'
import { ApiError, api, apiErrorMessage } from '@/api'
import type { User } from '@/types'

export default function App() {
  const [user, setUser] = useState<User | null>(null)
  const [checking, setChecking] = useState(true)
  const [sessionError, setSessionError] = useState<string | null>(null)

  const checkSession = useCallback(async () => {
    setChecking(true)
    setSessionError(null)
    try {
      const currentUser = await api.me()
      setUser(currentUser)
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        setUser(null)
        return
      }
      setSessionError(apiErrorMessage(err))
    } finally {
      setChecking(false)
    }
  }, [])

  useEffect(() => {
    void checkSession()
  }, [checkSession])

  const handleLogout = async () => {
    try {
      await api.logout()
      setUser(null)
    } catch (err) {
      toast.error(apiErrorMessage(err))
    }
  }

  const handleUnauthorized = useCallback(() => {
    setUser(null)
  }, [])

  if (checking) {
    return (
      <main className="flex min-h-svh items-center justify-center bg-muted/30">
        <Loader2Icon className="size-6 animate-spin text-muted-foreground" />
      </main>
    )
  }

  if (sessionError) {
    return (
      <main className="flex min-h-svh items-center justify-center bg-muted/30 px-4">
        <Card className="w-full max-w-sm">
          <CardContent className="space-y-4">
            <Alert variant="destructive">
              <AlertDescription>{sessionError}</AlertDescription>
            </Alert>
            <Button className="w-full" onClick={() => void checkSession()}>
              <RefreshCwIcon />
              Повторить
            </Button>
          </CardContent>
        </Card>
      </main>
    )
  }

  if (!user) {
    return <AuthPanel onAuthenticated={setUser} />
  }

  return (
    <Dashboard user={user} onLogout={handleLogout} onUnauthorized={handleUnauthorized} />
  )
}
