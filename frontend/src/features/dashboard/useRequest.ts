import { onBeforeUnmount, ref, shallowRef, watch, type WatchSource } from 'vue'

/**
 * Runs `run` now and whenever `source` changes, aborting the request it replaces; a late answer
 * of an older request is dropped. `reload` runs it again (Retry).
 */
export function useRequest<T>(run: (signal: AbortSignal) => Promise<T>, source: WatchSource) {
  const data = shallowRef<T>()
  const error = shallowRef<unknown>()
  const loading = ref(true)
  let controller: AbortController | undefined

  async function reload() {
    controller?.abort()
    const mine = new AbortController()
    controller = mine
    loading.value = true
    error.value = undefined
    try {
      const value = await run(mine.signal)
      if (controller === mine) data.value = value
    } catch (failure) {
      if (controller === mine) error.value = failure
    } finally {
      if (controller === mine) loading.value = false
    }
  }

  watch(
    source,
    () => {
      // Clear retained data when the request context changes so old results cannot pair with
      // new labels, ranges, tabs or pagination cursors while loading.
      data.value = undefined
      void reload()
    },
    { immediate: true, deep: true },
  )
  onBeforeUnmount(() => controller?.abort())

  return { data, error, loading, reload }
}
