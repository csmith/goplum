# Network plugin

The network plugin provides checks for low-level network services.

## Checks

### network.connect

```goplum
check network.connect "example" {
  address = "hostname:1234"
  network = "tcp6"
}
```

Attempts to open a network connection to the given address. Addresses must be in
the form "host:port", "host%zone:port", "\[host\]:port" or "\[host%zone\]:port".

By default, connection attempts will be made over TCP (IPv6 or IPv4 using Fast Fallback).
If the `network` parameter is included then connection attempts will be limited to that
network. Valid options are: "tcp", "tcp4", "tcp6".

### network.portscan

```goplum
check network.portscan "example" {
  address = "hostname"
  network = "tcp6"

  start = 1
  end = 1024
  allow = [80, 443]

  concurrent_connections = 100
  connection_timeout = 3s
}
```

Performs a scan of all ports from `start` to `end` inclusive on the given
address. Fails if any ports are open except those in the `allow` parameter.

If the target does not respond, connection attempts will be terminated after
the `connection_timeout` elapses and the port treated as closed. The check
fails if the address can't be resolved.

To improve speed, the check runs many connection attempts in parallel. This
can be controlled with the `concurrent_connections` parameter.

The check's `timeout` setting is ignored, as scans can take a long time if the
target doesn't respond: up to `connection_timeout` for every batch of
`concurrent_connections` ports. A scan also occupies one of Goplum's
[runners](../../docs/flags.md#runners) until it finishes. Scan a smaller range
of ports, or change those two settings, to make it quicker.

By default, connection attempts will be made over TCP (IPv6 or IPv4 using Fast Fallback).
If the `network` parameter is included then connection attempts will be limited to that
network. Valid options are: "tcp", "tcp4", "tcp6".
