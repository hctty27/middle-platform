export type SchemaType = 'object' | 'string' | 'integer' | 'boolean'
export interface SchemaCondition {
  when: { path: string; equals: string | number | boolean }
  required?: string[]
  forbidden?: string[]
}
export interface SchemaNode {
  type: SchemaType
  title?: string
  description?: string
  examples?: unknown[]
  properties?: Record<string, SchemaNode>
  required?: string[]
  additionalProperties?: boolean
  minimum?: number
  maximum?: number
  minLength?: number
  maxLength?: number
  enum?: unknown[]
  'x-non-blank'?: boolean
  'x-trimmed'?: boolean
  'x-max-event-time'?: boolean
  'x-conditions'?: SchemaCondition[]
  [key: string]: unknown
}
