# Verify processing limits

Use local servers with a known final payload. Count requests, published messages and committed files at the receiving end. A successful retry can hide an early timeout, so check the original attempt and any side effects. For a timed-out operation, check the failure phase, cancellation at the receiver and the next operation on the connection. See [settings and inheritance](limits.md).

## Full-size and real-time fixtures

From the repository root, these switches increase the delay or payload in the regular tests. They use test accounts and local upstreams.

```sh
CLARA_TEST_SLOW_MODEL=1 go test ./modules/models/cloud ./modules/settings/code -run '^Test(CloudModelWait(AfterHeaders)?|CodeModelWait)$' -count=1 -v
CLARA_TEST_SLOW_HTTP=1 go test ./internal/server -run '^TestAudioDiscoveryEachRequestHasOwnBudget$' -count=1 -v
CLARA_TEST_LARGE_MODEL=1 go test ./internal/server -run '^TestModelRequestBudgetAcrossTransports$' -count=1 -v
```

The first command includes both a failed and a successful wait. Allow about four minutes. Other tests use shorter delays or Go virtual time. The proxy and SSH tests run real protocol exchanges over controlled connections. The messaging fixtures use a local MTProto cluster and a simulated WeChat API and CDN. No live bot, object storage account or model subscription is required.

## Regression checks

