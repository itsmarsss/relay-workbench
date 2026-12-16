import { Notice, useResource } from './Session';
import { CopyButton } from './UI';

type AgentConnection = { command: string[]; claude: string; codex: string };

// How to let an outside agent manage this Relay over MCP (`relay-go mcp`).
export function ConnectAgent() {
  const connection = useResource<AgentConnection>('/api/agent-connection');
  const value = connection.data;
  const stdio = value?.command?.length
    ? JSON.stringify({ command: value.command[0], args: value.command.slice(1) }, null, 2)
    : '';
  const firstRequest =
    'Use work_queue to check for overlapping work and pending decisions. Use task_brief for the task that needs my attention first. Summarize the evidence and wait for my direction before making changes.';
  return (
    <section className="surface connect-agent">
      <div className="section-heading">
        <div>
          <h2>Connect an agent</h2>
          <p>
            Let Claude Code, Codex or another MCP client manage this board through Relay's own API.
            A connected agent can approve plans and accept results on your behalf. Only connect
            agents you trust.
          </p>
        </div>
      </div>
      {value &&
        [
          ['Claude Code', value.claude],
          ['Codex', value.codex],
        ].map(([name, command]) => (
          <div className="connect-command" key={name}>
            <span className="muted">{name}</span>
            <code>{command}</code>
            <CopyButton text={command || ''} />
          </div>
        ))}
      {stdio && (
        <details className="connect-guide">
          <summary>Other MCP clients</summary>
          <p>Add a stdio server named Relay using this executable and argument list.</p>
          <div className="connect-example">
            <code>{stdio}</code>
            <CopyButton text={stdio} />
          </div>
        </details>
      )}
      <details className="connect-guide">
        <summary>Try a read-only handoff</summary>
        <p>Send this to your connected agent to check the queue together.</p>
        <div className="connect-example">
          <span>{firstRequest}</span>
          <CopyButton text={firstRequest} />
        </div>
        <p>
          Use <code>propose_memory</code> to suggest context for review in Memory. Review the
          preview before confirming a publication or push.
        </p>
      </details>
      {connection.error && <Notice>{connection.error}</Notice>}
    </section>
  );
}
