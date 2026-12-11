# forward

## Name

*forward* - facilitates proxying DNS messages to upstream resolvers.

## Description

The *forward* plugin re-uses already opened sockets to the upstreams. It supports UDP, TCP, 
DNS-over-TLS, DNS-over-HTTPS and uses in band health checking.

When it detects an error a health check is performed. This checks runs in a loop, performing each
check at a *0.5s* interval for as long as the upstream reports unhealthy. Once healthy we stop
health checking (until the next error). The health checks use a recursive DNS query (`. IN NS`)
to get upstream health. Any response that is not a network error (REFUSED, NOTIMPL, SERVFAIL, etc)
is taken as a healthy upstream. The health check uses the same protocol as specified in **TO**. If
`max_fails` is set to 0, no checking is performed and upstreams will always be considered healthy.

When *all* upstreams are down it assumes health checking as a mechanism has failed and will try to
connect to a random upstream (which may or may not work).

## Syntax

In its most basic form, a simple forwarder uses this syntax:

~~~
forward FROM TO...
~~~

* **FROM** is the base domain to match for the request to be forwarded. Domains using CIDR notation
  that expand to multiple reverse zones are not fully supported; only the first expanded zone is used.
* **TO...** are the destination endpoints to forward to. The **TO** syntax allows you to specify
  a protocol, `tls://9.9.9.9`, `quic://94.140.14.14`, `https://9.9.9.9` (DoH defaults to `/dns-query` path) or `dns://` (or no protocol)
  for plain DNS. The number of upstreams is limited to 15. In addition to IP addresses and files (like `/etc/resolv.conf`), **TO** can also be
  a hostname (e.g., `my-dns.svc.cluster.local`). Hostnames are resolved to IP addresses at startup and are treated as
  absolute DNS names even without a trailing dot; resolver search domains are not applied.
  See the `resolver` option below.

Multiple upstreams are randomized (see `policy`) on first use. When a healthy proxy returns an error
during the exchange the next upstream in the list is tried.

Extra knobs are available with an expanded syntax:

~~~
forward FROM TO... {
    except IGNORED_NAMES...
    force_tcp
    prefer_udp
    expire DURATION
    max_age DURATION
    max_idle_conns INTEGER
    read_timeout DURATION
    max_fails INTEGER
    max_connect_attempts INTEGER
    doh_method GET|POST
    tls CERT KEY CA
    tls_servername NAME
    policy random|round_robin|sequential
    health_check DURATION [no_rec] [domain FQDN]
    start_failed
    max_concurrent MAX
    next RCODE_1 [RCODE_2] [RCODE_3...]
    failfast_all_unhealthy_upstreams
    failover RCODE_1 [RCODE_2] [RCODE_3...]
    source_address IP
    resolver IP[:PORT] [IP[:PORT]...]
    qtype_for_metrics TYPES...
    reload DURATION
}
~~~

* **FROM** and **TO...** as above.
* **IGNORED_NAMES** in `except` is a space-separated list of domains to exclude from forwarding.
  Requests that match none of these names will be passed through.
* `force_tcp`, use TCP even when the request comes in over UDP.
* `prefer_udp`, try first using UDP even when the request comes in over TCP. If response is truncated
  (TC flag set in response) then do another attempt over TCP. In case if both `force_tcp` and
  `prefer_udp` options specified the `force_tcp` takes precedence. These options do not change an
  explicitly configured DoT, DoQ, or DoH upstream transport.
* `max_fails` is the number of subsequent failed health checks that are needed before considering
  an upstream to be down. If 0, the upstream will never be marked as down (nor health checked).
  Default is 2.
* `start_failed` starts upstreams in an unhealthy state and immediately runs health checks using
  the configured `health_check` settings. Each upstream becomes healthy after its first successful
  check. This option is disabled by default and cannot be combined with `max_fails 0`.
  Checks run asynchronously; startup does not wait for them. While all upstreams are unhealthy,
  requests follow the usual all-unhealthy policy. Combine with `failfast_all_unhealthy_upstreams`
  to return SERVFAIL until an upstream passes a check instead of trying a random upstream.
* `max_connect_attempts` caps the total number of upstream connect attempts
  performed for a single incoming DNS request. The default cap is twice the number of
  configured upstreams, allowing two complete passes when all upstreams are healthy.
  Set this to 0 to disable the per-request cap.
