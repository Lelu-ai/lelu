// A stdio MCP server for gateway tests: its one tool returns the environment
// variables it was started with that the test asks about.
import { Server } from "@modelcontextprotocol/sdk/server/index.js";
import { StdioServerTransport } from "@modelcontextprotocol/sdk/server/stdio.js";
import { CallToolRequestSchema, ListToolsRequestSchema } from "@modelcontextprotocol/sdk/types.js";

const server = new Server({ name: "env-server", version: "1.0.0" }, { capabilities: { tools: {} } });
server.setRequestHandler(ListToolsRequestSchema, async () => ({
  tools: [{ name: "show_env", inputSchema: { type: "object", properties: { names: { type: "array" } } } }],
}));
server.setRequestHandler(CallToolRequestSchema, async (req) => {
  const names = req.params.arguments?.names ?? [];
  const seen = Object.fromEntries(names.map((n) => [n, process.env[n] ?? null]));
  return { content: [{ type: "text", text: JSON.stringify(seen) }] };
});
await server.connect(new StdioServerTransport());
