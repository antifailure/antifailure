export interface ShardSpec {
  index: number
  total: number
}

export function parseSpec(value: string | null | undefined): ShardSpec | null

export function selectShard(files: readonly string[], spec: ShardSpec | null): string[]