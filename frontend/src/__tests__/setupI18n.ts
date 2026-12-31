import { registerMessages } from '@/shared/i18n'
import en from '@/shared/i18n/messages/en'
import ru from '@/shared/i18n/messages/ru'
import dashboardEn from '@/shared/i18n/messages/parts/dashboard.en'
import dashboardRu from '@/shared/i18n/messages/parts/dashboard.ru'
import ticketEn from '@/shared/i18n/messages/parts/ticket.en'
import ticketRu from '@/shared/i18n/messages/parts/ticket.ru'
import wheelGameEn from '@/shared/i18n/messages/parts/wheelGame.en'
import wheelGameRu from '@/shared/i18n/messages/parts/wheelGame.ru'

// The app loads one language at a time (shared/i18n/index.ts); tests know both up front.
registerMessages('en', en, { dashboard: dashboardEn, ticket: ticketEn, wheelGame: wheelGameEn })
registerMessages('ru', ru, { dashboard: dashboardRu, ticket: ticketRu, wheelGame: wheelGameRu })
