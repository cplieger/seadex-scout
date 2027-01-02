# Security

This page covers how seadex-scout handles its credentials and how to run it with a hardened compose setup. The README's [Security](../README.md#security) section has the short version.

## What the ports expose

seadex-scout listens on three ports:

- Port `29300` serves the web UI and the API over HTTPS. The indexer answers here too.
- Port `29302` serves the [indexer](torznab-indexer.md) under `/nyaa` and `/ab` over plain HTTP, because many Sonarr and Radarr setups ask it that way. Only a machine of the home network gets an answer there. A page opened on `29302` leads to `29300`, and a request with an API key or a change is refused with `403` and the code `auth_https_required`.
- Port `29301`, unless `OPS_LISTEN_ADDR` moves it, serves `/healthz`, `/readyz` and `/metrics` and nothing else. They need no sign-in, so publish the port to your monitoring network only. `/healthz` answers `{"status":"ok"}`, or `503` with one fixed sentence for each of seadex-scout's own faults, which names no folder and no address. `/readyz` answers `503` while seadex-scout starts, stops or cannot open its store. [Monitoring](monitoring.md#metrics) lists the series of `/metrics`.

Every port answers only when the address names seadex-scout: an IP address, `localhost`, or a name that you have entered. Port `29301` has names of its own, those of your monitoring. A web page on another site cannot reach it through a name of its own. Any other name gets `403` with the code `host_not_allowed`, and `<error code="900">` from the indexer, because Sonarr, Radarr and Prowlarr read an error only on a `200` answer.

A change made in a browser has to come from seadex-scout's own page. One sent from another site gets `403` with the code `cross_origin_refused`. A script makes its changes with an API key. Every answer carries a strict Content Security Policy, and an API answer is never cached.

### HTTPS and the certificate

seadex-scout makes a certificate of its own at the first start and renews it by itself. It lies in `/data/tls`, which no other program should read. Its public half, for a proxy or a device that should trust it, is `/data/tls-public/bundle.pem`.

A browser does not know this certificate and warns once. To see that it is the right one, compare the fingerprint the browser shows with the line `certificate` of this command:

```sh
docker exec seadex-scout /seadex-scout admin fingerprint
```

The certificate is signed by a root of seadex-scout's own, whose fingerprint is the line `root`. A device that trusts `bundle.pem` never warns. The root lasts for years. In its last 90 days the status page and the alert `SeadexScoutNeedsYou` say so. `admin stage-root` then makes the next root and prints its fingerprint. `bundle.pem` holds both from then on. Once your devices trust the new one, `admin activate-root <fingerprint>` changes to it.

### A certificate of your own

