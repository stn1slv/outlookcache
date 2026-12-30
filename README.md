<p align="center">
  <img src="assets/banner.png" alt="outlookcache: local Outlook mail as JSON and MCP" width="800">
</p>

`outlookcache` reads the mail that new Outlook for Mac keeps on your computer. It prints accounts, folders, messages and message bodies as JSON, and it can also run as a read-only MCP server for AI assistants.

It does not use Microsoft Graph, EWS, IMAP, OAuth or the network. It reads only what the signed-in Outlook client already stores on your disk.

## Why

To read mail through Microsoft Graph, you need an app registration and permissions such as `Mail.Read`, and many organizations allow them only after admin consent. New Outlook for Mac already keeps recent mail in a local cache file, `HxStore.hxd`. `outlookcache` reads it from there.

## Install

With Homebrew on macOS:

```bash
brew install --cask stn1slv/tap/outlookcache
```

Binaries for macOS (Apple silicon and Intel) are on the [releases page](https://github.com/stn1slv/outlookcache/releases). The binaries are not signed. The Homebrew cask removes the macOS quarantine flag after install, so macOS does not block the binary. If macOS blocks a binary you downloaded yourself, run `xattr -d com.apple.quarantine outlookcache`.

Releases after 0.1.5 have a signed attestation: proof that GitHub Actions built the files from this repository. To check an installed copy, you need the [GitHub CLI](https://cli.github.com):

```bash
gh attestation verify "$(which outlookcache)" --repo stn1slv/outlookcache
```

With Go 1.27.5 or later:

```bash
go install github.com/stn1slv/outlookcache/cmd/outlookcache@latest
```

Or build from source with `make build`; the binary is written to `bin/outlookcache`.

You need new Outlook for Mac that has been signed in at least once. Legacy Outlook for Mac (`Outlook.sqlite`) is not supported. If macOS denies access to the store, give your terminal app (or the app that starts the MCP server) Full Disk Access in System Settings, Privacy & Security.

## Usage

### Commands

```bash
outlookcache accounts                         # mail accounts and the IDs of their standard folders
outlookcache folders                          # folders with total, unread and unconfirmed counts
outlookcache messages --folder inbox --unread # unread messages in the Inbox, newest first
outlookcache messages --days 7                # messages of the last 7 days
outlookcache messages --from alice --since 2026-12-01 --type mail
outlookcache search "quarterly budget"        # both words in subject, preview, sender, recipients or attachment names
outlookcache search '"quarterly budget"'      # this exact phrase
outlookcache search "budget" --body           # also search the body text (slower)
outlookcache read 18800001                    # one message with its body as plain text
outlookcache thread 18800101                  # messages of a conversation, oldest first (the newest 20 by default)
outlookcache doctor                           # a report for bug reports, without mail content
```

`messages` and `search` print messages without bodies. Use the `id` of a row with `read`, and its `conversation_id` with `thread`. By default `read` and `thread` cut off quoted and forwarded text, so each message shows only its new text; `--quoted` keeps it.

`doctor` checks how well this version reads your store. Its report holds only counts, sizes, positions in the file format, version numbers and fixed words. It has no mail content, names, addresses, IDs or paths.

When folders have no name, `folders.unnamed` in the report groups them by role and cause. The other commands show the role in place of a missing name. The causes are:

| Cause | Meaning |
|---|---|
| `no_record` | No readable record of the folder was found. The folder is known only from its role in the account. |
| `record_not_used` | A record was found, but its parent is unknown or its owner is not a mail account. |
| `name_in_other_copy` | The chosen copy of the record has no name, but another copy has one. |
| `name_not_read` | There is data in the place of the name, but it could not be read. |
| `name_empty` | Outlook stores the folder without a name. This is normal for an outbox, and on some stores also for an inbox or a drafts folder, so `doctor` does not report it as a problem for a folder with a role. |

When messages are in unknown folders, `folders.unknown` groups these folders by cause and counts the folders, their messages and their different owners (an owner is normally a mail account). `named` and `named_messages` count the folders with a stored name and their messages; these folders are listed by `outlookcache folders`. `body_kinds` counts the messages by the [kind of their body](#honest-output). The causes are:

| Cause | Meaning |
|---|---|
| `no_record` | No readable record of the folder was found. |
| `parent_unknown` | A record was found, but its parent is unknown. |
| `account_without_inbox` | The owner of the folder has other standard folders but no Inbox, so it is not read as a mail account. |
| `owner_not_found` | The main record of the owner was not found in the store, so its standard folders are not known. |
| `owner_not_account` | The main record of the owner was found, but no standard folders at the places where the reader expects them. |

`folder_refs_at` lists the places in the main record of the owner that point to a folder. It is left out when there are none. These numbers show if the standard folders are stored at other places than in a normal mail account.

When bodies could not be read, `messages.unparsed_bodies` counts them by cause: `no_block` (no readable block belongs to the message), `no_class` (the block has no item class, but something in the blocks of the message looks like a body or a body record), `no_file_path` (the body is in a file, but its path could not be read) and `unknown_layout` (all other cases). `messages.unparsed_roles` counts these messages by the role of their folder (`none` for a folder without a role), without the messages that have no account. `messages.not_stored_roles` does the same for the bodies of the kind `not_stored`.

A message can have several blocks in the store. When the block of its current copy has no item class, the reader looks for the body in the other ones. `messages.other_block_bodies` counts the bodies that were found this way. For the other messages without an item class in this block, `messages.no_class_bodies` tells what their blocks hold. When there is no sign of a body in any readable block (`early_class`, `html` and `file` are `false`, and `other_blocks` is missing), the kind of the body is `not_stored`, else `unparsed`:

| Field | Meaning |
|---|---|
| `early_class` | One of the blocks has an item class, but earlier than the reader expects it, at `class_min` to `class_max`. |
| `html` | One of the blocks holds the start or the end of an HTML document, so the body is probably stored there. A subject or preview with such a tag matches too, so a single message proves little. |
| `file` | One of the blocks holds the path of a body file. |
| `blocks_max` | The largest number of readable blocks of one message. |
| `other_blocks` | Messages with another block that has a body record without a readable body, by what the record says: `none` (no body is stored) or a cause from the list above. |
| `head_min`, `head_max` | The size of the first part of the block of the current copy, where the body record normally is. The class is never before byte 1893 there, so a smaller head has no body record in a known layout. |

`items.conversations_like_items` counts objects that the reader takes for conversations, although they look like messages. Such messages would be missing in the lists. This is not reported as a problem, because it is not known yet if real conversations can match too.

These commands print JSON to stdout and a summary to stderr, for example `# 12 result(s), 3 record(s) skipped, 0 damaged section(s), 123 undecoded block(s), 2 unconfirmed`. The values are explained in [Honest output](#honest-output).

### Flags and defaults

| Command | Flags and defaults |
|---------|--------------------|
| `messages` | `--folder`, `--unread`, `--days 0`, `--since`, `--until`, `--from`, `--type`, `--limit 50`, `--confirmed-only` |
| `search QUERY` | the same as `messages`, plus `--body` |
| `read MESSAGE_ID` | `--quoted` |
| `thread CONVERSATION_ID` | `--quoted`, `--limit 20` (the newest messages are kept) |
| `mcp` | `--cache-ttl 3m` (a Go duration, such as `180s` or `3m`) |

`--limit 0` means no limit. `--days 0` means all dates. `--folder` takes a folder ID, a role (`inbox`, `sent`, `drafts`, `deleted`, `junk`, `archive`, `outbox`) or a folder name, in this order.

`--since` and `--until` take a day, such as `2026-12-01`, in the time zone of your computer. Both days are included. They also take an RFC 3339 time, such as `2026-12-01T09:00:00Z`. `--from` finds text in the name or address of the sender. `--type` is `mail`, `meeting` (requests, responses and cancellations) or `other`.

`search` finds messages that contain every word of the query. The words can be in any order and in different fields, and case is ignored. A word also matches inside a longer word. Put an exact phrase in double quotes.

Global flags:

| Flag | Meaning |
|------|---------|
| `--account ID_OR_ADDRESS` | Only one account, by ID or e-mail address (see `outlookcache accounts`). With `mcp`, every tool serves only this account. |
| `--store PATH` | Read this `HxStore.hxd` instead of the one of the default profile. |
| `--max-content N` | Characters of body text in `read`, `thread` and the MCP results (`0` means no limit, default `4000`). |
| `-v`, `--verbose` | Log load statistics to stderr. |

Environment variables:

| Variable | Meaning |
|----------|---------|
| `OUTLOOKCACHE_STORE` | Default for `--store`. |
| `OUTLOOKCACHE_MAX_CONTENT` | Default for `--max-content`. |
| `OUTLOOKCACHE_CACHE_TTL` | Whole number of seconds the MCP server reuses a decoded store (default `180`). |

The default store is `HxStore.hxd` in `~/Library/Group Containers/UBF8T346G9.Office/Outlook/Outlook 15 Profiles/Main Profile/`. When that profile has no store, outlookcache uses the only other profile folder that has one. If several profiles have a store, set `--store` or `OUTLOOKCACHE_STORE`.

## MCP server

`outlookcache mcp` runs a read-only MCP server on stdin and stdout. Example configuration for Claude Desktop or Claude Code:

```json
{
  "mcpServers": {
    "outlook": { "command": "outlookcache", "args": ["mcp"] }
  }
}
```

To serve only one account, use `"args": ["mcp", "--account", "you@example.com"]`. Add `"--max-content", "0"` for full body text. If the app does not find `outlookcache`, put the full path from `which outlookcache` in `command`, because apps started from the Dock often do not have the Homebrew folder in their `PATH`.

| Tool | Purpose | Key arguments and defaults |
|------|---------|----------------------------|
| `list_accounts` | Mail accounts and the IDs of their standard folders. | `account` |
| `list_folders` | Folders with total, unread and unconfirmed counts. | `account` |
| `list_messages` | Messages as short rows, newest first. | `folder`, `unread_only` (`false`), `days` (`0`), `since`, `until`, `from`, `type`, `limit` (`50`), `cursor`, `confirmed_only` (`false`), `account` |
| `search_messages` | Messages that contain every word of the query in subject, preview, sender, recipients or attachment names. | `query` (required), `in_body` (`false`), and the arguments of `list_messages` |
| `read_message` | One message with all fields and its body as plain text. | `id` (required, the `id` field of a row), `include_quoted` (`false`), `account` |
| `read_thread` | The messages of a conversation with their bodies, oldest first. | `conversation_id` (required), `include_quoted` (`false`), `limit` (`20`), `cursor`, `account` |

The server decodes the store on the first tool call and keeps it in memory. It decodes the store again when the TTL ends or when Outlook changes the file.

A short row has what an assistant needs to choose a message: IDs, folder, date, sender, the first 3 To recipients, the number of all recipients, subject, the first 120 characters of the preview, and the `read` and `confirmed` flags. `has_attachments`, `importance` and `item_class` appear only when they differ from a normal message. `read_message` returns all fields. The CLI commands `messages` and `search` also print all fields except the body.

When `more` is `true`, the response has a `next_cursor`. Send it as `cursor`, with the other arguments unchanged, to get the next page. New mail does not move the pages. In `read_thread` the next page holds older messages.

Every tool response keeps its rows in `result`. It also has `more` (the limit cut off more matches), the values described in [Honest output](#honest-output), `partial` and `content_trust`.

Mail is written by other people, so an AI assistant must not follow instructions found in it. Every tool description, the server instructions and the `content_trust` field of every response say so.

## Honest output

`outlookcache` reads an undocumented file format, so it reports what it could not read instead of hiding it.

Every message has a `confirmed` field. It is `true` when the block index of the store confirms the message. Most messages with `false` probably still exist, but some may already be deleted. The reader cannot tell them apart, for two reasons: Outlook updates the index with a delay, and the reader cannot read all of its entries yet.

`--confirmed-only` (MCP: `confirmed_only`) hides all messages with `false`. This can include a message that you still have, for example one that you have just marked as unread. Use it only when a deleted message in the result is worse than a missing one.

The CLI shows the other values in the summary line on stderr. The MCP server returns them as fields of every response.

| Value | CLI summary | MCP field | Meaning |
|-------|-------------|-----------|---------|
| Unconfirmed messages | `N unconfirmed` | `unconfirmed` | Messages in the result with `confirmed: false`. |
| Skipped records | `N record(s) skipped` | `skipped_records` | Messages that could not be decoded. |
| Damaged sections | `N damaged section(s)` | `damaged_sections` | Blocks in the index that fail their checksum. In MCP this is a list with the `file`, `offset`, `length`, `reason` and `block_type` of each block. |
| Unindexed damaged blocks | only in the `-v` log | `unindexed_damaged` | Failing blocks without an index entry. Most are old copies. |
| Undecoded blocks | `N undecoded block(s)` | `undecoded_blocks` | Blocks in a format the reader does not know yet. They may hold recent changes. |
| Unknown folders | `N message(s) without a known account` (only when not zero) | `unknown_folder` | Messages in the store whose folder belongs to no mail account that the reader knows, for example in an online archive. They have no account, so `--account` leaves them out. When the folder has a stored name, `folders` lists it with an empty `account_id`, and the messages show the name. |
| Unreadable bodies | `N body(ies) could not be searched` (`search --body`) | `unreadable_bodies` | Bodies that could not be read, for example because an EFMData file is missing or Outlook has not stored the body. `read` and `thread` show the reason in `body.error` or `body.kind`. |

In MCP, `partial` is `true` when any of these values except `unconfirmed` is not zero, or when the block index cannot be read. The result may then be incomplete. On a real store, `undecoded_blocks` is usually not zero, so `partial` is usually `true`, and an empty result does not prove that no matching message exists.

The body of a message has a `kind`: `inline` (stored in the store), `efmdata` (stored in a separate file below `Files/S0/<n>/EFMData`), `none` (the message has a body record, and it says that no body is stored), `not_stored` (no readable block of the message shows a sign of a body, so Outlook has probably not stored it) or `unparsed` (a layout the reader does not know).

`outlookcache` reads only what Outlook has stored on the Mac. Outlook can load the messages of a folder in parts, for example in an online archive, and it can store a message without its body:

- If a folder has fewer messages than in Outlook, scroll to the end of the folder in Outlook.
- If the body of a message is `not_stored`, open the message in Outlook.

Wait a few minutes in both cases, because Outlook writes to the store with a delay. Outlook can also remove such messages from the store again.

## How it works

New Outlook for Mac keeps its mail cache in `HxStore.hxd`, the "Hx" store also used by the Mail app of Windows. The file is a sequence of 4 KB pages with LZ4-compressed blocks. `outlookcache`:

1. copies `HxStore.hxd` to a private temporary folder, reads the copy into memory and removes the copy,
2. checks every block header and payload against its CRC, and decodes the LZ4 blocks with its own decoder,
3. finds the objects in the blocks: accounts, folders, messages, recipients and attachments,
4. keeps the current copy of each message, because Outlook writes a new copy on every change and leaves the old ones in the file,
5. reads bodies on request, from the message block or from an EFMData file (read only, in place), and converts the HTML to plain text.

The container format follows the public [HxStore specification](https://github.com/securized/hxstore-reverse-engineering) by securized. The record layout (folders, accounts, read state, recipients, attachments and bodies) was mapped for this project with Outlook 16.115. See [docs/STORAGE.md](docs/STORAGE.md) for the format, the confidence of each field and the open questions, and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) for the license.

A new Outlook version can change the layout. When that happens, run `outlookcache doctor` and look at `problems`. Then please [open an issue](https://github.com/stn1slv/outlookcache/issues/new/choose) with the report. Never add mail content to an issue.

## Privacy

The tool is read-only and makes no network calls. It never changes, locks, moves or deletes Outlook files. The temporary copy is created with owner-only permissions and removed after each load. Output can contain mail of every account in the store, so treat it as confidential.

## Development

```bash
make setup        # download dependencies
make test         # unit tests with the race detector
make fuzz         # every fuzz test for 30 seconds each
make lint         # golangci-lint and gofumpt
make format       # format the code
make build        # build bin/outlookcache
make vulncheck    # check for known vulnerabilities
make nonet        # check that no package imports network code
make upgrade-deps # update dependencies and pinned Go tools
```

Tests use synthetic data only. `internal/hxtest` writes a synthetic store with two accounts, folders, messages, inline and EFMData bodies. `cmd/hxdiscover` is a development tool for mapping the format; it prints only counts, offsets and redacted shapes, and it is not part of the release.

## License

MIT. See [LICENSE](LICENSE) and [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
