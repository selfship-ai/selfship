# Updates

Selfship updates itself. The daemon checks GitHub for a new release once a day. When it finds one, it downloads it, checks it against the release's `checksums.txt`, runs the new binary once to confirm it starts, then replaces `selfship` and `selfship-bridge` and restarts. If the new version does not answer on its port within two starts, the daemon puts the previous binaries back and does not install that version again on its own.

## Settings

Change this in `~/.selfship/sship-oss/config.yml`, or under Settings → Service → Updates in the local UI:

```yaml
update:
  mode: auto      # auto installs updates; off only checks and tells you
  interval: 24h   # how often to check: 1h or 24h
```

With `mode: off`, `selfship status` and the settings page show when a release is available.

## Updating by hand

```bash
selfship update           # install the latest release and restart the daemon
selfship update --check   # only say whether one is available
```

`selfship update` works whatever `mode` says. If `selfship` was installed in a folder you cannot write, such as `/usr/local/bin` from an older installer, the first `selfship update` asks for sudo once. It moves the binary to `~/.selfship/sship-oss/bin` and leaves a link in its place, so later updates install themselves.

Running the install command again also upgrades. Builds from source never update themselves.