If another program already keeps a certificate that your browsers trust, such as certbot, acme.sh or lego, mount its folder into the container and enter the two paths as [the names of seadex-scout](#the-names-of-seadex-scout) shows: the certificate with its chain, for certbot `fullchain.pem`, and its key, `privkey.pem`. seadex-scout shows it to whoever comes by a name that is in it, and its own certificate to everybody else. So the IP address always works. It looks at both files every minute and takes a renewed pair by itself.

When the files cannot be used any more, the last good one stays until it runs out. The alert `SeadexScoutNeedsYou` tells you with the code `tls_files_failing`, and with `tls_files_expiring` when nobody has renewed it in time. Then open seadex-scout by its IP address.

### Behind a reverse proxy

1. Open seadex-scout by its IP address and sign in. Enter the name you will open, such as `https://scout.example.com`, among [the other names](#the-names-of-seadex-scout), and the proxy's IP address as a trusted proxy. Both count from the save on. For a proxy on the same server, put both containers into one Docker network and enter that network, such as `172.18.0.0/16`. Through the published port such a proxy arrives with the address of the network's gateway, which never counts as part of a network.
2. Give the proxy the file `data/tls-public/bundle.pem`, so that it knows seadex-scout's certificate. It has to check the certificate for the name `seadex-scout.internal`, which is always in it.
3. Point the proxy at port `29300` over HTTPS. From another machine that is `https://<server>:29300`, as in the examples below. In one Docker network with seadex-scout it is `https://seadex-scout:29300`, the name of its container. Let the proxy pass the visitor's `Host`, `X-Forwarded-Proto` and `X-Forwarded-For`. Without `X-Forwarded-Proto`, seadex-scout answers `forwarded_proto_required`. What anybody else sends in these headers does not count.

In Caddy, which sets the two `X-Forwarded` headers by itself:

```caddyfile
scout.example.com {
	reverse_proxy https://192.0.2.10:29300 {
		header_up Host {hostport}
		transport http {
			tls_trust_pool file /etc/caddy/seadex-scout.pem
			tls_server_name seadex-scout.internal
		}
	}
}
```

In nginx:

```nginx
location / {
	proxy_pass https://192.0.2.10:29300;
	proxy_ssl_trusted_certificate /etc/nginx/seadex-scout.pem;
	proxy_ssl_verify on;
	proxy_ssl_server_name on;
	proxy_ssl_name seadex-scout.internal;
	proxy_set_header Host $http_host;
	proxy_set_header X-Forwarded-Proto $scheme;
	proxy_set_header X-Forwarded-For $remote_addr;
	proxy_buffering off;
}
```

A proxy that cannot check a certificate asks `http://<server>:29302` instead. Then what it sends to seadex-scout crosses your network unencrypted.

A network among the trusted proxies, such as `172.18.0.0/16`, trusts every machine in it. The gateway of the container's own network is left out of it, because every caller through a published port can seem to come from there.

### What the indexer hands out

The indexer's links are Prowlarr proxy links for searches. For the AnimeBytes RSS feed, and for an AnimeBytes special search answered from the SeaDex catalogue, they are direct AnimeBytes links that embed your AnimeBytes passkey.

A Prowlarr proxy link contains your Prowlarr API key, because Prowlarr asks for the key when Sonarr or Radarr downloads the file. seadex-scout passes the link on as Prowlarr gives it. Anyone who has a feed key can therefore read your Prowlarr API key from a search result, and that key opens all of Prowlarr. Give a feed key only to Sonarr, Radarr, Prowlarr or another program you trust with that key. If a feed key leaks, revoke it in Settings, Indexer, make a new API key in Prowlarr, and save the new one in Settings, Indexer.

Treat the endpoint as sensitive and keep it on your local network. An internal reverse proxy in front of it is fine, and the names per tracker in the [setup guide](torznab-indexer.md#per-tracker-search-gating) exist for that. Do not put it on the public internet.

The indexer also holds two secrets of its own. A feed key opens the feed, and never the web UI or the API of seadex-scout. The feed reads no browser cookie, and takes no API key. A key made in Settings, Indexer works until you revoke it there, and the store keeps only its hash. A backup that comes back without the feed keys of today, as on a new server, brings its own back revoked, because one of them can have been revoked since. The AnimeBytes passkey goes only into the direct AnimeBytes links the feed serves to the arrs. The store keeps it sealed under the key file, and you replace it in Settings, Indexer with a new one from AnimeBytes. Neither appears in a log line, and an arr message that quotes the passkey shows it as `[redacted]`.

### Wrong feed keys

After ten wrong keys from one address within 15 minutes, every feed request with a key from that address gets `429` until the oldest of them is 15 minutes old. The right key is refused too, so that an answer never tells a guesser which key is right. Requests without a key do not count. They share a limit of their own, get `429` above it, and also appear as `bad apikey` in the log.

Several apps can share one address: in the same public IPv6 `/64` network, where Docker forwards the connection, or behind a reverse proxy that you have not entered. The `client_ip` in the log lines with `bad apikey` shows the address. After you correct a wrong key in Sonarr or Radarr, restart seadex-scout to end the wait at once.

## Your account

seadex-scout has one account, that of its owner, with a mail address as the user name, such as `anna@example.com`. seadex-scout sends no mail today. You sign in with a password and a second factor: a code from an authenticator app, or the recovery code, which is shown once when the app is set up. Keep that code apart from the password. A passkey takes the place of both, once seadex-scout has [an address](#the-address-of-seadex-scout). Single sign-on is not part of this version.

### The first account

A new seadex-scout has no account, and whoever sets it up owns it. Somebody in your home network who opens the IP address, such as `https://192.0.2.10:29300`, sets it up at once. Everybody else is asked for a setup code: through a reverse proxy, by [a name](#the-address-of-seadex-scout), from outside, and on Docker setups that hide where a caller comes from, such as Docker Desktop. seadex-scout also asks for the code when it finds a backup in its folder or in one below `/backups`. The code proves that you run the server. This command prints one, which works for a day:

```sh
docker exec seadex-scout /seadex-scout admin setup-token
```

### The address of seadex-scout

The address is the name you open seadex-scout by, such as `https://scout.example.com`. Passkeys belong to it. A new seadex-scout answers to its IP address alone. Set up by that, it has no address, and works with a password and an authenticator app. To set it up by a name, such as through your reverse proxy, save the name on the server first, with the command below.

To change the address, seadex-scout first has to answer to the new name. Add it to [the other names](#the-names-of-seadex-scout). Then open seadex-scout by the new name and save it there as the address. Passkeys of the old address stop working, and the check before the save says how many. The old name still works until you remove it from the other names. If nothing but your proxy reaches seadex-scout, or you cannot open it by its name, save the address on the server:

```sh
docker exec seadex-scout /seadex-scout admin set-address https://scout.example.com
```

### The names of seadex-scout

Settings, Security has the ways into seadex-scout. Each counts from the save on, with no restart:

- **The other names** beside the address, up to 32, each as `https://` and the name, such as `https://seadex-scout` or `https://nas.lan`. Enter the name of the container when Sonarr, Radarr or Prowlarr calls the feed by it, such as `http://seadex-scout:29302/nyaa`.
- **The trusted proxies**: the IP address of your reverse proxy, such as `192.0.2.10`, or a network. Only what a trusted proxy says about its visitor counts. `0.0.0.0/0` and the like are refused.
- **The names for monitoring**: what a scraper or an uptime probe calls port `29301` by, such as `seadex-scout`. An IP address needs none.
- **The certificate and its key** of [another program](#a-certificate-of-your-own).

Only you save them, signed in a moment ago, and a key with the right `settings` reads them. A save that would shut out the page you are on is refused, and the answer says how to go about it. The web UI has no page for these settings yet, so [the API](api-reference.md#the-settings-of-the-sign-in) shows the calls.

The certificate names the address and the other names too. All of this lies beside your account. So after a start at which the accounts cannot be read, seadex-scout knows neither the names nor the proxies and answers by its IP address alone, the feed too. A Sonarr that calls the feed by a name gets an error until the accounts are back. They belong to this installation: a backup that comes back leaves them as they are.

### The second factor

Everybody needs a second factor until you turn that off in [the settings of the sign-in](api-reference.md#the-settings-of-the-sign-in). Only you can, right after you signed in, and never an API key. An authenticator app that is set up is asked for all the same. While the second factor is off, keep seadex-scout inside your home network.

### Sessions

A sign-in on a device you call trusted lasts 7 days without use, and 30 minutes on any other device. You can [change both times](api-reference.md#the-settings-of-the-sign-in). The session is the cookie `__Host-seadex_scout_session`, which a browser sends over HTTPS alone and no script can read. A restart ends no session.

### API keys

A program signs in with an API key, sent as `Authorization: Bearer <key>` over HTTPS. A key has the rights you tick for it and no others, so a script can do no more than it needs:

| Right | What it allows |
| --- | --- |
| `view` | See the library, what SeaDex recommends for it, the feed, how seadex-scout is doing, and how its backups stand, when one is made and how many stay. |
| `triage` | Start and stop checks, dismiss a finding, hide an entry, and correct which show or film an entry belongs to. |
| `settings` | Change how often seadex-scout checks, how long it keeps what it checked, what it leaves out, what it shows and what it logs, check its data, make backups, and choose their hour, their folder and that more of them stay. |
| `connections` | Set the addresses and API keys of Sonarr, Radarr and Prowlarr, and make the keys that open the feed. |
| `api_keys` | Make API keys with at most the same rights, and read the security log. |

A right that is taken away counts from the next request on. When you change your password, all your API keys end, because somebody who knew the old one could have made a key. A program that changes the password keeps them with `"keep_keys": true` in that call. Over plain HTTP every API key is refused, in the home network too. [The HTTP API](api-reference.md) has the rest.

### When you cannot sign in

Whoever runs the server can always let you back in. The commands talk to the running seadex-scout over a socket that only its own user can open, so nothing goes over the network.

| Command | Use it when |
| --- | --- |
| `docker exec seadex-scout /seadex-scout admin temporary-password <user>` | You lost your password. It prints one that works once within a day, and you then choose your own. It ends your sessions and deletes your API keys. `--keep-keys` keeps the keys. |
| `docker exec seadex-scout /seadex-scout admin temporary-password <user> --reset-second-factor` | You lost your authenticator app and the recovery code. It deletes both, and your passkeys. You then choose a new password and set up a new authenticator app. |
| `docker exec seadex-scout /seadex-scout admin new-key` | Every copy of the key file is lost. [When the key file is gone](#when-the-key-file-is-gone) has the steps. |
| `docker exec seadex-scout /seadex-scout admin set-address <https://name>` | seadex-scout has no address yet, or nobody can open it by the one it has. `none` takes the address away. |
| `docker exec seadex-scout /seadex-scout admin create-key --label <text> --right <right>` | A server without a browser needs an API key. |

`docker exec seadex-scout /seadex-scout admin help` lists every command. The secret alone goes to standard output and every other word to standard error. The exit code is `1` for a refusal and `2` for a command that does not exist. The log says that a command ran, never what it printed.

If `/data/sqlite-live/accounts.db` cannot be read, nobody can sign in and no API key works, but the checks and the feed go on. The container is unhealthy, and the log and the alert `SeadexScoutAccessFault` say so. Meanwhile seadex-scout deletes no finished check and no old backup, because the good accounts are then only in those. Once you can sign in again, also after a restart, it keeps every backup for one more day. Restore the newest `seadex-scout-accounts-` file as [Backups](../README.md#backups) shows. Add `--without-today=accounts` when the damaged file is still there. Your account comes back without a password, so set it up again with the code that `admin setup-token` prints. Without a backup, `docker compose run --rm seadex-scout store reset accounts` makes a new, empty file, and you set up a new account the same way.

If the store of the findings cannot be opened, you can still sign in, see the backups and bring one back over [the API](api-reference.md#the-backups). Everything that needs that store answers `503` with the command that helps.

## Credentials on disk and in logs

seadex-scout sends the Prowlarr API key in a request header, never in a logged URL, and never writes it to the logs. Sonarr and Radarr keys are never logged either, only whether each is set. An error message written by Sonarr, Radarr or Prowlarr can quote a URL with a tracker passkey in it, or what was searched for, so no log line carries one: a failed call is logged by its class and status only. seadex-scout stores that message, and every other text one of them writes into a failure, a download's progress or end, or a rejection, with every URL cut to its host and every secret it has held since its start replaced by `[redacted]`, so neither the store nor a backup keeps a passkey or a key the arr quoted. The UI shows the text the same way. A secret you replace stays held until the next restart: after it, an arr message that quotes the old value outside a link is stored as written.

The indexer keeps its feed in the store. It stores the items without their download links, and rebuilds the AnimeBytes links from the current AnimeBytes passkey in Settings, Indexer when it serves them. This version has no `feed.json`. The one that v2 left in its folder `/config` can hold passkey links, so delete it when you no longer need v2.

## The key file

The key file at `KEY_PATH` (default `/data/keys/seadex-scout.key`) seals the secrets in both files of `/data/sqlite-live`, so nothing secret in them opens without it. The first start makes the `keys` folder inside `/data` at mode 0700 and writes the key file in it at mode 0600, then logs its path. If others can read or change the key file, the store or the certificate's folder, seadex-scout goes on and logs one warning for each at the start. Many a NAS gives every file such rights, and who may open your folders is yours to decide.

The data folder itself may stay as `mkdir` makes it, open for others to look into. What is secret in it lies in folders that are closed to them, at mode 0700: the store in `sqlite-live`, the key file in `keys` and the certificate in `tls`.

A copy of `/data` carries the key with the values it seals, so encrypt it. The [backups](../README.md#backups) seadex-scout makes hold none of these values, only that each was set. They do hold your settings with the addresses of your services, the hash of each feed key, and your user name. An older copy of the store needs the key that sealed it, so keep a protected copy of the key, apart from that store copy, after the first start and after each `admin new-key`. Losing every copy loses every stored secret, because the app never makes a new key by itself for a store that holds sealed values.

### When the key file is gone

A start that finds no key file beside something sealed, in the store or in the accounts, makes no new one. When it finds the key file of another installation, one from before the last `admin new-key`, or one without a key in it, it leaves that file alone and does not use it. The container is unhealthy, the alert `SeadexScoutAccessFault` fires, and the log names the path and what helps. Most often that is to stop the container, put your copy back at that path and start it. When the file belongs to another user, such as a copy that root has made, give it back with `chown`. Until then:

- Browsers that are signed in, API keys and passkeys work as before. A code of your authenticator app answers `503` with `auth_second_factor_unavailable`, and your recovery code is refused too. Your password alone does not let you in while a second factor is asked for or an authenticator app is set up.
- No finished check and no old backup is deleted. Every backup stays for one more day after the right file is back.
- The checks do not ask Sonarr, Radarr or Prowlarr, because their API keys do not open. The Torznab feed keeps serving. No secret can be saved.
- seadex-scout deletes no finished check and no old backup, because you may be locked out.

If you have lost every copy, make a new key file:

1. If a key file lies at the path, of another installation or without a key in it, move it away. Leave one from before where it is: step 2 then goes on with it and makes no new one, and what was saved with it opens again.
2. Run `docker exec seadex-scout /seadex-scout admin new-key`. It says how many stored values no longer open, and with a key file from before it counts those that do open too.
3. Restart the container.
4. Sign in with your recovery code and set up a new authenticator app. With a passkey, sign in with it instead, remove the old authenticator app, then set up a new one. If you have neither, run `docker exec seadex-scout /seadex-scout admin temporary-password <user> --reset-second-factor --keep-keys`. Sign in with the password it prints, choose your own, and set up a new authenticator app. Without `--keep-keys` every API key of seadex-scout ends.
5. In Settings, type the API keys of Sonarr, Radarr and Prowlarr and the AnimeBytes passkey again.
6. Keep a copy of the new key file.

### When the key file goes away while seadex-scout runs

seadex-scout looks once a minute whether the key file is at its path and still holds the key it started with. When the file is gone, or another one lies there, the alert `SeadexScoutAccessFault` fires with the code `key_file_gone`. Everything goes on, because seadex-scout still has the key in memory. Only a restart loses it. So put your copy back at the path first, with the owner and the rights it had. Leave the container running until the alert is over, and do not update it before. If the alert stays although you have put a file back, the newest log line `store.key.gone` says what is wrong with it: another owner, or the key of another installation.

Until the file is back, seadex-scout does nothing that needs a restart or that a restart would lose:

- A backup cannot be brought back, and you cannot go back to an earlier state. The answer is `409` with `backup_key_file_gone`.
- A new API key of Sonarr, Radarr or Prowlarr, a new AnimeBytes passkey and a new authenticator app are refused with `409` and `secret_key_file_gone`. Every other setting can be saved.
- `admin new-key` refuses, because the key is not lost yet.
- No finished check and no old backup is deleted. Every backup stays for one more day after the file is back.

When the whole data folder goes away, the key file goes with it. `SeadexScoutStoreFault` with the code `store_gone` tells both then. Bring the folder back before you restart.

One case needs the restart: the folder that you mount was itself deleted on the server and made anew. The running container still sees the deleted folder, and nobody can put a file into that one, `docker cp` included. So the alert stays with the reason `missing` although your copy is in the new folder. Make sure that the copy is there, is the right one and has its owner, then restart.

If you have no copy, nothing is lost as long as seadex-scout runs. After a restart, [make a new key file](#when-the-key-file-is-gone) and type the keys again.

## Hardened compose setup

The image is distroless, with no shell, and runs as a non-root user. Add these lines to the service in `compose.yaml`. [Hardening a compose file](https://github.com/cplieger/docs/blob/main/docs/hardening.md) explains each setting.

```yaml
    read_only: true
    cap_drop: ["ALL"]
    security_opt: ["no-new-privileges:true"]
```

`/data` stays writable through its volume. seadex-scout writes nowhere else.
