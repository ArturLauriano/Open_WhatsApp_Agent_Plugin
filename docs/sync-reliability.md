# Synchronization, diagnostics and targeted history

The local on-demand gateway can reconnect and process the delivery observed by
the linked device. It does not have a guaranteed copy of WhatsApp history.

```bash
# Normal synchronization (all already authorized chats delivered by WhatsApp)
python dot_monitor.py sync --wait

# Explicit recent-history request for one already authorized conversation
python dot_monitor.py sync --chat 123456789@g.us --wait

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
to 50 earlier records, using the oldest genuine locally stored message from that
chat in the last seven days as its anchor. No global/full-history request is sent.
The upstream protocol does not provide a lower timestamp bound: the existing
seven-day and current allowlist filters restrict what can be persisted. A chat
with no genuine recent anchor cannot be backfilled; the result is `no_anchor`.
This operation is best effort: it can fill history before the anchor, not certify
that there are no gaps between already stored records. It makes one bounded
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

The `sync.diagnostics` object reports aggregate counts only:
`unresolved_decryptions`, `processing_errors`, `unindexed_records` and
`diagnostics_available`. Its `backfill` shows a status and count of distinct
recent records received in a correlated response (including already-known
duplicates once each; not a count of newly added records). Possible statuses are
`not_requested`, `pending`, `waiting`, `response_received`, `empty_response`,
`no_anchor`, `no_response`, `partial_response`, `unconfirmed_response`,
`request_failed`, `unavailable` and `unsupported`. A response lacking the
request's correlation ID is never labeled confirmed. Explicit progress below
100% is not a completed response. The protocol may not support or correlate a
request on every client/device version; empty or missing responses are not proof
that a conversation has no older messages. An older bridge without the new
diagnostics cannot establish a complete cycle; update the bridge and local
gateway together.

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
another chat must wait until the current cycle finishes. A previous accepted
response must not be treated as a confirmation of a new request.

These behaviors are exercised with synthetic stores/events and the local CLI.
Real WhatsApp history availability and the correlation metadata are controlled by
the primary device; test with an explicitly authorized real chat only after
reviewing and installing the updated plugin.

Standalone cloud directory and panel-export commands acquire the same WhatsApp
connection lock as the gateway and outbound actions. Run them directly, not
inside the with-gateway wrapper. The gateway calls the bridge directly while
holding its own lock, so its nested directory lookup does not lock twice.
