# Third-party notices

The [Apache License](LICENSE) covers Yobo's original code. The following material retains separate terms.

- **OpenConnector 1.9.9** © 2026 OOMOL. The embedded `connector_catalog.zip` contains a selected and transformed directory, setup metadata and tool schemas. Yobo adapts authentication profiles, adds tool mappings and distributes localized descriptions and labels in `connector_copy.json.gz` and `connector-*.json`. Source material includes the [OpenConnector project](https://github.com/oomol-lab/open-connector) and [OOMOL directory](https://oomol.com/zh-cn/integrations/). See the [modified license](licenses/openconnector/LICENSE.txt), [Apache terms](licenses/openconnector/LICENSE-APACHE-2.0.txt) and [upstream notices](licenses/openconnector/NOTICE.md). The modified license includes additional conditions on hosted connector services. These materials are outside the blanket Apache-2.0 grant for Yobo code.
- Translation tooling used the [OPUS-MT English to Chinese model](https://aclanthology.org/2020.eamt-1.61/) by Jörg Tiedemann and Santhosh Thottingal under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). Translations were edited. Model weights are not bundled.
- Chinese holiday data comes from [NateScarlet/holiday-cn](https://github.com/NateScarlet/holiday-cn) under the [MIT license](server/internal/routines/holidays/LICENSE).
- The Claude Code, Cline, CodeBuddy, GitHub Copilot, Cursor, Devin, Gemini CLI, Goose, Grok, Hermes Agent, Kilo Code, Kimi, Kiro, Xiaomi MiMo, MiniMax, Muse, Pi and Qwen icons come from [Lobe Icons](https://github.com/lobehub/lobe-icons) (`@lobehub/icons-static-svg` 1.107.0) under the [MIT license](licenses/lobe-icons/LICENSE).
- The [Auggie](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/auggie/icon.svg) and [Factory Droid](https://github.com/agentclientprotocol/registry/blob/c955149b58f7bcf230e76ea4e8c2291c135e50d9/factory-droid/icon.svg) icons come from the Agent Client Protocol registry under the [Apache License 2.0](LICENSE).
- The [Oh My Pi icon](https://github.com/can1357/oh-my-pi/blob/c1c5cea69aeef2062cebfafd1b31d4a58727fee5/site/public/favicon.svg) is included under its [MIT license](licenses/oh-my-pi/LICENSE). The [ZCode icon](https://zcode.z.ai/favicon-192x192.png) comes from the product website.
- Provider names, logos and marks belong to their owners. References identify supported integrations and do not imply endorsement. The desktop app and demo use the OpenCode mark from Simple Icons (CC0).
- The app bundles Electron and Chromium, the Geist typeface, Lucide icons, JavaScript libraries and Go modules. Release packages include their license texts under `Resources/licenses`. Source dependencies are pinned in `apps/package-lock.json` and `server/go.sum`.

## Connector artwork

The offline connector sheet includes rasterized [SVG Logos](https://github.com/gilbarbara/logos) via @iconify-json/logos 1.2.21 and [Simple Icons](https://github.com/simple-icons/simple-icons) 16.42.0 (CC0), plus [Lucide](https://lucide.dev/) pictograms for service types. Some icons use alternate colors for dark mode. DingTalk and WeCom artwork comes from [Ant Design Icons](https://github.com/ant-design/ant-design-icons) (@ant-design/icons-svg 4.6.0).

MIT LICENSE

Copyright (c) 2018-present Ant UED, https://xtech.antfin.com/

Permission is hereby granted, free of charge, to any person obtaining
a copy of this software and associated documentation files (the
"Software"), to deal in the Software without restriction, including
without limitation the rights to use, copy, modify, merge, publish,
distribute, sublicense, and/or sell copies of the Software, and to
permit persons to whom the Software is furnished to do so, subject to
the following conditions:

The above copyright notice and this permission notice shall be
included in all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND,
EXPRESS OR IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF
MERCHANTABILITY, FITNESS FOR A PARTICULAR PURPOSE AND
NONINFRINGEMENT. IN NO EVENT SHALL THE AUTHORS OR COPYRIGHT HOLDERS BE
LIABLE FOR ANY CLAIM, DAMAGES OR OTHER LIABILITY, WHETHER IN AN ACTION
OF CONTRACT, TORT OR OTHERWISE, ARISING FROM, OUT OF OR IN CONNECTION
WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE SOFTWARE.
