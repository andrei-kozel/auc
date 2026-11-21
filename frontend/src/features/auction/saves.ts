/** Saves API (M1 design §5, §8.2). */
import { api } from '@/shared/api/http'
import type { Save, SaveList, SaveSummary, SaveWriteRequest } from '@/shared/api/contract'

const base = '/api/v1/saves'
const one = (id: string) => `${base}/${encodeURIComponent(id)}`

export const savesApi = {
  list: async (): Promise<SaveSummary[]> => (await api.get<SaveList>(base)).items ?? [],
  get: (id: string) => api.get<Save>(one(id)),
  create: (body: SaveWriteRequest) => api.post<Save>(base, body),
  overwrite: (id: string, body: SaveWriteRequest) => api.put<Save>(one(id), body),
  remove: (id: string) => api.delete<void>(one(id)),
}
