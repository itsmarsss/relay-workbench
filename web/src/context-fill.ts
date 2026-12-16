export type ContextKind = 'task' | 'project' | 'memory';
export const contextLabels = {
  title: 'Title',
  description: 'Description',
  ticket: 'Issue reference',
  name: 'Project name',
  goal: 'Goal',
  owner: 'Owner',
  teams: 'Teams',
  people: 'People',
  notes: 'Agent notes',
  content: 'Content',
  evidence: 'Evidence',
};
type Field = keyof typeof contextLabels;
export type ContextFields = Partial<Record<Field, string>>;
const maxBytes = 256 * 1024;
const encoder = new TextEncoder();
export const sourceError = (text: string) =>
  text.includes('\0')
    ? 'Use plain text without binary data.'
    : text.length > maxBytes || encoder.encode(text).length > maxBytes
      ? 'Use up to 256 KiB of context at a time.'
      : '';

export async function readContextFiles(files: File[]) {
  if (!files.length || files.length > 8 || files.some((file) => !/\.(md|txt)$/i.test(file.name)))
    throw new Error('Choose up to eight .md or .txt files.');
  if (files.reduce((size, file) => size + file.size, 0) > maxBytes)
    throw new Error('Choose up to 256 KiB of files at a time.');
  const parts: string[] = [];
  for (const file of files) {
    const data = await file.arrayBuffer();
    let text;
    try {
      text = new TextDecoder('utf-8', { fatal: true }).decode(data).trim();
    } catch {
      throw new Error('Choose UTF-8 text files.');
    }
    const error = sourceError(text);
    if (error) throw new Error(error);
    if (text) parts.push(text);
  }
  if (!parts.length) throw new Error('These files contain no text.');
  return parts.join('\n\n---\n\n');
}

// Only inspect the text of links. Never dereference them or parse the input as HTML.
function links(text: string) {
  const urls = new Set<string>();
  for (const match of text.matchAll(/https?:\/\/[^\s<>"'`]+/gi)) {
    if (match[0].length > 2016) continue;
    const raw = match[0].replace(/[.,;:!?\]}]+$/, '');
    const link = raw.endsWith(')') && !raw.includes('(') ? raw.slice(0, -1) : raw;
    try {
      const url = new URL(link);
      if (!url.username && !url.password && link.length <= 2000) urls.add(link);
    } catch {
      // Keep malformed references in the source text.
    }
    if (urls.size === 20) break;
  }
  return [...urls];
}

function linkTitle(link: string) {
  const url = new URL(link);
  const path = url.pathname.split('/').filter(Boolean);
  const leaf = path.at(-1);
  if (!leaf) return url.hostname;
  const kind = path.at(-2);
  if (/^\d+$/.test(leaf) && kind && /^(issues?|pull|pulls|tickets?)$/i.test(kind))
    return [path.at(-3), kind.replace(/s$/, ''), '#' + leaf].filter(Boolean).join(' ');
  try {
    return decodeURIComponent(leaf).replace(/[_-]+/g, ' ');
  } catch {
    return url.hostname;
  }
}

function short(value: string, limit: number) {
  const simple = value.replace(/\s+/g, ' ').trim();
  if (simple.length <= limit) return simple;
  return (
    simple
      .slice(0, limit - 1)
      .replace(/[\uD800-\uDBFF]$/, '')
      .trimEnd() + '…'
  );
}

