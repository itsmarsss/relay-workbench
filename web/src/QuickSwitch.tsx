import { useEffect, useMemo, useRef, useState } from 'react';
import type { Project } from './projects';
import { Modal } from './Modal';
import { Icon } from './UI';
import { projectLoad, taskDestinations, type Destination, type Visit } from './switcher';
import type { Task } from './types';

export function QuickSwitch({
  projects: planning,
  tasks,
  visits,
  pages,
  onClose,
  onNavigate,
}: {
  projects: Project[];
  tasks: Task[];
  visits: Visit[];
  pages: Destination[];
  onClose: () => void;
  onNavigate: (hash: string) => void;
}) {
  const [query, setQuery] = useState(''),
    [cursor, setCursor] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  const results = useMemo(() => {
    const matches = (v: Destination) =>
      query
        .toLowerCase()
        .trim()
        .split(/\s+/)
        .every((word) => (v.label + ' ' + v.detail).toLowerCase().includes(word));
    const links = pages.filter(matches);
    const projects = planning
      .filter((p) => !p.archived)
      .map((p) => ({
        label: p.name,
        detail: ['Project', p.owner, ...p.teams, ...p.people, ...p.tasks.map((t) => t.assignee)]
          .filter(Boolean)
          .join(' · '),
        icon: 'graph',
        hash: '#projects?id=' + p.id,
      }))
      .filter(matches);
    const repos = projectLoad(tasks)
      .map((p) => ({
        label: p.name,
        detail: 'Repository · ' + p.total + ' tasks',
        icon: 'repository',
        hash: '#tasks?repo=' + encodeURIComponent(p.id),
      }))
      .filter(matches);
    const hits = taskDestinations(tasks, visits, query);
    return query.trim()
      ? [...links, ...projects, ...hits, ...repos]
      : [...hits.slice(0, 6), ...links, ...projects, ...repos];
  }, [tasks, visits, pages, query, planning]);
  const selected = Math.min(cursor, results.length - 1);
  useEffect(() => {
    list.current?.children[selected]?.scrollIntoView({ block: 'nearest' });
  }, [selected, query]);
  function open(item: Destination) {
    onClose();
    onNavigate(item.hash);
  }
  return (
    <Modal title="Jump to" className="jump-dialog" onClose={onClose}>
      <div className="jump-query">
        <Icon name="search" size={18} />
        <input
          aria-label="Search tasks, projects and pages"
          role="combobox"
          aria-controls="jump-results"
          aria-expanded="true"
          aria-autocomplete="list"
          aria-activedescendant={selected >= 0 ? 'jump-' + selected : undefined}
          autoComplete="off"
          placeholder="Title, ticket, project, agent or page"
          value={query}
          onChange={(e) => {
            setQuery(e.target.value);
            setCursor(0);
          }}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing || !results.length) return;
            if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
              e.preventDefault();
              setCursor(
                (selected + (e.key === 'ArrowUp' ? -1 : 1) + results.length) % results.length,
              );
            }
            if (e.key === 'Enter' && results[selected]) {
              e.preventDefault();
              open(results[selected]!);
            }
          }}
        />
      </div>
      <div ref={list} role="listbox" id="jump-results" aria-label="Destinations">
        {results.map((item, i) => (
          <div
            key={item.hash}
            role="option"
            id={'jump-' + i}
            aria-selected={i === selected}
            onClick={() => open(item)}
          >
            <Icon name={item.icon} size={17} />
            <span>
              <strong>{item.label}</strong>
              <small>{item.detail}</small>
            </span>
            <Icon name="chevron" size={14} />
          </div>
        ))}
      </div>
      {!results.length && <p role="status">No matches. Try a ticket number or a project name.</p>}
      <div className="jump-hint">↑ ↓ to move · Enter to open · Esc to close</div>
    </Modal>
  );
}
