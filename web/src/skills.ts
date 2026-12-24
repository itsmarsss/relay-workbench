import { stageNames } from './presentation.ts';

export type SkillKind = 'instruction' | 'skill' | 'style';
export type SkillUse = {
  runId?: string;
  taskId?: string;
  chatId?: string;
  stage: string;
  version: number;
  how: string;
  at: string;
};
export type SkillEntry = {
  id: string;
  kind: SkillKind;
  revision: number;
  version: number;
  approvedVersion: number;
  enabled: boolean;
  scope: 'global' | 'repository';
  targetId: string;
  stages: string[];
  name: string;
  description: string;
  content: string;
  source: { type: string; taskId?: string; stage?: string };
  updatedAt: string;
  uses: SkillUse[];
};
export type SkillProposal = {
  id: string;
  skillId?: string;
  baseVersion?: number;
  scope: 'global' | 'repository';
  targetId: string;
  name: string;
  description: string;
  content: string;
  reason: string;
  source: { type: string; taskId?: string; stage?: string };
  createdAt: string;
};
export type SkillLibrary = {
  entries: SkillEntry[];
  proposals: SkillProposal[];
  defaultStyle: string;
};
// What a run or chat turn received: names and versions, never the text.
export type GivenSkills = {
  given: {
    id: string;
    kind: SkillKind;
    name: string;
    scope: string;
    version: number;
    how: string;
  }[];
  omitted?: { name: string; kind: SkillKind; why: string }[];
};
export type SkillDraft = Pick<
  SkillEntry,
  'kind' | 'scope' | 'targetId' | 'stages' | 'name' | 'description' | 'content' | 'enabled'
>;

export const styleName = 'How agents write to you';
export const maxRequired = 4;
// The same limits, in bytes, as the server.
export const limits = { style: 2 * 1024, instruction: 4 * 1024, skill: 16 * 1024 };
export const placeNames: Record<string, string> = {
  triage: stageNames.triage!,
  investigate: stageNames.investigate!,
  plan: stageNames.plan!,
  implement: stageNames.implement!,
  verify: stageNames.verify!,
  review: stageNames.review!,
  followup: stageNames.followup!,
  chat: 'Chats',
};

const encoder = new TextEncoder();
export const byteLength = (text: string) => encoder.encode(text).length;
export const reviewed = (row: SkillEntry) => row.approvedVersion === row.version;
export const isOn = (row: SkillEntry) => row.enabled && reviewed(row);

export function newSkill(kind: SkillKind): SkillDraft {
  return {
    kind,
    scope: 'global',
    targetId: '',
    stages: [],
    name: kind === 'style' ? styleName : '',
    description: '',
    content: '',
    enabled: true,
  };
}

// Checks what the server also checks, so a person sees the problem before sending.
export function skillPayload(draft: SkillDraft, existing?: SkillEntry, proposalId = '') {
  const { kind, scope, targetId, stages, content, enabled } = draft;
  const name = draft.name.trim(),
    description = draft.description.trim();
  if (scope === 'repository' && !targetId) throw new Error('Choose a repository.');
  if (!name) throw new Error(kind === 'skill' ? 'Name the skill.' : 'Add a title.');
  if (kind === 'skill') {
    if (name.length > 64 || !/^[a-z0-9]+(-[a-z0-9]+)*$/.test(name))
      throw new Error('Name the skill with lowercase letters, digits and single hyphens.');
    if (!description) throw new Error('Say in one line when to use the skill.');
    if (byteLength(description) > 1024) throw new Error('Shorten the description to 1,024 bytes.');
  }
  if (!content.trim()) throw new Error('Write the text agents should read.');
  const size = byteLength(content);
  if (size > limits[kind])
    throw new Error(
      `Shorten the text to ${limits[kind].toLocaleString()} bytes. It has ${size.toLocaleString()}.`,
    );
  return {
    ...(existing ? { revision: existing.revision } : { kind }),
    ...(proposalId ? { proposalId } : {}),
    scope,
    targetId: scope === 'global' ? '' : targetId,
    stages: kind === 'instruction' ? stages : [],
    name,
    description: kind === 'skill' ? description : '',
    content,
    enabled,
  };
}

