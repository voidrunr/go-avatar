import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import App from './App'
import type { Avatar, User } from './types'

const USER: User = {
  id: 'user-1',
  login: 'alice',
  created_at: '2026-01-02T03:04:05Z',
}

function makeAvatar(overrides: Partial<Avatar> = {}): Avatar {
  return {
    id: 'avatar-1',
    user_id: USER.id,
    status: 'ready',
    original_name: 'cat.png',
    content_type: 'image/png',
    size: 2048,
    created_at: '2026-01-02T03:04:05Z',
    updated_at: '2026-01-02T03:04:06Z',
    ...overrides,
  }
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json' },
  })
}

function blobResponse(contentType = 'image/png'): Response {
  return new Response(new Blob(['image-bytes'], { type: contentType }), {
    status: 200,
    headers: { 'Content-Type': contentType },
  })
}

function methodOf(init?: RequestInit): string {
  return (init?.method ?? 'GET').toUpperCase()
}

function installFetch(
  handler: (url: string, init?: RequestInit) => Response | Promise<Response>,
) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const url =
      typeof input === 'string'
        ? input
        : input instanceof URL
          ? input.toString()
          : input.url
    return handler(url, init)
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function expectNoAuthorization(fetchMock: ReturnType<typeof installFetch>): void {
  for (const [, init] of fetchMock.mock.calls) {
    expect(new Headers(init?.headers).has('Authorization')).toBe(false)
  }
}

