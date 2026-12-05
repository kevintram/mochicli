# mochicli

> [!WARNING]
> ## 🤖 Completely vibe-coded with [Claude](https://claude.ai). Use at your own risk.

Command-line tool for reading and writing [Mochi.cards](https://mochi.cards)
decks and cards. Modeled on Bear's `bearcli`: scriptable, pipe-friendly, and
safe for agents.

## Install

```bash
go install github.com/kevintram/mochicli@latest
```

Store your API key (Mochi → Account settings → API) in the Keychain:

```bash
security add-generic-password -a "$USER" -s mochi-api-key -w
```

Or set `MOCHI_API_KEY`. The key is never printed and never taken as a flag.

## Usage

```bash
mochicli decks list --tree
mochicli cards list --deck "SWE/Frontend/Web"
mochicli sync && mochicli cards search "event loop"
mochicli cards create --deck Japanese --content 'What is {{ka}}?\n---\nか'
mochicli cards edit <id> --find "old" --replace "new" --if-hash <hash>
mochicli help all   # full reference, for piping to an AI
```

Every write accepts `--dry-run` and is appended to
`~/Library/Application Support/mochicli/writes.jsonl` with the record's prior
state. `mochicli mcp-server` serves every command as an MCP tool over stdio.

## Config

Optional, at `~/.config/mochicli/config.toml`:

```toml
default_deck = "Japanese"   # used by `cards create` without --deck
max_age = "1h"              # sync the cache before reads when it is older
cache_path = "~/Library/Caches/mochicli/cache.db"
state_dir = "~/Library/Application Support/mochicli"
```

## Design

`proposal.tldraw` holds the design. `docs/api-notes.md` records where the
live API differs from its documentation, and how mochicli works around it:
cards cannot be trashed directly, trashed decks cannot be restored through
the API, and there is no batch endpoint.