// Preserve the original body, including all references and formatting. Extract
// only familiar headings and labelled fields, leaving scope and permissions alone.
export function contextSuggestions(kind: ContextKind, input: string, current: ContextFields) {
  const text = input.replace(/\r\n?/g, '\n').trim();
  const fields: ContextFields = {};
  const error = sourceError(text);
  if (!text || error) return { fields, error };
  const lines = text
    .split('\n')
    .map((line) => line.trim())
    .filter(Boolean);
  const attributes: Record<string, string> = {};
  let heading = '',
    first = '',
    body = '';
  let code = false;
  for (const [i, line] of lines.entries()) {
    if (/^(```|~~~)/.test(line)) {
      code = !code;
      continue;
    }
    if (code) continue;
    const plain = line
      .replace(/^#{1,6}\s+/, '')
      .replaceAll('**', '')
      .trim();
    const label = plain.match(
      /^(title|project|name|task|goal|objective|owner|teams?|people|ticket|issue|reference|source|evidence|description|content|notes)\s*(?:[:：]\s*(.*)|$)/i,
    );
    if (label) {
      const key = label[1]!.toLowerCase();
      const next = lines[i + 1] || '';
      const value = label[2] || (!/^#/.test(next) ? next : '');
      if (value) attributes[key] ||= value;
      continue;
    }
    if (/^#{1,6}\s+/.test(line)) {
      heading ||= plain;
      continue;
    }
    if (/^(?:https?:\/\/|---|===|<!--)/i.test(line)) continue;
    if (!first) first = plain;
    else body ||= plain;
  }
  const urls = links(text);
  const labelled = attributes.ticket || attributes.issue || attributes.reference || '';
  const issue =
    links(labelled)[0] ||
    labelled.match(/(?:\b[A-Z][A-Z0-9]+-\d+\b|#\d+\b)/)?.[0] ||
    urls.find((url) => /\/(?:issues?|tickets?|browse|pulls?)\//i.test(url)) ||
    text.match(/(?:\b[A-Z][A-Z0-9]+-\d+\b|(?:^|\s)#\d+\b)/)?.[0]?.trim() ||
    urls[0] ||
    (/^[\p{L}\p{N} #./_-]{1,200}$/u.test(labelled) ? labelled : '');
  const name =
    (kind === 'project' && (attributes.project || attributes.name)) ||
    attributes.title ||
    attributes.task ||
    heading ||
    first ||
    attributes.goal ||
    attributes.objective ||
    attributes.description ||
    attributes.content ||
    (urls[0] ? linkTitle(urls[0]) : issue);
  const title = name
    .replace(/^[-*+]\s+(?:\[[ xX]\]\s+)?/, '')
    .replace(/\[([^\[\]\n]+)\]\(https?:\/\/[^\s)]+\)/gi, '$1')
    .replaceAll('`', '');
  const fill = (key: Field, value: string) => {
    if (value && !current[key]?.trim()) fields[key] = value;
  };
  if (kind === 'project') {
    fill('name', short(title, 160));
    fill(
      'goal',
      short(
        attributes.goal ||
          attributes.objective ||
          attributes.description ||
          (name === first ? body : first) ||
          first,
        4000,
      ),
    );
    fill('owner', short(attributes.owner || '', 160));
    fill('teams', attributes.teams || attributes.team || '');
    fill('people', attributes.people || '');
    fill('notes', text);
  } else if (kind === 'memory') {
    fill('title', short(title, 120));
    fill('content', text);
    fill('evidence', attributes.evidence || attributes.source || urls.join('\n'));
  } else {
    fill('title', short(title, 240));
    fill('ticket', issue);
    fill('description', text);
  }
  let warning = '';
  if (fields.notes && fields.notes.length > 16000)
    warning = 'Shorten the context to 16,000 characters for agent notes.';
  if (fields.description && fields.description.length > 50000)
    warning = 'Shorten the context to 50,000 characters for the description.';
  if (
    encoder.encode(fields.content || '').length > 8000 ||
    encoder.encode(fields.evidence || '').length > 8000
  )
    warning = 'Shorten the context to 8,000 bytes for memory.';
  return { fields, error: warning };
}

// Keep source references when the model summarizes them away. Only use an
// issue-shaped URL as a ticket. The original remains available for review.
export function mergeFormFill(
  kind: ContextKind,
  source: string,
  current: ContextFields,
  suggestions: ContextFields,
) {
  const fields: ContextFields = {};
  for (const key of Object.keys(suggestions) as Field[]) {
    if (!current[key]?.trim()) fields[key] = suggestions[key];
  }
  const urls = links(source);
  if (!urls.length) return fields;
  if (kind === 'task' && !current.ticket?.trim() && !fields.ticket) {
    const ticket = urls.find((url) => /\/(?:issues?|tickets?|browse|pulls?)\//i.test(url));
    if (ticket) fields.ticket = ticket;
  }
  const body = kind === 'task' ? 'description' : kind === 'project' ? 'notes' : 'evidence';
  if (current[body]?.trim()) return fields;
  const existing = new Set(
    links(
      [
        current[body],
        fields[body],
        ...(kind === 'task' ? [current.ticket, fields.ticket] : []),
      ].join('\n'),
    ),
  );
  const missing = urls.filter((url) => !existing.has(url));
  if (missing.length) {
    const combined = [fields[body], missing.join('\n')].filter(Boolean).join('\n\n');
    if (
      kind === 'memory'
        ? encoder.encode(combined).length <= 8000
        : combined.length <= (kind === 'project' ? 16000 : 50000)
    )
      fields[body] = combined;
  }
  return fields;
}
