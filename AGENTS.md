# For AI agents

SimpleClient is a bootable RDP kiosk: a Go program on the Linux framebuffer
(`cmd/`, `internal/`), a FreeRDP session engine in C (`engine/`), and an image
built in Docker (`build/`). People read [README.md](README.md) first; so should
you.

## Managing a running kiosk

Addresses, defaults and every `sc-panel` command are in
[README.md](README.md#remote-management), the details in
[docs/MANAGEMENT.md](docs/MANAGEMENT.md). In short: panel
`https://<address>:1166`, SSH port `1165`, user `root`, password `116501` unless
it was changed. SSH is closed until someone opens it in the panel.

- `sc-panel status` prints everything about the kiosk as JSON. Look at
  `session` before anything that restarts: someone may be working.
- These end that person's session: `reboot`, `poweroff`, `restart-kiosk`,
  `disconnect`, `display`, `driver`, `update install`. After `poweroff` the
  machine has to be switched on by hand.
- `display` reverts after 2 minutes unless `display-keep` follows; it restarts
  the kiosk, which closes SSH, so keep the resolution from the panel.
- No sound: `sc-panel sound` lists outputs and sockets, `sc-panel sound test
  <output>` plays on one, `sc-panel sound set <output>` uses it from now on,
  without ending the session.
- 1024x768 on a larger display: `sc-panel detect` shows whether the display has
  an EDID and which driver the graphics card runs; `sc-panel driver` restarts
  to detect the card afresh.
- Something does not work: `sc-panel drivers` lists every device, its driver, and
  why one has none, with the kernel's messages; `sc-panel drivers restart <device>`
  restarts one. Restarting the network card's cuts your own connection.
- To update kiosks: `server/kiosk-push.sh simpleclient-update.tar <address>...`,
  with the password in `SC_PASSWORD`. It waits for sessions to end unless given
  `--now`.
- Five wrong passwords shut the address out for 15 minutes: do not guess.
- `sc-panel password` reads the new password twice from standard input.

## Working on the code

- `make -f build/Makefile test` and `vet`; [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md)
  has the loop, the screenshots and booting an image in QEMU.
- Text the kiosk shows goes in `internal/i18n`, in English and Turkish both.
- `vendor/` is patched (`build/vendor-patch.sh`): do not run `go mod vendor`.
- The kiosk's screen never mentions the panel or SSH. The notice shown while
  the screen is viewed is not to be made optional.
- A release is a `v*` tag; kiosks install it only when told to.
