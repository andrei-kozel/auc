import { useI18n } from 'vue-i18n'
import { formatDateTime } from './format'

/** "Dec 31, 7:20 PM": the year only when it is not this one. For rows that have little room. */
export function formatShortDateTime(value: string, locale: string, now = new Date()): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime()) || date.getFullYear() !== now.getFullYear())
    return formatDateTime(value, locale)
  return new Intl.DateTimeFormat(locale, {
    day: 'numeric',
    month: 'short',
    hour: 'numeric',
    minute: '2-digit',
  }).format(date)
}

export function useShortDate(): (value: string) => string {
  const { locale } = useI18n({ useScope: 'global' })
  return (value) => formatShortDateTime(value, locale.value)
}
