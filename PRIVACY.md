# mwcli privacy policy

Last updated: 2026-12-31

mwcli (`mw`) is a command-line client that runs on your computer and talks directly to the MediaWiki wikis you choose. **The mwcli project runs no server for it and receives no data from it**: `mw` has no telemetry, analytics, advertising, crash reporting or automatic update check.

## What mw stores on your computer

| Data | Where |
| :-- | :-- |
| Credentials you log in with: OAuth tokens and consumer keys, bot passwords, session cookies, and an account password only with `--save-password` | the system keyring (Windows Credential Manager, macOS Keychain, or the Secret Service on Linux); see below for when they are in a file |
| Settings: wikis and their API addresses, account names, OAuth client IDs, how each account logs in | `config.yml` in the configuration directory |
| API addresses found for wikis you did not add, with the time they were found | `apis.yml` in the cache directory; no credentials |
| Pages and files you download | where you choose to save them |

- The configuration directory is `MW_CONFIG_DIR`, else `$XDG_CONFIG_HOME/mw`, else `%AppData%\mw` on Windows, else `~/.config/mw`. The cache directory is `MW_CACHE_DIR`, else `mw` in your user cache directory.
- **Credentials are in plain text in `config.yml`** when you use `--insecure-storage`, or when the keyring is unavailable; in that case `mw` prints a warning.
- **Versions before 0.5.0 do not use the keyring.** They keep OAuth tokens and session cookies in plain text in `hosts.yml` in the configuration directory.
- When a new version changes the format of `config.yml`, `mw` keeps the previous file next to it as a backup and prints its name. The backup holds any credentials that were in that file, and `mw auth logout` does not change it.
- On Linux and macOS, `mw` makes the files that can hold credentials readable only by you. On Windows, they have the access rights of the directory they are in, by default your user profile.
- `mw` writes no log files. Your shell may keep the commands you type in its history.

## What mw sends, and to whom

`mw` sends requests to the wiki you name, or to your default wiki, when you run a command that needs it. Depending on the command, they contain:

- your credentials for that wiki, to log in and to act as your account
- what you ask for or submit: page titles, searches, page text, edit summaries, files and their descriptions, and API parameters
- the version of `mw`, in the `User-Agent` header

As with any network request, the wiki also sees your IP address. Related requests can go to other addresses:

- wikis that you set up to share one login (a farm) receive that login when you use them
- a file download can go to the media server that the wiki names, and a request can follow a redirect that the wiki sends
- browser login opens the wiki in your browser, which returns to `mw` on your own computer at `localhost`

Requests to an `https://` address are encrypted. If you choose a wiki with an `http://` address, everything sent to it, credentials included, is not encrypted.

**Edits and uploads are published on the wiki** under your account name, usually for anyone to see and permanently in the page history. `mw` submits them only when you run a command that does so.

Each wiki is run by its own operator, who decides how it keeps, uses, shares and deletes what it receives. Read that wiki's privacy policy; the mwcli project has no access to that data and cannot delete it. The mwcli project uses no other company to process your data.

## Your choices: keeping and deleting data

`mw` keeps stored data until you remove it.

- `mw auth logout` removes a stored account and its credentials from your computer. It does not revoke an OAuth token or a bot password: do that on the wiki, at `Special:OAuthConsumerRegistration/list` or `Special:BotPasswords`.
- To remove everything, log out of each account, then delete the configuration and cache directories. If you used a version before 0.5.0, also delete `hosts.yml`; later versions do not read or remove it.
- To store no credentials, pass an OAuth 2 token in the `MW_TOKEN` environment variable.
- Uninstalling `mw` does not delete these files or keyring entries.

See [Authentication](https://github.com/mwcli/mwcli/blob/main/docs/auth.md) for how to limit what a credential can do.

## Downloads, changes and contact

GitHub and package managers such as winget, Homebrew and Scoop have their own privacy policies for downloading `mw`.

Changes to this policy are published on this page, and its [history](https://github.com/mwcli/mwcli/commits/main/PRIVACY.md) shows them. For questions, open an [issue](https://github.com/mwcli/mwcli/issues). Issues are public: do not include credentials or other private information.
