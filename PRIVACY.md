# mwcli privacy policy

Last updated: 2026-12-31

mwcli (`mw`) is a command-line client that runs on your computer and talks directly to the MediaWiki wikis you choose. **The mwcli project runs no server for it and receives no data from it**: `mw` has no telemetry, analytics, advertising, crash reporting or automatic update check.

## What mw stores on your computer

| Data | Where |
| :-- | :-- |
| Credentials: OAuth 2 access and refresh tokens, OAuth 1.0a consumer secrets, access tokens and access secrets, bot passwords, session cookies, and an account password only with `--save-password` | the system keyring (Windows Credential Manager, macOS Keychain, or the Secret Service on Linux), or a file in the cases below |
| Settings: wikis and their API addresses, account and bot login names, OAuth 2 client IDs, OAuth 1.0a consumer keys, how each account logs in | `config.yml` in the configuration directory |
| API addresses found for wikis you did not add, with the time they were found | `apis.yml` in the cache directory; no credentials |
| Pages and files you download | where you choose to save them |

The configuration directory is `MW_CONFIG_DIR`, else `$XDG_CONFIG_HOME/mw`, else `%AppData%\mw` on Windows, else `~/.config/mw`. The cache directory is `MW_CACHE_DIR`, else `mw` in your user cache directory.

Credentials are in a **plain text file** in these cases:

- **You use `--insecure-storage`**: they go in `config.yml`.
- **The keyring cannot save them**, for example because it is unavailable or they are too large for it: `mw` prints a warning and saves them in `config.yml`, where they stay until you log out, or log in again and the keyring can save them.
- **Versions before 0.5.0**: they do not use the keyring, and keep OAuth tokens and session cookies in `hosts.yml` in the configuration directory. Later versions neither read nor remove that file.
- **Backups**: when a new version changes the format of `config.yml`, `mw` keeps the previous file next to it and prints its name. The backup holds any credentials that were in that file.

On Linux and macOS, `mw` makes the files that can hold credentials readable only by you. On Windows, they have the access rights of the directory they are in, by default your user profile.

`mw` writes no log files. `mw auth token` and `mw auth status --show-token` print credentials on request, so keep their output out of shared terminals and CI logs. Your shell may keep the commands you type in its history.

## What mw sends, and to whom

`mw` contacts a wiki only while a command you run needs it: the wiki you name, else your default wiki, else `en.wikipedia.org`. `mw auth status` checks each stored login, unless you limit it to one wiki with `--wiki`. Depending on the command, requests contain:

- your credentials for the wiki, to log in and to act as your account
- what you ask for or submit: page titles, searches, page text, edit summaries, files and their descriptions, and API parameters
- the version of `mw`, in the `User-Agent` header

**The operator of the wiki can see everything that reaches its server**: these requests, the account they come from, their time and your IP address. Each operator decides how it keeps, uses, shares and deletes them, so read that wiki's privacy policy. The mwcli project has no access to that data and cannot delete it, and uses no other company to process your data.

Some requests involve other addresses:

- **Wikis that share a login**: wikis in one farm use the same login, so each receives it when you use that wiki. Wikimedia projects, such as Wikipedia, Wikimedia Commons and Wikidata, are a built-in farm; you can set up others.
- **Media servers and redirects**: a file download can go to a media server the wiki names, and a read request can follow a redirect the wiki sends.
- **Browser login**: `--web` opens the wiki in your browser. With OAuth 2 the browser returns to `mw` at `localhost` on your own computer; with OAuth 1.0a the wiki shows a code that you enter in `mw`.

**Edits and uploads are recorded on the wiki under your account.** Depending on the wiki, they may be public, and earlier versions may stay in its history after a page or file is changed or deleted.

## Security

- Requests to an `https://` address are encrypted in transit and the server's certificate is checked. **If you choose a wiki with an `http://` address, everything sent to it is unencrypted**, credentials included.
- `mw` does not follow a redirect of a request that logs in with a password or bot password, edits or uploads, so that its contents do not go to another address. The requests that get or refresh the tokens of a browser login do not have this protection.
- `mw` adds your OAuth credentials only to requests to the wiki's own address, not to a file download from another host, such as a media server. If the wiki redirects a read or a download, they can follow to the same host, even at an unencrypted `http://` address, and an OAuth 2 token also to its subdomains; they do not go to other hosts.
- Browser login requires `https://`; with OAuth 2 it also uses PKCE.

These describe the current version; older versions may lack some of them.

## Your consent and choices

You decide what `mw` stores and sends by the commands you run:

- Logging in stores the login and sends it to that wiki, and to the wikis that share it, when you use them. You can read public wikis without logging in.
- An edit, upload or other change is sent only when you run a command that makes it.
- `--save-password` and `--insecure-storage` are off unless you give them.
- To store no credentials, pass an OAuth 2 token in the `MW_TOKEN` environment variable.

You can withdraw at any time by logging out, deleting the stored data and revoking the credential on the wiki.

## Keeping and deleting data

`mw` keeps stored data until you remove it. Uninstalling `mw` does not delete it.

1. **Log out** of each account with `mw auth logout`. This removes the account from `config.yml` and asks the keyring to delete its credentials. If `mw` warns that it could not, delete the entries named `mwcli` in the system keyring yourself.
2. **Delete the configuration directory**, which also removes any backups and `hosts.yml`, **and the cache directory**. Logging out does not change backups or `hosts.yml`.
3. **Revoke the credential on the wiki**, since logging out does not revoke OAuth tokens or bot passwords:
   - a consumer you registered, such as an owner-only one: `Special:OAuthConsumerRegistration/list`
   - access you granted in the browser: `Special:OAuthManageMyGrants`
   - a bot password: `Special:BotPasswords`

See [Authentication](https://github.com/mwcli/mwcli/blob/main/docs/auth.md) for how to limit what a credential can do.

## Downloads, changes and contact

GitHub and package managers such as winget, Homebrew and Scoop have their own privacy policies for downloading `mw`.

Changes to this policy are published on this page, and its [history](https://github.com/mwcli/mwcli/commits/main/PRIVACY.md) shows them. For questions, open an [issue](https://github.com/mwcli/mwcli/issues). Issues are public: do not include credentials or other private information.
