import { useState } from 'react';
import { Select, ProviderIcon, providerName } from './UI';
import { stageNames } from './presentation';
import { EffortSelect, ModelSelect, useModelCatalog } from './WorkspacePages';
import { asObject } from './task-data';
import type { RelayConfig } from './types';

export type AgentOptions = {
  routing: Record<string, string>;
  models: Record<string, string>;
  efforts: Record<string, string>;
  execution: Record<string, number>;
  smartRouting: boolean;
};
export function agentOptions(value: Record<string, unknown> = {}): AgentOptions {
  return {
    routing: { ...asObject(value.routing) } as Record<string, string>,
    models: { ...asObject(value.models) } as Record<string, string>,
    efforts: { ...asObject(value.efforts) } as Record<string, string>,
    execution: { ...asObject(value.execution) } as Record<string, number>,
    smartRouting: value.smartRouting === true,
  };
}
// Stage names are the ones used across Relay (Agents page, task rail).
const stages = [
  ['triage', stageNames.triage, 'Chooses agents for the task'],
  ['investigate', stageNames.investigate, 'Reproduction, evidence and affected files'],
  ['plan', stageNames.plan, 'Approaches, tradeoffs and recommendation'],
  ['implement', stageNames.implement, 'Source changes and supervised verification'],
  ['review', stageNames.review, 'Independent review of the result'],
];
type Props = {
  config: RelayConfig;
  value: AgentOptions;
  onChange: (next: AgentOptions) => void;
};

export function AgentSettings({ summary, ...props }: Props & { summary: string }) {
  // Mount on first use. Keep edited number fields in the form for native
  // validation even when the section closes, but stop catalog polling.
  const [open, setOpen] = useState<boolean | null>(null);
  return (
    <details onToggle={(event) => setOpen(event.currentTarget.open)}>
      <summary>{summary}</summary>
      {open !== null && <AgentFields {...props} active={open} />}
    </details>
  );
}

function AgentFields({ config, value, onChange, active }: Props & { active: boolean }) {
  const routing = asObject(config.routing) || {};
  // Which agents answer on this machine, as on the Agents page.
  const catalog = useModelCatalog(active);
  // Only a missing CLI counts; one Relay could not check may still run the stage.
  const unavailable = (id: string) =>
    asObject(asObject(config.harnesses)?.[id])?.enabled === false ||
    (!!catalog.data && asObject(catalog.data[id])?.status === 'missing');
  // The agent a stage falls back to: the first one that is on and answering.
  const fallback = ['claude', 'codex', 'pi'].find((id) => !unavailable(id));
  return (
    <div className="task-agent-settings">
      <label className="check-row">
        <input
          type="checkbox"
          checked={value.smartRouting}
          onChange={(e) => onChange({ ...value, smartRouting: e.target.checked })}
        />
        Let the routing agent recommend specialists
      </label>
      <div className="stage-agent-list">
        {stages
          .filter(([id]) => id !== 'triage' || value.smartRouting)
          .map(([id = '', title, hint]) => {
            const provider = value.routing[id] || String(routing[id] || 'codex');
            return (
              <fieldset key={id} className="stage-agent-row">
                <legend>{title}</legend>
                <p className="form-note">{hint}</p>
                <div className="agent-field-grid">
                  <label className="field">
                    Agent
                    <Select
                      label={`${title} agent`}
                      value={provider}
                      options={['codex', 'claude', 'pi'].map((value) => ({
                        value,
                        label: value === 'pi' ? 'Pi' : value === 'codex' ? 'Codex' : 'Claude',
                        icon: <ProviderIcon provider={value} size={22} />,
                        disabled: asObject(asObject(config.harnesses)?.[value])?.enabled === false,
                      }))}
                      onChange={(provider) =>
                        onChange({
                          ...value,
                          routing: { ...value.routing, [id]: provider },
                          models: { ...value.models, [id]: '' },
                          efforts: { ...value.efforts, [id]: '' },
                        })
                      }
                    />
                  </label>
                  <label className="field">
                    Model
                    <ModelSelect
                      sharedCatalog={catalog}
                      provider={provider}
                      value={value.models[id] || ''}
                      onChange={(model) =>
                        onChange({ ...value, models: { ...value.models, [id]: model } })
                      }
                    />
                  </label>
                  <label className="field">
                    Effort
                    <EffortSelect
                      provider={provider}
                      value={value.efforts[id] || ''}
                      onChange={(effort) =>
                        onChange({ ...value, efforts: { ...value.efforts, [id]: effort } })
                      }
                    />
                  </label>
                </div>
                {unavailable(provider) && (
                  <small className="agent-state stage-fallback" data-state="missing">
                    {providerName(provider)} is not installed, so{' '}
                    {fallback ? providerName(fallback) : 'an installed agent'} runs this stage.
                  </small>
                )}
              </fieldset>
            );
          })}
      </div>
      <fieldset>
        <legend>Execution limits</legend>
        <div className="agent-field-grid">
          {(
            [
              ['timeoutMinutes', 'Stage budget (minutes)', 1, 240],
              ['maxRepairRounds', 'Automatic repair rounds', 1, 10],
              ['maxRecoveryAttempts', 'Blocker recovery attempts', 0, 5],
            ] as const
          ).map(([key, label, min, max]) => (
            <label className="field" key={key}>
              {label}
              <input
                type="number"
                min={min}
                max={max}
                required
                value={value.execution[key] ?? Number(config[key] ?? min)}
                onChange={(e) =>
                  onChange({
                    ...value,
                    execution: { ...value.execution, [key]: e.target.valueAsNumber },
                  })
                }
              />
            </label>
          ))}
        </div>
      </fieldset>
    </div>
  );
}
