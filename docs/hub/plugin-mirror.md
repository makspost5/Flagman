# Install the plugin from an internal mirror

For teams whose machines do not reach GitHub, or that roll out only versions they have
reviewed. You mirror the Flagman repository into your own git server and point Claude Code
at a tag there. The plugin marketplace is the repository itself:
`.claude-plugin/marketplace.json` names the marketplace `flagman` and its plugin `flagman`.

What Claude Code does with marketplaces is described in its documentation:
[plugin marketplaces](https://code.claude.com/docs/en/plugin-marketplaces) and
[settings for an organization](https://code.claude.com/docs/en/plugins/org). This page uses
only what is described there.

## 1. Mirror the repository

On a machine that reaches GitHub:

```
git clone --mirror https://github.com/makspost5/Flagman.git
cd Flagman.git
git push --mirror https://git.example.com/tools/flagman.git
```

Repeat it, or let your git server mirror on a schedule, to take new releases. Without any
connection, carry the repository in as a file: `git bundle create flagman.bundle --all` on
the connected side, `git clone --mirror flagman.bundle` on the other.

Use the same release for the plugin and the hub: `v2.0.0` of the plugin with hub `2.0.0`.

## 2. Add it on one machine

In Claude Code, with the tag after `#`:

```
/plugin marketplace add https://git.example.com/tools/flagman.git#v2.0.0
/plugin install flagman@flagman
/reload-plugins
```

An SSH address works too (`git@git.example.com:tools/flagman.git#v2.0.0`): the server must be
in `known_hosts` and the key usable without a prompt. Claude Code runs git with the machine's
own credentials (SSH keys or a credential helper) and has no token of its own.

## 3. Roll it out to everyone

Put the marketplace and the plugin in Claude Code's managed settings, so every machine gets
them and nobody needs the commands above. The file is
`/etc/claude-code/managed-settings.json` on Linux,
`/Library/Application Support/ClaudeCode/managed-settings.json` on macOS and
`C:\Program Files\ClaudeCode\managed-settings.json` on Windows (your device management can
deliver it):

```json
{
  "extraKnownMarketplaces": {
    "flagman": {
      "source": { "source": "git", "url": "https://git.example.com/tools/flagman.git", "ref": "v2.0.0" },
      "autoUpdate": false
    }
  },
  "enabledPlugins": {
    "flagman@flagman": true
  }
}
```

- `ref` pins the release. A full commit SHA instead of a tag pins it even if someone moves the
  tag in your mirror.
- `autoUpdate: false` here cannot be turned on by a person in `/plugin`.
- To allow only your own marketplaces, add `strictKnownMarketplaces` with the same source; see
  Claude Code's documentation before you do, since an empty or narrow list also blocks the
  official marketplace. The list matches `ref` too: change both when you move to a new
  release.

The hub's address for `fm` is not a Claude Code setting: each person runs
`fm hub login https://flagman.example.com` once, or you hand out `~/.flagman/config.json`
([Team hub](../../README.md#team-hub)).

## 4. Update

Read the [changelog](../../CHANGELOG.md), mirror the new tag, change `ref` (or the `#tag` of
step 2) to it, and on the machines run, in a shell:

```
claude plugin marketplace update flagman
claude plugin update flagman@flagman
```

and `/reload-plugins` in running sessions. In a session, **Update now** on the installed
plugin in `/plugin` does the same.

Claude Code takes a new copy of the plugin when the plugin's version changes: Flagman sets
`version` in `plugin/.claude-plugin/plugin.json`, and each release changes it. Update the
hub to the same release.
