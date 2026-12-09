import { registerMessages } from '@/shared/i18n'
import en from '@/shared/i18n/messages/en'
import ru from '@/shared/i18n/messages/ru'

// The app loads one language at a time (shared/i18n/index.ts); tests know both up front.
registerMessages('en', en)
registerMessages('ru', ru)
