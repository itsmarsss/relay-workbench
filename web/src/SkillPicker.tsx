import { useMemo } from 'react';
import { useResource } from './Session';
import { Icon, Select } from './UI';
import { isOn, maxRequired, type SkillLibrary } from './skills';

// Skills a person requires on a task. Agents get their full text whether or not they would have
// picked them. Shows nothing while no skill is on and none was chosen.
export function SkillPicker({
  value,
  repositories,
  disabled,
  onChange,
}: {
  value: string[];
  repositories: string[];
  disabled?: boolean;
  onChange: (ids: string[]) => void;
}) {
  const library = useResource<SkillLibrary>('/api/skills');
  const skills = useMemo(
    () => (library.data?.entries || []).filter((row) => row.kind === 'skill'),
    [library.data],
  );
  const choices = skills.filter(
    (row) =>
      isOn(row) &&
      !value.includes(row.id) &&
      (row.scope === 'global' || repositories.includes(row.targetId)),
  );
  if (!library.data || (!choices.length && !value.length)) return null;
  return (
    <div className="skill-picker">
      {value.map((id) => {
        const row = skills.find((item) => item.id === id);
        const name = row?.name || 'Deleted skill';
        return (
          <span className="skill-chip" key={id}>
            {name}
            {(!row || !isOn(row)) && <small>{row ? 'off' : 'not given'}</small>}
            <button
              type="button"
              aria-label={'Stop requiring ' + name}
              disabled={disabled}
              onClick={() => onChange(value.filter((item) => item !== id))}
            >
              <Icon name="close" size={12} />
            </button>
          </span>
        );
      })}
      {value.length < maxRequired && choices.length > 0 && (
        <Select
          label="Require a skill"
          value=""
          disabled={disabled}
          options={[
            { value: '', label: 'Require a skill…', disabled: true },
            ...choices.map((row) => ({ value: row.id, label: row.name, detail: row.description })),
          ]}
          onChange={(id) => id && onChange([...value, id])}
        />
      )}
    </div>
  );
}
