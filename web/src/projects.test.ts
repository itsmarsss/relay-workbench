import assert from 'node:assert/strict';
import { test } from 'node:test';
import {
  canTalkToAgent,
  projectNames,
  projectPeople,
  projectProgress,
  projectTaskText,
  reviewProjectEdits,
  type Project,
} from './projects.ts';
import { boardFilters, boardURL, filteredTasks } from './board.ts';
import { withProjects, projectFields, projectOptions } from './project-links.ts';
import type { Task } from './types.ts';

const project: Project = {
  id: 'project',
  revision: 1,
  name: 'Launch',
  goal: 'Ship',
  notes: 'Keep existing links',
  people: ['Riley', 'Alex'],
  teams: ['Product'],
  owner: 'Riley',
  archived: false,
  tasks: [{ taskId: 'draft', assignee: 'Casey' }],
};

test('project membership combines names and local assignments without duplicates', () => {
  assert.deepEqual(projectNames('Riley, Alex, Riley, ,\nCasey'), ['Riley', 'Alex', 'Casey']);
  assert.deepEqual(projectPeople(project), ['Riley', 'Alex', 'Casey']);
  const task: Task = {
    id: 'draft',
    title: 'Check layout',
    status: 'draft',
    ticket: 'WEB-10',
    repository: { id: 'a', name: 'Website' },
    repositories: [{ repository: { id: 'b', name: 'Service' } }],
  };
  assert.match(projectTaskText(task), /WEB-10.*Website Service/);
  assert.ok(canTalkToAgent(task));
  assert.ok(!canTalkToAgent({ ...task, demo: true }));
  assert.ok(!canTalkToAgent({ ...task, terminalWorkspace: false }));
  assert.ok(!canTalkToAgent({ ...task, waitingFor: { reason: 'Checkout' } }));
  assert.ok(!canTalkToAgent({ ...task, currentRun: { id: 'run', status: 'running' } }));
});

test('progress follows visible board lanes and accounts for missing work', () => {
  const rows: Task[] = [
    { id: 'a', title: 'Proposal', status: 'awaiting_plan' },
    { id: 'b', title: 'Review', status: 'paused', statusOverride: { value: 'finished' } },
    { id: 'c', title: 'Investigation', status: 'completed', preset: 'investigate' },
    { id: 'd', title: 'Queue', status: 'queued' },
    { id: 'e', title: 'Draft', status: 'draft' },
  ];
  const tasks = ['a', 'b', 'c', 'd', 'e', 'f'].map((taskId) => ({ taskId, assignee: '' }));
  assert.deepEqual(
    projectProgress({ ...project, tasks }, new Map(rows.map((task) => [task.id, task]))),
    { total: 6, done: 2, running: 1, attention: 1, missing: 1 },
  );
});

test('review preserves local edits and competing text while retaining latest links, archive and revision', () => {
  const local = { ...project, goal: 'Keep this goal', teams: ['Design'], owner: 'Lee' };
  const latest = {
    ...project,
    revision: 3,
    owner: 'Lee',
    teams: ['Platform'],
    notes: 'Remote note',
    archived: true,
    tasks: [{ taskId: 'other', assignee: 'Drew' }],
  };
  const { draft, conflicts } = reviewProjectEdits(project, local, latest);
  assert.deepEqual(draft, { ...latest, goal: local.goal, teams: local.teams });
  assert.deepEqual(conflicts, [{ field: 'teams', value: 'Platform' }]);
  assert.equal(latest.goal, project.goal);
});

test('project membership is explicit even for tasks sharing a repository and ticket', () => {
  const row = {
    title: 'Review',
    status: 'draft',
    ticket: 'WEB-10',
    repository: { id: 'r', name: 'Client' },
  };
  const original: Task[] = [
    { ...row, id: 'draft' },
    { ...row, id: 'other' },
  ];
  const parallel = {
    ...project,
    id: 'parallel',
    name: 'Accessibility',
    tasks: [{ taskId: 'draft', assignee: 'Jordan' }],
  };
  const hidden = { ...project, id: 'old', name: 'Obsolete', archived: true };
  const joined = withProjects(original, [project, parallel, hidden]);
  assert.equal(original[0]?.workProjects, undefined);
  assert.deepEqual(
    joined[0]?.workProjects?.map((p) => p.assignee),
    ['Casey', 'Jordan'],
  );
  assert.equal(joined[1]?.workProjects, undefined);
  const filters = boardFilters('#tasks?project=project&repo=r&view=board');
  assert.deepEqual(boardFilters(boardURL(filters)), filters);
  for (const query of ['launch', 'Riley', 'Product', 'Casey', 'Jordan']) {
    assert.deepEqual(
      filteredTasks(joined, { ...boardFilters('#tasks'), query }).map((t) => t.id),
      ['draft'],
    );
  }
  assert.equal(filteredTasks(joined, filters).length, 1);
  assert.equal(filteredTasks(joined, { ...filters, repositories: ['elsewhere'] }).length, 0);
  assert.equal(filteredTasks(joined, { ...filters, project: 'old' }).length, 0);
  assert.equal(filteredTasks(joined, { ...filters, project: 'missing' }).length, 0);
});

test('restored project choices require an active project and send the current revision', () => {
  assert.deepEqual(projectFields([], ''), {});
  assert.deepEqual(projectFields([{ ...project, revision: 4 }], project.id), {
    projectId: project.id,
    projectRevision: 4,
  });
  for (const rows of [[], [{ ...project, archived: true }]]) {
    assert.equal(projectOptions(rows, project.id).at(-1)?.label, 'Unavailable project');
    assert.throws(() => projectFields(rows, project.id), /unavailable/);
  }
});
