import { useCallback, useEffect, useState } from 'react'
import { ImagePlusIcon, LogOutIcon, RefreshCwIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Button } from '@/components/ui/button'
import { AvatarList } from '@/components/AvatarList'
import { DeleteAvatarDialog } from '@/components/DeleteAvatarDialog'
import { UploadAvatar } from '@/components/UploadAvatar'
import { ApiError, api, apiErrorMessage } from '@/api'
import { isProcessing } from '@/lib/format'
import type { Avatar, User } from '@/types'

interface DashboardProps {
  user: User
  onLogout: () => Promise<void>
  onUnauthorized: () => void
}

export function Dashboard({ user, onLogout, onUnauthorized }: DashboardProps) {
  const [avatars, setAvatars] = useState<Avatar[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<Avatar | null>(null)
  const [deleting, setDeleting] = useState(false)

  const refresh = useCallback(
    async (silent = false) => {
      if (!silent) {
        setLoading(true)
      }
      try {
        const items = await api.listAvatars()
        setAvatars(items)
        setError(null)
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          onUnauthorized()
          return
        }
        if (!silent) {
          setError(apiErrorMessage(err))
        }
      } finally {
        if (!silent) {
          setLoading(false)
        }
      }
    },
    [onUnauthorized],
  )

  useEffect(() => {
    void refresh()
  }, [refresh])

  const hasProcessing = avatars.some((avatar) => isProcessing(avatar.status))

  useEffect(() => {
    if (!hasProcessing) {
      return
    }
    const timer = window.setInterval(() => {
      void refresh(true)
    }, 2000)
    return () => window.clearInterval(timer)
  }, [hasProcessing, refresh])

  const handleUploaded = (avatar: Avatar) => {
    setAvatars((current) => [avatar, ...current.filter((item) => item.id !== avatar.id)])
  }

  const handleDeleteConfirm = async () => {
    if (!deleteTarget) {
      return
    }
    setDeleting(true)
    try {
      await api.deleteAvatar(deleteTarget.id)
      setAvatars((current) => current.filter((item) => item.id !== deleteTarget.id))
      setDeleteTarget(null)
      toast.success('Аватар удалён')
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onUnauthorized()
        return
      }
      toast.error(apiErrorMessage(err))
    } finally {
      setDeleting(false)
    }
  }

  return (
    <div className="min-h-svh bg-muted/30">
      <header className="border-b bg-background">
        <div className="mx-auto flex max-w-5xl items-center justify-between gap-4 px-4 py-3">
          <div className="flex items-center gap-2">
            <ImagePlusIcon className="size-5" />
            <span className="font-semibold tracking-tight">go-avatar</span>
          </div>
          <div className="flex items-center gap-3">
            <span className="hidden text-sm text-muted-foreground sm:inline">{user.login}</span>
            <Button variant="outline" size="sm" onClick={() => void onLogout()}>
              <LogOutIcon />
              Выйти
            </Button>
          </div>
        </div>
      </header>

      <main className="mx-auto max-w-5xl space-y-8 px-4 py-8">
        <UploadAvatar onUploaded={handleUploaded} onUnauthorized={onUnauthorized} />

        <section className="space-y-4">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div>
              <h2 className="text-lg font-semibold tracking-tight">Мои аватары</h2>
              <p className="text-sm text-muted-foreground">
                Статусы обновляются автоматически, пока идёт обработка.
              </p>
            </div>
            <Button
              variant="outline"
              size="sm"
              onClick={() => void refresh()}
              disabled={loading}
            >
              <RefreshCwIcon className={loading ? 'animate-spin' : undefined} />
              Обновить
            </Button>
          </div>

          <AvatarList
            avatars={avatars}
            loading={loading}
            error={error}
            onRetry={() => void refresh()}
            onDelete={setDeleteTarget}
            onUnauthorized={onUnauthorized}
          />
        </section>
      </main>

      <DeleteAvatarDialog
        avatar={deleteTarget}
        deleting={deleting}
        onOpenChange={(open) => {
          if (!open && !deleting) {
            setDeleteTarget(null)
          }
        }}
        onConfirm={() => void handleDeleteConfirm()}
      />
    </div>
  )
}
