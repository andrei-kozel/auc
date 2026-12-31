import { registerMessages } from '@/shared/i18n'
import en from '@/shared/i18n/messages/en'
import ru from '@/shared/i18n/messages/ru'
import aiSettingsEn from '@/shared/i18n/messages/parts/aiSettings.en'
import aiSettingsRu from '@/shared/i18n/messages/parts/aiSettings.ru'
import dashboardEn from '@/shared/i18n/messages/parts/dashboard.en'
import dashboardRu from '@/shared/i18n/messages/parts/dashboard.ru'
import ticketEn from '@/shared/i18n/messages/parts/ticket.en'
import ticketRu from '@/shared/i18n/messages/parts/ticket.ru'
import wheelGameEn from '@/shared/i18n/messages/parts/wheelGame.en'
import wheelGameRu from '@/shared/i18n/messages/parts/wheelGame.ru'

// The app loads one language at a time (shared/i18n/index.ts); tests know both up front.
registerMessages('en', en, {
  aiSettings: aiSettingsEn,
  dashboard: dashboardEn,
  ticket: ticketEn,
  wheelGame: wheelGameEn,
})
registerMessages('ru', ru, {
  aiSettings: aiSettingsRu,
  dashboard: dashboardRu,
  ticket: ticketRu,
  wheelGame: wheelGameRu,
})
