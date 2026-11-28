import { useEffect, useState, type ReactNode } from 'react'
import { ApiError, request } from '../api'
import { LoadingState } from '../components'

export function errorMessage(cause: unknown) {
  if (cause instanceof ApiError && [401, 403].includes(cause.status)) return '没有权限访问这项记忆数据。'
  return cause instanceof Error ? cause.message : '读取记忆失败'
}

interface ReadProps<T> {
  path: string
  children: (data: T) => ReactNode
}

export function MemoryRead<T>(props: ReadProps<T>) {
  // A different query must never briefly display results from the previous scope.
  return <ReadRequest key={props.path} {...props} />
}

function ReadRequest<T>({ path, children }: ReadProps<T>) {
  const [retry, setRetry] = useState(0)
  const [result, setResult] = useState<{ data: T } | { error: string } | null>(null)
  useEffect(() => {
    const controller = new AbortController()
    request<T>(path, { signal: controller.signal }).then(
      (data) => { if (!controller.signal.aborted) setResult({ data }) },
      (cause: unknown) => { if (!controller.signal.aborted) setResult({ error: errorMessage(cause) }) },
    )
    return () => controller.abort()
  }, [path, retry])
  if (!result) return <LoadingState label="正在读取记忆…" />
  if ('error' in result) return <div role="alert">{result.error} <button type="button" className="btn sm" onClick={() => {
    setResult(null)
    setRetry(retry + 1)
  }}>重试</button></div>
  return <>{children(result.data)}</>
}

export const memoryPath = (route: string, params: Record<string, string>) => {
  const query = new URLSearchParams(Object.entries(params).filter(([, value]) => value !== ''))
  return '/api/memory/' + route + (query.size ? '?' + query.toString() : '')
}
