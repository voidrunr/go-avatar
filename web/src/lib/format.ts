import type { AvatarStatus } from '@/types'

export const statusLabels: Record<AvatarStatus, string> = {
  pending: 'В очереди',
  processing: 'Обработка',
  ready: 'Готов',
  failed: 'Ошибка',
}

export const statusVariants: Record<
  AvatarStatus,
  'default' | 'secondary' | 'destructive' | 'outline'
> = {
  pending: 'secondary',
  processing: 'outline',
  ready: 'default',
  failed: 'destructive',
}

export function isProcessing(status: AvatarStatus): boolean {
  return status === 'pending' || status === 'processing'
}

export function formatBytes(bytes: number): string {
  if (bytes < 1024) {
    return `${bytes} Б`
  }
  if (bytes < 1024 * 1024) {
    return `${(bytes / 1024).toFixed(1)} КБ`
  }
  return `${(bytes / (1024 * 1024)).toFixed(1)} МБ`
}

export function formatDate(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) {
    return value
  }
  return new Intl.DateTimeFormat('ru-RU', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
    hour: '2-digit',
    minute: '2-digit',
  }).format(date)
}
