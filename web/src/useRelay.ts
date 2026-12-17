import { useEffect, useRef, useState } from 'react';
import { watchRelay } from './relay-events';
import {
  acceptResult,
  approvePlan,
  createTask,
  fetchBootstrap,
  fetchTasks,
  importIssue,
  saveConfig,
  taskAction,
  resolveBlocker,
  type BlockerResolution,
} from './api';
import type { Bootstrap, ImportedIssue, RelayConfig, Task } from './types';

export function useRelay() {
  const [tasks, setTasks] = useState<Task[]>([]),
    [bootstrap, setBootstrap] = useState<Bootstrap | null>(null),
    [connected, setConnected] = useState(false),
    [error, setError] = useState('');
  const refreshRef = useRef<() => Promise<void>>(async () => {});
  useEffect(() => {
    let alive = true,
      started = false,
      pending = false,
      scheduled: number | undefined,
      controller: AbortController | undefined;
    async function load(replace = false) {
      if (!alive) return;
      started = true;
      window.clearTimeout(scheduled);
      scheduled = undefined;
      if (controller && !replace) {
        pending = true;
        return;
      }
      // A local write supersedes any older snapshot, even if its body is already
      // being decoded. A burst of server events needs only one trailing read.
      controller?.abort();
      pending = false;
      const current = new AbortController();
      controller = current;
      try {
        const [nextTasks, session] = await Promise.all([
          fetchTasks(current.signal),
          fetchBootstrap(current.signal),
        ]);
        if (!current.signal.aborted) {
          setTasks(nextTasks);
          setBootstrap(session);
          setError('');
        }
      } catch (failure) {
        if (!current.signal.aborted) {
          current.abort();
          setError(failure instanceof Error ? failure.message : 'Could not load Relay.');
        }
      } finally {
        if (controller === current) {
          controller = undefined;
          if (pending) void load();
        }
      }
    }
    function changed() {
      if (scheduled === undefined) scheduled = window.setTimeout(load, 150);
    }
    function notify() {
      if (alive) window.dispatchEvent(new Event('relay-data-change'));
    }
    function refresh() {
      notify();
      return load(true);
    }
    refreshRef.current = refresh;
    window.addEventListener('relay-data-change', changed);
    // Subscribe before reading so changes during startup are delivered. Keep
    // the workspace usable if the stream is blocked or slow to open.
    scheduled = window.setTimeout(load, 100);
    const stop = watchRelay((notice) => {
      if (!alive) return;
      if (notice === 'change') return notify();
      setConnected(notice === 'open');
      if (!started) void load();
      else if (notice === 'open') void refresh();
    });
    const interval = window.setInterval(() => {
      if (!document.hidden) void load();
    }, 10000);
    return () => {
      alive = false;
      controller?.abort();
      stop();
      window.removeEventListener('relay-data-change', changed);
      window.clearTimeout(scheduled);
      window.clearInterval(interval);
      if (refreshRef.current === refresh) refreshRef.current = async () => {};
    };
  }, []);
  async function create(request: Record<string, unknown>): Promise<Task> {
    if (!bootstrap) throw new Error('Relay is still connecting.');
    try {
      const result = await createTask(bootstrap.token, request);
      setTasks((current) => [result, ...current.filter((task) => task.id !== result.id)]);
      void refreshRef.current();
      return result;
    } catch (failure) {
      void refreshRef.current();
      throw failure;
    }
  }
  async function updateConfig(revision: string, config: RelayConfig) {
    if (!bootstrap) throw new Error('Relay is still connecting.');
    try {
      const result = await saveConfig(bootstrap.token, revision, config);
      setBootstrap((current) =>
        current ? { ...current, config: result.config, configRevision: result.revision } : current,
      );
      void refreshRef.current();
      return result;
    } catch (failure) {
      void refreshRef.current();
      throw failure;
    }
  }
  async function act(id: string, action: 'start' | 'resume' | 'pause'): Promise<Task> {
    if (!bootstrap?.workflowPreview) throw new Error('Workflow preview is unavailable.');
    try {
      const result = await taskAction(bootstrap.token, id, action);
      setTasks((current) => current.map((task) => (task.id === id ? result : task)));
      void refreshRef.current();
      return result;
    } catch (failure) {
      void refreshRef.current();
      throw failure;
    }
  }
  async function approve(
    id: string,
    optionId: string,
    note: string,
    planAttemptId: string,
    taskRevision: string,
  ): Promise<Task> {
    if (!bootstrap?.implementationPreview)
      throw new Error('Implementation preview is unavailable.');
    try {
      return await approvePlan(bootstrap.token, id, optionId, note, planAttemptId, taskRevision);
    } finally {
      void refreshRef.current();
    }
  }
  async function accept(id: string, taskRevision: string): Promise<Task> {
    if (!bootstrap?.implementationPreview)
      throw new Error('Implementation preview is unavailable.');
    try {
      return await acceptResult(bootstrap.token, id, taskRevision);
    } finally {
      void refreshRef.current();
    }
  }
  async function resolve(
    id: string,
    taskRevision: string,
    decisionId: string,
    resolution: BlockerResolution,
    optionId: string,
    note: string,
  ): Promise<Task> {
    if (!bootstrap?.debugRecoveryPreview) throw new Error('Debugger recovery is unavailable.');
    try {
      return await resolveBlocker(
        bootstrap.token,
        id,
        taskRevision,
        decisionId,
        resolution,
        optionId,
        note,
      );
    } finally {
      void refreshRef.current();
    }
  }
  async function importTicket(
    repositoryId: string,
    ticket: string,
    signal?: AbortSignal,
  ): Promise<ImportedIssue> {
    if (!bootstrap?.issueImportPreview) throw new Error('Issue import is unavailable.');
    try {
      return await importIssue(
        bootstrap.token,
        repositoryId,
        bootstrap.configRevision,
        ticket,
        signal,
      );
    } catch (failure) {
      void refreshRef.current();
      throw failure;
    }
  }
  return {
    tasks,
    bootstrap,
    connected,
    error,
    create,
    updateConfig,
    act,
    approve,
    accept,
    resolve,
    importTicket,
    refresh: () => refreshRef.current(),
  };
}
