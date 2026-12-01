export type AgentState = 'ready' | 'missing' | 'unknown' | 'off' | 'checking';

export const agentStateLabel: Record<AgentState, string> = {
  ready: 'Ready',
  missing: 'Not installed',
  unknown: "Couldn't check",
  off: 'Turned off',
  checking: 'Checking…',
};

// What the Agents page says about one provider, from its /api/models entry. Only a CLI
// that is not on PATH is "not installed"; a probe that failed or timed out says nothing
// about installation.
export function agentState(entry: unknown, enabled: boolean, loaded: boolean): AgentState {
  if (!enabled) return 'off';
  if (!loaded) return 'checking';
  const status =
    entry && typeof entry === 'object' ? (entry as Record<string, unknown>).status : undefined;
  if (status === 'ready' || status === 'empty') return 'ready';
  return status === 'missing' ? 'missing' : 'unknown';
}
