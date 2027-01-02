# Changelog

## Unreleased

- Wildcards in `include` no longer match the main config file
- Fix includes being skipped if the config file's directory has wildcard
  characters in its name
- Config files that end part way through a block now give a clearer error
- Fix reminders arriving one check interval late when alerts are slow to send
- Reminders suppressed by a group's `alert_limit` now wait for the next reminder
  interval, instead of taking the next available slot
- Groups with an `alert_limit` but no `alert_window` are now rejected when loading
  the config, as the limit had no effect
- Setting `--runners` below 1 is now an error, instead of running no checks
- `plumctl results` now prints results in a more readable format
- `plumctl` now prints errors once, to stderr, and without its usage unless the
  arguments are wrong
- `snmp.int` checks with `at_least` above `at_most` are now rejected when loading
  the config
- Fix `smtp.send` alerts showing memory addresses for some check settings
- Unknown settings in nested blocks such as `auth` are now rejected when loading
  the config, as are durations given for numbers or text, and unquoted booleans
  given for text
- Fix `prometheus.query` checks failing for several minutes after a network change
- `exec.command` checks that time out now kill any processes the command started,
  and say that they timed out
- `network.portscan` checks now fail if the address can't be resolved, instead of
  passing
- Heartbeats can now report a failure, with an optional explanation, by adding
  `/fail` to the URL
- Warnings that a group has reached its `alert_limit` are no longer cut off long
  alerts, and are included in the body of emails
- `twilio.call` alerts now shorten long text, instead of failing to send
- Fix `smtp.send` alerts being rejected by some mail servers when they contain
  non-ASCII text or long lines, or when an address includes a name
- Alerts that fail to send no longer count towards a group's `alert_limit`
- Alerts sent over HTTP now only follow 307 and 308 redirects, and treat any
  other redirect as a failure to send
- Invalid URLs for `discord.message` and `slack.message` alerts are now rejected
  when loading the config
- Fix Discord, Slack and `http.webhook` URLs being logged when alerts fail to send
- `http.get` checks with `content` now fail if the response is over 10 MiB, and
  `http.healthcheck` checks if it's over 1 MiB
- The API now limits the number of connections and concurrent calls when OIDC is
  enabled
- Very long check details and text facts are now shortened, and invalid UTF-8 in
  them is replaced

## 1.7.0 - 2026-12-26

- Checks now report facts such as status codes, response times and metric values
  to webhooks and the API
- Add a `message` check setting to customise alert messages, which can include
  those facts and the check's settings
- Fix `prometheus.query` checks sometimes failing when the server closes an idle
  connection
- Setting `groups` in a group's `defaults` is now rejected when loading the config
- The API's `Results` stream now ends with an error if the client falls too far
  behind, instead of skipping results

## 1.6.0 - 2026-12-11

- The API's `Check` message now includes the check's settings, link and
  redacted parameters
- Update to Go 1.27.5 (GO-2026-7051, CVE-2026-97044)
- Update golang.org/x/net to 0.64.0 (GO-2026-7051, CVE-2026-97044)

## 1.5.0 - 2026-12-08

- Add optional OIDC access token authentication for the API, with the
  `--api-oidc-issuer` and `--api-oidc-audience` flags
- The API now picks up a renewed server certificate without a restart
- Add a `--validate` flag to check the config file and exit
- Add `at_least` and `at_most` thresholds to `prometheus.query` checks
- Fix `msteams.message` alerts not sending to current Teams webhooks, and
  remove its `theme` setting
- Docker images now list third-party licences in a single `/notices/CREDITS` file
- Fix data races that could briefly show wrong check state in the API and `plumdash`
- Executed checks and received heartbeats are now only logged at `debug` level

## 1.4.0 - 2026-11-12

- Add OAuth2 client credentials authentication to the Prometheus plugin
- Allow digits in config identifiers
- Update to Go 1.27.4

## 1.3.0 - 2026-11-08

### Major changes

- Add `plumdash`, a web dashboard showing the state of each check and its
  recent results
- Add a `link` check setting to send a runbook or dashboard URL with alerts
- Logs are now structured, with `--log.level` and `--log.format` flags;
  `--quiet` is deprecated in favour of `--log.level warn`
- Duration settings now require a unit (`interval = 30s`, not `interval = 30`)

### Other changes

- Add an `ms` duration unit
- Add a `network` setting to HTTP checks to force IPv4 or IPv6
- Include recent results in the API's `Check` message
- Cancel running checks on shutdown
- Shorten alerts to fit each service's message limit
- Various improvements to config file parsing and validation
- Various `plumctl` fixes