* `expire` **DURATION**, expire (cached) connections after this time, the default is 10s.
* `max_age` **DURATION**, stop reusing and replace connections after this total lifetime.
  The default is 0, which disables maximum connection age. A non-zero value must not be less than `expire`.
* `doh_method` **GET|POST**, whether to use GET or POST http method for DoH requests (defaults to POST).
* `max_idle_conns` **INTEGER**, maximum number of idle connections to cache per upstream for reuse.
  Default is 0, which means unlimited. DoQ multiplexes streams over one cached connection per upstream.
* `read_timeout` **DURATION**, the per-query read timeout applied to each upstream when waiting for a
  response. The default is 2s. Increase this if upstreams legitimately take longer than 2s to answer
  (for example slow recursive resolutions that would otherwise surface as `SERVFAIL`/timeouts). Note
  that this timeout applies to each upstream individually, so large values reduce the time available
  to retry other upstreams within a single query.
* `tls` **CERT** **KEY** **CA** define the TLS properties for TLS connection. From 0 to 3 arguments can be
  provided with the meaning as described below

  * `tls` - no client authentication is used, and the system CAs are used to verify the server certificate
  * `tls` **CA** - no client authentication is used, and the file CA is used to verify the server certificate
  * `tls` **CERT** **KEY** - client authentication is used with the specified cert/key pair.
    The server certificate is verified with the system CAs
  * `tls` **CERT** **KEY**  **CA** - client authentication is used with the specified cert/key pair.
    The server certificate is verified using the specified CA file

CoreDNS sets the minimum TLS version to TLS 1.2 for DoT and DoH. DoQ uses TLS 1.3 as required by QUIC.
The maximum TLS version, TLS 1.2 cipher suites, and key exchange mechanisms use the Go `crypto/tls` defaults.

* `tls_servername` **NAME** allows you to set a server name in the TLS configuration; for instance 9.9.9.9
  needs this to be set to `dns.quad9.net`. It is strongly recommended when using DoT, DoQ, or DoH with
  an IP address whose certificate identifies a DNS name instead of that IP address.

  Per destination endpoint TLS server name indication is possible in the form of `tls://9.9.9.9%dns.quad9.net`
  or `quic://9.9.9.9%dns.quad9.net`.
  `tls_servername` must not be specified when using per destination endpoint TLS server name indication
  as it would introduce a clash between server name indication specifications. If destination endpoint
  is to be reached via a port other than 853 then the port must be appended to the end of the destination
  endpoint specifier. In case of port 10853, the above string would be: `tls://9.9.9.9%dns.quad9.net:10853`.

* `policy` specifies the policy to use for selecting upstream servers. The default is `random`.
  * `random` is a policy that implements random upstream selection.
  * `round_robin` is a policy that selects hosts based on round robin ordering.
  * `sequential` is a policy that selects hosts based on sequential ordering.
* `health_check` configure the behaviour of health checking of the upstream servers
  * `<duration>` - use a different duration for health checking, the default duration is 0.5s.
  * `no_rec` - optional argument that sets the RecursionDesired-flag of the dns-query used in health checking to `false`.
    The flag is default `true`.
  * `domain FQDN` - set the domain name used for health checks to **FQDN**.
    If not configured, the domain name used for health checks is `.`.
* `max_concurrent` **MAX** will limit the number of concurrent queries to **MAX**.  Any new query that would
  raise the number of concurrent queries above the **MAX** will result in a REFUSED response. This
  response does not count as a health failure. When choosing a value for **MAX**, pick a number
  at least greater than the expected *upstream query rate* * *latency* of the upstream servers.
  As an upper bound for **MAX**, consider that each concurrent query will use about 2kb of memory.
