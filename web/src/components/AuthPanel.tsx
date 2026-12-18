import { useState, type FormEvent } from 'react'
import { Loader2Icon } from 'lucide-react'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { api, apiErrorMessage } from '@/api'
import type { User } from '@/types'

type AuthMode = 'login' | 'register'

interface AuthPanelProps {
  onAuthenticated: (user: User) => void
}

export function AuthPanel({ onAuthenticated }: AuthPanelProps) {
  const [mode, setMode] = useState<AuthMode>('login')
  const [login, setLogin] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [submitting, setSubmitting] = useState(false)

  const handleModeChange = (value: unknown) => {
    if (value !== 'login' && value !== 'register') {
      return
    }
    setMode(value)
    setError(null)
    setPassword('')
  }

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    setError(null)
    setSubmitting(true)
    try {
      const action = mode === 'register' ? api.register : api.login
      const user = await action(login.trim(), password)
      onAuthenticated(user)
    } catch (err) {
      setError(apiErrorMessage(err))
    } finally {
      setSubmitting(false)
    }
  }

  return (
    <main className="flex min-h-svh items-center justify-center bg-muted/30 px-4 py-10">
      <div className="w-full max-w-sm space-y-4">
        <div className="space-y-1 text-center">
          <h1 className="text-2xl font-semibold tracking-tight">go-avatar</h1>
          <p className="text-sm text-muted-foreground">Загрузка и обработка аватаров</p>
        </div>

        <Card>
          <CardHeader>
            <Tabs value={mode} onValueChange={handleModeChange} className="w-full">
              <TabsList className="w-full">
                <TabsTrigger value="login">Вход</TabsTrigger>
                <TabsTrigger value="register">Регистрация</TabsTrigger>
              </TabsList>
            </Tabs>
            <CardDescription>
              {mode === 'login'
                ? 'Войдите, чтобы управлять своими аватарами.'
                : 'Создайте аккаунт с логином от 3 символов и паролем от 6 символов.'}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={handleSubmit} className="space-y-4">
              <div className="space-y-2">
                <Label htmlFor="login">Логин</Label>
                <Input
                  id="login"
                  name="login"
                  autoComplete="username"
                  value={login}
                  onChange={(event) => setLogin(event.target.value)}
                  required
                  disabled={submitting}
                  placeholder="alice"
                />
              </div>
              <div className="space-y-2">
                <Label htmlFor="password">Пароль</Label>
                <Input
                  id="password"
                  name="password"
                  type="password"
                  autoComplete={mode === 'login' ? 'current-password' : 'new-password'}
                  value={password}
                  onChange={(event) => setPassword(event.target.value)}
                  required
                  minLength={mode === 'register' ? 6 : 1}
                  maxLength={128}
                  disabled={submitting}
                  placeholder="••••••••"
                />
              </div>

              {error ? (
                <Alert variant="destructive">
                  <AlertDescription>{error}</AlertDescription>
                </Alert>
              ) : null}

              <Button type="submit" className="h-9 w-full" disabled={submitting}>
                {submitting ? <Loader2Icon className="animate-spin" /> : null}
                {mode === 'login' ? 'Войти' : 'Создать аккаунт'}
              </Button>
            </form>
          </CardContent>
        </Card>
      </div>
    </main>
  )
}
