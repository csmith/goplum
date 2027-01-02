# API

GoPlum features an API for extending its functionality in various ways.
The API uses [gRPC](https://grpc.io/). Clients authenticate with mutual TLS by
default, or optionally with an [OIDC access token](#oidc-authentication).

## Certificate management

GoPlum's API requires mutual TLS authentication: that is, clients and servers
both present certificates and verify that the peer certificates are issued by
a trusted CA.

> **Warning:** You should not use certificates issued by a public Certificate Authority
> such as Let's Encrypt, as this would allow anyone else with a
> Let's-Encrypt-issued certificate to use the API.

This guide will assume that you will create a new CA exclusively for
use with GoPlum's API. The quickest way to accomplish this is by using
[certstrap](https://github.com/square/certstrap).

First, create a new certificate authority. You should supply a strong
passphrase to protect the CA's private key.

```shell
$ certstrap init --common-name "ca"
Enter passphrase (empty for no passphrase): *********
Enter same passphrase again: *********
Created out/ca.key (encrypted by passphrase)
Created out/ca.crt
Created out/ca.crl
```

Now create and sign a certificate request for the GoPlum server. We won't
use a passphrase as we need to supply the private key to GoPlum (and passing
a passphrase into software tends to lead to the passphrase sitting in a config
file next to the key it's protecting, which is pointless).

```shell
$ certstrap request-cert --passphrase "" --common-name "goplum" --domain "goplum.example.com" --ip "192.168.1.1"
Created out/goplum.key
Created out/goplum.csr

$ certstrap sign "goplum" --CA "ca"
Enter passphrase for CA key (empty for no passphrase): *********
Created out/goplum.crt from out/goplum.csr signed by out/ca.key
```

The common name can be set to any name you like but you must supply the domain or IP
address that GoPlum will be accessed on. You can add as many domains or IPs as required.

For each client that needs to connect to the API you also need to create a signing
request and sign it:

```shell
$ certstrap request-cert --common-name "Client1"
Created out/Client1.key
Created out/Client1.csr

$ certstrap sign "Client1" --CA "ca"
Created out/Client1.crt from out/Client1.csr signed by out/ca.key
```

Note that clients do not need to specify IP addresses or domains.

> **Tip:** You should keep all `.key` files, and in particular the certificate authority's
> key file (`out/CertAuth.key` in the example above), private. You should consider
> adding a passphrase to the certificate authority's private key using
> certstrap's `--passphrase` flag.

## Configuration

In order to run the API server, GoPlum must be provided with:

* The CA's public certificate (`out/ca.crt`)
* Its own public certificate (`out/goplum.crt`)
* The corresponding private key (`out/goplum.key`)

By default, GoPlum will look for files named `ca.crt`, `goplum.crt` and `goplum.key`
in its working directory. You can change these by providing the appropriate paths
as a flag or environment variable - see the [flags documentation](flags.md) for
more information.

If any of the files are missing or invalid, GoPlum will not enable its API and will
report the error in its log file.

Clients will also require the CA certificate, and their own certificate and private
key.

## OIDC authentication

As an alternative to client certificates, the API can accept OAuth2 access
tokens issued by an OIDC provider. This suits clients that can't easily hold a
client certificate, and avoids running a certificate authority.

To enable it, give GoPlum the provider's issuer URL and the audience that tokens
must be issued for, using the `api-oidc-issuer` and `api-oidc-audience`
[flags](flags.md#api-oidc-issuer-and-api-oidc-audience). Both must be set: if
only one is, GoPlum won't enable its API and will report the error in its log.

Clients send the token as gRPC call metadata, in the form
`authorization: Bearer <token>`, on every call. GoPlum fetches the issuer's
discovery document and published keys, and checks each token's signature,
issuer, audience and expiry. Tokens must be [RFC 9068](https://www.rfc-editor.org/rfc/rfc9068)
JWT access tokens, with the `at+jwt` type: ID tokens and opaque tokens aren't
accepted. Any valid token for the audience may make any call.

Calls with a missing or invalid token fail with the `UNAUTHENTICATED` status.
If GoPlum can't reach the issuer to fetch its discovery document or keys, calls
fail with the `UNAVAILABLE` status instead, and may be retried.

The API still uses TLS, but only GoPlum's own certificate and key are needed.
Clients don't present certificates, so the server certificate can come from a
public CA such as Let's Encrypt. GoPlum loads the certificate and key again
when either file changes, so renewals don't need a restart.

If the CA certificate also exists, GoPlum accepts both: a client may present a
certificate signed by the CA *or* send a valid token. The warning above about
public CAs still applies to the CA certificate in that case. If the CA
certificate file doesn't exist, only tokens are accepted.

Because anyone can connect before sending a token, the API limits its clients in
this mode. It accepts 64 connections at once, each with up to 32 concurrent calls,
and further ones wait until there's room. Connections with no calls in progress
are closed after five minutes, but `Results` streams can stay open indefinitely.
The metadata for each call, including the token, can't be over 32 KiB.

Go clients can connect with a token using `api.ConnectWithToken`, which takes an
`oauth2.TokenSource` in place of the client certificate and key.

## Methods

The API is currently in development and may change in incompatible ways.
You can find the protocol definition in the [proto file](../api/goplum.proto).
The currently supported methods are:

### Results(Empty): stream Result

Provides a stream of check results as they are received. This includes all checks,
whether they result in the status of a service changing or not (i.e., this is
a much finer granularity than alerts).

Each result includes `facts`: named observations made by the check, such as
`chameth.com/goplum/plugins/http#status_code`, so clients don't need to parse
`detail`. They're reported whether the check passes or fails, but any that couldn't
be measured are left out. Durations are integers, in nanoseconds.

Very long text is shortened, and ends with `…`. A result's `detail` is limited to
4 KiB, and its text facts to 12 KiB in total. If there are too many text facts to
fit, some are left out.

If a client reads too slowly and falls too far behind, its stream is ended with a
`RESOURCE_EXHAUSTED` error. It should reconnect, then call `GetChecks` to catch up
on anything it missed.

### GetChecks(Empty): CheckList

Returns a list of all checks known to GoPlum, their current states, and their
most recent results (newest first).

Each check also carries its settings (interval, timeout, thresholds, groups and
so on), its link, and its own parameters as `config`. The `config` is the same
object alerts carry, with secrets redacted in the same way.

### GetCheck(CheckName): Check

Returns a single check with the given name, or an error if that check is not found.

### SuspendCheck(CheckName): Check

Suspends the check with the given name, and returns the updated check (or an error
if the check was not found). Suspended checks will not be executed until they are
unsuspended.

### ResumeCheck(CheckName): Check

Resumes a previously suspended check with the given name, and returns the updated check
(or an error if the check was not found).
