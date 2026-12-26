# Connect agents

Pick one transport per agent:

- **stdio through `punk-mcp`**: a small local binary that forwards every call to `punkd`. Works with any client that can run a local MCP server.
- **Streamable HTTP**: the client talks to `punkd` directly at `/mcp`. Nothing to install.

`punk init --client claude|cursor|vscode|codex|http` prints the config for your client, filled in from your `PUNK_*` environment variables.

If teams have [their own keys](run-punkd.md#give-each-team-a-key), use the team's key wherever `PUNK_API_KEY` appears below.

## Install punk-mcp

Install `punk-mcp` onto your `PATH` via `go install github.com/vss96/punk-records/cmd/punk-mcp@latest`, [download it](getting-started.md), or build locally with `make build` (which writes `./bin/punk-mcp`; pass its absolute path as `command` or add `bin/` to `PATH`). `punk-mcp` holds no database or embedding credentials; it forwards every call to `punkd`. Run `punk-mcp --version` or `punkd --version` to verify your installed build.

> **Keep `PUNK_API_KEY` out of git.** Workspace files such as `.cursor/mcp.json` and `.vscode/mcp.json` are often committed; prefer user-level MCP configs, environment variables, or client secret prompts (like VS Code `${input:...}`) instead of hardcoding `PUNK_API_KEY`.

## Claude Code

```bash
# Local stdio via punk-mcp
claude mcp add punk-records \
  -e PUNK_URL=https://punk.internal \
  -e "PUNK_API_KEY=$PUNK_API_KEY" \
  -e PUNK_COMPANY=acme \
  -e PUNK_TEAM=checkout \
  -e PUNK_FUNCTION=engineering \
  -e PUNK_USER=alice \
  -- punk-mcp

# Or direct Streamable HTTP (no local binary needed)
claude mcp add --transport http punk-records https://punk.internal/mcp \
  -H "Authorization: Bearer $PUNK_API_KEY" \
  -H "X-Punk-Company: acme" \
  -H "X-Punk-Team: checkout" \
  -H "X-Punk-Function: engineering"
```

## Cursor, Antigravity, and other stdio clients

For Cursor, use the user config `~/.cursor/mcp.json`, or the workspace `.cursor/mcp.json` without secrets:

```json
{
  "mcpServers": {
    "punk-records": {
      "command": "punk-mcp",
      "env": {
        "PUNK_URL": "http://localhost:8080",
        "PUNK_COMPANY": "acme",
        "PUNK_TEAM": "checkout",
        "PUNK_FUNCTION": "engineering",
        "PUNK_USER": "alice"
      }
    }
  }
}
```

## VS Code

In `.vscode/mcp.json`, with an input prompt for `PUNK_API_KEY`:

```json
{
  "inputs": [
    {
      "id": "punkApiKey",
      "type": "promptString",
      "description": "Punk Records API key",
      "password": true
    }
  ],
  "servers": {
    "punk-records": {
      "type": "stdio",
      "command": "punk-mcp",
      "env": {
        "PUNK_URL": "http://localhost:8080",
        "PUNK_API_KEY": "${input:punkApiKey}",
        "PUNK_COMPANY": "acme",
        "PUNK_TEAM": "checkout",
        "PUNK_FUNCTION": "engineering"
      }
    }
  }
}
```

## Codex

In `~/.codex/config.toml`:

```toml
[mcp_servers.punk-records]
command = "punk-mcp"

[mcp_servers.punk-records.env]
PUNK_URL = "http://localhost:8080"
PUNK_API_KEY = "..."
PUNK_COMPANY = "acme"
PUNK_TEAM = "checkout"
PUNK_FUNCTION = "engineering"
```

## Remote agents over HTTP

Point the client at `https://<punkd>/mcp` (through your TLS proxy; see [Use TLS beyond localhost](run-punkd.md#use-tls-beyond-localhost)) and send the caller context as headers: `Authorization: Bearer <key>`, `X-Punk-Company`, `X-Punk-Team`, `X-Punk-Unit`, `X-Punk-Function`, `X-Punk-User`, `X-Punk-Session-ID`, `X-Punk-Agent`.

## Let agents check sources

Facts can cite the files they are based on. An agent that can run commands checks them fastest with `punk verify`, so install the [`punk` CLI](cli.md) next to `punk-mcp`, and set the same `PUNK_*` variables in the shell the agent uses. The variables in an MCP config reach only `punk-mcp`.

Agents without `punk`, including remote ones, compare the files themselves and call the `verify_fact` tool. See [Cite and verify](guide.md#cite-and-verify).

## Caller context

With either transport, the context you configure is the default for every tool call. A tool call can override any part of it with its `company`, `team`, `unit`, or `function` arguments. Name the team rather than the unit: the unit is filled in from the team.

Then see [Using the tools well](guide.md), including [instructions to give your agents](guide.md#suggested-agent-instructions).
