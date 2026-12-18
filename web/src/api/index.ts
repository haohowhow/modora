import { createHttpService } from './httpService'
import { createMockService } from './mockService'
import type { ModoraApi } from './service'

export function createApiService(): ModoraApi {
  const mode = import.meta.env.VITE_API_MODE === 'http' ? 'http' : 'mock'
  return mode === 'http' ? createHttpService() : createMockService()
}

export const apiService: ModoraApi = createApiService()

export * from './client'
export * from './service'
export * from './previewCompiler'
