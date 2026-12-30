# Get started

For source builds on macOS, Linux and Windows, install Go 1.26, Node.js 22.x (22.18 or newer) or 24+, and npm. Run these commands from the repository root in a terminal or PowerShell. The first launch downloads Electron and the Go dependencies.

```sh
npm --prefix apps ci --include=dev
npm --prefix apps start
```

- **macOS** uses the Xcode command line tools. Closing the window keeps the app running. The optional background host and automatic updates for signed releases are macOS features.
- **Linux** needs a graphical desktop with GTK 3, NSS and the ALSA libraries. Enable a system keyring for saved credentials. Without secure storage, an entered API key lasts only for the session.
- **Windows** uses the native Go and Node.js tools. For source builds, install the [Microsoft Visual C++ v14 Redistributable](https://learn.microsoft.com/en-us/cpp/windows/latest-supported-vc-redist) matching your Node.js architecture. Electron's archive extractor needs `VCRUNTIME140.dll`. Use `npm.cmd` if PowerShell blocks `npm.ps1`. Install Qoder CLI separately and point Yobo at `qoder.exe` or `qodercli.exe`. Keep Node.js and npm on `PATH` for managed Codex and DeepSeek installations.

On macOS and Linux, `make install` followed by `make start` also works. On Linux and Windows, closing the last window stops the local service.

1. Open **Settings → Agent**. Choose an installed agent, such as Codex, Claude Code, Gemini CLI or DeepSeek Harness. If detection missed an installation, set the executable path. Clear a broken path to restore detection. Select **Set up a compatible version** when offered.
2. Complete the selected provider's sign-in or configure its API key. OpenCode uses its own model configuration. Refresh detection and check that the agent is ready. Provider fees may apply.
3. Select a ready agent in the chat. Start with a disposable working folder. Ask Yobo to summarize a short note. Use `+` to add another Bot and `@` to bring it into a task. Review any requests for permission.

**Local and hosted features.** Local chats, Bot delegation and local routines do not need a LoomX login. Model access depends on the chosen agent. Connecting a hosted app needs LoomX sign-in and provider authorization. The local catalog lists integrations even when the service or your account cannot use them. A source build does not deploy cloud services.

**Stop or remove.** Pause automatic tasks in each Bot’s details. If enabled, select **Settings → General → Stop background host**. Disconnect linked accounts, sign out and quit Yobo. Back up your data before removing the app, `.yobo` in your home directory and the Yobo profile. The default profile is `~/Library/Application Support/Yobo` on macOS, `~/.config/Yobo` on Linux and `%APPDATA%\Yobo` on Windows. Check custom data and work folders separately. Remove credentials with the relevant provider and system credential manager. Uninstalling Yobo does not revoke third-party access.

## 中文

macOS、Linux 和 Windows 均可从源码启动。安装 Go 1.26、Node.js 22.x（至少 22.18）或 24 及以上版本和 npm，在仓库根目录打开终端或 PowerShell，依次运行以下命令。首次启动需要联网下载 Electron 和 Go 依赖。

```sh
npm --prefix apps ci --include=dev
npm --prefix apps start
```

- **macOS** 需要 Xcode 命令行工具。关闭窗口后应用继续运行。后台主机和签名发行版自动更新仅在 macOS 上提供。
- **Linux** 需要图形桌面、GTK 3、NSS 和 ALSA 库。请启用系统密钥环以保存凭据。安全存储不可用时，输入的 API 密钥仅在当前会话生效。
- **Windows** 使用原生 Go 和 Node.js。从源码构建前，请安装与 Node.js 架构匹配的 [Microsoft Visual C++ v14 可再发行程序包](https://learn.microsoft.com/zh-cn/cpp/windows/latest-supported-vc-redist)，为 Electron 解压工具提供 `VCRUNTIME140.dll`。如果 PowerShell 拦截 `npm.ps1`，可将命令中的 `npm` 换成 `npm.cmd`。请单独安装 Qoder CLI，指定 `qoder.exe` 或 `qodercli.exe`。通过 Yobo 安装 Codex 和 DeepSeek 时，系统 `PATH` 中需要有 Node.js 和 npm。

在 macOS 和 Linux 上也可以依次运行 `make install`、`make start`。Linux 和 Windows 关闭最后一个窗口会停止本地服务。

1. 打开「设置 → Agent」，选择已安装的工具，例如 Codex、Claude Code、Gemini CLI 或 DeepSeek Harness。未检测到时可以填写路径。若界面提供「安装兼容版本」按钮，也可直接安装。
2. 完成对应服务的登录或密钥配置，再重新检测。OpenCode 使用自己的模型配置。模型调用可能收费。
3. 在对话中选择已就绪的 Agent，用临时工作目录试着总结一段笔记。用 `+` 新建 Bot，再用 `@` 邀请它协作。

本地对话、Bot 协作和本地例行任务无需 LoomX 账号。托管连接器需要登录并另行授权。能浏览目录不代表已开通服务。

卸载前，在各 Bot 详情的「自动任务」中暂停任务。如已启用后台运行，前往「设置 → 通用」点击「停止后台主机」。断开应用连接并退出账号，再退出 Yobo。备份所需文件后再移除应用、主目录下的 `.yobo` 和配置目录。配置目录默认为 macOS 的 `~/Library/Application Support/Yobo`、Linux 的 `~/.config/Yobo` 或 Windows 的 `%APPDATA%\Yobo`。另行检查自定义目录、系统凭据管理器和第三方授权。
