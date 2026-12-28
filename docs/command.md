# Command structure

```text
mw
├── auth
│   ├── login   [--wiki WIKI] [--with-token | --oauth1 [--with-token] | -u USER [--bot-password | --save-password] [--domain DOMAIN]]
│   ├── logout  [--wiki WIKI] [-u USER]
│   ├── status  [--wiki WIKI] [-a] [-t]
│   ├── switch  [--wiki WIKI] [-u USER]
│   └── token   [--wiki WIKI] [-u USER]
├── site
│   ├── add     [NAME] WIKI [--alias ALIAS] [--farm FARM]
│   ├── list    [--builtin | --cached]
│   ├── view    [-w] [--json FIELDS [-q EXPR]] [WIKI]
│   ├── remove  NAME
│   └── default [NAME]
├── page
│   ├── view    [--wiki WIKI] [-w] [--follow-redirects] [--json FIELDS [-q EXPR]] TITLE
│   ├── list    [--wiki WIKI] [--prefix TEXT | --category NAME | -S QUERY | --links-to TITLE | --embeds TITLE | --redirects-to TITLE] [--filter-redirects MODE] [--follow-redirects] [-n ID] [-L N] [--json FIELDS [-q EXPR]]
│   ├── history [--wiki WIKI] [--follow-redirects] [-L N] [--json FIELDS [-q EXPR]] TITLE
│   ├── diff    [--wiki WIKI] [-w] [--color WHEN] [--follow-redirects] REV|TITLE [REV|TITLE]
│   ├── download [--wiki WIKI] [-D DIR] [--clobber | --skip-existing] [--follow-redirects] (TITLE... | - | --prefix TEXT | --category NAME | -S QUERY | --links-to TITLE | --embeds TITLE | --redirects-to TITLE) [--filter-redirects MODE] [-n ID] [-L N]
│   ├── create  [--wiki WIKI] [-s SUMMARY] [--minor] [--bot] [--dry-run] (--text WIKITEXT | -F FILE) TITLE
│   ├── edit    [--wiki WIKI] [-s SUMMARY] [--minor] [--bot] [--baserevid ID] [--dry-run] (--text WIKITEXT | -F FILE) TITLE
│   ├── move    [--wiki WIKI] [--reason TEXT] [--move-talk] [--move-subpages] [--no-redirect] TITLE NEW-TITLE
│   ├── delete  [--wiki WIKI] [--reason TEXT] [--yes] TITLE
│   ├── undo    [--wiki WIKI] [-s SUMMARY] [--minor] [--bot] [--dry-run] REV
│   └── rollback [--wiki WIKI] [-s SUMMARY] [--bot] TITLE USER
├── file
│   ├── view     [--wiki WIKI] [-w] [--json FIELDS [-q EXPR]] FILE
│   ├── download [--wiki WIKI] [-D DIR] [--clobber | --skip-existing] (FILE... | - | --category NAME [-L N])
│   └── upload   [--wiki WIKI] [--name NAME] [-s SUMMARY] [--text WIKITEXT | --text-file FILE] [--ignore-warnings] PATH...
├── user
│   ├── contribs [--wiki WIKI] [-n ID] [-L N] [-w] [--json FIELDS [-q EXPR]] USER
│   ├── view     [--wiki WIKI] [-w] [--json FIELDS [-q EXPR]] USER
│   ├── block    [--wiki WIKI] [--expiry WHEN] [--reason TEXT] [--no-create] [--autoblock] [--no-email] [--allow-talk] [--reblock] [--yes] USER
│   └── unblock  [--wiki WIKI] [--reason TEXT] USER
├── log
│   └── list    [--wiki WIKI] [--type TYPE[/ACTION]] [--user USER] [--title TITLE] [-n ID] [-L N] [-w] [--json FIELDS [-q EXPR]]
├── browse      [--wiki WIKI] [-n] [TITLE]
├── api         [--wiki WIKI] [-X METHOD] [-f key=value] [-F key=@file] [--paginate [--slurp]] [--input FILE] [-q EXPR] [/PATH] [key=value ...]
├── completion  SHELL
└── version
```

