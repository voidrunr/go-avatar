import type { Avatar, ShareLink, User } from './types'

export class ApiError extends Error {
  status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

async function errorFromResponse(response: Response): Promise<ApiError> {
  let message = response.statusText || 'Request failed'
  try {
    const data = (await response.json()) as { error?: unknown }
    if (typeof data.error === 'string' && data.error.trim()) {
      message = data.error
    }
  } catch {
    return new ApiError(response.status, message)
  }
  return new ApiError(response.status, message)
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const response = await fetch(path, {
    credentials: 'same-origin',
    ...init,
  })
  if (!response.ok) {
    throw await errorFromResponse(response)
  }
  if (response.status === 204) {
    return undefined as T
  }
  return (await response.json()) as T
}

function jsonRequest(body: unknown): RequestInit {
  return {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  }
}

export const api = {
  register(login: string, password: string): Promise<User> {
    return request<User>('/api/user/register', jsonRequest({ login, password }))
  },

  login(login: string, password: string): Promise<User> {
    return request<User>('/api/user/login', jsonRequest({ login, password }))
  },

  me(): Promise<User> {
    return request<User>('/api/user/me')
  },

  logout(): Promise<void> {
    return request<void>('/api/user/logout', { method: 'POST' })
  },

  listAvatars(): Promise<Avatar[]> {
    return request<Avatar[]>('/api/avatars')
  },

  uploadAvatar(file: File): Promise<Avatar> {
    const form = new FormData()
    form.append('avatar', file, file.name)
    return request<Avatar>('/api/avatars', { method: 'POST', body: form })
  },

  deleteAvatar(id: string): Promise<void> {
    return request<void>(`/api/avatars/${encodeURIComponent(id)}`, { method: 'DELETE' })
  },

  shareAvatar(id: string): Promise<ShareLink> {
    return request<ShareLink>(`/api/avatars/${encodeURIComponent(id)}/share`, {
      method: 'POST',
    })
  },

  revokeAvatarShare(id: string): Promise<void> {
    return request<void>(`/api/avatars/${encodeURIComponent(id)}/share`, {
      method: 'DELETE',
    })
  },

  async fetchAvatarContent(id: string): Promise<Blob> {
    const response = await fetch(`/api/avatars/${encodeURIComponent(id)}/content`, {
      credentials: 'same-origin',
    })
    if (!response.ok) {
      throw await errorFromResponse(response)
    }
    return response.blob()
  },

  async fetchAvatarOriginal(id: string, signal?: AbortSignal): Promise<Blob> {
    const response = await fetch(`/api/avatars/${encodeURIComponent(id)}/original`, {
      credentials: 'same-origin',
      signal,
    })
    if (!response.ok) {
      throw await errorFromResponse(response)
    }
    return response.blob()
  },
}

const errorLabels: Record<string, string> = {
  'invalid input': 'Проверьте введённые данные',
  unauthorized: 'Требуется вход в аккаунт',
  forbidden: 'Нет доступа к этому аватару',
  'not found': 'Аватар не найден',
  conflict: 'Логин уже занят',
  'avatar not ready': 'Аватар ещё обрабатывается',
  'unsupported media type': 'Поддерживаются только JPEG, PNG и GIF',
  'rate limited': 'Слишком много запросов, попробуйте позже',
  'file too large': 'Файл превышает допустимый размер',
}

export function apiErrorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    return errorLabels[error.message] ?? 'Не удалось выполнить запрос'
  }
  if (error instanceof Error && error.message) {
    return error.message
  }
  return 'Не удалось выполнить запрос'
}