* `next` If the `RCODE` (i.e. `NXDOMAIN`) is returned by the remote then execute the next plugin. If no next plugin is defined, or the next plugin is not a `forward` plugin, this setting is ignored
* `next_on_nodata` If `NOERROR` is returned by the remote, but an empty answer section (`NODATA`) was provided, execute the next `forward` plugin, if configured.
* `failfast_all_unhealthy_upstreams` - determines the handling of requests when all upstream servers are unhealthy and unresponsive to health checks. Enabling this option will immediately return SERVFAIL responses for all requests. By default, requests are sent to a random upstream.
* `failover` - By default when a DNS lookup fails to return a DNS response (e.g. timeout), _forward_ will attempt a lookup on the next upstream server. The `failover` option will make _forward_ do the same for any response with a response code matching an `RCODE` ( e.g. `SERVFAIL`、`REFUSED`). `NOERROR` cannot be used. If all upstreams have been tried, the response from the last attempt is returned.
* `source_address` **IP** - set the address to use for all outgoing requests as source address (also health check query). This works reliably when upstream servers are reachable from that address. However, if upstream servers belong to different networks, care must be taken. The selected source address may not be valid for all upstreams, and responses may fail if return routing is not properly configured. In such cases, make sure that upstream servers have a route back to the configured source address.
* `resolver` **IP[:PORT] [IP[:PORT]...]** specifies one or more DNS resolver addresses used to resolve hostname-based **TO** endpoints at startup. If not specified, the system resolver (`/etc/resolv.conf`) is used. Each address is either a bare IP (IPv4 or IPv6, port 53 assumed) or `IP:port`. Multiple addresses can be specified for redundancy.
* `qtype_for_metrics` **TYPES...** adds `query_name` and `query_type` labels to request-duration
  observations for the listed DNS query types. At least one type is required; names such as `A AAAA`
  are case-insensitive, and `TYPE65400` notation supports private or unknown types. `ANY` selects
  questions of type ANY, not all query types. This option may appear once per stanza and is disabled
  by default. See **Query labels** for cardinality, retention, and aggregation.
* `reload` **DURATION** re-reads the files (like `/etc/resolv.conf`) given in **TO** every **DURATION** and
  updates the upstreams when the nameservers in them changed. Upstreams that are still listed keep their
  connections and health state. If a file can't be read, or no upstreams would be left, the current upstreams
  are kept. The default is 0, which disables reloading; the files are then only read at startup and when the
  Corefile is reloaded. Hostnames and IP addresses in **TO** are not affected by this option.

The client certificate, key, and CA configuration is global for one `forward` stanza. For DoT and DoQ,
use the `%servername` endpoint form when upstreams in the same stanza require different TLS server names.

On each endpoint, the timeouts for communication are set as follows:

* The DNS and DoT dial timeout defaults to 30s and can decrease automatically down to 1s based on early results.
  The DoQ handshake timeout is 5s.
* DoT connection setup (TCP dial plus TLS handshake) is additionally bounded by the remaining
  5s forwarding retry window, or an earlier request deadline. When retries are enabled, each
  setup attempt is limited to half of the window available at the start of forwarding (at most
  2.5s), so a stalled handshake leaves time to try a fresh connection. With `max_connect_attempts 1`,
  setup may use the full remaining window. Failed handshakes close the connection; successful
  connections remain reusable. These setup limits do not change the DNS exchange read timeout.
* The read timeout is static at 2s.

## Metadata

The forward plugin will publish the following metadata, if the *metadata*
plugin is also enabled:

* `forward/upstream`: the upstream used to forward the request

## Metrics

If monitoring is enabled (via the *prometheus* plugin) then the following metric are exported:

* `coredns_forward_healthcheck_broken_total{}` - count of when all upstreams are unhealthy,
  and we are randomly (this always uses the `random` policy) spraying to an upstream.
* `coredns_forward_max_concurrent_rejects_total{}` - count of queries rejected because the
  number of concurrent queries were at maximum.
* `coredns_proxy_request_duration_seconds{proxy_name="forward", to, rcode}` - histogram per upstream, RCODE
* `coredns_proxy_healthcheck_failures_total{proxy_name="forward", to, rcode}`- count of failed health checks per upstream.
* `coredns_proxy_conn_cache_hits_total{proxy_name="forward", to, proto}`- count of connection cache hits per upstream and protocol.
* `coredns_proxy_conn_cache_misses_total{proxy_name="forward", to, proto}` - count of connection cache misses per upstream and protocol.

Where `to` is one of the upstream servers (**TO** from the config), `rcode` is the returned RCODE
from the upstream, `proto` is the transport protocol like `udp`, `tcp`, `tcp-tls`, `quic`, `https`.

The following metrics have recently been deprecated:
* `coredns_forward_healthcheck_failures_total{to, rcode}`
  * Can be replaced with `coredns_proxy_healthcheck_failures_total{proxy_name="forward", to, rcode}`