beforeEach(() => {
  window.localStorage.clear()
  window.sessionStorage.clear()
  vi.mocked(URL.createObjectURL).mockClear()
  vi.mocked(URL.revokeObjectURL).mockClear()
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('App', () => {
  it('restores the cookie session, shows avatars and previews, and stores no tokens', async () => {
    const avatar = makeAvatar()
    const fetchMock = installFetch((url, init) => {
      if (url === '/api/user/me' && methodOf(init) === 'GET') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && methodOf(init) === 'GET') {
        return jsonResponse([avatar])
      }
      if (url === '/api/avatars/avatar-1/content') {
        return blobResponse()
      }
      throw new Error(`Unexpected request: ${methodOf(init)} ${url}`)
    })

    const { unmount } = render(<App />)

    expect(await screen.findByText('alice')).toBeInTheDocument()
    expect(await screen.findByText('cat.png')).toBeInTheDocument()
    await waitFor(() => {
      expect(fetchMock).toHaveBeenCalledWith(
        '/api/avatars/avatar-1/content',
        expect.objectContaining({ credentials: 'same-origin' }),
      )
    })
    await waitFor(() => {
      expect(URL.createObjectURL).toHaveBeenCalled()
    })

    expect(window.localStorage.length).toBe(0)
    expect(window.sessionStorage.length).toBe(0)
    expect(document.cookie).not.toMatch(/token/i)
    expectNoAuthorization(fetchMock)

    unmount()
    expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:preview')
  })

  it('logs in with the cookie endpoint and renders the dashboard', async () => {
    const fetchMock = installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse({ error: 'unauthorized' }, 401)
      }
      if (url === '/api/user/login' && method === 'POST') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && method === 'GET') {
        return jsonResponse([])
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    const user = userEvent.setup()
    render(<App />)

    await user.type(await screen.findByLabelText('Логин'), 'alice')
    await user.type(screen.getByLabelText('Пароль'), 'secret123')
    await user.click(screen.getByRole('button', { name: 'Войти' }))

    expect(await screen.findByText('Аватаров пока нет')).toBeInTheDocument()

    const loginCall = fetchMock.mock.calls.find(([url]) => url === '/api/user/login')
    expect(loginCall).toBeDefined()
    expect(loginCall?.[1]).toEqual(
      expect.objectContaining({
        method: 'POST',
        credentials: 'same-origin',
        body: JSON.stringify({ login: 'alice', password: 'secret123' }),
      }),
    )
    expect(new Headers(loginCall?.[1]?.headers).get('Content-Type')).toBe('application/json')
    expect(window.localStorage.length).toBe(0)
    expect(window.sessionStorage.length).toBe(0)
    expectNoAuthorization(fetchMock)
  })

  it('switches to registration and creates an account', async () => {
    const registeredUser = { ...USER, login: 'newuser' }
    const fetchMock = installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse({ error: 'unauthorized' }, 401)
      }
      if (url === '/api/user/register' && method === 'POST') {
        return jsonResponse(registeredUser, 201)
      }
      if (url === '/api/avatars' && method === 'GET') {
        return jsonResponse([])
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    const user = userEvent.setup()
    render(<App />)

    await screen.findByLabelText('Логин')
    await user.click(screen.getByRole('tab', { name: 'Регистрация' }))
    await user.type(screen.getByLabelText('Логин'), 'newuser')
    await user.type(screen.getByLabelText('Пароль'), 'secret123')
    await user.click(screen.getByRole('button', { name: 'Создать аккаунт' }))

    expect(await screen.findByText('newuser')).toBeInTheDocument()
    const registerCall = fetchMock.mock.calls.find(
      ([url]) => url === '/api/user/register',
    )
    expect(registerCall?.[1]).toEqual(
      expect.objectContaining({
        method: 'POST',
        credentials: 'same-origin',
        body: JSON.stringify({ login: 'newuser', password: 'secret123' }),
      }),
    )
  })

  it('uploads an avatar as multipart FormData and displays the pending card', async () => {
    const pendingAvatar = makeAvatar({ status: 'pending' })
    const fetchMock = installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && method === 'GET') {
        return jsonResponse([])
      }
      if (url === '/api/avatars' && method === 'POST') {
        return jsonResponse(pendingAvatar, 201)
      }
      if (url === '/api/avatars/avatar-1/content' && method === 'GET') {
        return blobResponse()
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    const user = userEvent.setup()
    render(<App />)

    expect(await screen.findByText('Аватаров пока нет')).toBeInTheDocument()

    const file = new File(['avatar-bytes'], 'cat.png', { type: 'image/png' })
    await user.upload(screen.getByLabelText('Файл изображения'), file)
    await user.click(screen.getByRole('button', { name: 'Загрузить' }))

    expect(await screen.findByText('В очереди')).toBeInTheDocument()

    const uploadCall = fetchMock.mock.calls.find(
      ([url, init]) => url === '/api/avatars' && methodOf(init) === 'POST',
    )
    expect(uploadCall?.[1]?.credentials).toBe('same-origin')
    expect(uploadCall?.[1]?.body).toBeInstanceOf(FormData)
    const uploaded = (uploadCall?.[1]?.body as FormData).get('avatar')
    expect(uploaded).toBeInstanceOf(File)
    expect((uploaded as File).name).toBe('cat.png')
  })

  it('polls the avatar list while pending and stops after the avatar is ready', async () => {
    let listCalls = 0
    const pendingAvatar = makeAvatar({ status: 'pending' })
    const readyAvatar = makeAvatar({
      status: 'ready',
      updated_at: '2026-01-02T03:04:08Z',
    })
    installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && method === 'GET') {
        listCalls += 1
        return jsonResponse([listCalls === 1 ? pendingAvatar : readyAvatar])
      }
      if (url === '/api/avatars/avatar-1/content') {
        return blobResponse()
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    const intervalSpy = vi.spyOn(window, 'setInterval')
    const clearSpy = vi.spyOn(window, 'clearInterval')
    render(<App />)

    expect(await screen.findByText('В очереди')).toBeInTheDocument()
    await waitFor(() => {
      expect(intervalSpy).toHaveBeenCalledWith(expect.any(Function), 2000)
    })

    const intervalCall = intervalSpy.mock.calls.find(([, delay]) => delay === 2000)
    const poll = intervalCall?.[0] as (() => void) | undefined
    expect(poll).toBeDefined()
    await act(async () => {
      poll?.()
      await Promise.resolve()
    })

    expect(await screen.findByText('Готов')).toBeInTheDocument()
    expect(listCalls).toBe(2)
    await waitFor(() => {
      expect(clearSpy).toHaveBeenCalled()
    })

    intervalSpy.mockRestore()
    clearSpy.mockRestore()
  })

  it('deletes an avatar after confirmation in the dialog', async () => {
    let deleted = false
    const fetchMock = installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && method === 'GET') {
        return jsonResponse(deleted ? [] : [makeAvatar()])
      }
      if (url === '/api/avatars/avatar-1/content' && method === 'GET') {
        return blobResponse()
      }
      if (url === '/api/avatars/avatar-1' && method === 'DELETE') {
        deleted = true
        return new Response(null, { status: 204 })
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    const user = userEvent.setup()
    render(<App />)

    expect(await screen.findByText('cat.png')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Удалить' }))

    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/Файл «cat.png»/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Удалить' }))

    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })
    expect(await screen.findByText('Аватаров пока нет')).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/avatars/avatar-1',
      expect.objectContaining({ method: 'DELETE', credentials: 'same-origin' }),
    )
  })

  it('shares a ready avatar, copies the link, and revokes it', async () => {
    let revoked = false
    const fetchMock = installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && method === 'GET') {
        return jsonResponse([makeAvatar()])
      }
      if (url === '/api/avatars/avatar-1/content' && method === 'GET') {
        return blobResponse()
      }
      if (url === '/api/avatars/avatar-1/share' && method === 'POST') {
        return jsonResponse({
          path: revoked
            ? '/api/share/avatars/share-token-2'
            : '/api/share/avatars/share-token-1',
        })
      }
      if (url === '/api/avatars/avatar-1/share' && method === 'DELETE') {
        revoked = true
        return new Response(null, { status: 204 })
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    const user = userEvent.setup()
    const writeText = vi.spyOn(navigator.clipboard, 'writeText')
    render(<App />)

    expect(await screen.findByText('cat.png')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Поделиться' }))

    const dialog = await screen.findByRole('dialog')
    const input = within(dialog).getByLabelText('Публичная ссылка на аватар')
    const firstUrl = new URL(
      '/api/share/avatars/share-token-1',
      window.location.origin,
    ).toString()
    await waitFor(() => {
      expect(input).toHaveValue(firstUrl)
    })
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/avatars/avatar-1/share',
      expect.objectContaining({ method: 'POST', credentials: 'same-origin' }),
    )

    await user.click(within(dialog).getByRole('button', { name: 'Скопировать' }))
    expect(writeText).toHaveBeenCalledWith(firstUrl)
    expect(
      await within(dialog).findByRole('button', { name: 'Скопировано' }),
    ).toBeInTheDocument()

    await user.click(within(dialog).getByRole('button', { name: 'Отозвать ссылку' }))
    expect(within(dialog).getByText('Старая ссылка перестанет работать.')).toBeInTheDocument()
    await user.click(within(dialog).getByRole('button', { name: 'Отозвать' }))

    await waitFor(() => {
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    })
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/avatars/avatar-1/share',
      expect.objectContaining({ method: 'DELETE', credentials: 'same-origin' }),
    )

    await user.click(screen.getByRole('button', { name: 'Поделиться' }))
    const reopened = await screen.findByRole('dialog')
    const secondUrl = new URL(
      '/api/share/avatars/share-token-2',
      window.location.origin,
    ).toString()
    await waitFor(() => {
      expect(within(reopened).getByLabelText('Публичная ссылка на аватар')).toHaveValue(secondUrl)
    })
    writeText.mockRestore()
  })

  it('disables sharing until the avatar is ready', async () => {
    const fetchMock = installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && method === 'GET') {
        return jsonResponse([makeAvatar({ status: 'failed', error: 'broken image' })])
      }
      if (url === '/api/avatars/avatar-1/content' && method === 'GET') {
        return blobResponse()
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    render(<App />)

    expect(await screen.findByText('cat.png')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Поделиться' })).toBeDisabled()
    expect(fetchMock).not.toHaveBeenCalledWith(
      '/api/avatars/avatar-1/share',
      expect.anything(),
    )
  })

  it('logs out through the cookie endpoint and returns to the auth form', async () => {
    const fetchMock = installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && method === 'GET') {
        return jsonResponse([])
      }
      if (url === '/api/user/logout' && method === 'POST') {
        return new Response(null, { status: 204 })
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    const user = userEvent.setup()
    render(<App />)

    expect(await screen.findByText('alice')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Выйти' }))

    expect(await screen.findByLabelText('Логин')).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/user/logout',
      expect.objectContaining({ method: 'POST', credentials: 'same-origin' }),
    )
  })

  it('returns to the auth form when a protected request responds with 401', async () => {
    installFetch((url, init) => {
      const method = methodOf(init)
      if (url === '/api/user/me' && method === 'GET') {
        return jsonResponse(USER)
      }
      if (url === '/api/avatars' && method === 'GET') {
        return jsonResponse({ error: 'unauthorized' }, 401)
      }
      throw new Error(`Unexpected request: ${method} ${url}`)
    })
    render(<App />)

    expect(await screen.findByLabelText('Логин')).toBeInTheDocument()
    expect(screen.queryByText('Мои аватары')).not.toBeInTheDocument()
  })
})
