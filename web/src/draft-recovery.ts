import type { AgentOptions } from './AgentSettings';
import type { RelayConfig, RepositoryProfile } from './types.ts';

type Project = Pick<RepositoryProfile, 'id' | 'name' | 'path' | 'cwd' | 'strategy'>;
export type ImportedContext = {
  repositoryId: string;
  references: string[];
  description: string;
  title: string;
  warnings: string[];
};
type ImportMarker = Omit<ImportedContext, 'description'> & { offset: number };
// Retain the location of unchanged imported text without saving another copy.
// Editing the imported text invalidates the marker so refreshing cannot replace user edits.
export function importMarker(
  description: string,
  previous: ImportedContext | null,
): ImportMarker | undefined {
  if (!previous || !description.endsWith(previous.description)) return;
  const { description: text, ...metadata } = previous;
  return { ...metadata, offset: description.length - text.length };
}
export function restoredImport(draft: UnfinishedDraft): ImportedContext | null {
  const marker = draft.imported;
  if (
    !marker ||
    !Number.isSafeInteger(marker.offset) ||
    marker.offset < 0 ||
    marker.offset > draft.description.length ||
    typeof marker.repositoryId !== 'string' ||
    !draft.projects.some((repo) => repo.id === marker.repositoryId) ||
    typeof marker.title !== 'string' ||
    !Array.isArray(marker.references) ||
    !marker.references.every((ref) => typeof ref === 'string') ||
    !Array.isArray(marker.warnings) ||
    !marker.warnings.every((warning) => typeof warning === 'string')
  )
    return null;
  return {
    repositoryId: marker.repositoryId,
    references: marker.references,
    title: marker.title,
    warnings: marker.warnings,
    description: draft.description.slice(marker.offset),
  };
}
export type UnfinishedDraft = {
  projectId?: string;
  imported?: ImportMarker;
  title: string;
  description: string;
  ticket: string;
  demo: boolean;
  projects: Project[];
  primary: string;
  preset: string;
  advanced: string;
  agents: AgentOptions;
};
export type Recovery = { key: string; at: number; draft: UnfinishedDraft };
const prefix = 'relay-unfinished-v1-';

export function draftProjects(config: RelayConfig, selected: string[]): Project[] {
  return selected.flatMap((id) => {
    const repo = config.repositories.find((entry) => entry.id === id);
    if (!repo) return [];
    const { name, path, cwd, strategy } = repo;
    return [{ id, name, path, cwd, strategy }];
  });
}

// A reused ID can now identify a different checkout. Require a new selection for
// the complete task in that case, including any surviving secondary projects.
export function scopeChanged(projects: Project[], config: RelayConfig) {
  return projects.some(
    (project) =>
      !config.repositories.some(
        (entry) =>
          entry.id === project.id &&
          entry.path === project.path &&
          entry.cwd === project.cwd &&
          entry.strategy === project.strategy,
      ),
  );
}

const object = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === 'object' && !Array.isArray(value);
const stages = ['triage', 'investigate', 'plan', 'implement', 'review'];
function validStages(value: unknown): value is Record<string, string> {
  return (
    object(value) &&
    Object.entries(value).every(([id, text]) => stages.includes(id) && typeof text === 'string')
  );
}
function validAgents(value: unknown): value is AgentOptions {
  return (
    object(value) &&
    typeof value.smartRouting === 'boolean' &&
    validStages(value.routing) &&
    Object.values(value.routing).every((id) => ['codex', 'claude', 'pi'].includes(id)) &&
    validStages(value.models) &&
    validStages(value.efforts) &&
    object(value.execution) &&
    Object.entries(value.execution).every(
      ([key, n]) =>
        ['timeoutMinutes', 'maxRepairRounds', 'maxRecoveryAttempts'].includes(key) &&
        (Number.isFinite(n) || n === null),
    )
  );
}
function validDraft(value: unknown): value is UnfinishedDraft {
  if (
    !object(value) ||
    (value.projectId !== undefined && typeof value.projectId !== 'string') ||
    typeof value.title !== 'string' ||
    value.title.length > 240 ||
    typeof value.description !== 'string' ||
    typeof value.ticket !== 'string' ||
    value.ticket.length > 2000 ||
    typeof value.advanced !== 'string' ||
    typeof value.demo !== 'boolean' ||
    typeof value.primary !== 'string' ||
    typeof value.preset !== 'string' ||
    !['bugfix', 'small', 'investigate', 'cross-repo', ''].includes(value.preset) ||
    !validAgents(value.agents) ||
    !Array.isArray(value.projects)
  )
    return false;
  const ids = new Set<string>();
  for (const project of value.projects) {
    if (
      !object(project) ||
      typeof project.id !== 'string' ||
      !project.id ||
      ids.has(project.id) ||
      typeof project.name !== 'string' ||
      typeof project.path !== 'string' ||
      typeof project.cwd !== 'string' ||
      typeof project.strategy !== 'string' ||
      !['worktree', 'managed', 'attach'].includes(project.strategy)
    )
      return false;
    ids.add(project.id);
  }
  return ids.size ? ids.has(value.primary) : !value.primary;
}

// Only draft fields are restored. A storage record cannot supply extra request fields.
export function recoveries(storage: Storage): Recovery[] {
  const result: Recovery[] = [];
  for (let i = 0; i < storage.length; i++) {
    const key = storage.key(i);
    if (!key?.startsWith(prefix)) continue;
    try {
      const saved: unknown = JSON.parse(storage.getItem(key) || '');
      if (
        !object(saved) ||
        typeof saved.at !== 'number' ||
        !Number.isFinite(saved.at) ||
        !validDraft(saved.draft)
      )
        continue;
      // JSON encodes an in-progress, empty numeric input as null. Restore its default.
      const { agents } = saved.draft;
      for (const [key, n] of Object.entries(agents.execution))
        if (n === null) delete agents.execution[key];
      result.push({ key, at: saved.at, draft: saved.draft });
    } catch {
      /* A damaged entry does not hide its neighbours. */
    }
  }
  return result.sort((a, b) => b.at - a.at);
}

export function saveRecovery(storage: Storage, draft: UnfinishedDraft, key?: string) {
  const slot = key || prefix + crypto.randomUUID();
  storage.setItem(slot, JSON.stringify({ at: Date.now(), draft }));
  return slot;
}

export function restoredAgents(saved: AgentOptions, config: RelayConfig) {
  const agents: AgentOptions = {
    routing: { ...saved.routing },
    models: { ...saved.models },
    efforts: { ...saved.efforts },
    execution: { ...saved.execution },
    smartRouting: saved.smartRouting,
  };
  const harnesses = config.harnesses;
  let changed = false;
  for (const [stage, id] of Object.entries(agents.routing)) {
    const provider = object(harnesses) ? harnesses[id] : null;
    if (object(provider) && provider.enabled === false) {
      delete agents.routing[stage];
      delete agents.models[stage];
      delete agents.efforts[stage];
      changed = true;
    }
  }
  return { agents, changed };
}