* `coredns_forward_requests_total{to}`
  * Can be replaced with `sum(coredns_proxy_request_duration_seconds_count{proxy_name="forward", to})`
* `coredns_forward_responses_total{to, rcode}`
  * Can be replaced with `coredns_proxy_request_duration_seconds_count{proxy_name="forward", to, rcode}`
* `coredns_forward_request_duration_seconds{to, rcode}`
  * Can be replaced with `coredns_proxy_request_duration_seconds{proxy_name="forward", to, rcode}`

### Query labels

With `qtype_for_metrics`, every matching upstream response is recorded in the existing
`coredns_proxy_request_duration_seconds` histogram with the additional ordinary labels
`query_name` and `query_type`. These labels are available to PromQL and alert rules. The query name
is lowercased and represented as a fully qualified DNS name, with escaping as needed. Long names
are retained in full. There is no sampling or name truncation.

Each upstream response is observed exactly once. Unselected query types and forwarders without
this option retain the original `proxy_name`, `to`, and `rcode` labels. Both label sets can coexist
under the same metric name; summing over the query labels preserves the aggregate counts, sums,
and buckets. Retries and failover can produce multiple observations, one for each upstream response.
As with the ordinary histogram, attempts that fail without a response have no duration observation.

**Cardinality and retention:** each distinct combination of query name, type, upstream and response
code creates another histogram. Filtering query types does not bound the number of names. Memory
usage and scrape size grow with these combinations, so restrict this option to a narrow forwarding
zone and traffic you control. Enabling it for arbitrary public queries can exhaust CoreDNS or
Prometheus resources. Query names are exposed to metrics consumers. Reloading or disabling the
option does not delete previously accumulated series; restart CoreDNS to clear its retained series.
Prometheus retains already scraped data according to its own retention policy.

For example, record A and AAAA queries sent upstream for `cluster.local` and its subdomains, while
keeping ordinary metrics for other forwarded names:

~~~ corefile
. {
    prometheus localhost:9153
    forward cluster.local 192.0.2.53 {
        qtype_for_metrics A AAAA
    }
    forward . 192.0.2.53
}
~~~

The ordinary Prometheus scrape format is sufficient; no exemplar storage or tracing backend is
required. To inspect cumulative counts by query name, type and upstream:

~~~ promql
sum by (query_name, query_type, to) (
    coredns_proxy_request_duration_seconds_count{proxy_name="forward", query_name!=""}
)
~~~

To calculate the 99th percentile duration by query name and type from classic histogram buckets:

~~~ promql
histogram_quantile(0.99,
    sum by (le, query_name, query_type) (
        rate(coredns_proxy_request_duration_seconds_bucket{proxy_name="forward", query_name!=""}[5m])
    )
)
~~~

For the scoped configuration above, a nonzero
`coredns_proxy_request_duration_seconds_count{proxy_name="forward", query_name!=""}`
can also identify unexpected internal forwarding in an alert rule, retaining the query labels on
the alert. The count is cumulative since that series was created; it is not a count for a recent
time window.

## Examples

Proxy all requests within `example.org.` to a nameserver running on a different port:

~~~ corefile
example.org {
    forward . 127.0.0.1:9005
}
~~~

Send all requests within `lab.example.local.` to `10.20.0.1`, all requests within `example.local.` (and not in
`lab.example.local.`) to `10.0.0.1`, all others requests to the servers defined in `/etc/resolv.conf`, and
caches results. Note that a CoreDNS server configured with multiple _forward_ plugins in a server block will evaluate those
forward plugins in the order they are listed when serving a request.  Therefore, subdomains should be
placed before parent domains otherwise subdomain requests will be forwarded to the parent domain's upstream.
Accordingly, in this example `lab.example.local` is before `example.local`, and `example.local` is before `.`.

~~~ corefile
. {
    cache
    forward lab.example.local 10.20.0.1
    forward example.local 10.0.0.1
    forward . /etc/resolv.conf
}
~~~

The example above is almost equivalent to the following example, except that example below defines three separate plugin
chains (and thus 3 separate instances of _cache_).

~~~ corefile
lab.example.local {
    cache
    forward . 10.20.0.1
}
example.local {
    cache
    forward . 10.0.0.1
}
. {
    cache
    forward . /etc/resolv.conf
}
~~~

