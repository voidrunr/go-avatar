import { useEffect, useState } from 'react'
import { ImageOffIcon, Loader2Icon, RefreshCwIcon } from 'lucide-react'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { ApiError, api, apiErrorMessage } from '@/api'
import { formatBytes, formatDate, statusLabels } from '@/lib/format'
import type { Avatar } from '@/types'

interface AvatarViewerDialogProps {
  avatar: Avatar | null
  onOpenChange: (open: boolean) => void
  onUnauthorized: () => void
}

export function AvatarViewerDialog({
  avatar,
  onOpenChange,
  onUnauthorized,
}: AvatarViewerDialogProps) {
  const [imageUrl, setImageUrl] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [retryKey, setRetryKey] = useState(0)

  const avatarId = avatar?.id

  useEffect(() => {
    if (!avatarId) {
      return
    }

    const controller = new AbortController()
    let objectUrl: string | null = null
    let active = true

    setImageUrl(null)
    setError(null)
    setLoading(true)

    api
      .fetchAvatarOriginal(avatarId, controller.signal)
      .then((blob) => {
        const nextUrl = URL.createObjectURL(blob)
        objectUrl = nextUrl
        if (!active) {
          URL.revokeObjectURL(nextUrl)
          return
        }
        setImageUrl(nextUrl)
      })
      .catch((err: unknown) => {
        if (!active || controller.signal.aborted) {
          return
        }
        if (err instanceof ApiError && err.status === 401) {
          onUnauthorized()
          return
        }
        setError(apiErrorMessage(err))
      })
      .finally(() => {
        if (active) {
          setLoading(false)
        }
      })

    return () => {
      active = false
      controller.abort()
      if (objectUrl) {
        URL.revokeObjectURL(objectUrl)
      }
    }
  }, [avatarId, onUnauthorized, retryKey])

  if (!avatar || !avatarId) {
    return null
  }

  return (
    <Dialog open onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-5xl">
        <DialogHeader>
          <DialogTitle className="truncate pr-8" title={avatar.original_name}>
            {avatar.original_name}
          </DialogTitle>
          <DialogDescription>
            {statusLabels[avatar.status]} · {formatBytes(avatar.size)} ·{' '}
            {formatDate(avatar.created_at)}
          </DialogDescription>
        </DialogHeader>

        <div className="flex min-h-56 items-center justify-center overflow-auto rounded-lg bg-muted/30 p-3">
          {loading ? (
            <div className="flex items-center gap-2 text-sm text-muted-foreground">
              <Loader2Icon className="size-4 animate-spin" />
              Загрузка оригинала…
            </div>
          ) : null}

          {!loading && error ? (
            <div className="flex flex-col items-center gap-3 text-center">
              <ImageOffIcon className="size-8 text-muted-foreground" />
              <p role="alert" className="text-sm text-destructive">
                {error}
              </p>
              <Button variant="outline" size="sm" onClick={() => setRetryKey((value) => value + 1)}>
                <RefreshCwIcon />
                Повторить
              </Button>
            </div>
          ) : null}

          {!loading && !error && imageUrl ? (
            <img
              src={imageUrl}
              alt={avatar.original_name}
              className="max-h-[75vh] max-w-full object-contain"
            />
          ) : null}
        </div>

        <DialogFooter>
          <Button variant="outline" onClick={() => onOpenChange(false)}>
            Закрыть
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
