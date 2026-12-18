import { ImageIcon, RefreshCwIcon } from 'lucide-react'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import { AvatarCard } from '@/components/AvatarCard'
import type { Avatar } from '@/types'

interface AvatarListProps {
  avatars: Avatar[]
  loading: boolean
  error: string | null
  onRetry: () => void
  onDelete: (avatar: Avatar) => void
  onUnauthorized: () => void
}

export function AvatarList({
  avatars,
  loading,
  error,
  onRetry,
  onDelete,
  onUnauthorized,
}: AvatarListProps) {
  if (loading && avatars.length === 0) {
    return (
      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
        {[0, 1, 2].map((item) => (
          <Card key={item} size="sm">
            <CardContent className="space-y-4">
              <div className="flex gap-3">
                <Skeleton className="size-16 rounded-full" />
                <div className="flex-1 space-y-2">
                  <Skeleton className="h-4 w-32" />
                  <Skeleton className="h-3 w-24" />
                  <Skeleton className="h-5 w-20 rounded-3xl" />
                </div>
              </div>
              <Skeleton className="ml-auto h-7 w-24" />
            </CardContent>
          </Card>
        ))}
      </div>
    )
  }

  if (error) {
    return (
      <Alert variant="destructive">
        <AlertDescription className="flex flex-wrap items-center justify-between gap-3">
          <span>{error}</span>
          <Button variant="outline" size="sm" onClick={onRetry}>
            <RefreshCwIcon />
            Повторить
          </Button>
        </AlertDescription>
      </Alert>
    )
  }

  if (avatars.length === 0) {
    return (
      <Card>
        <CardContent className="flex flex-col items-center gap-3 py-8 text-center">
          <div className="flex size-12 items-center justify-center rounded-full bg-muted">
            <ImageIcon className="size-6 text-muted-foreground" />
          </div>
          <div className="space-y-1">
            <p className="font-medium">Аватаров пока нет</p>
            <p className="text-sm text-muted-foreground">
              Загрузите первое изображение — оно появится здесь после обработки.
            </p>
          </div>
        </CardContent>
      </Card>
    )
  }

  return (
    <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
      {avatars.map((avatar) => (
        <AvatarCard
          key={avatar.id}
          avatar={avatar}
          onDelete={onDelete}
          onUnauthorized={onUnauthorized}
        />
      ))}
    </div>
  )
}
