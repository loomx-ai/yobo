// ACP mounts MCP clients per session but does not expose toolCallTimeoutMs.
// Preserve Yobo's 30-minute approval/tool window through Cordis' config hook.
// This affects only Yobo's HTTP bridge in the private Harness process.
export const name = 'yobo-mcp-policy';

export function apply(ctx) {
  ctx.on('internal/config', function (_config, next) {
    const config = next();
    if (this?.runtime?.name === 'mcp-client' && config?.serverName === 'yobo' && config.transport === 'streamable-http') {
      return { ...config, toolCallTimeoutMs: 1_800_000 };
    }
    return config;
  }, { global: true });
  ctx.provide('yoboMcpPolicy', { ready: true });
}
