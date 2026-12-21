# sr

Run Claude Code and Codex across several subscription accounts. sr tracks each
account's usage, starts every session on an account with headroom, and moves a
running session to another account when the current one hits its limit.

## Install

On macOS or Linux, install the CLI from the [Homebrew tap](https://github.com/cgrunewald/homebrew-tap).

```sh
brew install cgrunewald/tap/sr
sr --help
```

You can also download a [prebuilt CLI](https://github.com/cgrunewald/sr/releases/latest)
or build from a checkout with Go 1.23.2 or newer using `go build -o sr .`.

Install the `claude` or `codex` CLI on your `PATH` for each provider you use.

## Use

```
sr status                      # refresh and show usage for every account
sr status --json               # same refresh, with JSON output
sr status --cached             # show saved usage without contacting providers
sr login claude work           # sign in to another account (runs the tool's own login)
sr login codex personal
sr claude [claude args...]     # supervised session; switches account when full
sr codex [codex args...]
sr claude -p "summarise this"  # non-interactive commands just run under a good account
sr exec claude -- some-command # run anything with an account's environment
sr serve --addr 127.0.0.1:8787 # OpenAI-compatible chat completions API
sr daemon install              # ...as a background service
sr remove claude work
sr profile create claude lean  # see Profiles
```

Your existing `claude` and `codex` logins are adopted as an account named
`default` the first time sr runs; nothing is copied.

`sr status` asks Claude Code and Codex for current limits in parallel, without
sending a model prompt. It saves the results for account selection and the
usage API. If a CLI is unavailable, reports no usage, or misses the eight-second
deadline, sr warns on stderr and keeps that account's previous numbers and
timestamp. Use `sr status --cached --json` for offline scripts.

Before an interactive launch or resume, sr checks that provider's accounts and
prints the login it selected. To avoid repeated quota requests, launches reuse
readings less than two minutes old unless a window reset or a limit was flagged.
Running `sr status` or switching accounts after a limit always requests fresh data.

To reopen a Claude session, pass its ID as usual.

```sh
sr claude --resume <session-id>
```

When the saved owner differs from the selected login, sr uses Claude's
`--fork-session` to continue the history under a new ID. The original session
stays intact. If Claude has yet to record the selected login's identity, sr
also forks an owned session as a precaution. Session names and the interactive
picker are handled by Claude.

A session created by a local command like `/status` can have an ID but no
conversation to restore. When sr confirms this, it warns before launching and
suggests a recent session with messages from the same project if it finds one.
It still opens the ID you requested. To use the suggestion, rerun your command
with the suggested ID after `--resume`.

For `sr <provider>` and `sr exec`, `--sr-account=<name>` selects the starting
account, `--sr-profile=<name>` selects a profile, and `--sr-no-switch` disables
switching. `SR_CONTINUE_PROMPT` overrides
the message sent to a resumed session.

### What happens at the limit

1. The provider reports the limit (Claude Code: a `StopFailure` hook with
   `rate_limit`; Codex: `rate_limit_reached_type` or a usage-limit error in the
   session log).
2. sr benches that account until its window resets, and picks the available
   account with the most headroom.
3. sr stops the agent, restores the terminal, and continues the conversation
   under the new account with the same profile and a "continue" prompt.
   Claude forks the session and Codex resumes the existing session.

If no other account has headroom the session is left running and sr sets the
terminal title to say when the next account frees up.

### Profiles

A profile is a named agent configuration (settings, skills, plugins, hooks)
that is independent of the account. Session history is shared by all profiles.

```
sr profile create claude lean                 # blank: no skills, plugins or hooks
sr profile create claude review --from default  # a copy of your current setup
sr profile list
sr profile path claude lean                   # the directory to edit
sr claude --sr-profile=lean
sr profile remove claude lean
```

| | Claude Code | Codex |
|---|---|---|
| A profile is | a complete config directory (`CLAUDE_CONFIG_DIR`) | an overlay: any top-level entry in it (`config.toml`, `skills/`, `AGENTS.md`, ...) replaces the one in `~/.codex` |
| Blank profile | clean configuration | changes nothing until you add files |
| Works with | every account, any number at once | accounts added with `sr login` only, one profile per account at a time |

The Codex restrictions exist because Codex keys its stored login to the home
directory's path, so sr applies the profile to the account's home rather than
giving each profile its own. sr never modifies `~/.codex`, which is why the
adopted `default` Codex account only runs the default profile. sr picks an
account that is free to run the requested profile.

### API server

`POST /v1/chat/completions`, `GET /v1/models`, `GET /v1/models/{id}`, plus
sr's own `GET /v1/usage` (each account's subscription usage; times in Unix
seconds), `GET /v1/discover` (other sr servers on the tailnet) and the
unauthenticated `GET /.well-known/sr` (identifies an sr server by host name). Each
request runs `claude -p` or `codex exec` under an account from the pool and
retries on another account if the first is limited. Models: `claude/default`,
`claude/<model>`, `codex/default`, `codex/<model>`, or a bare model name with a
known prefix (`sonnet`, `gpt-5`, ...).

| Feature | Support |
|---|---|
| `stream`, `stream_options.include_usage` | SSE chunks. Claude streams token deltas; Codex sends each message whole. |
| `tools`, `tool_choice`, `parallel_tool_calls`, tool result messages | Yes, for both providers, including streaming. Legacy `functions` / `function_call` too. |
| Image input (`image_url`: data or http(s) URL; PNG, JPEG, GIF, WebP) | Yes |
| `response_format`: `json_object`, `json_schema` | Yes. The schema is enforced by the CLI (`--json-schema`, `--output-schema`) unless tools are also offered. |
| `stop` | Yes; the run is ended at the stop sequence. |
| `max_tokens`, `max_completion_tokens` | Claude: yes, and like `max_completion_tokens` the cap includes thinking, so a very small cap can return no text. Codex: ignored. |
| `n` | Up to 8, generated one after another. |
| `reasoning_effort` | Passed to the CLI. |
| `usage` | Prompt (with `cached_tokens`), completion and total tokens. Completion tokens are 0 when a stop sequence ends the run. |
| `temperature`, `top_p`, penalties, `seed`, `logprobs`, `logit_bias` | Accepted and ignored: the CLIs do not expose sampling. Ignored parameters are listed in the `X-SR-Ignored-Params` response header. |
| Audio input or output | Rejected with 400. |

How it works, and what follows from that:

- The API is stateless (every request carries its whole conversation), but
  the history is not resent to the model each turn. See
  [Prompt caching](#prompt-caching).
- Function calling is a reply format the model is instructed to use, which sr
  parses back into `tool_calls`. A model that ignores the format produces
  ordinary text instead.
- Requests use the default profile and run with the CLI's own tools disabled
  (Claude) or in a read-only sandbox (Codex). Your Claude Code hooks do not
  run for API requests.
- `GET /v1/usage` reads saved usage. Run `sr status` on the server to refresh
  all accounts. Interactive sessions update their own usage, as do Claude
  API requests.

#### Prompt caching

Both providers cache a request's prefix, and a long conversation costs far
less against a subscription when its history is read from that cache. The
cache only matches history sent as real turns, so sr keeps each conversation
as a saved CLI session:

1. Each completed turn leaves a session behind, filed under a hash of the
   model, the system prompt and every message, including the reply as the
   client will send it back.
2. The next request that extends that conversation resumes the session and
   sends only the new messages. sr prefers the account that served the last
   turn, because caches are per account.
3. A request whose history is not on file (an edited message, another
   server, a session unused for 12 hours) is answered from a written
   transcript of the conversation, and starts a new chain.

Measured with a 12,500-token conversation: before this, Claude wrote the
whole history to the cache on every turn and read none of it; now a turn
reads about 12,550 tokens from the cache and writes about 20. Codex went
from occasional hits on its own instructions to all but about 30 tokens
cached. `usage.prompt_tokens_details.cached_tokens` shows it per response.

- Claude sessions are forked on each turn, so regenerating or editing an
  earlier turn still starts from cached history. Codex sessions are appended
  to, so only the latest turn can be continued; regenerating is a cold start.
- Nothing is saved when a reply is cut short by `stop` or `max_tokens`,
  since the client's copy of the reply then differs from the session's.
- Moving to another account at a usage limit keeps the session but starts
  that account's cache cold.
- Conversations are therefore on the server's disk, in the CLIs' own session
  stores, until 12 hours after their last use.

Set `SR_API_KEY` to require a bearer token; sr refuses to listen on a
non-loopback address without it. There is deliberately no CORS support, so web
pages cannot call a local server.

### Running the API as a service

```
sr daemon install --addr 127.0.0.1:8787   # launchd agent on macOS, systemd user unit on Linux
sr daemon status
sr daemon key                             # the API key clients must send
sr daemon uninstall
```

`install` generates an API key on first use (kept in `~/.sr/api-key`, mode
0600, and reused by later installs), starts the service, and keeps it running
across logins and crashes. Run it again to change the address. The service
runs the `sr` binary at the path it was installed from, with the `PATH` in
effect at install time so it can find `claude` and `codex`.

#### On a tailnet

```
sr daemon install --tailscale   # publish inside your tailnet over HTTPS
sr daemon pair                  # QR code and link for connecting an app
```

`--tailscale` keeps sr listening on loopback and runs `tailscale serve` so the
API is reachable at `https://<machine>.<tailnet>.ts.net:8787` by members of
your tailnet only, with a certificate Tailscale manages (HTTPS certificates
must be enabled for the tailnet; the first request can take several seconds
while the certificate is issued). `sr daemon uninstall` removes the serve
entry again.

`sr daemon pair` prints an `sr://pair?url=…&key=…&name=…` link and its QR
code. It contains the API key, so treat it like a password.

Finding servers: an app cannot ask Tailscale for the device list itself, so
discovery goes through a server it has already paired with. `GET /v1/discover`
makes that server read `tailscale status`, probe each online machine for
`/.well-known/sr` on its own port, and return the ones that answer. Each
server has its own key, so a discovered server still needs its own pairing code.

#### Without Tailscale

To reach it from another device, listen on a non-loopback address and use TLS:

```
sr daemon install --addr 0.0.0.0:8787 --tls-cert /path/fullchain.pem --tls-key /path/key.pem
```

Without TLS the key and all traffic cross the network in the clear, and sr
warns about it. A private network such as Tailscale, which can also provide
the certificate, is the simplest safe setup. On Linux, `loginctl enable-linger
$USER` keeps the service running while you are logged out; logs are in
`journalctl --user -u dev.sr.serve`. On macOS they are in `~/.sr/daemon.log`.

### iOS and macOS apps: SRClient

This repository is also a Swift package. Add it in Xcode (File > Add Package
Dependencies) or in `Package.swift`, and import `SRClient`. It has no
dependencies and supports iOS 16, macOS 13, tvOS 16, watchOS 9 and visionOS 1.

```swift
import SRClient

let sr = SRClient(baseURL: URL(string: "https://my-mac.tailnet.ts.net:8787")!, apiKey: key)

// Chat, streamed
var text = ""
for try await chunk in sr.chatStream(.init(model: "claude/default", messages: [.user("Hello")])) {
    text += chunk.text
}

// Whole reply, with an image and a tool
let weather = Tool(name: "get_weather", description: "Current weather for a city",
                   parameters: ["type": "object", "properties": ["city": ["type": "string"]], "required": ["city"]])
let reply = try await sr.chat(.init(
    model: "codex/default",
    messages: [.user([.text("Where is this, and what's the weather there?"), .image(jpegData)])],
    tools: [weather]))
if let call = reply.message?.toolCalls?.first {
    // run it, then send .tool(callID: call.id, content: result) back in the next request
}

// Subscription usage of every account on the server
for account in try await sr.usage() {
    print(account.id, account.isAvailable, account.mostUsedWindow?.usedPercent ?? 0)
}
```

- `chat`, `chatStream`, `models`, `usage` and `isReachable` cover the whole API;
  `ChatStreamAccumulator` assembles streamed chunks (including tool calls)
  into complete messages.
- Failures are thrown as `SRError`; `isRateLimited` means every account for
  that model is at its limit, and `retryAfter` says when one frees up if known.
- `PairingLink` parses the link from `sr daemon pair`; `discover()` lists the
  other sr servers on the tailnet and `identity()` checks an address without a key.
- Check `AccountUsage.updatedAt` for freshness. Run `sr status` on the server
  to refresh both providers.
- Store the API key in the Keychain. iOS blocks plain `http://` to other
  machines by default (App Transport Security), so serve HTTPS; for a server
  on the local network you can instead set `NSAllowsLocalNetworking`.

```
swift test                                                               # stubbed network
SR_LIVE_URL=http://127.0.0.1:8787 SR_LIVE_KEY=... swift test --filter Live   # against a running server
```

### Demo app: SR Chat

`Demo/SRChat` is a SwiftUI chat app built on SRClient: threads with search,
rename and delete, streamed replies with Markdown and code blocks, a model
picker fed by the server, image attachments, stop and regenerate, a
subscription usage screen, and a servers screen with tailnet discovery. It
uses a split view, so the thread list sits beside the conversation on an
unfolded iPhone Duo or an iPad and collapses to a stack when narrow. Threads
are stored on the device with SwiftData; API keys are in the Keychain.

```
cd Demo/SRChat
xcodegen generate            # only after editing project.yml
open SRChat.xcodeproj        # pick your team under Signing & Capabilities, then run
```

To connect: run `sr daemon install --tailscale` and `sr daemon pair` on the
server, make sure the phone is connected in the Tailscale app, and scan the
code in SR Chat (or open the link on the phone, or paste it).

`SRChatUITests` drives the whole flow against a real server:

```
TEST_RUNNER_SR_PAIR_LINK="$(sr daemon pair | grep '^sr://')" \
  xcodebuild test -project SRChat.xcodeproj -scheme SRChat -destination 'platform=iOS Simulator,name=iPhone Duo'
```

## Where things live

sr never stores tokens. State is under `~/.sr` (override with `SR_HOME`):

| Path | Contents |
|---|---|
| `accounts.json` | account names |
| `usage/` | last known usage per account |
| `accounts/<provider>/<name>/` | the account's private directory |
| `profiles/<provider>/<name>/` | profile configuration |
| `leases/` | which running process is using which account and profile |
| `api-key`, `daemon.json`, `daemon.log` | the daemon's API key (0600), its settings and, on macOS, its log |
| `sessions/` | event files for running sessions |
| `serve/` | the API server's index of saved conversations, and the directory its CLI runs start in |

| | Claude Code | Codex |
|---|---|---|
| Account selected by | `CLAUDE_SECURESTORAGE_CONFIG_DIR` (undocumented; verified on 2.1.326) | `CODEX_HOME` per account |
| Token on macOS | Keychain, one entry per account | Keychain (`cli_auth_credentials_store="keyring"`) |
| Token on Linux | `.credentials.json`, mode 0600, in the account directory | system keyring, else a 0600 `auth.json` in the account directory |
| Shared across accounts | settings, history and plugins by symlink. Managed logins keep their own `.claude.json` identity and usage caches | everything in `~/.codex` except the login and the app-server daemon, by symlink |

The `default` accounts use each tool's own storage unchanged, so Codex's
default login stays wherever Codex already keeps it.

## Design

```
internal/core        Account, Usage, Provider interface, events
internal/store       ~/.sr state
internal/pool        account selection (pluggable Strategy)
internal/claude      Claude Code provider
internal/codex       Codex provider
internal/supervisor  interactive session loop: watch, stop, resume
internal/server      chat completions API
internal/daemon      launchd / systemd service for the API, pairing
internal/tailnet     Tailscale: publishing, peers, finding sr servers
internal/cli         commands
Sources/SRClient     Swift client for the API (Package.swift at the root)
Demo/SRChat          SwiftUI chat app built on SRClient
internal/fake        scriptable provider used by tests
```

A new agent CLI is a new package implementing `core.Provider` and registering
itself in `init`; the pool, supervisor, server and commands work for it
unchanged. Everything that needs an account calls `pool.Pick`.

## Tests

```
go test ./...
SR_LIVE=1 go test ./internal/codex -run Live   # runs the real codex CLI once
```

## License

[MIT](LICENSE)
