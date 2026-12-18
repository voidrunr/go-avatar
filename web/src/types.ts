export type AvatarStatus = 'pending' | 'processing' | 'ready' | 'failed'

export interface User {
  id: string
  login: string
  created_at: string
}

export interface Avatar {
  id: string
  user_id: string
  status: AvatarStatus
  original_name: string
  content_type: string
  size: number
  error?: string
  created_at: string
  updated_at: string
}

export interface ShareLink {
  path: string
}
