import { registerMessages } from '@/shared/i18n'
import en from '@/shared/i18n/messages/en'
import ru from '@/shared/i18n/messages/ru'
import ticketEn from '@/shared/i18n/messages/parts/ticket.en'
import ticketRu from '@/shared/i18n/messages/parts/ticket.ru'
import wheelGameEn from '@/shared/i18n/messages/parts/wheelGame.en'
import wheelGameRu from '@/shared/i18n/messages/parts/wheelGame.ru'

// The app loads one language at a time (shared/i18n/index.ts); tests know both up front.
registerMessages('en', en, { ticket: ticketEn, wheelGame: wheelGameEn })
registerMessages('ru', ru, { ticket: ticketRu, wheelGame: wheelGameRu })
