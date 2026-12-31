/** AI checks over HTTP (M6-05, m6-design §7): the streamer's settings, rules and what is used. */
import { api } from '@/shared/api/http'
import type { AIRules, AISettings, AIStatus } from '@/shared/api/generated/dto'

const base = '/api/v1/ai'

export const aiApi = {
  status: () => api.get<AIStatus>(`${base}/status`),
  settings: () => api.get<AISettings>(`${base}/settings`),
  /** A stale `version` is a 409 `conflict`. */
  saveSettings: (body: AISettings) => api.put<AISettings>(`${base}/settings`, body),
  rules: (kind: string) => api.get<AIRules>(`${base}/rules/${encodeURIComponent(kind)}`),
  /** Only `version` and `rules` are read; a stale version is a 409 `conflict`. */
  saveRules: (kind: string, body: Pick<AIRules, 'version' | 'rules'>) =>
    api.put<AIRules>(`${base}/rules/${encodeURIComponent(kind)}`, body),
}
