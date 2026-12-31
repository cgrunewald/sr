# sr

Run Claude Code, Codex, Google Antigravity and Grok Build across multiple
subscription accounts. `sr` checks quota, picks an available login and can
resume an interactive conversation on another account at a usage limit.

| Start here | What you get |
| --- | --- |
| [Terminal](#install) | Install `sr` and run an agent from your shell. |
| [API server](#api-server) | Serve chat completions, available models and account usage from your Mac or Linux machine. |
| [SRClient for iOS and macOS](#srclient-for-ios-and-macos) | Add the [Swift package](Package.swift) to your own app. |
| [SRChatUI for SwiftUI](#srchatui-for-swiftui) | Drop a themed, streaming chat into an iOS or macOS app. |
| [SR Chat for iPhone and iPad](#sr-chat-for-iphone-and-ipad) | Open the included [SwiftUI project](Demo/SRChat) in Xcode and pair it with your server. |

## Install

On macOS or Linux, install the CLI from the [Homebrew tap](https://github.com/cgrunewald/homebrew-tap).

```sh
brew install cgrunewald/tap/sr
sr --help
```

You can also download a [prebuilt CLI](https://github.com/cgrunewald/sr/releases/latest)
or build from a checkout with Go 1.23.2 or newer using `go build -o sr .`.

Install the CLI for each provider you use and put it on your `PATH`.

| Provider | CLI | Start a session | Add an account |
| --- | --- | --- | --- |
| Claude Code | `claude` | `sr claude` | `sr login claude work` |
| Codex | `codex` | `sr codex` | `sr login codex work` |
| [Antigravity CLI](https://antigravity.google/docs/getting-started/) | `agy` | `sr antigravity` or `sr agy` | `sr login antigravity work` |
| [Grok Build](https://docs.grok.com/build/overview) | `grok` | `sr grok` | `sr login grok work` |

Use Antigravity CLI 1.5.22 or later for `agy usage --json` and the unified
Grok Build 2.x CLI for `grok usage --json`. Desktop apps alone don't install
these commands. The two new providers appear in `sr status` when their CLIs
are available. Use `SR_AGY_BIN` or `SR_GROK_BIN` to select a specific binary.

### Tab completion

`sr completion <shell>` prints completions for bash, fish or zsh. They cover
commands, options and providers, plus your own account and profile names.

```sh
# fish
sr completion fish > ~/.config/fish/completions/sr.fish
# zsh, in ~/.zshrc after compinit
source <(sr completion zsh)
# bash, in ~/.bashrc
eval "$(sr completion bash)"
```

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
sr upgrade                     # update every installed agent CLI
sr remove claude work
sr profile create claude lean  # see Profiles
```

The `default` account uses the CLI's own login. To sign in for the first time,
use `sr login antigravity default` or `sr login grok default`. Use another name
for a separate login. For example, resume a saved conversation with

```sh
sr agy --conversation <conversation-id>
sr grok --resume <session-id>
```

Antigravity reports separate limits for Gemini and third-party models. The
status table shows both groups. The account state and automatic selection
use Gemini by default. An explicit `--model claude-…` or `--model gpt-…` on
`sr agy` selects the third-party group.

`sr status` asks the installed providers for current limits in parallel, without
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
picker are handled by Claude. Recent versions of Claude Code also ask you to
confirm copying a session that belongs to another login.

A session created by a local command like `/status` can have an ID but no
conversation to restore. When sr confirms this, it warns before launching and
suggests a recent session with messages from the same project if it finds one.
It still opens the ID you requested. To use the suggestion, rerun your command
with the suggested ID after `--resume`.

For `sr <provider>` and `sr exec`, `--sr-account=<name>` selects the starting
account, `--sr-profile=<name>` selects a profile, and `--sr-no-switch` disables
switching. After a switch, sr sends a prompt that names the earlier session
and its transcript, followed by an instruction to continue.
`SR_CONTINUE_PROMPT` replaces that last instruction.

Interactive Claude sessions started through sr differ from plain `claude` in
two ways, so that a switch never waits at a dialog:

- The working directory is recorded as trusted in Claude's `.claude.json`.
  Only run `sr claude` in folders whose contents you trust. Claude never saves
  trust for your home directory, so it still asks there.
- `--allow-dangerously-skip-permissions` is a [default option](#default-options)
  and its warning is skipped. Bypass mode can then be selected with Shift+Tab,
  but is not turned on. sr leaves the flag out as root and with `--restricted`.

### Default options

sr can pass the same options every time it runs an agent. Claude starts with
`--allow-dangerously-skip-permissions`; the others start with none.

```sh
sr defaults                       # show them for every provider
sr defaults claude -- --allow-dangerously-skip-permissions --model opus
sr defaults codex -- --search     # replaces the whole list
sr defaults claude --             # pass nothing
sr defaults claude --reset        # back to sr's own
```

An option you type yourself wins over a default with the same name. Options
that can be repeated, such as `--add-dir` and Codex's `-c`, are combined. Write
`--add-dir=<path>` for an option that takes several values, or it can take in
your prompt. Defaults apply to sessions and to `-p`, but not to agent
subcommands such as `sr claude mcp`, `sr exec` or the API server. They are
saved in `~/.sr/defaults.json`.

### Machines without a browser

Create a one-year subscription token on a machine with a browser, then give it
to sr on the other machine through stdin.

```sh
claude setup-token
sr login claude work --token < token-file
```

sr keeps the token in the account's directory with mode 0600 and rejects API
keys, which would be billed separately. Repeat the command to replace it.
`sr remove` deletes the local copy without revoking the token.

### What happens at the limit

1. The provider reports a limit. Claude Code and Grok send `StopFailure`,
   Antigravity reports an error through `Stop`, and Codex records the limit
   in the session log.
2. sr benches that account until its window resets, and picks the available
   account with the most headroom.
3. sr stops the agent, restores the terminal, and continues the conversation
   under the new account with the same profile.
   Grok forks the session. Codex and Antigravity resume by ID. Claude ties a
   session to the login that started it, so sr starts a new Claude session in
   the same permission mode and has it read the old transcript.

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

Antigravity and Grok profiles use `settings.json` and `config.toml`,
respectively. Use a named login for a custom profile. One profile can be
active per managed account. Keep the native CLI's login files out of profiles.

### API server

`POST /v1/chat/completions`, `GET /v1/models`, `GET /v1/models/{id}`, plus
sr's own `GET /v1/usage` (each account's subscription usage; times in Unix
seconds), `GET /v1/discover` (other sr servers on the tailnet) and the
unauthenticated `GET /.well-known/sr` (identifies an sr server by host name).
Each request runs the provider CLI and retries on another login if it reaches a
limit before sending a reply. Pass `claude/default`, `codex/default`,
`antigravity/default` or `grok/default`. A specific model uses
`<provider>/<model>`. Bare `gemini-` and `grok-` model names route to
Antigravity and Grok respectively.

| Feature | Support |
|---|---|
| `stream`, `stream_options.include_usage` | SSE chunks. Claude streams token deltas. The other adapters send completed messages. |
| `tools`, `tool_choice`, `parallel_tool_calls`, tool result messages | Supported through the chat message format, including streaming. |
| Image input (`image_url`: data or http(s) URL; PNG, JPEG, GIF, WebP) | Yes |
| `response_format`: `json_object`, `json_schema` | Yes. The schema is enforced by the CLI (`--json-schema`, `--output-schema`) unless tools are also offered. |
| `stop` | Yes; the run is ended at the stop sequence. |
| `max_tokens`, `max_completion_tokens` | Claude: yes, and like `max_completion_tokens` the cap includes thinking, so a very small cap can return no text. Other providers ignore the cap. |
| `n` | Up to 8, generated one after another. |
| `reasoning_effort` | Passed to the CLI. |
| `usage` | Prompt (with `cached_tokens`), completion and total tokens. Completion tokens are 0 when a stop sequence ends the run. |
| `temperature`, `top_p`, penalties, `seed`, `logprobs`, `logit_bias` | Accepted and ignored: the CLIs do not expose sampling. Ignored parameters are listed in the `X-SR-Ignored-Params` response header. |
| Audio input or output | Rejected with 400. |

How it works, and what follows from that:

- Clients send the whole conversation on each request. Claude and Codex can
  reuse prior turns through [prompt caching](#prompt-caching). Antigravity
  and Grok receive the full transcript on each request.
- Function calling is a reply format the model is instructed to use, which sr
  parses back into `tool_calls`. A model that ignores the format produces
  ordinary text instead.
- Requests use the default profile and run with the CLI's own tools disabled
  (Claude) or in a read-only sandbox (Codex). The Claude adapter disables Claude Code hooks for API requests. For text chat, sr supplies Antigravity with a
  tool-denial hook and deny rules, and restricts Grok's tool list.
- `GET /v1/usage` reads saved usage. Run `sr status` on the server to refresh
  all accounts. Interactive sessions update their own usage, as do Claude
  API requests.

#### Prompt caching

Claude and Codex cache a request's prefix, and a long conversation costs far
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
effect at install time so it can find your provider CLIs.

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

## SRClient for iOS and macOS

[SRClient](Sources/SRClient) is a dependency-free Swift 6 package in this
repository. It supports iOS 16, macOS 13, tvOS 16, watchOS 9 and visionOS 1
or later. The agent CLIs run on your server. Your app needs only the server
URL and its API key.

In Xcode, choose **File → Add Package Dependencies**, enter
`https://github.com/cgrunewald/sr.git` and select version **0.4.0** or later.

- Add **SRClient** to your target for networking alone.
- Add **SRClient** and **SRChatUI** for the [SwiftUI chat](#srchatui-for-swiftui).
  The UI supports iOS 16 and macOS 13 or later.

If you use `Package.swift`, add the repository once and choose the products
in your target's dependencies.

```swift
// In Package.dependencies
.package(url: "https://github.com/cgrunewald/sr.git", from: "0.4.0")

// In your target's dependencies
.product(name: "SRClient", package: "sr"),
.product(name: "SRChatUI", package: "sr") // optional
```

Run [the server](#api-server) first. Pass the `sr://pair` link from
`sr daemon pair` to this example. It lists models, streams a reply and
checks account usage.

```swift
import Foundation
import SRClient

func tryServer(pairingURL: URL) async throws {
    guard let pairing = PairingLink(pairingURL) else { throw URLError(.badURL) }
    let client = SRClient(baseURL: pairing.serverURL, apiKey: pairing.apiKey)
    let models = try await client.models()
    for model in models { print(model.id) }

    // Choose a model whose CLI is installed and signed in on the server.
    let request = ChatRequest(model: "claude/default", messages: [.user("Hello")])
    for try await chunk in client.chatStream(request) {
        print(chunk.text, terminator: "")
    }
    for account in try await client.usage() {
        print(account.id, account.isAvailable, account.updatedAt as Any)
    }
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
  to refresh all providers.
- Store the API key in the Keychain. iOS blocks plain `http://` to other
  machines by default (App Transport Security), so serve HTTPS; for a server
  on the local network you can instead set `NSAllowsLocalNetworking`.

```
swift test                                                               # stubbed network
SR_LIVE_URL=http://127.0.0.1:8787 SR_LIVE_KEY=... swift test --filter Live   # against a running server
```

## SRChatUI for SwiftUI

With [both products](#srclient-for-ios-and-macos) linked, pass a configured
client and a model ID from `client.models()`. The view streams replies, keeps
multi-turn history in memory and handles stop, retry and regenerate. It
renders inline Markdown, headings, lists and fenced code with copy buttons.

```swift
import SwiftUI
import SRClient
import SRChatUI

struct AskView: View {
    let client: SRClient
    let model: String

    var body: some View {
        SRChatView(client: client, model: model,
                   systemPrompt: "Give short, concrete examples.",
                   welcomeTitle: "What are you building?",
                   suggestions: ["Show me a SwiftUI badge", "How do I scale fonts?"],
                   placeholder: "Ask a question", assistantName: "Swift guide")
            .srChatTheme(.ocean)
    }
}
```

Use `SRChatView(client: client, model: model)` for the default experience.
Add `allowsImages: true` for models that support images. The composer sends up
to four resized JPEGs. Antigravity and Grok currently accept text only.
The view stops a running request when it disappears. Give it `.id(threadID)`
to reset history and the draft when switching threads or signed-in users.

### Theme the chat

<p>
  <img src="Docs/Chat/orchid.png" width="285" alt="Orchid theme in light mode with a Swift code block">
  <img src="Docs/Chat/ocean.png" width="285" alt="Ocean theme in dark mode with the same reply">
</p>

Choose `.standard`, `.ocean` or `.orchid`, or customize a value and pass it
to `.srChatTheme(.brand)`. Attach the modifier to one view or to a parent
to style every chat component below it.

```swift
import SwiftUI
import SRChatUI

extension SRChatTheme {
    static let brand: Self = {
        var theme = SRChatTheme(accent: .indigo, cornerRadius: 16)
        theme.assistantSymbol = "swift"
        theme.userBubble = .indigo
        theme.userText = .white
        theme.bodyFont = .system(.body, design: .rounded)
        theme.maxWidth = 660
        return theme
    }()
}
```

All [theme properties](Sources/SRChatUI/SRChatTheme.swift) are public. Use
semantic or asset catalog colors for light and dark mode and relative fonts
for Dynamic Type. In the demo, open [ChatView.swift](Demo/SRChat/SRChat/ChatView.swift)
and choose the **Chat themes** preview to compare presets without a server.

### Bring your own history

| Component | What your app supplies |
| --- | --- |
| `SRChatView` | A client and model. The view manages the network request and conversation. |
| `SRConversationView` | An array of `SRChatMessage`, `isStreaming`, `onSend`, `onStop` and optional `onRegenerate`. Your app owns requests and persistence. |
| `SRMessageView` | One message to display inside your own list. |
| `SRChatComposer` | A binding to your draft, `isStreaming`, `onSend` and `onStop`. |

For a stored thread, keep each message's UUID stable while streaming.
Append an empty assistant message after each user message and update its
text in place. `messages.compactMap(\.chatMessage)` builds API history
without empty or failed replies. The [demo](Demo/SRChat/SRChat/ChatView.swift)
uses this approach with [SwiftData](Demo/SRChat/SRChat/Models.swift).

## SR Chat for iPhone and iPad

[SR Chat](Demo/SRChat) is a SwiftUI demo for **iOS 17 or later**. The
checked-in Xcode project links both local package products. It includes streaming
chat, a model picker, subscription usage, image attachments and server
discovery. Threads are saved on the device with SwiftData. Server keys are
stored in the Keychain.

1. On the machine with your signed-in CLIs, follow the [tailnet setup](#on-a-tailnet)
   and run `sr daemon pair`. Keep the resulting link and QR code private.
2. Clone the repository and open the included project.

   ```sh
   git clone https://github.com/cgrunewald/sr.git
   cd sr
   open Demo/SRChat/SRChat.xcodeproj
   ```

3. Choose the **SRChat** scheme. Select a simulator or choose your signing team
   under **Signing & Capabilities** for a physical device. Run the app.
4. Connect the device to the same tailnet, then scan the QR code or paste the
   pairing link. Pick a model from a provider configured on the server.

Only regenerate the project with `xcodegen generate` in `Demo/SRChat` after
editing `project.yml`. Run `swift test` at the repo root for the
[client tests](Tests/SRClientTests) and [chat component tests](Tests/SRChatUITests).
The [UI tests](Demo/SRChat/SRChatUITests)
need a live server and `TEST_RUNNER_SR_PAIR_LINK`.

## Where things live

Each CLI manages its own credentials. State is under `~/.sr` (override with `SR_HOME`):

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

Grok uses a separate `GROK_HOME` for each named login and links its sessions
directory to the native history. A temporary hook records session starts and
rate-limit failures. Antigravity uses a private home and credential scope per
managed login. It shares conversation files, artifacts and the summary index.
On macOS each managed login keeps its token in a file with mode 0600 in its own
directory, because Antigravity has a single Keychain entry for all logins. The
default login stays in the Keychain.
Interactive launches use an isolated hook configuration and `--no-server` so
they don't attach to another login's server. Commands spawned by Antigravity
also see the isolated `HOME`. Remote sessions and explicit server connections
run directly without automatic handoff.

## Design

```
internal/core        Account, Usage, Provider interface, events
internal/store       ~/.sr state
internal/pool        account selection (pluggable Strategy)
internal/agents      Antigravity CLI and Grok Build providers
internal/claude      Claude Code provider
internal/codex       Codex provider
internal/supervisor  interactive session loop: watch, stop, resume
internal/server      chat completions API
internal/daemon      launchd / systemd service for the API, pairing
internal/tailnet     Tailscale: publishing, peers, finding sr servers
internal/cli         commands
Sources/SRClient     Swift client for the API (Package.swift at the root)
Sources/SRChatUI     Reusable SwiftUI chat views and themes
Demo/SRChat          SwiftUI chat app built on SRClient and SRChatUI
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
