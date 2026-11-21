import { computed, useId, type Ref } from 'vue'

/** Ids and ARIA wiring shared by labelled form controls. */
export function useField(props: { id?: string; hint?: string; error?: string }): {
  inputId: Ref<string>
  hintId: Ref<string | undefined>
  errorId: Ref<string | undefined>
  describedBy: Ref<string | undefined>
  invalid: Ref<boolean>
} {
  const generated = useId()
  const inputId = computed(() => props.id ?? `a-field-${generated}`)
  const hintId = computed(() => (props.hint ? `${inputId.value}-hint` : undefined))
  const errorId = computed(() => (props.error ? `${inputId.value}-error` : undefined))
  const describedBy = computed(
    () => [errorId.value, hintId.value].filter(Boolean).join(' ') || undefined,
  )
  const invalid = computed(() => Boolean(props.error))
  return { inputId, hintId, errorId, describedBy, invalid }
}