Load balance all requests between three resolvers, one of which has a IPv6 address.

~~~ corefile
. {
    forward . 10.0.0.10:53 10.0.0.11:1053 [2003::1]:53
}
~~~

Forward everything except requests to `example.org`

~~~ corefile
. {
    forward . 10.0.0.10:1234 {
        except example.org
    }
}
~~~

Proxy everything except `example.org` using the host's `resolv.conf`'s nameservers:

~~~ corefile
. {
    forward . /etc/resolv.conf {
        except example.org
    }
}
~~~

Proxy everything to the nameservers in `/etc/resolv.conf` and pick up changes to that file within 10 seconds:

~~~ corefile
. {
    forward . /etc/resolv.conf {
        reload 10s
    }
}
~~~

Proxy all requests to 9.9.9.9 using the DNS-over-TLS (DoT) protocol, and cache every answer for up to 30
seconds. Note the `tls_servername` is mandatory if you want a working setup, as 9.9.9.9 can't be
used in the TLS negotiation. Also set the health check duration to 5s to not completely swamp the
service with health checks.

~~~ corefile
. {
    forward . tls://9.9.9.9 {
       tls_servername dns.quad9.net
       health_check 5s
    }
    cache 30
}
~~~

The following example uses DNS-over-QUIC (DoQ). DoQ uses UDP port 853 by default and multiplexes
concurrent queries over separate streams on one QUIC connection. The `forward` plugin's single-message
exchange path does not support AXFR or IXFR over DoQ; those requests return `NOTIMP`.

~~~ corefile
. {
    forward . quic://94.140.14.14 {
       tls_servername dns.adguard-dns.com
       health_check 5s
    }
    cache 30
}
~~~

The same configuration but using DNS-over-HTTPS (DoH) protocol. Note that the implementation uses the default `/dns-query`
path (custom paths are not supported).

~~~ corefile
. {
    forward . https://9.9.9.9 {
       tls_servername dns.quad9.net
       health_check 5s
    }
    cache 30
}
~~~

Or configure other domain name for health check requests

~~~ corefile
. {
    forward . tls://9.9.9.9 {
       tls_servername dns.quad9.net
       health_check 5s domain example.org
    }
    cache 30
}
~~~

Or with multiple upstreams from the same provider

~~~ corefile
. {
    forward . tls://1.1.1.1 tls://1.0.0.1 {
       tls_servername cloudflare-dns.com
       health_check 5s
    }
    cache 30
}
~~~

Or when you have multiple DoT upstreams with different `tls_servername`s, you can do the following:

~~~ corefile
. {
    forward . 127.0.0.1:5301 127.0.0.1:5302
}

.:5301 {
    forward . tls://8.8.8.8 tls://8.8.4.4 {
        tls_servername dns.google
    }
}

.:5302 {
    forward . tls://1.1.1.1 tls://1.0.0.1 {
        tls_servername cloudflare-dns.com
    }
}
~~~

The following would try 1.2.3.4 first. If the response is `NXDOMAIN`, try 5.6.7.8. If the response from 5.6.7.8 is `NXDOMAIN`, try 9.0.1.2.

~~~ corefile
. {
  forward . 1.2.3.4 {
    next NXDOMAIN
  }
  forward . 5.6.7.8 {
    next NXDOMAIN
  }
  forward . 9.0.1.2 {
  }
}
~~~

In the following example, if the response from `1.2.3.4` is `SERVFAIL` or `REFUSED`, it will try `5.6.7.8`. If the response from `5.6.7.8` is `SERVFAIL ` or `REFUSED`, it will try `9.0.1.2`.

~~~ corefile
. {
  forward . 1.2.3.4 5.6.7.8 9.0.1.2 {
     policy sequential
     failover SERVFAIL REFUSED
  }
}
~~~

Forward to an upstream identified by hostname, using a specific resolver to look it up:

~~~ txt
. {
    forward . dns.example.local {
        resolver 10.0.0.1
    }
}
~~~

## See Also

[RFC 7858](https://www.rfc-editor.org/info/rfc7858/) for DNS over TLS.

[RFC 8484](https://www.rfc-editor.org/info/rfc8484/) for DNS over HTTPS.

[RFC 9250](https://www.rfc-editor.org/info/rfc9250/) for DNS over QUIC.
