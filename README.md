<p align="center">
  <img src=".github/assets/budgie.png" width="128" alt="Şükrü, the Budgie budgie">
</p>

<h1 align="center">Budgie</h1>

<p align="center">
  Open-source, self-hosted team chat in a single binary.<br>
  Encrypted DMs, voice calls, screen sharing and webhooks.
</p>

<p align="center">
  <a href="https://github.com/BudgieChat/BudgieChat/actions/workflows/ci.yml"><img src="https://github.com/BudgieChat/BudgieChat/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/BudgieChat/BudgieChat/actions/workflows/ci.yml"><img src="https://img.shields.io/endpoint?url=https%3A%2F%2Fraw.githubusercontent.com%2FBudgieChat%2FBudgieChat%2Fbadges%2Fcoverage.json" alt="Coverage"></a>
  <a href="https://github.com/BudgieChat/BudgieChat/releases"><img src="https://img.shields.io/github/v/release/BudgieChat/BudgieChat?sort=semver" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-AGPL--3.0-blue" alt="License: AGPL-3.0"></a>
</p>

<p align="center">
  <img src=".github/assets/demo.gif" width="800" alt="Budgie demo: group chat, encrypted DMs and a call with screen sharing">
</p>

Budgie is a self-hosted team chat server written in Go. It uses SQLite for storage and embeds the web client and media server in the same binary.

No separate database, no message queue, no container, and no extra server for voice calls. No surprise installs.

Even an old Raspberry Pi 3 is enough to get started.

## Features

- **Channels, threads and DMs**: public and private channels, threads with their own unread state, group DMs, reactions, reminders and full-text search.
- **End-to-end encrypted DMs**: direct messages are sealed on the device with X-Wing (ML-KEM-768 + X25519) and signed with Ed25519. The server stores only ciphertext and cannot read them. Your private keys are locked with a key derived from your password (Argon2id). You can restore them on a new device using a recovery code.
- **Native apps**: iOS and macOS in Swift, Android in Kotlin. No Electron. We care about how much memory and CPU a chat app uses.
- **Voice calls and screen sharing**: a small SFU inside the binary carries 1:1 and group calls of up to 25 people.
- **Slack-compatible webhooks**: incoming webhooks accept Slack-compatible payloads, so integrations built for Slack keep working. GitHub, GitLab and Sentry can post to a channel directly, and Standard Webhooks signatures are checked.
- **Mentions**: `@nick` for individual users, `@channel` for everyone in the channel and `@here` for online members.
- **Do not disturb**: each user can pause notifications for a few hours or until they turn them back on. Urgent DMs bypass this setting.
- **File storage**: local disk or S3-compatible storage, with per-workspace quotas.
- **Push notifications**: Budgie Cloud relays push notifications to the official apps. Push notifications contain no message text.
- **HTTPS built in**: Budgie automatically obtains and renews Let's Encrypt certificates for your domain. You can also run Budgie behind Caddy, nginx or a Cloudflare Tunnel.
- **Signed upgrades**: `budgie upgrade` installs a new release only when its checksums carry both an Ed25519 and an ML-DSA-65 signature from the Budgie release key.

## Install

On Linux with systemd (amd64, arm64 and 32-bit Raspberry Pi):

```sh
curl -fsSL https://github.com/BudgieChat/BudgieChat/releases/latest/download/install.sh | sh
```

