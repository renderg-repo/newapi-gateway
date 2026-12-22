import { api } from '@/lib/api'
import type {
  AllowedUserSummary,
  GetModelSpecsParams,
  GetModelSpecsResponse,
  GetModelSpecResponse,
  ModelSpec,
  ModelSpecMutatePayload,
} from './types'

/**
 * Get paginated list of model specs
 */
export async function getModelSpecs(
  params: GetModelSpecsParams = {}
): Promise<GetModelSpecsResponse> {
  const res = await api.get('/api/model-catalog/admin/specs', { params })
  return res.data
}

/**
 * Get single model spec by ID
 */
export async function getModelSpec(
  id: number
): Promise<GetModelSpecResponse> {
  const res = await api.get(`/api/model-catalog/admin/specs/${id}`)
  return res.data
}

/**
 * Create new model spec
 */
export async function createModelSpec(
  data: ModelSpecMutatePayload
): Promise<{ success: boolean; message?: string; data?: ModelSpec }> {
  const res = await api.post('/api/model-catalog/admin/specs', data)
  return res.data
}

/**
 * Update existing model spec
 */
export async function updateModelSpec(
  data: ModelSpecMutatePayload & { id: number }
): Promise<{ success: boolean; message?: string; data?: ModelSpec }> {
  const res = await api.put('/api/model-catalog/admin/specs', data)
  return res.data
}

/**
 * Delete model spec
 */
export async function deleteModelSpec(
  id: number
): Promise<{ success: boolean; message?: string }> {
  const res = await api.delete(`/api/model-catalog/admin/specs/${id}`)
  return res.data
}

/**
 * Search users by username, display_name, email, or ID for model whitelist assignment
 */
export async function searchUsersForWhitelist(
  keyword: string
): Promise<AllowedUserSummary[]> {
  const res = await api.get('/api/user/search', {
    params: { keyword: keyword.trim(), p: 1, page_size: 20 },
  })
  const items = res.data?.data?.items ?? res.data?.data ?? []
  if (!Array.isArray(items)) return []
  return items.map((u: Record<string, unknown>) => ({
    id: Number(u.id),
    username: String(u.username ?? ''),
    display_name: u.display_name ? String(u.display_name) : undefined,
    email: u.email ? String(u.email) : undefined,
  }))
}

/**
 * Fetch all enabled channel models (including private/unlisted models) for model spec creation
 */
export async function getEnabledChannelModels(): Promise<string[]> {
  const res = await api.get('/api/channel/models_enabled')
  const items = res.data?.data
  if (!Array.isArray(items)) return []
  return [...new Set(items.filter((m: unknown): m is string => typeof m === 'string' && m.trim().length > 0))].sort()
}