`--wiki WIKI` accepts a site name, an alias, a host, or the URL of a page of the wiki or of its `api.php`. See [Choosing a wiki](wikis.md) for the target selection order. `--retry N` is a global flag (default `3`) controlling retries for HTTP 429 and MediaWiki API `ratelimited` responses; setting it explicitly also enables retries for generic HTTP 429 write requests that may be applied twice (see [Rate limits](api.md#rate-limits)). Every command prints its own help with `-h, --help`.

## Environment

| Variable | Use |
| --- | --- |
| `MW_WIKI` | Wiki for commands without `--wiki`; accepts the same values |
| `MW_TOKEN` | OAuth 2 access token used instead of stored credentials |
| `MW_PASSWORD` | Password or bot password for `mw auth login --username` without a prompt |
| `MW_CONFIG_DIR` | Configuration directory (default `~/.config/mw`) |
| `MW_CACHE_DIR` | Cache directory for the APIs of wikis that were not added (default `~/.cache/mw`) |
| `MW_BROWSER` | Browser command for `--web` and `mw browse`, before `BROWSER` |

## config.yml

```yaml
version: 1
context: wikipedia
farms:
  - name: wikimedia
    site: ko.wikipedia.org
    users:
      - username: Jane Doe
        auth: oauth2
        credential_ref: ...
  - name: docs
    site: handbook
    sites:
      - host: wiki.example.org
        aliases: [docs-home]
      - host: wiki.example.org
        aliases: [handbook]
        api: https://wiki.example.org/docs/api.php
    user: Carol
    users:
      - username: Bob
        auth: botpassword
        bot_name: Bob@mybot
        bot_password: ...
      - username: Carol
        auth: oauth2
        credential_ref: ...
```

`version` is the format of the file; mw writes it on every save. Version 0 is the format before mw 0.6.0, with `farms` as a map and a separate `logins`; mw 0.6.0 wrote version 1 without the key. A file without `version` is version 0 when its `farms` is a map or it has `logins`, else version 1. A file with `version: 1` and `logins` or a map of `farms` is refused, as saving it would drop them; remove `version` to convert it. A version 0 file is converted when mw reads it, with its farms sorted by name, the order version 0 looked them up in, and the old file is kept next to it as `config.yml.v0.bak`. The conversion is refused, and the file left as it is, for farms whose names differ only in case, a login whose `user` is empty or names none of its accounts, and a login with two users that are one name now, such as `Jane Doe` and `Jane_Doe`. `context` names the default site, farm alias, host or API URL. `farms` is an ordered list of farms, checked in listed order. Each entry groups a farm's wiki endpoints (`sites`) and stored accounts (`users`). An endpoint uses `host`, optional `aliases` and optional `api`. When omitted, `api` defaults to `https://<host>/w/api.php`. mw leaves `api` out when it is that default, and makes page URLs from it, with `index.php` in place of `api.php`. A `host` such as `*.example.org` is a pattern whose `api` may use `{host}`; see [Host patterns](wikis.md#host-patterns). `site` names the farm's default site (host, alias or API URL); when omitted, the first non-pattern entry in `sites` is the default. `user` names the farm's active account; when omitted, the first account in `users` is active. A `username` is stored as the wiki gives it, with spaces; `user:` and `--user` also accept underscores, so `Jane_Doe` is the account `Jane Doe`. Every wiki in a farm shares its accounts. Account-password logins use `auth: session` and store `cookies`, and `password` with `--save-password`, with `password_api`, the API it is sent to. See [Authentication](auth.md) for credential storage details.

## Exit status

- 0: success
- 1: the command failed, or the API reported an error
- 2: wrong usage
- 4: a login is required
- 130: interrupted with Ctrl-C; requests in flight are cancelled
