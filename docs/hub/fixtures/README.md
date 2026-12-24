# Hub protocol fixtures

Test data for [the hub protocol](../protocol.md). The hub (Go, `hub/`) and `fm` (Python,
`plugin/scripts/`) both run their tests against these files, so the two sides cannot drift
apart. `tests/test_hub_protocol.py` checks the fixtures against a small reference of the
rules, so the fixtures cannot drift from the document either.

When you change the protocol, change the document, the fixtures and the reference in the
same pull request.

## Files

| File | What it holds | Hub tests | `fm` tests |
|---|---|---|---|
| `snapshot-fields.json` | The snapshot allow-list: every field, its type, limits and references. | The validator accepts exactly these fields with these rules. | The allow-list keeps exactly these fields. |
| `snapshot/prepare-full.json` | A local graph with everything the client must strip, drop, replace, clean or cut (`local`), the person's home directory, host names (full and short) and OS (`context`), and the snapshot to send (`sent`). | `sent` is accepted. | Preparing `local` in `context` gives `sent`. |
| `snapshot/prepare-minimal.json` | The same for an old graph with only the required fields. | `sent` is accepted. | Preparing `local` gives `sent`. |
| `snapshot/refused.json` | Local graphs that pass `fm check` but that the client must refuse to send (an id over its limit, duplicate group ids, a control character in an id, ...), with the code and field it reports. | | Preparing `local` fails with `error`. |
| `snapshot/valid.json` | Requests the hub accepts: `endpoint` (`POST graphs` or `PUT snapshot`) and `request` (the body). | Accepted. | |
| `snapshot/invalid.json` | Requests with exactly one problem each and the error the hub answers: `status`, `error.code`, `error.field` and, for limits, `error.details`. | Answered with that error. | |
| `entries/cases.json` | Entry requests against one graph state (`state`): `valid` with the stored entry the hub returns, `invalid` with the error. `channel` is `agent` (bearer token) or `web` (session cookie); `owner` tells whether the caller owns the graph. A case has one problem unless `problems` says how many; then the first in the protocol's order of checks answers. | Accepted or answered with that error. | |
| `wait-since.json` | A sequence of snapshots and entries with the expected `wait_since` and the items that count as answered after each step. | `wait_since` after each step. | Which answers move an item out of `wait-me`. |
| `subgraph-status.json` | Items of a subgraph (`status`, `stage`; a missing `stage` is -1) and the status its parent's item shows, with the counts (`want`). | The status rule of a subgraph. | The same rule (`sub_status`). |
| `extract-cases.json` | Graphs with a group `W2` (stages `plan`, `code`, `done`) and what `fm TASK extract W2` makes of them: the items that move, the links that become common or stricter, the dependencies after it (`deps`), or the chain (`cycle`) for which it is refused. The hub's server does not work this out: its page shows it with the rule of `graphmodel.js`, which `tests/test_page.py` runs in the local page. | | The same rule (`extract.plan`). |
| `frame-states.json` | Groups and items (stages `plan`, `done`), the state every item shows (`states`) and the frames that are closed (`closed`). The hub's server does not work this out: its page does, with the frame rules of `graphmodel.js`, which `tests/test_page.py` runs in the local page. | | The same rule (`item_states`). |
| `responses.json` | Example responses by endpoint: `status`, `headers` and `body`. Seq numbers, times, ids and tokens are examples. | Responses have the same fields and types. | The fake hub in the client tests serves them. |

Values in `stored` and in `responses.json` that the hub sets (`seq`, `created_at`, ids,
tokens, times) are examples: compare their presence and type, not their value.

## Rules of `snapshot-fields.json`

`snapshot` is the root node; `definitions` holds nodes used in several places, referred to
as `{"$ref": "name"}`. A node has a `type` and rules by type:

- **`object`**: `fields` maps each allowed key to its node; `required` lists keys that must
  be present and not `null`. Any other key is `unknown_field`. A key that is not required
  may be absent or `null`.
- **`list`**: `of` is the node of every element. `min` and `max` bound the number of
  elements: fewer than `min` is `invalid`, more than `max` is `too_many`. `unique: true`
  means no two elements are equal; `unique_key: "id"` means no two elements have the same
  `id`. The duplicate (the later one) is `invalid`.
- **`string`**: `min` and `max` bound the length in characters (Unicode code points): over
  `max` is `too_long`, under `min` is `invalid`. `enum` lists the allowed values. `ref`
  names a top-level list (`items`, `groups`, `sessions`) whose element ids the value must
  be one of. `format: "graph-id"` means the value has the form of a graph id, `^[a-z0-9]{1,64}$`.
  `url: true` means a URL of this form, case-insensitive:
  `http` or `https`, then `://`; a host, either an ASCII letter or digit followed by ASCII
  letters, digits, `.` and `-` (an international name in its `xn--` form), or a valid IPv6
  address in brackets that is not a plain IPv4 address (`[::1]`, `[::ffff:1.2.3.4]`, not
  `[1.2.3.4]`), without a zone; optionally `:` and a port of 1 to 5 digits; optionally a
  path, query or fragment starting with `/`, `?` or `#`, without ASCII white space and
  with every `%` followed by two hex digits. No user name or password, and no character a
  string must not contain (see the protocol's Conventions). Go's `url.Parse` accepts every URL of this form but
  also some that are not (a non-ASCII or an empty host), so the hub checks the form itself. Every string
  must be free of the control characters the protocol rejects.
- **`int`**: a JSON number without a fraction or exponent that fits in a signed 64-bit
  integer; `true` and `false` are not numbers. `min`, `max` and `enum` as for strings. `stage: "item"` means
  `-1 ≤ value < len(stages)`; `stage: "dep"` means `0 ≤ value < len(stages)`.

`cut: true` on a string marks the text fields: the client replaces local names in them and
cuts them to `max - 1` characters plus `…` instead of refusing to send (protocol, "What the
client must do before sending"). For the hub a `cut` field is like any other.

Error paths start at the request body: `snapshot.items[0].title`. In `snapshot/refused.json`
they start at the graph: `items[0].id`.
