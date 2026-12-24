import { SkillPicker } from './SkillPicker';
import { Notice, useMutation, useResource } from './Session';
import { Icon } from './UI';
import type { GivenSkills } from './skills';

export function givenText({ given }: GivenSkills) {
  return given.map(
    (row) =>
      row.name +
      (row.kind === 'style' ? '' : ' · version ' + row.version) +
      (row.how === 'listed'
        ? ' · name only'
        : row.how === 'required'
          ? ' · required'
          : row.how === 'named'
            ? ' · asked for by name'
            : ''),
  );
}

export function GivenList({ value }: { value: GivenSkills }) {
  return (
    <ul>
      {givenText(value).map((text) => (
        <li key={text}>{text}</li>
      ))}
      {value.omitted?.map((row) => (
        <li key={'omitted/' + row.name}>
          Left out: {row.name} · {row.why}
        </li>
      ))}
    </ul>
  );
}

export function TaskSkills({
  taskId,
  repositories,
  latest,
  started,
}: {
  taskId: string;
  repositories: string[];
  latest?: GivenSkills;
  started: boolean;
}) {
  const path = '/api/tasks/' + encodeURIComponent(taskId) + '/skills';
  const next = useResource<{ required: string[] }>(path);
  const mutation = useMutation();
  const left = latest?.omitted?.length || 0;
  return (
    <section className="surface task-memory-summary task-skills">
      <div className="section-heading">
        <h2>Skills</h2>
        <a href="#skills">Open skills</a>
      </div>
      {latest ? (
        <details>
          <summary>
            {latest.given.length} in latest run{left ? ` · ${left} left out` : ''}
          </summary>
          <GivenList value={latest} />
        </details>
      ) : (
        <p>
          {started
            ? 'The latest run had no custom instructions or skills.'
            : 'Your instructions and skills reach each stage they fit.'}
        </p>
      )}
      {Array.isArray(next.data?.required) && (
        <SkillPicker
          value={next.data.required}
          repositories={repositories}
          disabled={mutation.busy}
          onChange={(required) =>
            void mutation
              .run(path, { required }, 'PUT')
              .then(next.refresh)
              .catch(() => {})
          }
        />
      )}
      {mutation.error && <Notice>{mutation.error}</Notice>}
      <a href={'#skills?task=' + taskId}>
        Preview next stage <Icon name="arrow" size={14} />
      </a>
    </section>
  );
}
