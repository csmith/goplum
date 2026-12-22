# Prometheus plugin

The Prometheus plugin runs PromQL queries against a Prometheus-compatible API
(such as Prometheus itself or VictoriaMetrics), so services can be checked using
metrics that are already being collected.

The plugin must be configured with the URL of the API, and can optionally
authenticate, send extra headers, and use custom TLS settings:

```goplum
plugin prometheus {
  # URL is required
  url = "https://prometheus.example.com/"

  # Basic authentication
  auth {
    username = "goplum"
    password = "hunter2"
  }

  # Or a bearer token
  bearer_token = "abc123"

  # Or an OAuth2 client credentials grant
  oauth2 {
    client_id = "goplum"
    client_secret = "hunter2"
    token_url = "https://id.example.com/api/oidc/token"

    # Optional scopes to request
    scopes = ["metrics:read"]

    # Optional extra parameters for the token request, such as an RFC 8707
    # resource indicator
    params = ["resource=https://prometheus.example.com"]
  }

  # Additional headers, such as a tenant ID for Mimir or Cortex
  headers = ["X-Scope-OrgID: tenant-1"]

  tls {
    # CA certificate(s) to verify the server with, instead of the system's
    ca_file = "/etc/goplum/prometheus-ca.pem"

    # Client certificate and key, for mutual TLS
    cert_file = "/etc/goplum/client.pem"
    key_file = "/etc/goplum/client-key.pem"
  }
}
```

Only one of `auth`, `bearer_token` and `oauth2` may be specified. With
`oauth2`, Goplum fetches an access token from `token_url`, reuses it until it
expires, and sends it as a bearer token. If a token can't be fetched, checks
fail with the error. The `tls` settings don't apply to the token request.

Headers are given in
`"Name: Value"` format, and a header may be repeated to send multiple values.
`cert_file` and `key_file` must be specified together, and all TLS files must
be PEM-encoded.

## Checks

### prometheus.query

```goplum
check prometheus.query "example" {
  query = "up{job='example'}"
}
```

Runs an instant query, which should describe the healthy state of the service.
By default, the check passes if the query returns at least one series and
every value is non-zero. It fails if:

- the query returns no series, so a metric that has disappeared fails without
  needing `absent()`;
- any series has a value of zero (or `NaN`); or
- the query is invalid, or the API can't be reached.

This means a plain `up{job='example'}` works as expected: `up` remains present
with a value of zero when a scrape fails. Comparisons also work, as they filter
out series that don't match:

```goplum
check prometheus.query "backup ran" {
  query = "time() - backup_last_success_timestamp_seconds < 86400"
  interval = 10m
}
```

When a query matches several series, a series that vanishes won't be noticed
as long as others remain. To make sure all of them are present, count them:

```goplum
check prometheus.query "all hosts reporting" {
  query = "count(up{job='node'} == 1) == 3"
}
```

#### Thresholds

To check a value against limits, set `at_least`, `at_most` or both, and have
the query return the value itself:

```goplum
check prometheus.query "load" {
  query = "node_load15{instance='web1'} / count(node_cpu_seconds_total{instance='web1',mode='idle'})"
  at_most = 2
}
```

With either set, zero is an ordinary value. Each series must be within the
limits (inclusive), and failures report the value and the limit it broke. The
check still fails if the query returns no series, or any value is `NaN`.

#### Messages

A [custom message](../../README.md#custom-messages) can use `{value}`, `{at_least}`, `{at_most}`
and any label returned by the query:

```goplum
check prometheus.query "disk space" {
  query = "100 * node_filesystem_avail_bytes / node_filesystem_size_bytes"
  at_least = 15
  message = "{device} has {value}% free, minimum {at_least}%"
}
```

Numbers are rounded to two decimal places. If several series fail, the message is
repeated for each of the first five. Labels called `name`, `type`, `detail` or `value`
can't be used directly, but can be renamed in the query with `label_replace`.

#### Quoting

PromQL accepts single-quoted label values, so queries don't need to escape
Goplum's double quotes.
