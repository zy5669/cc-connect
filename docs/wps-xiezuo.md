# WPS Xiezuo Platform Setup Guide

This guide explains how to connect **cc-connect** to WPS Xiezuo (WPS 365 collaboration) so users can talk to an AI coding agent from WPS chats.

## Prerequisites

- A WPS Open Platform application with app chat events enabled
- `app_id` and `app_secret` for the application
- A machine running cc-connect; no public IP is required
- An agent such as Claude Code, Codex, or Gemini CLI configured in cc-connect

## Connection Model

The platform uses WPS event WebSocket delivery and WPS REST APIs:

- Incoming events: WebSocket at `wss://openapi.wps.cn/v7/event/ws`
- Authentication: KSO-1 HMAC-SHA256 headers
- Event payloads: encrypted with AES-256-CBC and verified with HMAC-SHA256 signatures
- Outgoing replies: REST API with a cached `client_credentials` access token

cc-connect sends ACK frames on the WebSocket writer loop, so no public callback URL is needed.

## Configure WPS

In the WPS Open Platform console:

1. Create or select an application.
2. Enable app chat/message capabilities for the application.
3. Enable event WebSocket delivery.
4. Subscribe to message events:
   - `kso.app_chat.message`
   - Recall events (`kso.app_chat.message` with operation `recall`) to stop or remove a user request when its message is withdrawn
5. Grant the permissions needed to send app chat messages and reactions.
6. Grant `kso.chat_message.readwrite` so cc-connect can download images and local files attached to chat messages.
7. Grant `kso.file.read` (or `kso.file.readwrite`) so cc-connect can resolve shared cloud-document links and extract their content.
8. Copy the application `app_id` and `app_secret`.

The exact console names may vary by WPS tenant and app type. If the connection fails with authorization errors, verify that the app is published/enabled for the target organization and has the required app chat permissions.

## Configure cc-connect

Add `wps-xiezuo` to a project in `config.toml`:

```toml
[[projects]]
name = "my-project"

[projects.agent]
type = "claudecode"

[projects.agent.options]
work_dir = "/path/to/your/project"

[[projects.platforms]]
type = "wps-xiezuo"

[projects.platforms.options]
app_id = "your-wps-xiezuo-app-id"
app_secret = "your-wps-xiezuo-app-secret"
allow_from = "*"        # optional; set to WPS user IDs in production
clean_reply = false     # optional; strip thinking/tool progress lines
quote_reply = "normal"  # normal, off, or all
recall_notify = false   # send a separate message after successful recall
group_reply_all = false # optional; true also answers unmentioned group messages
max_attachment_bytes = 2147483648 # optional; default 2 GiB, maximum 5 GiB
```

### Options

| Option | Required | Default | Description |
|--------|----------|---------|-------------|
| `app_id` | yes | - | WPS Open Platform application ID |
| `app_secret` | yes | - | WPS Open Platform application secret |
| `allow_from` | no | all users | Comma-separated WPS user IDs allowed to use the bot; set this in production |
| `clean_reply` | no | `false` | Removes common thinking/tool progress lines from replies before sending |
| `quote_reply` | no | `"normal"` | `normal` quotes regular text replies and sends thinking and tool progress as standalone messages. `off` sends all text as standalone messages. `all` also quotes thinking and tool progress. |
| `recall_notify` | no | `false` | Set to `true` to send a separate bot message after a successful recall. Errors still receive a reply. |
| `group_reply_all` | no | `false` | By default, group messages must @mention this bot or quote one of its messages to trigger an agent reply. Set to `true` to also answer other group messages from allowed users. |
| `base_url` | no | `https://openapi.wps.cn` | Override WPS REST API base URL for private or test environments |
| `max_attachment_bytes` | no | `2147483648` (2 GiB) | Per-attachment limit used by the WPS adapter. Must be greater than zero and no more than `5368709120` (5 GiB). |

The public WPS chat-resource upload documentation does not specify a maximum file size. cc-connect therefore uses a 2 GiB default and allows deployments to raise it up to 5 GiB, based on the 5 GB limit documented for WPS document-attachment uploads. This is an adapter-side bound, not a claim that the chat-resource API guarantees 5 GiB. The top-level `max_attachment_size_mb` setting still limits files loaded by the `cc-connect send` command before they reach a platform; raise that setting as well when sending larger generated files through the CLI.

