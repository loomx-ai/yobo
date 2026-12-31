# Native chat with a local ACP agent

In Settings → Agent, select an agent and choose Download and install. Complete browser sign-in or enter the provider key shown in settings. You can also use a CLI configured outside Yobo. If the program is outside `PATH`, set its executable path in the agent’s settings. Select the agent when creating a Bot or change agents in the model picker.

Each JSON profile here defines one executable and its fixed launch arguments and optional environment variables for both the desktop picker and the Go runtime. Yobo can use the CLI's credentials or a key scoped to that agent and executable. Detection checks the installed program, and the CLI may still request authentication when opening a session or sending a prompt.

Yobo starts an isolated ACP process for each chat execution and model lookup. The CLI’s own workspace access policy remains in effect. Yobo handles permission requests sent by the CLI and exposes the current Bot’s tools through a session-scoped MCP endpoint. When the agent only accepts stdio MCP, it starts a local Yobo subprocess that forwards requests to the same endpoint.

The managed installer handles the following dependencies. For a custom installation, check these requirements.

- For ZCode, sign in to ZCode and install `zcode-acp-server` with npm on Node.js 24 or newer. Select the `zcode-acp` executable.
- For Pi, install Pi and `@wenzewoo/pi-acp`. Select `pi-acp` and use Pi's own login.
- For Hermes Agent, include both ACP and MCP support so the CLI can connect to Bot tools.
- For OpenCode 2 over ACP, use `opencode2` or set the path to a V2 `opencode` executable. The existing OpenCode entry continues to use its native HTTP API.
- Qoder CLI (China) discovers `qoderclicn` or `qodercn` and uses its own login. The international Qoder entry is configured separately.

Cursor CLI uses ACP with a signed-in account. For read-only text chat with a local provider, set the executable path to `cursor-agent-local` or `agent-local`. Configure the provider and trust the workspace in Cursor first. The local variant uses Cursor’s streaming Ask mode and accepts `CURSOR_MODEL` as its default model. It does not receive Yobo tools or image attachments.

## Adding a brand icon

Include the provider's mark as `<id>-icon.svg` or `<id>-icon.png` under [agent-logos](../../../../apps/desktop/src/components/agent-logos/) and import it in [AgentIcon](../../../../apps/desktop/src/components/agent-icon.tsx). Record the source in the [third-party notices](../../../../THIRD_PARTY_NOTICES.md). Set dark-mode inversion or a shared product mark in [agent-brand.ts](../../../../apps/desktop/src/components/agent-brand.ts).

Run `make contracts` after adding or renaming an agent or changing artwork. The [public catalog](../../../../apps/shared/agent-catalog.json) supplies the website with display names, icon filenames, theme treatment and content hashes. `make check` verifies the catalog against the native agents, these profiles and the artwork. The Electron settings test checks that every card loads the expected image.
