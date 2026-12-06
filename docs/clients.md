# Connecting clients

makemcp serves MCP over **Streamable HTTP** at `/mcp` and authenticates with a static bearer
token. The client must be able to send a fixed `Authorization: Bearer <token>` header and
must not require OAuth. Support varies between clients and versions, so check your client's
current documentation.

Examples below assume `http://127.0.0.1:5858/mcp` and a token in `$MAKEMCP_TOKEN`.

| Client | How to send the token |
| --- | --- |
| Claude Code | `claude mcp add --transport http <name> <url> --header "Authorization: Bearer $MAKEMCP_TOKEN"` |
| Claude Desktop, custom connectors | A "Request headers" field in the custom connector dialog, where available for your plan. |
| Claude Desktop (stdio-only setups) | Bridge with [`mcp-remote`](https://github.com/geelen/mcp-remote) and `--header "Authorization: Bearer ${AUTH_TOKEN}"`. |
| Cursor | `headers` in `.cursor/mcp.json`. |
| VS Code | `headers` in the MCP config, with `${input:...}` prompts for the secret. |
| SDKs (Claude Agent SDK, Vercel AI SDK, LangChain) | `headers` option on the HTTP transport; use `type: "http"`, not `sse`. |

A client that supports only OAuth cannot connect to this release.

## Claude Code

```bash
claude mcp add --transport http myproject http://127.0.0.1:5858/mcp \
  --header "Authorization: Bearer $MAKEMCP_TOKEN"
```

makemcp advertises no OAuth metadata, so clients are not redirected to discovery.

## Cursor

```json
{
  "mcpServers": {
    "myproject": {
      "url": "http://127.0.0.1:5858/mcp",
      "headers": { "Authorization": "Bearer <token>" }
    }
  }
}
```

## VS Code

```json
{
  "inputs": [
    { "type": "promptString", "id": "makemcp-token", "description": "makemcp token", "password": true }
  ],
  "servers": {
    "myproject": {
      "type": "http",
      "url": "http://127.0.0.1:5858/mcp",
      "headers": { "Authorization": "Bearer ${input:makemcp-token}" }
    }
  }
}
```

## stdio-only clients via `mcp-remote`

```json
{
  "mcpServers": {
    "myproject": {
      "command": "npx",
      "args": ["mcp-remote", "http://127.0.0.1:5858/mcp", "--header", "Authorization: Bearer ${AUTH_TOKEN}"],
      "env": { "AUTH_TOKEN": "<token>" }
    }
  }
}
```

## Dangerous targets need elicitation

Tools tagged `mcp-danger: true` ask the human through MCP **elicitation** (protocol version
2025-06-18 or newer). If your client does not advertise the `elicitation` capability, those
calls are refused with a message saying so. The other tools are unaffected.

## Trying it by hand

```bash
H=(-H "Authorization: Bearer $MAKEMCP_TOKEN" -H 'Content-Type: application/json' \
   -H 'Accept: application/json, text/event-stream')

# Initialize and capture the session id.
curl -s -D - "${H[@]}" http://127.0.0.1:5858/mcp \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{}}}'

# Use the Mcp-Session-Id from the response headers on every later request.
curl -s "${H[@]}" -H "Mcp-Session-Id: <id>" http://127.0.0.1:5858/mcp \
  -d '{"jsonrpc":"2.0","id":2,"method":"tools/list"}'
```

Troubleshooting:

| Symptom | Likely cause |
| --- | --- |
| `401` | Missing or wrong token, or the header is not `Bearer <token>`. |
| `403` | The request has an `Origin` header that is not listed in `--allow-origin`. |
| `400 missing Mcp-Session-Id` | Send `initialize` first and reuse the returned header. |
| `404 unknown session` | The server restarted or the session expired; initialize again. |
| A tool is missing from `tools/list` | It is untagged, or hidden because its limits cannot be enforced. Run `makemcp list`. |
| `pin mismatch` | The Makefile changed since approval. Run `makemcp approve`, then `kill -HUP`. |
