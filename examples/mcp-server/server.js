import crypto from "node:crypto";
import express from "express";
import { McpServer } from "@modelcontextprotocol/sdk/server/mcp.js";
import { StreamableHTTPServerTransport } from "@modelcontextprotocol/sdk/server/streamableHttp.js";
import { z } from "zod";

const orders = { "ORD-1042": "shipped", "ORD-1043": "waiting for payment" };

function createServer() {
  const server = new McpServer({ name: "orders", version: "1.0.0" });
  server.registerTool(
    "order_status",
    {
      description: "The status of one order, by its number.",
      inputSchema: { order: z.string().describe("For example ORD-1042") },
      annotations: { readOnlyHint: true },
    },
    async ({ order }) => ({
      content: [{ type: "text", text: orders[order] ?? `No order ${order}` }],
    }),
  );
  return server;
}

const want = Buffer.from(`Bearer ${process.env.MCP_TOKEN}`);
function signedIn(req, res, next) {
  const got = Buffer.from(req.headers.authorization ?? "");
  if (process.env.MCP_TOKEN && got.length === want.length && crypto.timingSafeEqual(got, want)) return next();
  res.status(401).json({ error: "unauthorized" });
}

const app = express();
app.use(express.json());
app.get("/healthz", (req, res) => res.send("ok"));

app.post("/mcp", signedIn, async (req, res) => {
  const server = createServer();
  const transport = new StreamableHTTPServerTransport({ sessionIdGenerator: undefined });
  res.on("close", () => {
    transport.close();
    server.close();
  });
  await server.connect(transport);
  await transport.handleRequest(req, res, req.body);
});
app.all("/mcp", (req, res) => res.status(405).set("Allow", "POST").end());

app.listen(8080, "0.0.0.0", () => console.log("listening on 8080"));
