# Code tool channels

Clara Code, the TUI and ACP share one channel catalog. Discover it with `return await api()` in Code Mode. The active model and the device connector are independent of tool availability.

Code checks each feature separately. A local channel wins, including a disabled or invalid one. If a local call fails, Code reports the error without sending the input to another provider. For an unconfigured feature, a signed-in client can use the channel assigned by [Clara Cloud](../cloud/configuration.md#tool-channels). The search provider controls both search and fetch. A local MCP server name takes precedence over the same service name in Cloud, including for disabled and disconnected servers.

For a Go host, see [media provider packages](package-boundaries.md#media-providers).

## Configure local services

Put any needed entries in `~/.clara/tools.json` or the current directory's `.clara/tools.json`. This example runs an sd.cpp HTTP server locally, sends OCR to a configured DeepSeek account and disables speech synthesis.

```json
{
  "channels": {
    "image": {"provider": "sdcpp", "endpoint": "http://127.0.0.1:8368"},
    "document": {"provider": "deepseek", "request_timeout_seconds": 1200},
    "speech": {"enabled": false}
  }
}
```

Put provider credentials in the global `~/.clara/auth.json`. Keep existing model credentials. Cloud sign-in uses the separate `cloud.json` file.

```json
{
  "channels": {
    "document": {"api_key": "REPLACE_ME"}
  }
}
```

| Feature | Local configuration | Code Mode function |
| --- | --- | --- |
| Web | [`web_search`](configuration.md#web-search-and-fetch), DeepSeek or OpenSERP | `clara__web__search`, `clara__web__fetch` |
| Image | `channels.image`, provider `sdcpp` | `clara__image__generate` |
| Document | `channels.document`, provider `deepseek` | `clara__document__ocr` |
| Transcription | `channels.asr`, provider `deepseek` or `audiocpp` | `clara__speech__recognize` |
| Speech | `channels.speech`, provider `deepseek`, `audiocpp` or `breeze` | `clara__speech__generate` in the main session |
| MCP | [`mcp.json`](configuration.md#mcp-servers) | `mcp__<server>__<tool>`, plus resource and prompt helpers |

DeepSeek media channels use `https://api.deepseek.com` unless an `endpoint` is supplied. For audio.cpp set the server `endpoint` and registered `model`. For Breeze set the HTTP endpoint and pass the desired voice ID when generating speech. For sd.cpp specify the HTTP base URL, with an optional `/v1`, model ID and API key. Start the server separately.

## Channel deadlines

For a local image, document, transcription or speech channel, set `request_timeout_seconds` to a positive number of whole seconds. Code uses the same value for tool execution and provider requests. Zero or omission inherits `default_timeout_seconds` in `tools.json` (600 seconds by default). See [tool deadlines](configuration.md#tool-deadlines). A failed or timed-out request keeps the selected provider.

Breeze discovery, WebSocket setup and synthesis share the time remaining for the call.

For Cloud tools, Code retrieves the effective channel deadline before each call, including before local file reads. The saved catalog is for discovery only. When an older server omits execution limits, Code uses its ordinary tool deadline. An existing session picks up the next saved limit without a restart. Caller cancellation still ends the operation.

## Use channels

```js
const path = await tools.clara__image__generate({
  prompt: "An ink sketch of a forest trail",
  size: "768x512"
})
return path
```

Pass a reference image in `path` to edit it. Code saves generated PNG and WAV files in the agent home's `outputs/` directory. When a Cloud operation needs an input file, Code reads the selected file and sends its bytes and basename with the tool input. The provider credentials stay on the host that calls the provider.

Local OCR returns five pages per batch. Continue with `start_page` set to the preceding response's `next_page` in the same run. Local recognition splits WAV or Ogg Opus audio into requests of at most 32 MiB or 600 seconds, subject to tighter provider requirements. These batch sizes come from the [shared processing defaults](../../internal/mediaconfig/audio.go). Cloud uses the channel's [processing settings](../cloud/limits.md). Neither batch size limits the total input processed.

## Cloud discovery

Signing in enables [desktop tool discovery](../cloud/api.md#tool-discovery-and-execution) even with a local model. The generated `cloud/tools-store.json` contains the last public catalog for the current account and instance. If discovery is offline, Code can present this matching catalog. Execution still requires the current login and Cloud checks the channel on every call. Changing the account or instance prevents reuse of earlier tools. A Cloud sign-in never writes the catalog into the local tool configuration.
