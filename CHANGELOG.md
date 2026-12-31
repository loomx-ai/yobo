# Changelog

## Unreleased

- Install and configure all 29 agents from Settings. Use browser sign-in, a provider key or an existing CLI account.

- Native chat with ZCode, Kiro, Auggie, Factory Droid, Muse Code, Goose, Kilo Code, Cline, Pi, OMP (Oh My Pi), Hermes Agent, Devin CLI, OpenCode 2 and Qoder CLI (China). ZCode and Pi use local ACP adapters. OpenCode 2 has a separate `opencode2` entry alongside the existing OpenCode integration.
- Agents that only accept stdio MCP can now use Yobo tools.

## 0.1.0 — 2026-12-30

- Local Bot conversations, delegation, proactive reminders, routines and paired devices.
- Support for Codex, DeepSeek Harness, Qoder, Antigravity and OpenCode V2.
- Native chat with Claude Code, Gemini CLI, GitHub Copilot CLI, CodeBuddy, Grok CLI, Qwen Code, Kimi Code, MiMo Code, MiniMax Code and Cursor CLI.
- Official macOS builds ask before downloading an update. The sidebar shows download progress and offers a retry after an interruption. Yobo waits for active work to finish before restarting and restores the selected local Bot and its text draft.
- The official macOS build enables usage statistics by default. You can inspect pending events or turn off sharing in **Settings → General → Privacy**. See [Privacy](PRIVACY.md).
- Agent detection leaves missing tools uninstalled. Install compatible versions from Settings.
- Supported agents now request approval by default. Older versions saved full access even when you never chose it. On the first upgrade, all Bots with full access return to request approval. Re-enable full access individually if needed. Historical runs retain their recorded permissions.
- After upgrading, open the assistant to review how reminders use the selected model. Background checks resume after the notice appears and only consider new messages from the last seven days.
- Full access requires confirmation in the desktop permission picker.