const unquote = (value: string) => {
  const text = value.trim();
  if (text.length > 1 && text[0] === '"' && text.at(-1) === '"') {
    try {
      return String(JSON.parse(text));
    } catch {
      return text.slice(1, -1);
    }
  }
  if (text.length > 1 && text[0] === "'" && text.at(-1) === "'")
    return text.slice(1, -1).replaceAll("''", "'");
  return text.replace(/\s+#.*$/, '');
};

// Reads a SKILL.md file: its name, description and text. Anything Relay does not carry over, such
// as tool permissions, hooks or files beside it, is named so that nothing is dropped silently.
export function parseSkillFile(source: string, fileName = '') {
  const text = source.replace(/^\uFEFF/, '').replace(/\r\n?/g, '\n');
  const fields: Record<string, string> = {};
  const notes: string[] = [];
  const front = text.match(/^---[ \t]*\n([\s\S]*?)\n---[ \t]*(?:\n|$)/);
  const body = front ? text.slice(front[0].length) : text;
  const lines = front?.[1]?.split('\n') || [];
  for (let i = 0; i < lines.length; i++) {
    const match = lines[i]!.match(/^([A-Za-z_][\w-]*):[ \t]*(.*)$/);
    if (!match) continue;
    const nested: string[] = [];
    while (i + 1 < lines.length && (/^\s/.test(lines[i + 1]!) || !lines[i + 1]!.trim()))
      nested.push(lines[++i]!.trim());
    // A folded, literal or wrapped value becomes one line, which is all a description can be.
    const inline = /^[>|][+-]?\d?$/.test(match[2]!.trim()) ? '' : match[2]!;
    fields[match[1]!] = unquote([inline, ...nested].filter(Boolean).join(' '));
  }
  const when = fields.when_to_use || '';
  const ignored = Object.keys(fields).filter(
    (key) => !['name', 'description', 'when_to_use', 'license', 'metadata'].includes(key),
  );
  if (!front) notes.push('The file has no name or description block. Add both below.');
  if (ignored.length)
    notes.push(`Not carried over: ${ignored.join(', ')}. Relay skills hold text only.`);
  if (
    /\]\((?!https?:|#|mailto:)[^)\s]+\)|\$\{CLAUDE_SKILL_DIR\}|(?:^|[\s`(])(?:scripts|references|assets)\//m.test(
      body,
    )
  )
    notes.push('The text mentions files beside it. They were not imported; put what matters here.');
  if (/\$ARGUMENTS|!`[^`]+`/.test(body))
    notes.push('The text uses placeholders or commands that only one CLI fills in. Replace them.');
  const name = (
    fields.name || fileName.replace(/\.(md|markdown|txt)$/i, '').replace(/^SKILL$/i, '')
  )
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '-')
    .replace(/^-+|-+$/g, '');
  return {
    draft: {
      ...newSkill('skill'),
      name,
      description: [fields.description, when].filter(Boolean).join(' '),
      content: body.trim(),
      enabled: false,
    },
    notes,
  };
}

export function placesText(row: Pick<SkillEntry, 'kind' | 'stages'>) {
  if (row.kind === 'skill') return 'When its description fits';
  if (!row.stages.length) return 'All stages and chats';
  return row.stages.map((stage) => placeNames[stage] || stage).join(', ');
}

const howText: Record<string, string> = {
  text: 'given',
  required: 'required',
  named: 'asked for by name',
  read: 'read',
};
export function useText(use: SkillUse) {
  const where = use.stage === 'external' ? 'an outside agent' : placeNames[use.stage] || use.stage;
  return `${where} · version ${use.version} · ${howText[use.how] || use.how}`;
}

// The last word before the cursor when it starts with a slash, as in "/fix-fl".
export function slashQuery(text: string) {
  return text.match(/(?:^|\s)\/([a-z0-9-]{0,64})$/)?.[1];
}

export const skillExamples: Pick<SkillDraft, 'name' | 'description' | 'content'>[] = [
  {
    name: 'fix-flaky-test',
    description:
      'Use when a test passes and fails without a code change, or only fails in CI or in a full run.',
    content: `Find the cause before changing the test. A retry or a longer timeout hides it.

1. Measure. Run the test alone 20 times or more and note how often it fails. If it never fails alone, run it with its file, then its package, to find the test it depends on.
2. Read the failure messages side by side. Different messages usually mean more than one cause.
3. Check the usual causes in this order: shared state left by another test, time and time zones, unordered results, waiting for a fixed time instead of a condition, ports or files used twice, network access.
4. Make it fail on demand: fix the order, seed or clock that triggers it.
5. Fix the cause. If the product code has the race, fix that and not the test.
6. Run it again as often as in step 1, in the setting where it failed.

Report the failure rate before and after, the cause and the commands you ran. If you could not make it fail, say so and do not claim a fix.`,
  },
  {
    name: 'find-breaking-commit',
    description:
      'Use when something worked before and is broken now, and reading the code does not show why.',
    content: `Let git find the commit instead of guessing. Work in a separate copy, so this checkout stays as it is.

1. Write one command that exits 0 when it works and 1 when it is broken. Keep it short: it runs many times. Exit 125 when a commit cannot be built.
2. Make a copy: \`git clone --shared . "$(mktemp -d)/bisect"\`. Run everything below there.
3. Confirm both ends. The command must fail on the current commit and pass on an older one. If it never passes, the cause is probably outside the repository: a dependency, a service or the environment.
4. Run \`git bisect start <bad> <good>\`, then \`git bisect run <command>\`.
5. Read the commit it names and explain how it causes the failure. Check by reverting only that change in the copy.
6. Delete the copy.

Report the commit, the command, and the reason it breaks. A large or merge commit is a starting point, so narrow it to the lines.`,
  },
];

// Each sample shows the same result in that style, because text alone does not show the effect.
export const styleExamples = [
  {
    name: 'Answer first, short bullets',
    content: `Start with the answer or result in one sentence. Then at most five short bullets, one fact each. Put the decision I need to make last, on its own line. No headings for short answers. Leave out what you tried unless it changes what I should do.`,
    sample: `Exports now include archived rows.

- The filter dropped them before the date check
- 1 file changed, 1 test added
- All 84 export tests pass
- Older exports are not rewritten

**You decide:** rebuild old exports, or leave them?`,
  },
  {
    name: 'Plain words',
    content: `Write for someone who has not read the code. Use everyday words and explain any technical term the first time. Keep to three short paragraphs. Name files only when I need to open one.`,
    sample: `Archived rows were missing from exports. They are included again.

A filter removed them too early. I moved it and added a test, so it will be noticed if it breaks again.

Files exported before today still lack those rows. Tell me if you want them rebuilt.`,
  },
];
