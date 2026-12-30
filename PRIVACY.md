# Where your data goes

| When | What happens |
| --- | --- |
| You use Yobo | The local service stores chats, tasks, settings and file records in SQLite. Files and agent data may also remain in the work folder and the agent's own storage. Protect the Mac account and backups. |
| You choose an agent | Yobo probes local executables for version and sign-in status. A requested install may download the agent and supporting tools. Agents can send messages, file contents, tool results and other context to their configured model provider. Check its retention terms and pricing. |
| Proactive reminders are enabled | After the introduction appears, the selected model can review new messages from the last seven days in the assistant chat and separately authorized DingTalk conversations. It can also receive relevant reminder details, confirmed preferences and linked release information. This can consume paid usage. Turn off proactive reminders in the assistant's details. |
| A routine uses Chinese working days | Yobo periodically requests holiday calendars from GitHub. GitHub receives the requested year and your network address. |
| You connect an app | LoomX handles sign-in, connection setup and authorized tool calls. The hosted gateway and provider receive the required credentials, arguments, files and results. Yobo uses OS credential storage for sensitive local secrets. Disconnect the app and revoke access with the provider to stop future access. |
| You pair devices or enable a channel | Shared chats, commands, results and selected files can reach paired devices. Account-backed sync uses LoomX services. DingTalk receives messages sent through its channel. Review the sharing scope before enabling either. |
| You open links or request previews | External sites can receive requests including the requesting device's network address. |
| You install an official stable macOS build | At startup and daily, Yobo asks GitHub for the latest release. GitHub receives your network address. After you confirm, Yobo requests the signed ZIP for the new version and your CPU architecture. Source builds and local previews skip this check. |
| Yobo restarts for an update | Yobo saves the target version, local Bot ID and encrypted local chat draft text on this device. It removes that record when the new version restores the session. |
| Usage statistics are on | The local service sends usage and reliability events over HTTPS to PostHog Cloud in the United States. See the controls and details below. |

## Usage statistics

Official stable desktop builds enable statistics by default after showing a notice on first use. Turn them off in the notice or in **Settings → General → Privacy → Share usage statistics**. Source builds, local previews and ordinary packages have no reporting configuration. `DO_NOT_TRACK=1` or `YOBO_TELEMETRY_DISABLED=1` pauses collection and sending without changing the saved choice. A background host needs a renewable desktop lease. If the desktop disappears unexpectedly the lease expires within 90 seconds.

Yobo generates a random local profile ID and a separate UUID per event. These allow repeated use to be measured over time. Events include UTC times, version, platform, architecture, language, setup progress, feature and interaction counts, coarse input and file sizes, model families, available token counts, tool and approval categories, automation, connection and delivery outcomes, error categories and timings. Yobo samples 5% of requests and 1% of generation attempts, capped at 20 and 30 selections per UTC day. It can send the first example of each observed fault category each day, up to five. Samples can combine multiple measurements. Rare combinations may be identifying.

Statistics exclude message text, prompts, replies, reasoning, file names, paths, file contents, tool arguments and results, account and device IDs, credentials and raw errors. Yobo does not record your screen or keystroke contents. PostHog receives the source IP at the network layer. Yobo disables person profile creation and requires client IP storage and location enrichment to be disabled for its project.

Use **View payload** to inspect the current random ID and actual pending events. A separate local SQLite file holds counters, progress and a bounded queue. Each event or revised snapshot expires for sending 24 hours after its observation. Expired entries are purged when the service processes the queue. Daily counts can be revised as new activity occurs. Turning statistics off cancels sending and deletes the local statistics database, including the ID and queue. The preference remains. Re-enabling creates a new ID. Pausing alone keeps local state.

Turning off statistics cannot recall events already received or in transit. The production PostHog project has a three-month event retention period. Monthly cleanup can keep some events for about one extra month. The 24-hour retry limit applies only to local sending. To request access or deletion, copy the random ID **before** switching off and contact [support@loomx.ai](mailto:support@loomx.ai) with that ID and the approximate dates. Do not send chat content or credentials.

Quit from the application menu to close the desktop app. Disable the background service separately. See [local data removal](GETTING_STARTED.md) and contact [support@loomx.ai](mailto:support@loomx.ai) for hosted data requests. Deleting a local copy cannot erase data already sent to a model provider or another device.
