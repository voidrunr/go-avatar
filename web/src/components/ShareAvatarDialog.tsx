import { useEffect, useState } from 'react'
import { CheckIcon, CopyIcon, Loader2Icon, RefreshCwIcon, UnlinkIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { ApiError, api, apiErrorMessage } from '@/api'
import type { Avatar } from '@/types'

const shareInputId = 'share-avatar-link'

interface ShareAvatarDialogProps {
  avatar: Avatar | null
  onOpenChange: (open: boolean) => void
  onUnauthorized: () => void
}

export function ShareAvatarDialog({
  avatar,
  onOpenChange,
  onUnauthorized,
}: ShareAvatarDialogProps) {
  const [link, setLink] = useState('')
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [copied, setCopied] = useState(false)
  const [confirmingRevoke, setConfirmingRevoke] = useState(false)
  const [revoking, setRevoking] = useState(false)
  const [retryKey, setRetryKey] = useState(0)

  const avatarId = avatar?.id

  useEffect(() => {
    if (!avatarId) {
      return
    }
    let cancelled = false
    setLink('')
    setError(null)
    setCopied(false)
    setConfirmingRevoke(false)
    setLoading(true)

    api
      .shareAvatar(avatarId)
      .then(({ path }) => {
        if (cancelled) {
          return
        }
        setLink(new URL(path, window.location.origin).toString())
      })
      .catch((err: unknown) => {
        if (cancelled) {
          return
        }
        if (err instanceof ApiError && err.status === 401) {
          onUnauthorized()
          return
        }
        setError(apiErrorMessage(err))
      })
      .finally(() => {
        if (!cancelled) {
          setLoading(false)
        }
      })

    return () => {
      cancelled = true
    }
  }, [avatarId, onUnauthorized, retryKey])

  if (!avatar || !avatarId) {
    return null
  }

  const handleCopy = async () => {
    if (!link) {
      return
    }
    let copiedOk = false
    if (navigator.clipboard?.writeText) {
      try {
        await navigator.clipboard.writeText(link)
        copiedOk = true
      } catch {
        copiedOk = false
      }
    }
    if (!copiedOk) {
      const input = document.getElementById(shareInputId)
      if (input instanceof HTMLInputElement) {
        input.focus()
        input.select()
        try {
          copiedOk = document.execCommand('copy')
        } catch {
          copiedOk = false
        }
      }
    }
    if (copiedOk) {
      setCopied(true)
      toast.success('Ссылка скопирована')
    } else {
      setError('Не удалось скопировать автоматически — выделите ссылку и скопируйте вручную')
    }
  }

  const handleRevoke = async () => {
    setRevoking(true)
    try {
      await api.revokeAvatarShare(avatarId)
      toast.success('Ссылка отозвана')
      onOpenChange(false)
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onUnauthorized()
        return
      }
      toast.error(apiErrorMessage(err))
      setConfirmingRevoke(false)
    } finally {
      setRevoking(false)
    }
  }

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Поделиться аватаром</DialogTitle>
          <DialogDescription>
            Публичная ссылка на обработанный JPEG открывается без входа в аккаунт. Она действует
            до отзыва или удаления аватара.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-2">
          <div className="flex gap-2">
            <Input
              id={shareInputId}
              aria-label="Публичная ссылка на аватар"
              readOnly
              value={link}
              placeholder={loading ? 'Создаём ссылку…' : 'Ссылка недоступна'}
              onFocus={(event) => event.currentTarget.select()}
            />
            <Button
              variant="outline"
              size="sm"
              onClick={() => void handleCopy()}
              disabled={!link || loading}
            >
              {copied ? <CheckIcon /> : <CopyIcon />}
              {copied ? 'Скопировано' : 'Скопировать'}
            </Button>
          </div>
          {error ? (
            <div className="flex flex-wrap items-center gap-2">
              <p role="alert" className="text-xs text-destructive">
                {error}
              </p>
              {!loading ? (
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => setRetryKey((value) => value + 1)}
                >
                  <RefreshCwIcon />
                  Повторить
                </Button>
              ) : null}
            </div>
          ) : null}
        </div>

        <DialogFooter>
          {confirmingRevoke ? (
            <>
              <p className="mr-auto self-center text-xs text-muted-foreground">
                Старая ссылка перестанет работать.
              </p>
              <Button
                variant="outline"
                onClick={() => setConfirmingRevoke(false)}
                disabled={revoking}
              >
                Отмена
              </Button>
              <Button
                variant="destructive"
                onClick={() => void handleRevoke()}
                disabled={revoking}
              >
                {revoking ? <Loader2Icon className="animate-spin" /> : <UnlinkIcon />}
                Отозвать
              </Button>
            </>
          ) : (
            <>
              <Button variant="outline" onClick={() => onOpenChange(false)}>
                Закрыть
              </Button>
              <Button
                variant="destructive"
                onClick={() => setConfirmingRevoke(true)}
                disabled={!link || loading || revoking}
              >
                <UnlinkIcon />
                Отозвать ссылку
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