| Area | Inputs and expected observations | Coverage |
| --- | --- | --- |
| 1.1 Tool migration | Start with a ten-minute tool deadline. Change it to 60 minutes. A 45-minute channel override survives and clearing it restores 60. Ignore the old automatically saved speech value. | `TestToolChannelDeadlineInheritance`, `TestLegacySpeechTimeoutAndInheritance` |
| 1.2 Model inheritance | With a provider at 5/1 minutes, check empty fields, wait only, idle only and both. Expect 5/1, 10/10, 5/2 and 10/2. | `TestUpstreamTimeoutOverrides`, `TestModelWaitInheritance`, `TestRouteTimeoutInheritance` |
| 1.3 Backups | Preview and import obsolete keys. Check partial restore, re-export and rejection of unrelated unknown keys. Run with SQLite and a disposable PostgreSQL database via `TEST_POSTGRES_DSN`. | `TestRuntimeLimitBackupInheritance`, `TestAdminBackupRoundTrip`, `TestAdminBackupRejectsRemovedFieldsBeforeSelection` |
| 1.4–1.5 Code and RPC | Check layered settings, explicit zero, omitted overrides, timer range, revision conflicts and cached tools. | `TestLayeredConfigurationAndRepeatedOverrides`, `TestTimeoutPrecedenceAndRange`, `TestWebTimerRange`, `TestProcessingLimitEditors`, `TestRuntimeSettingsPatchIsAtomic` |
| 2.1 HTTP | With a 30-second HTTP setting, two 20-second requests for models and voices finish. With one second, the stalled voice step is identified separately. | `TestAudioDiscoveryEachRequestHasOwnBudget` |
| 2.2–2.3 Connections | Exercise dial, TLS and headers. Delay CONNECT by 65 seconds with a 90-second budget. Repeat with 30 seconds and explicit cancellation. Verify proxy selection, authentication, HTTP/2 and reuse. | `TestDirectSetupBudget`, `TestConnectBudget`, `TestProxiedHTTP2AndBypass` |
| 2.4–2.5 Shared sockets | Delay a control frame by six seconds. A ten-second operation continues and a three-second operation stops. A late ping must not close a busy device or another container stream. | `TestWebSocketControlDeadline`, `TestIdleProbeStaleFailure`, `TestNodeStreamsSurviveDelayedPong`, `TestDesktopCommandDuringHeartbeat` |
| 3.1 First output | Hold the first body until 70 seconds with and without early headers. A 45- or 30-second wait yields `502 upstream_timeout`. A ten-minute or 90-second wait succeeds in one attempt. Check the same 70-second delay in direct Code. | `TestCloudModelWait`, `TestCloudModelWaitAfterHeaders`, `TestCodeModelWait` |
| 3.2–3.3 Output gaps | Distinguish text, reasoning, tool arguments and audio from headers, empty events, heartbeats and split JSON. Check progress, disabled timers and cancellation. | `TestOutputWaitUploadFirstOutputAndIdle`, `TestModelWaitIgnoresEmptyEvents`, `TestJSONOutputAcrossReads`, `TestOutputWaitDisabledAndCancellation` |
| 3.4–3.5 Titles and routing | Check provider deadlines for titles, idle-only socket collection, fallback before output and an interrupted partial stream. | `TestConversationTitleRequestUsesProviderDeadline`, `TestWebSocketReclaimsOnlyIdleConnections`, `TestStickyFailoverReplaysContinuationAndDoesNotReplayPartialStreams` |
| 4.1–4.3 Tool channels | Check all six channel types in Agent and desktop catalogs. Delay MCP initialization and execution separately. A 100 ms management deadline expires, while a three-second tool call succeeds over Streamable HTTP and SSE. Change the deadline in an existing Code session. | `TestChannelTimeoutsReachAgentAndDesktop`, `TestMCPDiscoveryAndToolHandshakeDeadlines`, `TestCloudToolUsesCurrentTimeout`, `TestDesktopToolsWithoutDevice`, `TestBodyTimeoutRespectsRoutedRequests` |
| 4.4 Commands | Simulate a 35-minute command under a 45-minute tool limit on local, SSH, device and container paths. A two-minute explicit timeout preserves initial output. Check execution counts. | `TestLocalShellCommandRuntime`, `TestSSHCommandRuntime`, `TestDesktopCommandDuringHeartbeat`, `TestRemoteCommandRuntime` |
| 4.5 Delegation | Run a 15-minute task with a 20-minute tool deadline. Wait one minute, then resume the same task. Distinguish canceling a wait from interrupting the task. | `TestTaskWaitInheritsToolTimeoutAndResumes`, `TestCancelWaitAndInterruptTask` |
| 5.1–5.3 File progress | Delay Telegram acknowledgments, send duplicate progress and interrupt blocked I/O. A 32 MiB upload crosses the former total budget, with each part and the final message sent once. | `TestIdleProgressAndCancellation`, `TestTelegramHeartbeatAndProtocolTimers`, `TestTelegramCancellationInterruptsBlockedIO`, `TestTelegramIdleOnlyTracksNewProgress`, `TestSendTelegramLargeFileOverSlowConnection` |
| 5.4 Quotes and delivery | Check an attachment on a quoted message, recovery of the fifth file and delivery ordering. | `TestTelegramQuoteDownloadIdle`, `TestReceiveFifthAttachmentRetryIsAtomic`, `TestMessageDeliveryOrderingRetryAndRouteInvalidation` |
| 5.5 Object storage | Read and write in small increments, stall a retry and confirm a signed upload after expiry. A 90-second PUT pause inside a ten-minute tool succeeds despite a one-minute ordinary interval. | `TestS3IdleTransferContinuesWhileMoving`, `TestS3IdleTracksEachByteOnce`, `TestS3UploadProgressOutlivesSignature`, `TestS3ToolKeepsExecutionDeadline` |
| 5.6 Remote files | Let the receiver commit after the transfer stops and reconnect after a lost response. Verify a single committed upload. | `TestContainerCommitOutlivesTransferIdle`, `TestNodeReconnectKeepsCompletedUpload` |
| 6.1 File size | Allow PDFs up to 64 MiB. Compare a 40 MiB document byte-for-byte through each message adapter and the WebUI download. | `TestTelegramLargePDF`, `TestWeChatEncryptedLargePDF`, browser check below |
| 6.2 Whole request | Set the limit to 32 MiB + 64 KiB. Check plain HTTP, zstd, WebSocket and Code. One byte over the effective limit yields 413. A rejected Code request must not reach the model. | `TestModelRequestBudgetAcrossTransports`, `TestProxyBodyLimitDoesNotMasqueradeAsModelOverflow` |
| 6.3 Images | Check source size and decode area independently of resize targets. Select a different Cloud model and check history packing. | `TestImageSubmissionLimitsAreOptional`, `TestCloudImageBudgetFollowsSelectedModel`, `TestHistoryUsesModelImageBudget` |
| 6.4 Complete output | Cross previous response limits, page tool results and replay ACP frames without losing the tail or executing again. | `TestFetchBeyondLegacyLimits`, `TestWebFetchPreservesMarkdownPastOldLimit`, `TestOriginalOutputSurvivesBatchPaging`, `TestACPFrameChunksPreserveToolAndHistory` |
| 6.5 Concurrency | Change the site and account settings independently. Check parallel children and batch ordering with more calls than slots. | `TestAgentAppliesRuntimeQuotas`, `TestSubagentParallelCodeMode`, `TestMixedToolBatchRetainsOrderAndCompleteResults` |

## Client checks

Use an isolated Cloud data directory. At 1440 × 900 and 390 × 844, inspect Processing limits, the tool channel, provider, model and messaging binding. Save, reopen and clear the fields. Switch the model from a 5/1-minute provider to a 7/3-minute provider and check both placeholders. Confirm an idle-only override survives reopening. Test a health probe delayed beyond five seconds. Upload and preview a 40 MiB PDF, download it and compare all bytes.

Run the CLI integration tests `TestCloudEntrypoints`, `TestInlineScriptStepsPTY` and `TestACPResumeAcrossProcesses`. Open a local demo session, exit, resume and verify both turns. In foreground device mode, run two overlapping commands with a one-second HTTP setting. Verify a longer command completes, a shorter command preserves partial output, and the same connection accepts a third command.

For dependency upgrades, follow the [WebSocket](../../third_party/websocket/CLARA.md) and [ACP](../../third_party/acp-go-sdk/CLARA.md) patch notes. Repeat the Telegram heartbeat and acknowledgment tests when changing gotd. External proxy policy, third-party disconnections and the line-size capabilities of older ACP peers remain outside the application.
