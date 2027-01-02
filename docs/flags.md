# Flags

The following flags are available to customise Goplum's behaviour. They can be
either passed on the command-line, or set as environment variables.

## api-port

```shell
# Command line
goplum --api-port 1234

# Environment variable
API_PORT=1234 goplum
```

Sets the port that GoPlum will listen on for API clients.

For more information on the GoPlum API see the [API documentation](api.md).

Default: `7586`.

## api-oidc-issuer and api-oidc-audience

```shell
# Command line
goplum --api-oidc-issuer https://auth.example.com \
  --api-oidc-audience goplum

# Environment variable
API_OIDC_ISSUER=https://auth.example.com \
API_OIDC_AUDIENCE=goplum goplum
```

Lets API clients authenticate with an OIDC access token from the given issuer,
issued for the given audience, instead of a client certificate. Both must be
set to enable this; if only one is, the API isn't enabled.

When these are set, the `ca-cert` file is optional: if it exists, clients may
use either a certificate or a token.

For more information see the [API documentation](api.md#oidc-authentication).

Default: none (OIDC is disabled).

## ca-cert, cert and key

```shell
# Command line
goplum --ca-cert /etc/ssl/authority.crt \
  --cert /home/goplum/server.crt \
  --key /home/goplum/server.key

# Environment variable
CA_CERT=/etc/ssl/authority.crt \
CERT=/home/goplum/server.crt \
KEY=/home/goplum/server.key goplum
```

Sets the path for the certificate authority's public certificate, GoPlum's public
certificate, and GoPlum's private key, for use with the GoPlum API.

For information on how to generate these see the [API documentation](api.md).

Defaults: `ca.crt`, `goplum.crt` and `goplum.key`, respectively.

Note: if any of the three files are not found, GoPlum's API will not be enabled.
When [OIDC authentication](#api-oidc-issuer-and-api-oidc-audience) is enabled,
the CA certificate isn't required.

## config

```shell
# Command line
goplum -config /etc/goplum.conf

# Environment variable
CONFIG=/etc/goplum.conf goplum
```

Sets the path to Goplum's configuration file.

If the path is relative it is interpreted with respect to Goplum's working directory.

Default: `goplum.conf`.

## log.level and log.format

```shell
# Command line
goplum --log.level debug --log.format json

# Environment variable
LOG_LEVEL=debug LOG_FORMAT=json goplum
```

Sets the lowest level of logs to output (`debug`, `info`, `warn` or `error`),
and whether logs are written as `text` or `json`. Routine activity, such as
each check being executed, is only logged at `debug`.

Defaults: `info` and `text`, respectively.

## quiet

```shell
# Command line
goplum -quiet

# Environment variable
QUIET=true goplum
```

Deprecated: use `--log.level warn` instead. This flag will be removed in a
future release.

Sets the default log level to `warn`, hiding logs from normal operations such
as alerts being raised. An explicit `--log.level` takes precedence.

Default: `false`

## runners

```shell
# Command line
goplum -runners 10

# Environment variable
RUNNERS=10 goplum
```

Configures the number of runners that will be used to execute checks
concurrently. Running multiple checks at once increases throughput,
but checks running in parallel can interfere with one another. On
the other hand, not allowing any parallelism will cause long-running
checks (e.g. those failing due to a timeout) to block other checks.
There must be at least one.

Default: `4`

## tombstone

```shell
# Command line
goplum -tombstone /var/run/goplum.tomb

# Environment variable
TOMBSTONE=/var/run/goplum.tomb goplum
```

The path to save and load Goplum's "tombstone" data. This is data saved when Goplum is
shutting down, and reloaded if it starts up again within a short period of time.

Goplum can operate without a tombstone file, and will run even if it can't read or
write to the specified file, but the status of checks will be lost when it is restarted.

Default: `/tmp/goplum.tomb`

## validate

```shell
# Command line
goplum --validate

# Environment variable
VALIDATE=true goplum
```

Loads the config file, including any included files and plugin settings,
then exits. Goplum exits with status 0 if the config is valid, or prints the
error and exits with status 1 if it isn't. No checks are run, the tombstone
isn't read or written, and nothing listens for connections.

Default: `false`