## Start and Verify

Start cc-connect:

```bash
cc-connect -config /path/to/config.toml
```

Expected logs include:

```text
level=INFO msg="wps-xiezuo: connecting" endpoint=wss://openapi.wps.cn/v7/event/ws
level=INFO msg="wps-xiezuo: connected"
level=INFO msg="platform started" project=my-project platform=wps-xiezuo
```

Send a message to the WPS app chat. cc-connect should receive the encrypted event, ACK it, forward the text to the configured agent, and send the reply back through the WPS message API.

When you quote another message, cc-connect includes its text in the context sent to the agent if the app can read the original. The `quote_reply` setting controls whether the bot's outgoing text quotes your request. If WPS reports that the request is unavailable, the bot sends a standalone message to the chat.

### Incoming files and images

Images and local files sent in WPS chats are downloaded through the WPS message-resource API and forwarded to the configured agent as attachments. This includes images embedded in rich-text messages. The adapter applies `max_attachment_bytes` per attachment.

WPS cloud-document messages are different from local attachments. With `kso.file.read` (or `kso.file.readwrite`) application permission, cc-connect resolves the `link_id` and attempts to extract Markdown正文 using the Drive content API. The document title, link, and extracted content are forwarded to the agent under an explicit marker stating that the content was read with application authorization; the agent should use that body directly instead of trying to open the login-protected web link. If the application cannot access a document, cc-connect falls back to forwarding only the title and `link_url`.

### Sending files and images back to WPS

From an active WPS chat turn, use `cc-connect send --image /absolute/path/to/image.png` or `cc-connect send --file /absolute/path/to/report.pdf`. The bot uploads the attachment and sends it to the current chat. Both `max_attachment_size_mb` (50 MiB by default for the CLI) and the adapter's `max_attachment_bytes` limit apply.

### Audio and video

Incoming voice messages can be transcribed when speech recognition is configured. Incoming videos are forwarded to the agent as file attachments. From an active turn, `cc-connect send --audio /absolute/path/to/voice.wav` and `cc-connect send --video /absolute/path/to/clip.mp4` send native WPS media messages. Other audio and video formats are sent as file attachments.

### Recalling bot messages

Use Reply on a message sent by the bot, then send `/recall` or “撤回这条消息”. The WPS adapter reads the request's message details when the WebSocket event omits the quote ID.

The bot recalls the exact quoted message using its application credentials and the `kso.chat_message.readwrite` permission. This works for text, images, and files the bot sent. The sender of the recall request must be allowed by `allow_from`, and the bot must still be in the chat. WPS displays its system notice after the recall. Set `recall_notify = true` to receive an additional confirmation from the bot. [WPS recall API](https://365.kdocs.cn/3rd/open/documents/app-integration-dev/wps365/server/message/message_managment/recall-chat-message)

## Security Notes

- Always set `allow_from` for production deployments.
- Keep `app_secret` out of source control. Environment variable substitution is supported in `config.toml`, for example `app_secret = "${WPS_XIEZUO_APP_SECRET}"`.
- Debug logs avoid printing decrypted WPS message payloads by default.

## Troubleshooting

**Connection fails immediately**

- Confirm `app_id` and `app_secret` are correct.
- Confirm the app has WebSocket event delivery enabled.
- Confirm the app is available to the organization where you are testing.

**Messages arrive but replies fail**

- Confirm the app has message send permissions.
- Check whether the tenant requires the `/oauth2/token` or `/openapi/oauth2/token` token endpoint; cc-connect tries both.
- Verify the target chat allows app messages.

**Images or local files are ignored**

- Confirm the app has `kso.chat_message.readwrite` permission.
- Confirm the permission is enabled for the organization where the file was sent.
- Check for `wps-xiezuo: image download failed` or `wps-xiezuo: file download failed` in the logs.

**Bot responds to unexpected users**

- Set `allow_from` to a comma-separated list of WPS user IDs.
- Users can send `/whoami` to discover the ID used by cc-connect.
