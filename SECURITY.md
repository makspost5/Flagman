# Security policy

## Report a vulnerability

Do not open a public issue. Report it privately through GitHub:
[Security → Report a vulnerability](https://github.com/makspost5/Flagman/security/advisories/new).

Include what an attacker can do, the steps to reproduce, the Flagman version (`fm --version`),
your OS and shell. You will get an answer within 7 days. A fix goes out in a new release, and
the advisory is published after it, with credit to you unless you ask otherwise.

## Supported versions

Only the latest release gets security fixes.

## Verify a hub release

Hub releases (2.0.0 and later) are signed with cosign; the public key is `hub/cosign.pub`.
From 2.1.0 on they also carry GitHub build provenance. [Hub releases](docs/hub/releases.md)
shows how to check the image and the files, also without network access.

## Scope

In scope:

- **`fm`** (`plugin/bin/`, `plugin/scripts/taskgraph/`): for example, writing outside the task
  folder, running code from a `taskgraph.js` or from arguments, or a crafted graph that corrupts
  other files.
- **The hook** (`plugin/scripts/hook`, `plugin/hooks/hooks.json`): for example, running
  commands or reading files it should not, based on what a session edits.
- **The page** (`plugin/page/taskgraph.html`) rendering `taskgraph.js`: for example, a title,
  summary, note or link in the graph that runs script in the page (XSS) or a link that opens
  a `javascript:` URL.

- **The hub** (`hub/`, 2.0.0 and later): for example,
  - **API:** reading or changing a graph, an entry or a token without the right sign-in;
    getting past the snapshot allow-list or the size limits; a request that crashes the hub
    or makes it hang for everyone;
  - **sign-in:** taking over a session, a device sign-in or a token; signing in as someone
    else; getting around the emergency admin's limits; the hub trusting user headers from a
    peer that is not the configured sign-in proxy;
  - **multi-user XSS:** text one person writes in a graph or a note that runs script in
    another person's browser on the hub's pages;
  - **role bypass:** a member doing what only an admin may (hiding entries, deleting graphs,
    revoking others' sign-ins), or a token acting with admin powers;
  - **leaks:** tokens, codes, cookies or note text in the logs; the hub connecting anywhere
    but the identity provider.

  [Security of the hub](docs/hub/security.md) describes what it stores and whom it trusts.

Out of scope:

- What a Claude Code session does with its own tools. Flagman only suggests `fm` commands.
- Anyone who can already write to your task folder or plugin folder: they can change the
  page and the scripts directly.
- Issues in Claude Code, Python, bash or the browser themselves.
- For the hub: an admin of the hub's server, the identity provider or a hub admin doing what
  their role allows; what Claude Code sessions send to the model provider; settings the
  [hardening checklist](docs/hub/security.md#hardening-checklist) warns against (plain HTTP,
  `/metrics` in public, the emergency admin left on).
