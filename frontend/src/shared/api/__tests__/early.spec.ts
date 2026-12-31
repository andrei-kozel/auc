import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { api } from '../http'
import { askEarly, getEarly } from '../early'

const get = vi.spyOn(api, 'get')

beforeEach(() => {
  vi.useFakeTimers()
  let n = 0
  get.mockReset().mockImplementation(() => Promise.resolve((n += 1)) as never)
})
afterEach(() => vi.useRealTimers())

describe('early answers', () => {
  it('uses the answer asked for early, once', async () => {
    askEarly('/a')
    await expect(getEarly('/a')).resolves.toBe(1)
    expect(get).toHaveBeenCalledTimes(1)
    await expect(getEarly('/a')).resolves.toBe(2)
  })

  it('asks again when the early answer is old', async () => {
    askEarly('/a')
    vi.advanceTimersByTime(10_000)
    await expect(getEarly('/a')).resolves.toBe(2)
  })

  it('hands a failure to the page that takes it', async () => {
    get.mockImplementationOnce(() => Promise.reject(new Error('offline')))
    askEarly('/a')
    await expect(getEarly('/a')).rejects.toThrow('offline')
    await expect(getEarly('/a')).resolves.toBe(1)
  })
})
