# Remote management

Every kiosk serves its own management panel, over HTTPS, and can open an SSH
server from it. There is no central server.

| | |
|---|---|
| Panel | `https://<kiosk address>:1166` |
| SSH | port `1165`, closed until opened from the panel |
| User name | `root` |
| Password | `116501` |

**Change the password.** It is the same on every kiosk and written here for
anyone to read, and it leads to a root shell. The panel says so for as long as
it is in use. The kiosk's address is in the top right corner of its server
list, with whether it came from DHCP or was set by hand.

## Who gets in

- Only addresses on the networks the kiosk itself is on. Others are added in
  the panel (*İzinli ek ağlar*) or with `sc-panel allow`. Everyone else is hung
  up on before a byte is exchanged.
- Five wrong passwords shut an address out for 15 minutes, from the panel and
  SSH alike.
- The password is kept as a SHA-512 crypt hash, on the data partition of an
  installed kiosk or on the USB stick a live one runs from. A kiosk booted from
  a CD keeps nothing and is back to the defaults at every start.
- The certificate is one the kiosk made itself, so a browser asks about it the
  first time. It is kept: a browser that asks again is talking to something
  else, or to a kiosk that was installed anew.
- A login lasts 12 hours at most, and 30 minutes without the page open.

## What the panel does

Status; sound output with a test sound for each, and whether something is in
the sockets; resolution; detecting displays, sound and the graphics card afresh; network; updates; restart and switching off, or
restarting the kiosk's own program alone; ending the session; SSH; the log; the user name, password and ports; and the screen,
to look at or to work with.

Two settings could leave the kiosk out of reach, and go back by themselves:

- **Network** — the settings before return unless the panel is opened under
  the new ones within 3 minutes.
- **Resolution** — the kiosk restarts at it, and goes back unless it is
  confirmed, in the panel or at the kiosk, within 2 minutes.

**Viewing the screen** puts a notice at the top of the kiosk's screen, over a
session too, for as long as it lasts. There is no way to view without it. One
person at a time can. A session that runs in the built-in client (no display
the engine can drive) cannot be viewed.

## SSH

Opened for a time in the panel, at most 8 hours, with the panel's user name and
password. It closes when the time is up and at every restart. Whoever logs in
is root in the kiosk's own system, which runs from memory: files changed there
are back at the next start, `/data` aside. `sc-panel` does
what the panel does, the screen aside:

```
sc-panel                       show the panel's account and ports
sc-panel password              set a new password
sc-panel user NAME             set the user name
sc-panel ports PANEL SSH       set the ports
sc-panel allow [NETWORK...]    set the networks let in besides the kiosk's own

sc-panel status                what the kiosk is doing, all of it, as JSON;
                               clock.wasBehind is how many seconds behind it started up
sc-panel log                   the last lines it logged
sc-panel reboot                restart the machine
sc-panel poweroff              switch it off; it cannot be switched on from here
sc-panel restart-kiosk         restart the kiosk's own program; SSH closes with it
sc-panel disconnect            end the remote desktop session
sc-panel sound                 list the outputs
sc-panel sound test [OUTPUT]   play the test sound
sc-panel sound set [OUTPUT]    use an output from now on, in a session too; none: automatic
sc-panel display [WxH]         restart at a resolution; none: the display's own
sc-panel display-keep          keep the resolution being tried
sc-panel detect                look again for displays, sound and other devices, and list them
sc-panel drivers               list the devices: driver, whether it works, and why not
sc-panel drivers -v            the same, with the kernel's last lines on each
sc-panel drivers restart DEV   restart one's driver, DEV as listed: "pci 0000:00:1f.3"
sc-panel driver                load the graphics card's driver when in safe graphics, which
                               ends the session; otherwise restart to detect the card afresh
sc-panel update                check for a new release
sc-panel update install        install it, and restart
sc-panel update file FILE      install simpleclient-update.tar, - for standard input
                               (--idle after either: restart once no one is in a session)
```

## A forgotten password

In the boot menu press `e`, add `sc.panelreset` to the line that starts with
`linux`, and boot with `Ctrl+X`: that boot is back to the user name, password
and ports above.

## The socket

The page talks to the kiosk over a WebSocket at `/ws`: JSON text messages with
a `type`. The kiosk sends `hello`, `state` whenever it changes, `result` for
each command, `log`, `view` and `pointer`; the page sends `cmd`
(`id`, `name`, `args`; see `internal/ui/remote.go`) and `input`. A screen frame
is binary: byte 0 is `1`, then width and height as 16-bit big-endian numbers,
then a JPEG, four a second at most and only when something changed.
