# Orders: a remote MCP server

One tool, `order_status`, over Streamable HTTP. It keeps no sessions, so it can sleep or run in several replicas. Until `MCP_TOKEN` is set, it refuses every call.

```sh
dcloud project create orders-mcp
dcloud init --project orders-mcp --upload
dcloud deploy --wait
export MCP_TOKEN=$(openssl rand -hex 32)
dcloud vars set MCP_TOKEN=$MCP_TOKEN --service orders-mcp
dcloud redeploy orders-mcp --wait
dcloud endpoint add orders-mcp public_http --port 8080
```

Connect Claude Code, with the address that the last command printed:

```sh
claude mcp add --transport http orders https://<address>/mcp --header "Authorization: Bearer $MCP_TOKEN"
```

Health check path: `/healthz`. More: [Host a remote MCP server](https://dispralabs.com/cloud/hosting/mcp-server).
