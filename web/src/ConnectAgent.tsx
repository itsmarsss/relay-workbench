import { Notice, useResource } from './Session';
import { CopyButton } from './UI';

type AgentConnection = { command: string[]; claude: string; codex: string };

// How to let an outside agent manage this Relay over MCP (`relay-go mcp`).
export function ConnectAgent() {
  const connection = useResource<AgentConnection>('/api/agent-connection');
  const value = connection.data;
  return (
    <section className="surface connect-agent">
      <div className="section-heading">
        <div>
          <h2>Connect an agent</h2>
          <p>
            Let Claude Code, Codex or another MCP client manage this board through Relay's own API.
            A connected agent can do anything you can here, including approving plans and accepting
            results, so connect only agents you trust.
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
      {connection.error && <Notice>{connection.error}</Notice>}
    </section>
  );
}
