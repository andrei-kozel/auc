import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { captureInviteToken, clearInviteToken, readInviteToken } from '../inviteToken'

const token = 'A'.repeat(43)

beforeEach(() => {
  sessionStorage.clear()
})
afterEach(() => {
  window.history.replaceState(null, '', '/')
})

describe('captureInviteToken', () => {
  it('stores the token and strips the fragment from the address bar', () => {
    window.history.replaceState(null, '', `/invite#t=${token}`)
    captureInviteToken()
    expect(readInviteToken()).toBe(token)
    expect(window.location.href).not.toContain('#')
    expect(window.location.pathname).toBe('/invite')
    expect(window.location.href).not.toContain(token)
  })

  it('leaves other paths untouched', () => {
    window.history.replaceState(null, '', `/settings#t=${token}`)
    captureInviteToken()
    expect(readInviteToken()).toBeNull()
    expect(window.location.hash).toBe(`#t=${token}`)
  })

  it('stores nothing without t=', () => {
    window.history.replaceState(null, '', '/invite#x=1')
    captureInviteToken()
    expect(readInviteToken()).toBeNull()
    expect(window.location.hash).toBe('')
  })

  it('keeps an existing token when a revisit has no fragment', () => {
    sessionStorage.setItem('auc.invite', token)
    window.history.replaceState(null, '', '/invite')
    captureInviteToken()
    expect(readInviteToken()).toBe(token)
  })

  it('clears the token', () => {
    sessionStorage.setItem('auc.invite', token)
    clearInviteToken()
    expect(readInviteToken()).toBeNull()
  })
})
