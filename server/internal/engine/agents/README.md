# Native chat with a local ACP agent

Install the CLI and complete its sign-in in a terminal. Open Settings → Agents in Yobo and run detection again. If the program is outside `PATH`, set its executable path in the agent’s settings. Select the agent when creating a Bot or change agents in the model picker.

Each JSON profile here defines one executable and its fixed launch arguments for both the desktop picker and the Go runtime. Yobo uses the CLI's credentials. Detection checks the installed program, and the CLI may still request authentication when opening a session or sending a prompt.

Yobo starts an isolated ACP process for each chat execution and model lookup. The CLI’s own workspace access policy remains in effect. Yobo handles permission requests sent by the CLI and exposes the current Bot’s tools through a session-scoped MCP endpoint.

Cursor CLI uses ACP with a signed-in account. For read-only text chat with a local provider, set the executable path to `cursor-agent-local` or `agent-local`. Configure the provider and trust the workspace in Cursor first. The local variant uses Cursor’s streaming Ask mode and accepts `CURSOR_MODEL` as its default model. It does not receive Yobo tools or image attachments.
