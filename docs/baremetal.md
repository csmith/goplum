# Installing Goplum without Docker

## Compiling

You must have [Go](https://golang.org/) installed, at the version given in
`go.mod` or newer.

```shell
go build -o goplum ./cmd/goplum
```

This will produce a `goplum` binary with all plugins included. You can disable
individual plugins with build tags, e.g. to exclude the Discord and Slack plugins:

```shell
go build -tags "nodiscord,noslack" -o goplum ./cmd/goplum
```

## Paths

By default, Goplum will look for a config file named `goplum.conf` in its working directory.
It will also try to persist data to `/tmp/goplum.tomb` when stopping, and read the same file
when it starts up. These are good defaults for Docker and for local development, but probably
aren't good for a system-wide install.

These can be configured using either flags or environment variables. See
[the flags documentation](flags.md) for more information.

```shell
# Flags
goplum --config /path/to/goplum.conf --tombstone /var/run/goplum.tomb

# Environment
CONFIG=/path/to/goplum.conf TOMBSTONE=/var/run/goplum.tomb goplum
```

## Execution

The goplum binary does not fork, and does not require any special privileges, so it should
be easy enough to integrate with most init systems.

For example, with systemd:

```systemd
[Unit]
Description=Goplum
After=network.target

[Service]
Type=simple
Restart=always
User=goplum
Group=goplum
WorkingDirectory=/etc
ExecStart=/usr/bin/goplum --config /etc/goplum.conf --tombstone /var/run/goplum.tomb

[Install]
WantedBy=multi-user.target
```

This assumes that:

 * The `goplum` binary is in `/usr/bin/goplum`
 * The config file is at `/etc/goplum.conf`
 * The tombstone will be created at `/var/run/goplum.tomb`
 * You have created a `goplum` user and group.
 * The `goplum` user can read and write to `/var/run/goplum.tomb`

To use the [API](api.md), put its certificates at `/etc/ca.crt`, `/etc/goplum.crt` and
`/etc/goplum.key`, readable by the `goplum` user. Goplum looks for them in its working
directory by default, so don't set `WorkingDirectory` to somewhere other users can write
to, such as `/tmp`. To keep them elsewhere, set the [`--ca-cert`, `--cert` and `--key`
flags](flags.md#ca-cert-cert-and-key).
