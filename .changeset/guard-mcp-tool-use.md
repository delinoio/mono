---
"delino-gateway": patch
"@servers/gateway-api": patch
---

Apply tool name and type policies to Anthropic `mcp_tool_use` blocks. A denied or unlisted MCP tool name now blocks the request or response. These blocks have the tool type `mcp`.
