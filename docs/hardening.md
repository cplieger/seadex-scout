# Security

This page covers how seadex-scout handles its credentials and how to run it with a hardened compose setup. The README's [Security](../README.md#security) section has the short version.

## What the ports expose

seadex-scout listens on two ports. Port `9118` carries the indexer and the web UI. The ops port, `8119` unless `OPS_LISTEN_ADDR` moves it, carries `/healthz`, `/readyz` and `/metrics` and nothing else, so publish it to your monitoring network only:

- The [indexer](torznab-indexer.md), on every path under `/nyaa` and `/ab` and on the `nyaa.` and `ab.` host names. It answers only the host names the web UI answers on, and refuses any other with `<error code="900">` before anything else. Until a Prowlarr Torznab URL is set, it answers with an "API Disabled" error naming that step, before it checks a key. It checks the `apikey` against the feed keys made in Settings, Indexer: while no feed key exists it answers "API Disabled", and a missing or wrong key gets `<error code="100" description="Incorrect user credentials"/>`, which the arrs show as an invalid API key. A stored key is kept only as a hash. A web UI API key is refused there, and it reads no browser cookie. Every answer it sends is marked `Referrer-Policy: no-referrer` and never cached, because an AnimeBytes feed answer holds your passkey and every feed URL holds its key. [The Torznab guide](torznab-indexer.md#when-the-feed-refuses-a-request) lists every refusal and the order the checks run in.
- `/healthz`, on the ops port, for an uptime probe. It answers `{"status":"ok"}`, or `503` with one fixed sentence for each of seadex-scout's own faults that stands, and holds no data from the store.
- `/readyz`, on the ops port, for an orchestrator that routes traffic only to a ready instance. It answers `{"status":"ok"}` while port `9118` serves, and `503` while seadex-scout starts, stops or cannot open its store.
- `/metrics`, on the ops port, for a Prometheus scraper. It needs no sign-in, and [Monitoring](monitoring.md#metrics) lists its series.
- The web UI, on every other path of port `9118`. It answers only when the request's host names this instance: an IP address, `localhost`, the public URL's host from Settings, Security, or a name in `SEADEX_SCOUT_ALLOWED_HOSTS`. Any other host gets `403` with the code `host_not_allowed`, so a web page on another site cannot reach the UI through a DNS name it controls. A change made with a browser session must come from seadex-scout's own page: one sent from another site, or with neither a `Sec-Fetch-Site: same-origin` nor an `Origin` header naming the public URL, gets `403` with the code `cross_origin_refused` (`auth_cross_origin` under `/api/auth/`), so a script makes its changes with an API key. Every answer that passes both checks carries a strict Content Security Policy, and an API answer is never cached. [The HTTP API](api.md) says which credential each API route takes. While the store file cannot be opened, the host check admits an IP address, `localhost` and the names in `SEADEX_SCOUT_ALLOWED_HOSTS`, but not the public URL's host, which is stored in the file that cannot be read. Every path it admits then answers one plain-text `503` naming the fault, and accepts no change.

`/healthz`, `/readyz` and `/metrics` answer on the same hosts as the web UI and refuse any other with the same `403`. A scraper or prober that calls the container by name, such as `seadex-scout:8119`, needs that name in `SEADEX_SCOUT_ALLOWED_HOSTS`. While the store cannot be opened they keep the check, admitting an IP address, `localhost` and the listed names, but not the public URL's host. The indexer checks the host the same way, but refuses with a Torznab error, `<error code="900">` naming the IP address and `SEADEX_SCOUT_ALLOWED_HOSTS`, because Sonarr, Radarr and Prowlarr read an error only on a `200` answer. An arr that calls it by container name, such as `http://seadex-scout:9118/nyaa`, or by a host name such as `nyaa.example.com`, needs that name in `SEADEX_SCOUT_ALLOWED_HOSTS`. An IP address needs none.

`SEADEX_SCOUT_ALLOWED_HOSTS` takes host names separated by commas, such as `nas.lan,scout.example.com`. An entry that is not a host name is ignored with an `error` line naming the variable and the entry's position, never the entry itself, and the Credentials health component is Degraded with `host_setting_refused` until a restart with the variable fixed. A wrong entry can refuse a name but never admit one.

Behind a reverse proxy, list the proxy's address in `SEADEX_SCOUT_TRUSTED_PROXIES`. The access log then records the client's address from `X-Forwarded-For` instead of the proxy's, and only a listed proxy's `X-Forwarded-Proto: https` counts. Behind an HTTPS proxy that is not listed, every request reads as plain HTTP, so setup, sign-in, Settings and the API are refused. A forwarded address from a peer not in that list is ignored.

### HTTPS only

Setup, sign-in, Settings and the API work only at an HTTPS address. seadex-scout does not serve HTTPS itself yet, so put a reverse proxy on the same host in front of port `9118`, have it send `X-Forwarded-Proto: https`, and list its address in `SEADEX_SCOUT_TRUSTED_PROXIES`. Signing in directly at `http://<address>:9118` is not available: every sign-in, setup and API request over plain HTTP gets `403` with the code `auth_https_required`, and no session cookie. The indexer, `/healthz`, `/readyz` and `/metrics` keep answering over plain HTTP.

The indexer's links are Prowlarr proxy links for searches. For the AnimeBytes RSS feed, and for an AnimeBytes special search answered from the SeaDex catalogue, they are direct AnimeBytes links that embed your AnimeBytes passkey.

A Prowlarr proxy link contains your Prowlarr API key, because Prowlarr asks for the key when Sonarr or Radarr downloads the file. seadex-scout passes the link on as Prowlarr gives it. Anyone who has a feed key can therefore read your Prowlarr API key from a search result, and that key opens all of Prowlarr. Give a feed key only to Sonarr, Radarr, Prowlarr or another program you trust with that key. If a feed key leaks, revoke it in Settings, Indexer, make a new API key in Prowlarr, and save the new one in Settings, Indexer.

Treat the endpoint as sensitive and keep it on your local network. An internal reverse proxy in front of it is fine, and the per-tracker subdomains in the [setup guide](torznab-indexer.md#per-tracker-search-gating) exist for that. Do not put it on the public internet.

The indexer also holds two secrets of its own. A feed key opens the feed, and never the web UI or the API of seadex-scout. A key made in Settings, Indexer works until you revoke it there, and the store keeps only its hash. The AnimeBytes passkey goes only into the direct AnimeBytes links the feed serves to the arrs. The store keeps it sealed under the key file, and you replace it in Settings, Indexer with a new one from AnimeBytes. Neither appears in a log line, and an arr message that quotes the passkey shows it as `[redacted]`.

## The owner account

seadex-scout has one account, the owner's. There are no other users, no invitations and no recovery links. The owner signs in with a password, a passkey, or single sign-on (OIDC), in any combination set up on the Account page. Password sign-in is always on, so a single sign-on provider that is down never locks the owner out. Settings, Security refuses any save that would leave the owner with no sign-in method that still works, such as turning OIDC off when it is the only method linked.

### The second factor

A second factor is on by default: Require a second factor in Settings, Security covers every account. The first setup asks for an authenticator app before it creates the account, then shows a recovery code once; keep it somewhere apart from the password. Each password sign-in then asks for a code from the app, a passkey or the recovery code. While the switch is on, the account's last second factor cannot be removed.

Turning it off lets a password alone sign in, so do it only while seadex-scout is reachable from your own network and nowhere else. While it is off, Settings, Security shows a standing warning and the Credentials component is Degraded with `second_factor_off`. A sign-in from an address that is neither private nor loopback, as seadex-scout reads the client's address, makes it `second_factor_off_public` and names the account, until the switch is on again. Carrier-grade NAT and Tailscale addresses (`100.64.0.0/10`) count as outside.

Turning it back on is refused while the account holds no second factor, and with `409` `auth_last_method`, reason `owner_needs_break_glass`, while it holds a passkey but neither an authenticator app nor a recovery code, because a passkey alone could lock the owner out. Turning it on also needs the single sign-on multi-factor claim and its values set in Settings, Security, even while single sign-on is off: with no claim set, the save answers `422` on `oidc.multi_factor_claim`. The save that turns it on ends every session that signed in without a second factor. A passkey works only at the public URL's domain name, so it cannot sign you in at any other address, such as the server's IP address. There, the password with an authenticator code or the recovery code signs you in, over HTTPS ([HTTPS only](#https-only)).

While the switch is on, a single sign-on counts only when your provider's ID token says it asked for more than one factor: set the multi-factor claim and its values in Settings, Security ([Configuration](configuration.md) lists what Authelia, authentik and Keycloak send). A sign-in without that evidence is refused. While single sign-on is on, the switch is on and no claim is set, single sign-on is held off and Settings, Security says so.

### The first account and the setup token

Every first setup takes the setup token, whatever address it comes from: the container's own host, a device on your network or a client a reverse proxy forwards. No address lets a setup through without it, so no device or web page on your network can claim the instance before you do.

seadex-scout writes the token to `/config/run/setup-token`, readable only by its own user, and writes a new one every 24 hours while no account exists. The token never appears in a log line or an answer on port `9118`. While no account exists, an `info` line starting `no account exists yet` says so at start and at each new token, and names the command below and the file's path. Run `docker exec <container> seadex-scout admin setup-token` (below), or read `/config/run/setup-token`, and enter the token on the setup page to create the account. When `/config/run` is open to other users or owned by another one, neither the file nor the command works, and the `error` line names the folder fix ([Scheduling](configuration.md#scheduling) explains it). Once the account exists, the file is removed, and no token can create another account.

### Commands from inside the container

`seadex-scout admin <command>` talks to the running daemon over the socket `/config/run/admin.sock`. The socket and its directory are open only to seadex-scout's own user, so run it as that user, such as `docker exec <container> seadex-scout admin temporary-password`; another user is refused. Nothing is sent over the network.

- `temporary-password` prints a one-time password for the owner, once, on standard output, and says on standard error what it did and until when the password works. It reads nothing from the terminal. It ends every session and deletes the owner's API keys, unless you add `--keep-keys`. Sign in with it at the HTTPS address before it expires; the sign-in page then asks you to choose a new password, and you sign in with that new password. It works once.
- `setup-token` prints a new setup token while no account exists, writes it to `/config/run/setup-token`, and stops the previous one from working. Once the account exists, it exits with status `1`, saying setup is complete.

An API key is made in Settings, Account, not from the container, at the HTTPS address like every other sign-in step. Each API route belongs to one of five classes, `public`, `read`, `operate`, `admin` and `person` ([The HTTP API](api.md#the-classes)), and a key's scope, `read`, `operate` or `admin`, sets the classes it reaches. No key reaches a `person` route, which is the store backup, or makes a person-only change, one to the Security part or to an address a secret is sent to ([Person-only changes](api.md#person-only-changes)); only the owner's recently signed-in browser session does.

Each command that changes something writes one `admin command` log line naming the command, never the password or the token. While the store cannot be opened, every command answers so, names two commands that help and changes nothing. Those run with the container stopped, as [Backups](../README.md#backups) shows.

### Sessions

A browser session is the cookie `__Host-ssc_session`, with `Secure` and `HttpOnly`, set only over HTTPS. Settings, Security sets how long a session lasts while idle and in total: by default 1 hour idle and 24 hours in total, and at most 30 days for either. Set the idle limit over 1 hour only if one person signs in, on their own devices, with a second factor at every sign-in. seadex-scout refuses an idle limit over 1 hour while Require a second factor is off, and the save that turns the switch off lowers a longer idle limit to 1 hour. Each session keeps the limits in force when it signed in, so a raised limit reaches only the sessions signed in after the save, and no expired session comes back. A lowered limit applies to every session at once. The security log records each limit change and each switch change. A session signed in by single sign-on ends 24 hours after sign-in at the latest, whatever longer limit Settings, Security sets, because seadex-scout does not learn when your provider's own session ends. API keys never reach the sign-in and account routes under `/api/auth/`; only a browser session does.

### Single sign-on

OIDC needs the issuer, the client ID, a button label and, for a confidential client, the client secret in Settings, Security, and a public URL that is `https`. The label is the provider's name on the sign-in button, at most 64 characters; a label holding a control or invisible character is refused. Single sign-on works alongside the owner's password and passkeys, never in place of them. Keep your provider's own session at 24 hours or less too, so the sign-in after those 24 hours asks the provider for a fresh one.

Register `<public URL>/api/auth/oidc/callback` as the redirect URL at your provider; changing the public URL changes it. seadex-scout reads the provider's discovery document in the background. A configuration the OIDC library refuses outright, such as an over-long client ID, is shown on Settings, Security and not tried again until you change it. A provider that cannot be reached is retried every 30 seconds, with one `warn` line for the first failure and one `info` line when it recovers. Until it succeeds, single sign-on answers that it is unavailable, and the other sign-in methods keep working.

## Credentials on disk and in logs

seadex-scout sends the Prowlarr API key in a request header, never in a logged URL, and never writes it to the logs. Sonarr and Radarr keys are never logged either, only whether each is set. An error message written by Sonarr or Radarr can quote a URL with a tracker passkey in it, so no log line carries one: a failed call is logged by its class and status only. seadex-scout stores that message, and every other text an arr writes into a failure, a download's progress or end, or a rejection, with every URL cut to its host and every secret it has held since its start replaced by `[redacted]`, so neither the store nor a backup keeps a passkey or a key the arr quoted. The UI shows the text the same way. A secret you replace stays held until the next restart: after it, an arr message that quotes the old value outside a link is stored as written.

The indexer keeps its feed in the store. It stores the items without their download links, and rebuilds the AnimeBytes links from the current AnimeBytes passkey in Settings, Indexer when it serves them. This version no longer reads or writes `/config/feed.json`. Delete one an earlier version left, because it can hold passkey links.

## The key file

The key file at `SEADEX_SCOUT_KEY_PATH` (default `/config/keys/seadex-scout.key`) seals what the store keeps secret, so the store opens nothing without it. The first start makes the `keys` folder inside `/config` at mode 0700 and writes the key file in it at mode 0600, then logs its path. seadex-scout refuses a key file or folder another user could read or replace, and then sign-in stays unavailable.

A copy of `/config` carries the key with the values it seals, as an export carries them decrypted, so encrypt it with the same tools. The [backups](../README.md#backups) seadex-scout makes in `/config/backups` hold none of these values, only that each was set. They do hold your settings, with the addresses of your services, and the hash of each feed key. An older copy of the store needs the key that sealed it, so keep a protected copy of the key, apart from that store copy, after the first start and after every rotation. Losing every copy loses every stored secret, because the app never makes a new key for a store that holds sealed values. An export carries the secrets decrypted and needs no key file.

A start that finds no key file beside a store holding sealed values makes no new one. It logs an error naming the path, sign-in answers `503`, and the Torznab feed keeps serving. Put your copy back at the path and restart.

## Hardened compose setup

The image is distroless, with no shell, and runs as a non-root user. Add these lines to the service in `compose.yaml`. [Hardening a compose file](https://github.com/cplieger/docs/blob/main/docs/hardening.md) explains each setting.

```yaml
    read_only: true
    cap_drop: ["ALL"]
    security_opt: ["no-new-privileges:true"]
```

`/config` stays writable through its volume, and seadex-scout writes nowhere else, so it needs no `tmpfs`.
