# Security

This page covers how seadex-scout handles its credentials and how to run it with a hardened compose setup. The README's [Security](../README.md#security) section has the short version.

## What the indexer exposes

seadex-scout opens no network port until you configure the [indexer](torznab-indexer.md). The indexer then listens on port `9118`. It checks every request against `feed_api_key`, and a request without the matching `apikey` gets `401`.

After ten wrong keys from one address within 15 minutes, every feed request with a key from that address gets `429` until the oldest of them is 15 minutes old. The right key is refused too, so that an answer never tells a guesser which key is right. Requests without a key do not count. They share a limit of their own, get `429` above it, and also appear as `bad apikey` in the log. Several apps can count as one address: behind the same reverse proxy, in the same public IPv6 `/64` network, or where Docker forwards the connection. The `client_ip` in the log lines with `bad apikey` shows the address. After you correct a wrong key in Sonarr or Radarr, restart seadex-scout to end the wait at once.

Keep the long random key that the first start generates, or make one with `openssl rand -hex 16`. A short key of your own can be guessed.

Its links are Prowlarr proxy links for searches. For the AnimeBytes RSS feed, they are direct AnimeBytes links that embed your `ab_passkey`. Treat the endpoint as sensitive and keep it on your local network. An internal reverse proxy in front of it is fine, and the per-tracker subdomains in the [setup guide](torznab-indexer.md#per-tracker-search-gating) exist for that. Do not put it on the public internet.

## Credentials on disk and in logs

seadex-scout sends the Prowlarr API key in a request header, never in a logged URL, and never writes it to the logs. Sonarr and Radarr keys are never logged either, only whether each is set.

When a Prowlarr query fails, seadex-scout logs a reason such as `credentials rejected` or `unavailable`.

The indexer saves its feed between checks as `/config/feed.json`. Each write stores the items without their download links, and the indexer rebuilds the AnimeBytes links from your current `ab_passkey` when it serves them. The file is readable only by its owner, with mode `0600`. A `feed.json` written by an earlier version can still hold passkey links until the next feed write replaces it. A backup of `/config` carries the passkey when `config.yaml` holds it directly rather than through `${SEADEX_SCOUT_AB_PASSKEY}`.

## Hardened compose setup

The image is distroless, with no shell, and runs as a non-root user. Add these lines to the service in `compose.yaml`. [Hardening a compose file](https://github.com/cplieger/docs/blob/main/docs/hardening.md) explains each setting.

```yaml
    read_only: true
    cap_drop: ["ALL"]
    security_opt: ["no-new-privileges:true"]
    tmpfs: ["/tmp:size=1m,mode=1777,noexec,nosuid,nodev"]  # holds the health marker
```

The small `/tmp` holds the health marker, which the read-only file system would otherwise block. `/config` stays writable through its volume.
