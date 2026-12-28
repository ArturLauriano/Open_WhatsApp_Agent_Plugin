# Synchronization, diagnostics and targeted history

The local on-demand gateway can reconnect and process the delivery observed by
the linked device. It does not have a guaranteed copy of WhatsApp history.

```bash
# Normal synchronization (all already authorized chats delivered by WhatsApp)
python dot_monitor.py sync --wait

# Explicit recent-history request for one already authorized conversation
python dot_monitor.py sync --chat 123456789@g.us --wait

# Optional explicit older anchor ID (must already exist in the authorized chat)
python dot_monitor.py sync --chat 123456789@g.us --anchor-id EXAMPLE_STORED_ID --wait

# Observe the index coverage of an exact authorized conversation
python dot_monitor.py coverage --chat 123456789@g.us

# Status of the shared local cycle
python dot_monitor.py sync-status
```

On Linux/cloud installations, use `bash cloud/cli.sh` instead of
`python dot_monitor.py` as usual. Windows clients use their installed Python
launcher. Replace the example JID with the exact ID found through `chats`,
not a guessed ID. No owner allowlist changes or re-pairing are made.

A targeted cycle still captures ordinary deliveries for chats that the owner has
authorized. Once the device is online and its offline delivery queue is drained,
it asks the account's primary device (not the conversation participants) for up
to 50 earlier records, using the newest genuine locally stored message from that
chat in the last seven days as its anchor (or the exact stored ID selected
with `--anchor-id`). This allows a bounded request to look for gaps between
already observed records as well as older records. No global/full-history request is sent.
The upstream protocol does not provide a lower timestamp bound: the existing
seven-day and current allowlist filters restrict what can be persisted. A chat
with no genuine recent anchor cannot be backfilled; the result is `no_anchor`.
If the primary device has provided a verified PN/LID mapping and both exact IDs
are still authorized, an anchor may be found on the mapped ID instead when the
requested ID has no usable anchor. A same-name contact is not evidence of the
same identity. The caller cannot supply a timestamp or invent a message anchor.
This operation is best effort: it can fill history before the anchor, not certify
that there are no gaps or retrieve unseen records after the anchor. It makes one bounded
request, not an automatic history crawl.

**Interpret the result:**

* `completed`: the locally observed delivery reached a quiet, indexed state;
  no unresolved eligible decrypt gaps or known processing/indexing errors were
  reported. For an explicit history request, a correlated response containing
  stored records was also observed. This does not prove complete server history.
* `partial`: the normal delivery was processed, but diagnostic evidence is
  missing, crypto/processing/index gaps remain, or explicit history was not
  confirmed. Query available records and disclose the limitation.
* `time_limit`, `failed`, `interrupted`: the cycle could not settle within
  its normal three-minute window or was stopped. Available indexed records may
  still be useful.

The `sync.diagnostics` object reports aggregate counts and optional build provenance only:
`unresolved_decryptions`, `processing_errors`, `unindexed_records` and
`diagnostics_available`. Its `backfill` shows a status and count of distinct
recent records received in a correlated response (including already-known
duplicates once each; not a count of newly added records). `received_records`
counts only correlated records; `observed_records` includes other matching
records that were stored without correlation metadata. Uncorrelated evidence
does not turn a partial result into a completed request. Possible statuses are
`not_requested`, `pending`, `waiting`, `response_received`, `empty_response`,
`no_anchor`, `no_response`, `partial_response`, `unconfirmed_response`,
`request_failed`, `unavailable` and `unsupported`. A response lacking the
request's correlation ID is never labeled confirmed. Explicit progress below
100% is not a completed response. The protocol may not support or correlate a
request on every client/device version; empty or missing responses are not proof
that a conversation has no older messages. An older bridge without the new
diagnostics cannot establish a complete cycle; update the bridge and local
gateway together. The bridge publishes its history protocol and available Git
revision/modified flag without exposing build paths or configuration; explicit
anchor selection fails closed when an older bridge would ignore it.

**Read-only observed coverage.** `coverage --chat JID` (also the MCP
`coverage` read tool) returns `messages`, `oldest`, `newest`, and
`status=unverified` for one authorized exact JID, or `status=unavailable`.
These are indexed record count and timestamp bounds, not a measurement of
missing messages. An empty result means nothing is indexed, not that nothing
was sent. When WhatsApp identifies a PN/LID pair, a verified alias may satisfy
request diagnostics and prevent new duplicate echoes. Existing alias rows are
not migrated or combined; inspect each authorized exact ID when needed.
Identical display names never establish a relationship.

`health.last_sync_utc` remains backward-compatible and reports the last message
persistence watermark, also exposed as `last_message_persisted_utc`.
`last_cycle_finished_utc`, `last_cycle_status` and `last_completed_cycle_utc`
describe the most recent finished/completed bounded cycles (when recorded).
A quiet cycle can complete without changing the message persistence watermark.
The bridge and worker deliberately stop between bounded cycles, so connection
may be disconnected/unknown and heartbeat stale in this idle state. Diagnose
with `sync-status` and the per-chat index coverage, not heartbeat age alone.

A server-accepted operator send is archived only in a conversation still
authorized at the time of acceptance, using its verified route and original
message ID. This gives targeted history a real later anchor even when the
primary device does not echo the outgoing message. It does not establish
recipient delivery; the delivery tracker and one-use approval rules still
apply. An archive error never authorizes another send.

Decrypt failures for eligible authorized chats are tracked locally by a hashed
message ID, chat and timestamp, without body or key material. Late deliveries
clear corresponding gaps, duplicate failures are counted once per chat/message,
and gaps outside seven days or from revoked chats are pruned when health is read.
View-once and explicitly intentionally unavailable/hidden events are not counted
as recoverable gaps. The CLI exposes counts, never the stored gap identifiers.
A configured directory lookup preserves ordinary authorized deliveries rather than
discarding them; collection remains disabled during initial pair-code setup.
No message is sent to a conversation by this synchronization feature.

Concurrent normal requests can share a cycle, but a targeted history request for
another chat or another explicit anchor must wait until the current cycle finishes. A previous accepted
response must not be treated as a confirmation of a new request.

These behaviors are exercised with synthetic stores/events and the local CLI.
Real WhatsApp history availability and the correlation metadata are controlled by
the primary device; test with an explicitly authorized real chat only after
reviewing and installing the updated plugin.

Standalone cloud directory and panel-export commands acquire the same WhatsApp
connection lock as the gateway and outbound actions. Run them directly, not
inside the with-gateway wrapper. The gateway calls the bridge directly while
holding its own lock, so its nested directory lookup does not lock twice.

When a real recent message reference is available out of band (for example,
a server-accepted outbound receipt), but the local archive lacks a usable
anchor, the owner can run `recover-history` via the operator, not the read
gateway or MCP. Pass a JSON object over standard input with `chat` (exact
allowlisted ID), `id` (real message ID), `timestamp` (UTC ISO 8601),
`from_me` (boolean) and `count` (1–50). Do not invent anchors or request a
whole history. Linux: `bash cloud/run.sh recover-history` with redirected
stdin. Windows: `service.ps1 -Service recover-history` with redirected stdin,
the same native operator pathway as an approved send. Run the usual sync
afterwards to update the read projection; the operation never sends a chat
message. A missing correlation ID stays unconfirmed even when records appear
in the index. The existing seven-day and current allowlist filters apply.