The script asks how people will reach Budgie (through your own HTTPS proxy, with Budgie's own certificate, or only on your network), checks the binary against `SHA256SUMS`, runs it as a `budgie` service and helps you create the workspace and the first admin.

Configuration is stored in `/etc/budgie.env`. Data is stored in `/var/lib/budgie` by default.

To update, run the installer again or use `sudo budgie upgrade`. Both preserve your settings.

## Development

You need Go 1.27 and Node 22.

```sh
make web     # builds the web client into the binary; without it the server shows a placeholder page
make dev     # the server on :8080
make test    # Go tests with the race detector, and the 90% coverage floor
```

From the [`web/`](web) directory, run `npm ci && npm test` to test the web client and `npm run check` to run the type and lint checks.

## FAQ

<details>
<summary><b>Why Budgie?</b></summary>
<br>

Team chat is not rocket science.

Whether you're a team of 5 or 500, you should be able to run your own chat server and keep control of your data.

A chat app shouldn't drain your battery or take up half your RAM. And it shouldn't cost you $8–10 per user every month.

A hosted version is planned for teams that would rather not run a server. It will have the same end-to-end encryption and all Pro features at roughly a quarter to a third of the price of other team chat services.
</details>

<details>
<summary><b>How fast is it on small hardware?</b></summary>
<br>

We ran Budgie on a Raspberry Pi 3 Model B (1 GB RAM, SD card) for 7 hours with 34 bots simulating regular users. The bots sent messages, replied, reacted, edited messages, uploaded files, searched and reconnected while we continuously generated background traffic.

- 118,516 requests, no server errors, no restarts, no warnings in the log.
- Memory stayed between 48 and 64 MB for the whole run.
- CPU load stayed under 1.5, and the Pi never throttled.
- 99% of all requests finished in under 271 ms.

| Operation | Median | p95 |
|---|---|---|
| Send a message | 45 ms | 126 ms |
| Message reaches the other clients | 59 ms | 145 ms |
| Search | 23 ms | 95 ms |
| Load channel history | 26 ms | 99 ms |
| Catch up after reconnecting | 130 ms | 184 ms |
| Upload a file | 122 ms | 278 ms |

On a Mac with 100 connected users, the server used 32 MB of RAM while idle and 37 MB at 5 messages per second.
</details>

<details>
<summary><b>Does it slow down when the database gets big?</b></summary>
<br>

We populated a workspace with 10 million messages (150 people, 511 channels) and ran Budgie's own queries against it on a Mac (M4 Pro, October 2026). It was still fast, with a small memory footprint.

| | Result |
|---|---|
| Database size, search index included | 1.95 GB |
| Send a message at ~30 messages a second (median / p99) | 1.0 ms / 10.8 ms |
| Load channel history (median) | 0.6 ms |
| Slowest search (ten common words) | 39 ms |
| 150 concurrent writers | 334 messages a second |
| Full backup with `VACUUM INTO` | 6.6 s |
| Test process memory usage (peak / stress test) | 50 MB / 62 MB |

A team of 50 people sending 100 messages each per working day would take about 8 years to reach 10 million messages 🙂
</details>

<details>
<summary><b>Which messages are end-to-end encrypted?</b></summary>
<br>

Direct messages, including group DMs. Channel messages are stored in plaintext on your server to support full-text search and webhooks.
</details>

<details>
<summary><b>Does Budgie collect telemetry?</b></summary>
<br>

**No.**
</details>

<details>
<summary><b>Do I need Budgie Cloud?</b></summary>
<br>

Only for push notifications on the official iOS and Android apps. The macOS app shows notifications while it is running. Everything else runs on your own server.

The official apps use Budgie's APNs and FCM credentials, so push notifications go through Budgie Cloud. Your server sends no message text to Budgie Cloud, Apple or Google as part of a push notification. The installer sets `PUSH_MODE=relay` by default.

You can also build and publish the apps under your own developer accounts and use `PUSH_MODE=direct` with your own credentials. You'll be responsible for app updates and store reviews.

Running the relay costs us money, but the first few thousand notifications every month are free.
</details>

<details>
<summary><b>How do I back up my server?</b></summary>
<br>

By default, Budgie stores its database and uploaded files in `/var/lib/budgie`. You can back up the database while Budgie is running with the following command.

```sh
sqlite3 /var/lib/budgie/budgie.db ".backup /path/to/budgie-backup.db"
```

Back up `/etc/budgie.env` and your uploaded files separately. If you use S3 for uploads, back up your bucket.

Budgie also creates a database backup in the data folder's `backups/` directory before applying migrations during an upgrade.
</details>

<details>
<summary><b>Is there a Docker image or a Windows app?</b></summary>
<br>

A Docker image is coming soon. The Windows app is planned for the first half of 2027.

Server releases are Linux binaries for amd64, arm64 and 32-bit Raspberry Pi.
</details>

## Security

**Please do not open a public issue for a vulnerability.** Email it to [hey@budgiechat.com](mailto:hey@budgiechat.com) instead.

## Contributing

Budgie does not accept outside pull requests yet. We'll start accepting pull requests after 1.0.0 and publish the contribution guidelines here.

Bug reports and ideas are welcome as [issues](https://github.com/BudgieChat/BudgieChat/issues).

## License

See [LICENSE](LICENSE) file.

The license does not cover the Budgie name or logo. Forks must use a different name and logo.
