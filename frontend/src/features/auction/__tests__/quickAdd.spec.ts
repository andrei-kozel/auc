import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { deferred, json } from '@/__tests__/fetchMock'
import { cleanup, commands, mountBoard } from './boardHarness'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

/** A command endpoint whose answers the test releases one by one. */
function delayedCommands() {
  const answers: ReturnType<typeof deferred<Response>>[] = []
  return {
    answers,
    route: () => {
      const answer = deferred<Response>()
      answers.push(answer)
      return answer.promise
    },
  }
}

describe('quick successive adds (QA BUG-04)', () => {
  it('sends every lot typed while the previous add is in flight and loses no text', async () => {
    const slow = delayedCommands()
    const { wrapper, api } = await mountBoard({
      routes: { 'POST /api/v1/auctions/auc-1/commands': slow.route },
    })
    const nameInput = wrapper.get('input[data-test="add-lot-name"]')
    const form = wrapper.get('[data-test="add-lot-form"]')
    for (const name of ['Quick 1', 'Quick 2', 'Quick 3']) {
      await nameInput.setValue(name)
      await form.trigger('submit')
      // Cleared at once, ready for the next one, while the add is still in flight.
      expect((nameInput.element as HTMLInputElement).value).toBe('')
    }
    await nameInput.setValue('Typed B')
    slow.answers.forEach((answer, i) =>
      answer.resolve(json(200, { seq: 20 + i, firstSeq: 20 + i })),
    )
    await flushPromises()
    expect(commands(api.requests).map((c) => (c.payload as { name: string }).name)).toEqual([
      'Quick 1',
      'Quick 2',
      'Quick 3',
    ])
    // The answers did not wipe what the user typed meanwhile.
    expect((nameInput.element as HTMLInputElement).value).toBe('Typed B')
  })

  it('gives the text back when an add fails and nothing new was typed', async () => {
    const slow = delayedCommands()
    const { wrapper } = await mountBoard({
      routes: { 'POST /api/v1/auctions/auc-1/commands': slow.route },
    })
    await wrapper.get('input[data-test="add-lot-name"]').setValue('Silksong')
    await wrapper.get('input[data-test="add-lot-amount"]').setValue('300')
    await wrapper.get('[data-test="add-lot-form"]').trigger('submit')
    slow.answers[0]!.resolve(json(409, { code: 'limit', message: 'x', limit: 'lots' }))
    await flushPromises()
    expect((wrapper.get('input[data-test="add-lot-name"]').element as HTMLInputElement).value).toBe(
      'Silksong',
    )
    expect(
      (wrapper.get('input[data-test="add-lot-amount"]').element as HTMLInputElement).value,
    ).toBe('300')
  })

  it('queue entry: clears at once, sends all, keeps text typed meanwhile', async () => {
    const slow = delayedCommands()
    const { wrapper, api } = await mountBoard({
      routes: { 'POST /api/v1/auctions/auc-1/commands': slow.route },
    })
    await wrapper.get('[data-test="queue-add-toggle"]').trigger('click')
    await flushPromises()
    const amount = wrapper.get('input[data-test="queue-add-amount"]')
    const nick = wrapper.get('input[data-test="queue-add-nickname"]')
    for (const [who, value] of [
      ['a', '10'],
      ['b', '20'],
    ] as const) {
      await nick.setValue(who)
      await amount.setValue(value)
      await wrapper.get('[data-test="queue-add-form"]').trigger('submit')
      expect((amount.element as HTMLInputElement).value).toBe('')
    }
    await nick.setValue('typing')
    slow.answers[0]!.resolve(json(200, { seq: 20, firstSeq: 20 }))
    slow.answers[1]!.resolve(json(409, { code: 'limit', message: 'x', limit: 'bids' }))
    await flushPromises()
    expect(commands(api.requests)).toHaveLength(2)
    // The failed one is not restored over the user's new text.
    expect((nick.element as HTMLInputElement).value).toBe('typing')
  })
})
