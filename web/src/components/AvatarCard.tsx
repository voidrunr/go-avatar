import { useCallback, useEffect, useState } from 'react'
import { EyeIcon, ImageIcon, Share2Icon, Trash2Icon } from 'lucide-react'
import { Avatar, AvatarFallback, AvatarImage } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { AvatarViewerDialog } from '@/components/AvatarViewerDialog'
import { ShareAvatarDialog } from '@/components/ShareAvatarDialog'
import { ApiError, api } from '@/api'
import { formatBytes, formatDate, statusLabels, statusVariants } from '@/lib/format'
import type { Avatar as AvatarModel } from '@/types'

interface AvatarCardProps {
  avatar: AvatarModel
  onDelete: (avatar: AvatarModel) => void
  onUnauthorized: () => void
}

export function AvatarCard({ avatar, onDelete, onUnauthorized }: AvatarCardProps) {
  const [previewUrl, setPreviewUrl] = useState<string | null>(null)
  const [previewFailed, setPreviewFailed] = useState(false)
  const [shareOpen, setShareOpen] = useState(false)
  const [viewerOpen, setViewerOpen] = useState(false)

  const handleShareOpenChange = useCallback((open: boolean) => {
    setShareOpen(open)
  }, [])

  const handleViewerOpenChange = useCallback((open: boolean) => {
    setViewerOpen(open)
  }, [])

  useEffect(() => {
    let cancelled = false
    let objectUrl: string | null = null
    setPreviewUrl(null)
    setPreviewFailed(false)

    api
      .fetchAvatarContent(avatar.id)
      .then((blob) => {
        const nextUrl = URL.createObjectURL(blob)
        objectUrl = nextUrl
        if (cancelled) {
          URL.revokeObjectURL(nextUrl)
          return
        }
        setPreviewUrl(nextUrl)
      })
      .catch((error: unknown) => {
        if (cancelled) {
          return
        }
        if (error instanceof ApiError && error.status === 401) {
          onUnauthorized()
          return
        }
        setPreviewFailed(true)
      })

    return () => {
      cancelled = true
      if (objectUrl) {
        URL.revokeObjectURL(objectUrl)
      }
    }
  }, [avatar.id, avatar.status, avatar.updated_at, onUnauthorized])

  return (
    <>
      <Card
        size="sm"
        className="cursor-pointer transition-colors hover:bg-muted/30"
        onClick={() => setViewerOpen(true)}
      >
        <CardContent className="space-y-4">
          <button
            type="button"
            aria-label={`Открыть оригинал аватара ${avatar.original_name}`}
            className="group flex w-full items-start gap-3 rounded-lg text-left outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2"
            onClick={(event) => {
              event.stopPropagation()
              setViewerOpen(true)
            }}
          >
            <span className="relative shrink-0">
              <Avatar className="size-16">
                {previewUrl ? <AvatarImage src={previewUrl} alt={avatar.original_name} /> : null}
                <AvatarFallback>
                  <ImageIcon className="size-6" />
                </AvatarFallback>
              </Avatar>
              <span className="absolute inset-0 flex items-center justify-center rounded-full bg-black/40 opacity-0 transition-opacity group-hover:opacity-100 group-focus-visible:opacity-100">
                <EyeIcon className="size-4 text-white" />
              </span>
            </span>

            <div className="min-w-0 flex-1 space-y-1.5">
              <p className="truncate font-medium" title={avatar.original_name}>
                {avatar.original_name}
              </p>
              <p className="text-xs text-muted-foreground">
                {formatBytes(avatar.size)} · {formatDate(avatar.created_at)}
              </p>
              <Badge variant={statusVariants[avatar.status]}>{statusLabels[avatar.status]}</Badge>
            </div>
          </button>

          {previewFailed ? (
            <p className="text-xs text-destructive">Не удалось загрузить превью</p>
          ) : null}

          {avatar.status === 'failed' && avatar.error ? (
            <p className="text-xs break-words text-destructive">{avatar.error}</p>
          ) : null}

          <div className="flex flex-wrap justify-end gap-2">
            <Button
              variant="outline"
              size="sm"
              disabled={avatar.status !== 'ready'}
              title={
                avatar.status !== 'ready' ? 'Ссылка будет доступна после обработки' : undefined
              }
              onClick={(event) => {
                event.stopPropagation()
                setShareOpen(true)
              }}
            >
              <Share2Icon />
              Поделиться
            </Button>
            <Button
              variant="outline"
              size="sm"
              onClick={(event) => {
                event.stopPropagation()
                onDelete(avatar)
              }}
            >
              <Trash2Icon />
              Удалить
            </Button>
          </div>
        </CardContent>
      </Card>
      <AvatarViewerDialog
        avatar={viewerOpen ? avatar : null}
        onOpenChange={handleViewerOpenChange}
        onUnauthorized={onUnauthorized}
      />
      <ShareAvatarDialog
        avatar={shareOpen ? avatar : null}
        onOpenChange={handleShareOpenChange}
        onUnauthorized={onUnauthorized}
      />
    </>
  )
}
