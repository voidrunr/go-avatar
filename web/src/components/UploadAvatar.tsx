import { useRef, useState, type FormEvent } from 'react'
import { Loader2Icon, UploadIcon } from 'lucide-react'
import { toast } from 'sonner'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { ApiError, api, apiErrorMessage } from '@/api'
import { formatBytes } from '@/lib/format'
import type { Avatar } from '@/types'

const MAX_UPLOAD_BYTES = 5 * 1024 * 1024

interface UploadAvatarProps {
  onUploaded: (avatar: Avatar) => void
  onUnauthorized: () => void
}

export function UploadAvatar({ onUploaded, onUnauthorized }: UploadAvatarProps) {
  const inputRef = useRef<HTMLInputElement>(null)
  const [file, setFile] = useState<File | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [uploading, setUploading] = useState(false)

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    if (!file) {
      setError('Выберите файл изображения')
      return
    }
    if (file.size > MAX_UPLOAD_BYTES) {
      setError('Файл не должен превышать 5 МБ')
      return
    }

    setError(null)
    setUploading(true)
    try {
      const avatar = await api.uploadAvatar(file)
      onUploaded(avatar)
      toast.success('Аватар загружен и отправлен на обработку')
      setFile(null)
      if (inputRef.current) {
        inputRef.current.value = ''
      }
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onUnauthorized()
        return
      }
      const message = apiErrorMessage(err)
      setError(message)
      toast.error(message)
    } finally {
      setUploading(false)
    }
  }

  return (
    <Card>
      <CardHeader>
        <CardTitle>Загрузить аватар</CardTitle>
        <CardDescription>Поддерживаются JPEG, PNG и GIF размером до 5 МБ.</CardDescription>
      </CardHeader>
      <CardContent>
        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="space-y-2">
            <Label htmlFor="avatar-file">Файл изображения</Label>
            <Input
              ref={inputRef}
              id="avatar-file"
              name="avatar"
              type="file"
              accept="image/jpeg,image/png,image/gif"
              onChange={(event) => {
                setFile(event.target.files?.[0] ?? null)
                setError(null)
              }}
              disabled={uploading}
              className="cursor-pointer"
            />
            {file ? (
              <p className="text-xs text-muted-foreground">
                {file.name} · {formatBytes(file.size)}
              </p>
            ) : null}
          </div>

          {error ? (
            <Alert variant="destructive">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          ) : null}

          <Button type="submit" disabled={!file || uploading}>
            {uploading ? <Loader2Icon className="animate-spin" /> : <UploadIcon />}
            {uploading ? 'Загрузка…' : 'Загрузить'}
          </Button>
        </form>
      </CardContent>
    </Card>
  )
}
