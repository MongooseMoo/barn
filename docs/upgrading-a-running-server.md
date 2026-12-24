# Upgrading a running server

Start the new Barn exactly like the running one, while that one runs:

```bash
barn serve --db game.db --listen tcp://:7777
```

It finds the running server by the database, the interface and the port of the first
listener. The running server saves the world, the new one loads that save, and then the
listeners and the connections move to it. Players stay connected and what they type
meanwhile waits. The world stands still while the new server loads the database.

If the new server cannot load the world, or cannot restore every task, it exits with an
error and the running one carries on.

The world does not notice an upgrade: `#0:server_started`, `#0:shutdown_started` and start
scripts do not run, and nobody is disconnected. Suspended and forked tasks carry on, and a
task in `read()` still waits for its line.

## What does not survive

These connections close, and the world gets `#0:user_disconnected` for them:

- TLS clients that offer no AES-GCM or ChaCha20-Poly1305 cipher
- TLS connections that the server itself opened

A client that is still in its TLS or WebSocket handshake after two seconds has to connect again.

A restart ends these, and so does an upgrade:

- tasks in `read_http()`, `exec()` and `curl()`
- open file and SQLite handles

A server whose first listener has port 0 cannot be upgraded. Neither can one whose database
has a path too long for the name of a Unix socket, about 60 characters. The log says so when
the server starts.

## systemd

The unit must let the server name its successor (`NotifyAccess=main`, which `Type=notify`
implies). Without that Barn refuses the upgrade, because systemd would stop the new server.

```ini
[Service]
Type=notify
User=moo
WorkingDirectory=/srv/moo
ExecStart=/usr/local/bin/barn serve --db game.db --listen tcp://:7777
ExecReload=/usr/local/bin/barn serve --db game.db --listen tcp://:7777
```

Replace the program and run `systemctl reload`. It fails if the upgrade does. `systemctl
restart` stops the old server first, so it drops everybody.

The running server starts the new one, so that it belongs to the service and has the
service's user and environment. New `Environment=` lines take effect at the next restart.

## The meeting place

While a server runs, there is a directory `<database>.running.<interface>-<port>` beside
the database, which only its user can enter. Whoever can enter it can take over the server
with all its TLS connections.
