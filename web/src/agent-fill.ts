import type { ContextFields, ContextKind } from './context-fill';

const allowed: Record<ContextKind, readonly string[]> = {
  task: ['title', 'ticket', 'description'],
  project: ['name', 'goal', 'owner', 'teams', 'people', 'notes'],
  memory: ['title', 'content', 'evidence'],
};

// Previews are disposable. Only a complete, validated response can update the draft.
export async function readFormFill(
  response: Response,
  kind: ContextKind,
  preview: (fields: ContextFields) => void,
): Promise<ContextFields> {
  if (!response.ok) {
    const body = await response.json().catch(() => null);
    throw new Error(typeof body?.error === 'string' ? body.error : 'Could not start form fill.');
  }
  const invalid = new Error('The agent returned an invalid draft. Try again.');
  if (!response.body) throw invalid;
  const reader = response.body.getReader();
  const decoder = new TextDecoder('utf-8', { fatal: true });
  const fields: ContextFields = {};
  let buffer = '',
    bytes = 0,
    complete = false;
  try {
    for (;;) {
      const { value, done } = await reader.read();
      bytes += value?.byteLength ?? 0;
      if (bytes > 1 << 20) throw invalid;
      buffer += decoder.decode(value, { stream: !done });
      const lines = buffer.split('\n');
      buffer = done ? '' : lines.pop()!;
      for (const line of lines) {
        if (!line.trim()) continue;
        if (complete) throw invalid;
        let row;
        try {
          row = JSON.parse(line);
        } catch {
          throw invalid;
        }
        if (typeof row?.error === 'string') throw new Error(row.error);
        if (row?.done === true && Object.keys(row).length === 1) {
          complete = true;
          continue;
        }
        if (
          !allowed[kind].includes(row?.field) ||
          typeof row.value !== 'string' ||
          !row.value.trim() ||
          Object.hasOwn(fields, row.field) ||
          Object.keys(row).length !== 2
        )
          throw invalid;
        fields[row.field as keyof ContextFields] = row.value;
        preview({ ...fields });
      }
      if (done) break;
    }
    if (!complete || !Object.keys(fields).length)
      throw new Error('The draft was incomplete. Try again or fill the form locally.');
    return fields;
  } finally {
    await reader.cancel().catch(() => {});
  }
}

export async function fillWithAgent(
  kind: ContextKind,
  source: string,
  token: string,
  signal: AbortSignal,
  preview: (fields: ContextFields) => void,
) {
  const response = await fetch('/api/form-fill', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Accept: 'application/x-ndjson',
      'X-Relay-Token': token,
    },
    body: JSON.stringify({ kind, source }),
    signal,
  });
  return readFormFill(response, kind, preview);
}