### Bug fixes

- Fix goplum crashing or delaying checks when API clients stream results
- Fix checks with several `alerts` also sending to alerts with similar names
- Fix group `defaults` leaking between checks and ignoring zero values
- Fix `alert_limit` counting alerts that were never sent
- Fix `http.healthcheck` passing on error responses or unknown statuses
- Fix resumed checks sometimes waiting up to a minute to run
- Fix saved state from the future stopping checks from running

## 1.2.0 - 2026-11-04 

### Added

- The config file can now `include` other files. Defaults may only
  be specified in the main config file, but everything else can be
  split up ([issue #8](https://github.com/csmith/goplum/issues/8))
- A new `prometheus` plugin provides a `prometheus.query` check
  that runs PromQL queries

### Changed

- Potentially sensitive fields from alert configurations and
  HTTP check URLs are no longer passed to alerts
- Config file errors now include the file and line
- Each plugin may only have a single configuration block;
  previously multiple were silently merged with undefined
  precedence
- A lot of configuration mistakes are now caught at startup
  and raise errors, instead of failing checks or silently
  being ignored
- Interrupted portscans are now treated as an indeterminate
  result not good.
- Alert when a check first settles as failing, instead of
  sending a "still failing" reminder

### Fixed

- Fix a crash at startup when an alert or check type has no plugin prefix
- Webhook and SMTP alerts now have a 20 second timeout instead of blocking
  checks indefinitely
- Fix `network.portscan` hanging when every port in the range is open
- Fix SNMP checks leaking a UDP socket on every execution
- Fix `snmp.string` panicking on every string value
- Fix `snmp.int` passing when an OID returns no value instead of a number
- Allow priority -2 in `pushover.message` alerts
- Fix HTTP checks leaking a connection when the status code is unexpected
- Fix garbled `plumctl` error messages
- Fix HTTP checks panicking when the URL cannot be parsed
- Fix check history only keeping 9 results, so a threshold of 10 was never
  reached

## 1.1.1 - 2026-10-20

### Fixed

- Require Go 1.27.3 and update the base image to dockerbase 1.20261020.1,
  for fixes to the eMudhra intermediate CA compromise
- Update gRPC to fix HTTP/2 vulnerabilities

## 1.1.0 - 2026-04-25

### Features

* The http.webhook alert method can now be configured to send arbitrary
  headers (e.g. auth tokens).
* The http.webhook alert method can now be configured with a secret;
  if specified it will send an X-Goplum-Signature header with a SHA256
  digest of the payload.

## 1.0.0 - 2026-02-26

### Breaking changes

* Removed support for runtime plugins. Plugins are now selected at compile
  time using build tags. The `plugins` option no longer exists. This should
  be a transparent change for users of the Docker image.
* Go package named changed from `github.com/csmith/goplum` to
  `chameth.com/goplum`.

### Features

* Add support for groups. These can provide default settings to checks,
  and rate limiting for alerts. Checks can be members of any number of groups,
  and alerts will be suppressed if any goes over the rate limit.
* Add support for reminders. If set, a failing check will repeatedly emit
  alerts with the given period.

### Other changes

* Various dependency updates
* Converted documentation to markdown

## 0.8.0 - 2025-06-13

### Changes

* Various dependency updates
* Dockerfile now uses `ghcr.io/greboid/dockerbase/nonroot` as a base

## 0.7.0 - 2023-06-01

### Features

* The number of runners used for concurrent checks is now configurable
  via a command-line option.

### Changes

* Update to Go 1.20
* Various dependency updates

## 0.6.0 - 2021-09-13

### Features

* Checks may now return "facts" as part of their results, for example server
  response times or HTTP codes. These are not handled by Goplum itself but are
  passed on to alerts and API clients.
  ([#34](https://github.com/csmith/goplum/issues/34))
  * All results will get a `check_time` fact by default, containing the time
    the check took to execute.
* Added `portscan` check to the `network` plugin, which fails if unpermitted
  ports are found to be open.

### Changes

* Checks can implement the `LongRunning` interface if they intentionally run
  over long periods of time. This allows them to extend the default timeout
  based on their own unique configuration.
* Arrays in goplum's config file can now contain types other than strings.
  See the [syntax guide](docs/syntax.md) for more details.
* Improved formatting of error messages when an unexpected token is found
  in the config file.
* Update to Go 1.17
* Official container images are how hosted on GitHub (`ghcr.io/csmith/goplum`)
  rather than DockerHub. Changed base images to those from
  [csmith/dockerfiles](https://github.com/csmith/dockerfiles).

## 0.5.0 - 2021-02-26

### Features

* Added `smtp` plugin to send alerts by e-mail
  ([#4](https://github.com/csmith/goplum/issues/4))
* Added `msteams` plugin for sending messages to
  Microsoft Teams.
* Added `discord` plugin to send alerts to Discord
  ([#16](https://github.com/csmith/goplum/issues/16))
* Added `snmp` plugin to check values from SNMP
  ([#26](https://github.com/csmith/goplum/issues/26))
* The `http.get` check now allows you to specify a range of
  acceptable status codes, which lets you check that a URL
  returns an error.

### Changes

* Docker images now include a `/notices` directory containing
  copyright information for all compiled code.
* The `Config` field in the `AlertDetails` struct passed to
  alerts is now correctly populated.
* The gRPC API and the `plumctl` client now require TLS 1.3
  or greater.
* Goplum is now compiled with Golang 1.16.
* Goplum is now stricter about validating its configuration
  on startup:
  * Checks can no longer have invalid alerts (i.e., an
    `alerts` property that doesn't match any configured alert).
    ([#36](https://github.com/csmith/goplum/issues/36))
  * Only one "defaults" block may exist in the configuration file.
    ([#37](https://github.com/csmith/goplum/issues/37))

## 0.4.0 - 2020-10-22

### Features

* Verbose logging can now be suppressed with the quiet flag
  ([#29](https://github.com/csmith/goplum/issues/29))
* GoPlum now exposes a gRPC API to allow for custom tooling
  and integration with other services.
  See the [API docs](docs/api.md) for further information.
  ([#30](https://github.com/csmith/goplum/issues/30))
* Checks can now be suspended and resumed (via the API), for
  e.g. planned maintenance
  ([#31](https://github.com/csmith/goplum/issues/31))
* Added `plumctl` command line tool that uses the API to
  interact with a GoPlum instance.
  See the [plumctl docs](docs/plumctl.md) for further
  information.
* The configuration file now supports plugin-specific
  config via `plugin <identifier> {}` blocks.
  ([#33](https://github.com/csmith/goplum/issues/33))
* Added a `heartbeat` plugin to enable monitoring or periodic/offline
  tasks such as cron jobs. See the
  [heartbeat documentation](plugins/heartbeat) for more information.
  ([#32](https://github.com/csmith/goplum/issues/32))

### Changes

* Small improvement to error messages for invalid config keys
* GoPlum now errors if checks or alerts have duplicate names
  (this was previously documented but not enforced)
* Plugins can now implement the Validator interface to check
  their own configuration in the same way as Alerts and Checks
* Checks can now implement the Stateful interface to backup
  and restore their internal state

## 0.3.0 - 2020-09-27

### Features

* The `http.get` check can now make sure content *isn't* present
  ([#28](https://github.com/csmith/goplum/issues/28))
* The `http.get` check now supports basic authentication
  ([#7](https://github.com/csmith/goplum/issues/7))
* Added a timeout setting for checks, and updated bundled plugins
  to respect it ([#10](https://github.com/csmith/goplum/issues/10))
* Check state is now persisted across restarts
  ([#14](https://github.com/csmith/goplum/issues/14))
* Added `twilio.call` alert for announcing alerts using TTS
  over a phone call.
* Added `http.healthcheck` check for monitoring healthcheck endpoints.
  ([#2](https://github.com/csmith/goplum/issues/2))

### Changes

* Added boolean support to configuration files
  * The following are now reserved keywords: `yes`, `no`, `true`, `false`, `on`, `off`
* Keywords in configuration files are now case-insensitive
* The "network" argument in `network.connect` is now actually optional,
  per its documentation.

## 0.2.0 - 2020-09-24

### Features

* Switched to a custom config format instead of JSON
* Added `exec.command` check ([#9](https://github.com/csmith/goplum/issues/9))
* Added `pushover.message` alert ([#23](https://github.com/csmith/goplum/issues/23))
* Added `network.connect` check ([#1](https://github.com/csmith/goplum/issues/1))
* The configuration path is now configurable via a flag or env var
  ([#13](https://github.com/csmith/goplum/issues/13))

### Changes

* Checks are now executed in parallel
* Fixed potential resource leak in several checks/alerts using HTTP requests
* Fixed timing issues if a check took a long time to execute
* Fixed issue with connection reuse when multiple http.get checks ran
  against the same host ([#21](https://github.com/csmith/goplum/issues/21))

## 0.1.0 - 2020-09-17

_Initial release._
