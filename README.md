# gleipnir

```
  ____  _      _____  ___  ____   _   _  ___  ____
 / ___|| |    | ____||_ _||  _ \ | \ | ||_ _||  _ \
| |  _ | |    |  _|   | | | |_) ||  \| | | | | |_) |
| |_| || |___ | |___  | | |  __/ | |\  | | | |  _ <
 \____||_____||_____||___||_|    |_| \_||___||_| \_\
```

A coding agent you point at your own model: your ChatGPT plan, an API key, a model on your own machine, or a model a friend serves with `gleip fenrir`. Under the hood it's [OpenCode](https://opencode.ai) with a one-line installer, a hardware-aware model picker, and cautious permission defaults.

## Install

macOS / Linux:
```sh
curl -fsSL https://github.com/bjornaer/gleipnir/releases/latest/download/install.sh | sh
```

Windows (PowerShell):
```powershell
irm https://github.com/bjornaer/gleipnir/releases/latest/download/install.ps1 | iex
```

The installer checks the download against the release checksums, installs `gleip` and a pinned OpenCode into `~/.opencode/bin`, and prints the help. If VS Code is installed, it also adds the [OpenCode extension](https://marketplace.visualstudio.com/items?itemName=sst-dev.opencode), which uses the model you pick in `gleip setup`. Open a new terminal afterwards so `gleip` is on your PATH.

## Quick start

```sh
gleip setup   # choose which model to use (once)
gleip         # start coding in the current directory, inline in your terminal
opencode      # the same agent in OpenCode's full-screen UI
gleip chat    # just talk to your local model, no coding tools
gleip models  # list the models you can use; gleip models openrouter (or :free) narrows it
gleip model openrouter/google/gemma-4-31b-it:free   # make one the default (gleip model alone shows it)
gleip knowledge --help   # ask questions about offline Wikipedia and other ZIM archives
gleip --help  # all commands
```

The inline `gleip` has no `/models` picker. Switch with `gleip model <id>`, use one for a single session with `gleip mini -m <id>`, or run `opencode` for the full-screen UI, which has `/models`.

## In VS Code

The installer adds OpenCode's extension, which runs the same agent with the model from `gleip setup`. It's labelled **opencode**, not gleip:
- **Open it:** `Cmd+Esc` (Mac) / `Ctrl+Esc` (Linux), the opencode button at the top right of an editor, or "Open opencode" in the command palette. On Windows `Ctrl+Esc` opens the Start menu, so use the button.
- **Point it at code:** `Cmd+Option+K` / `Ctrl+Alt+K` inserts the current file and selection, like `@main.go#37-42`.

It opens as a terminal split beside your code, not a chat sidebar.

## Choosing a model: `gleip setup`

`gleip setup` offers three options:

**1. Your subscription or API key.** This opens OpenCode's login.
- **ChatGPT Plus/Pro:** choose OpenAI → Sign in with ChatGPT. Usage counts against your plan.
- **API keys:** Anthropic, OpenAI, OpenRouter, DeepSeek and others.
- **Claude Pro/Max can't be used.** Anthropic's terms forbid subscriptions in third-party tools and accounts get banned for it. Use an Anthropic API key, or Claude Code.

**2. A local model.** gleip reads your RAM (or NVIDIA VRAM) and free disk, picks the best model from [`models.sql`](models.sql) that fits, and pulls it with Ollama. You can type a different model at the prompt (any tag from [ollama.com/library](https://ollama.com/library)). If Ollama isn't installed, gleip installs it with Ollama's official installer (on Windows it tells you the command).

**3. A gleipnir endpoint.** Use this for a model someone serves with `gleip fenrir`. You'll enter:
- the URL, for example `https://llm.example.com/v1`
- the model name
- then set the key in your shell profile: `export GLEIPNIR_API_KEY=glp_...`. If the server has no auth, set it to any value.

Settings are written to `~/.config/opencode/opencode.json`. An existing config is merged, not replaced, and backed up to `opencode.json.bak` first.

## Chatting: `gleip chat`

For questions that aren't about code, `gleip chat` talks to your local model directly through `ollama run`. It skips OpenCode's tools and system prompt, so replies come faster and the whole context goes to the conversation. It uses the model you picked in `gleip setup` (option 2); `gleip chat qwen3:8b` uses another. Type `/bye` to leave.

## Asking an offline library: `gleip knowledge`

Download archives from the [Kiwix library](https://library.kiwix.org) (Wikipedia, medical references, Wikivoyage, ...; `.zim` files) and ask questions about them. Answers come from passages found in the archives, with links to the original articles. After the models are downloaded it works offline.

```sh
gleip knowledge init                     # once: creates the index, downloads the embedding model (640 MB)
gleip knowledge add ~/Library/zim        # a folder (searched recursively) or a single .zim
gleip knowledge index                    # Ctrl-C any time; run it again to continue
gleip knowledge chat                     # /sources shows the exact passages behind an answer
gleip knowledge search "water purification"   # just the passages, no LLM
```

- **Large archives work too.** Reading is quick: WikiMed's 104,000 articles take under two minutes on an Apple laptop. Embedding, which finds passages by meaning rather than by word, is the slow part, so if it would take more than 3 hours gleip skips it and embeds only the best keyword matches when you ask. `chat` then also has the model suggest search words first. `--no-embed` does this for any archive, which suits computers without a GPU; `--embed-all` embeds everything.
- **New editions:** put the new file in the folder, run `scan` and `index`, then `remove` the old one. Text that didn't change isn't embedded again.
- **Check the sources.** The source list comes from the search, not from the model, and gleip warns when an answer cites nothing or cites a passage that doesn't exist. The model can still misread a passage, so open the article before acting on anything medical or urgent. Links work while the chat is open.
- **Which model answers:** the local model from `gleip setup`, or `--model qwen3:8b`.
- **Narrow a search** with `--archive <id>` or `--lang spa`, or switch an archive off with `gleip knowledge disable <id>`.
- **Your files:** archives are only read, never changed. The index is one file in `~/.config/gleipnir/knowledge`; set `GLEIP_KNOWLEDGE` to keep it elsewhere. After moving archives, `add` their new folder and they're relinked without indexing again.
- **Not supported:** archives from before about 2021 (xz compression), split `.zimaa` files, and scanned PDFs without text.

### On your phone and other computers

Run this on the machine that has the archives, such as a NAS or an always-on PC:
```sh
gleip knowledge serve                          # this machine only: http://127.0.0.1:47200
gleip knowledge serve --listen 0.0.0.0:47200   # your whole network, with a key
```
Open `http://<its address>:47200` in a browser and enter the key it printed. Keys live in `~/.config/gleipnir/knowledge-keys`, one per line; delete a line to lock someone out. The answers are generated on that machine, so phones do no work.

It speaks plain HTTP. That's fine at home; from outside, use a VPN or put [HTTPS in front](#exposing-it-to-the-internet-https) (with port 47200). Anyone with a link to an article can open that archive's articles until the server restarts, even without a key.

A coding agent on another computer can use the same library:
```sh
opencode mcp add --global knowledge --url http://<its address>:47200/mcp --header "Authorization=Bearer glp_..."
```

### In the coding agent

Off by default. To let OpenCode search your library when you ask it to:
```sh
opencode mcp add --global knowledge -- gleip knowledge mcp
```
Passages it finds go to whatever model the agent uses. With a ChatGPT plan, an API key or a remote endpoint, that means they leave your machine.

### Found a problem?

[Open an issue](https://github.com/bjornaer/gleipnir/issues) with the output of `gleip knowledge status`, your hardware, and for a bad answer: the question, the model, and what `/sources` showed. That tells whether the right passage wasn't found, or was found but misread.

## Serving a model: `gleip fenrir`

`fenrir` turns a machine (your laptop, a Hetzner box) into a model server for gleipnir clients.

```sh
gleip fenrir                                   # this machine only, no auth
gleip fenrir --auth --listen 0.0.0.0:47100     # reachable from the network, keys required
gleip fenrir --model qwen3:8b                  # choose the model yourself
```

Without gleip installed (servers):
```sh
curl -fsSL https://github.com/bjornaer/gleipnir/releases/latest/download/fenrir.sh | sh -s -- --auth
```
`fenrir.sh` installs only `gleip`, not the coding agent.

What it does:
1. **Port check.** Checks the listen port is free before downloading anything. The default is `127.0.0.1:47100`; pick another with `--listen` if something else uses it.
2. **Model choice.** It leaves room for your other services:
   - at most 60% of RAM
   - on Linux, at most 80% of the RAM other services leave free
   - 10 GB of disk left spare
3. **Ollama.** Installs it if it's missing. It stays on `127.0.0.1:11434` and is never exposed directly.
4. **Resource caps (Linux with systemd).** Writes `/etc/systemd/system/ollama.service.d/gleipnir.conf`:
   - half your CPUs
   - the memory budget
   - one model loaded at a time, 2 requests in parallel

   Edit that file and run `sudo systemctl restart ollama` to retune.
5. **Proxy.** Serves only the OpenAI-compatible `/v1/*` API. Ollama's admin API (pulling, deleting models) is never reachable from outside.

It runs in the foreground. Use `tmux`, or a systemd unit, to keep it running after you log out.

### API keys (`--auth`)

The first `--auth` run generates a key into `~/.config/gleipnir/keys` and prints it. The file holds one key per line, with an optional label:

```
glp_3f9a...  max
glp_81c2...  alice
```

To add a friend, append a line (`echo "glp_$(openssl rand -hex 32) bob" >> ~/.config/gleipnir/keys`) and send them their key. To remove a friend, delete their line. Changes apply immediately, with no restart.

### Exposing it to the internet (HTTPS)

fenrir speaks plain HTTP, so don't expose it raw: keys would cross the internet in clear text. Keep it on `127.0.0.1` and put your existing web server in front.

Caddy (gets certificates automatically):
```
llm.example.com {
    reverse_proxy 127.0.0.1:47100
}
```

nginx:
```nginx
location / {
    proxy_pass http://127.0.0.1:47100;
    proxy_buffering off;        # stream tokens as they arrive
    proxy_read_timeout 600s;    # slow CPU models take a while
}
```

Clients then use `https://llm.example.com/v1` in `gleip setup` → 3.

## Updating

```sh
gleip --update
```
This upgrades Ollama (Homebrew installs, or the Linux installer; the macOS/Windows apps update themselves), then re-runs the installer, which updates gleip and OpenCode with the same checksum checks as a fresh install.

## Safety defaults

When your OpenCode config has no permissions of its own, gleip adds these:
- **Shell commands:** OpenCode asks before running any, except `git status`, `git diff` and `git log`.
- **`sudo`:** always denied.
- **Files outside the project:** OpenCode asks before touching them.
- **`.env` files:** reading them is denied; `.env.example` is allowed.

If you already have permission rules, gleip leaves them alone.

## Uninstall

```sh
rm ~/.opencode/bin/gleip && opencode uninstall
# if you ran fenrir:
sudo rm /etc/systemd/system/ollama.service.d/gleipnir.conf && sudo systemctl daemon-reload && sudo systemctl restart ollama
rm -r ~/.config/gleipnir   # keys and the knowledge index
```

## Development

```sh
go test ./...                       # model picker, config merge, proxy auth/path filtering, knowledge search
git tag v0.x.y && git push --tags   # CI builds all platforms and publishes the release
```

- **Model table:** local models live in [`models.sql`](models.sql), with sizes and licenses from Ollama's registry. A lower `rank` means preferred.
- **Pinned OpenCode version:** set by `OPENCODE_VERSION` in `install.sh` and `install.ps1`.
