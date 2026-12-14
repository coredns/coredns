# azure

## Name

*azure* - enables serving zone data from Microsoft Azure DNS service.

## Description

The azure plugin is useful for serving zones from Microsoft Azure DNS. The *azure* plugin supports
A, AAAA, CNAME, MX, PTR, SOA, SRV and TXT records. Public DNS zones also support NS records.

Zone data is loaded asynchronously after startup and refreshed every minute by default,
configurable via `refresh`. An unavailable zone or zone-listing error is logged without
preventing CoreDNS from starting or other configured zones from being updated. Each zone
listing, including retries and pagination, has a one-minute timeout.
Configuration and credential initialization errors still prevent startup.

Until a zone has been successfully loaded, queries for it return SERVFAIL unless
`fallthrough` is explicitly configured. Only complete, successful updates replace
the in-memory zone. Failed updates, including a deleted Azure zone returning an
error, retain the last successfully loaded data and are retried. Remove the zone
from the Corefile to stop serving this retained data. Snapshots are not persisted
across restarts or configuration reloads.

## Syntax

~~~ txt
azure RESOURCE_GROUP:ZONE... {
    subscription SUBSCRIPTION_ID
    [tenant TENANT_ID]
    [client CLIENT_ID]
    [secret CLIENT_SECRET]
    environment ENVIRONMENT
    fallthrough [ZONES...]
    access private
    refresh DURATION
}
~~~

*   **RESOURCE_GROUP:ZONE** is the resource group to which the hosted zones belongs on Azure,
    and **ZONE** the zone that contains data.

*   `subscription` specifies the **SUBSCRIPTION_ID** containing the zones. The identity
    needs permission to list record sets in each zone.

*   For a system-assigned managed identity, omit `tenant`, `client` and `secret`.
    For a user-assigned managed identity, set only `client` to the identity's client ID.
    To use a service principal with a client secret, specify all three settings.
    A configured secret requires both `tenant` and `client`.

*   `environment` selects the Azure cloud. The default is `AzurePublicCloud`.
    Other supported names include `AzureChinaCloud`, `AzureUSGovernmentCloud`,
    `AzureGermanCloud` and `AzureStackCloud`. For Azure Stack, set
    `AZURE_ENVIRONMENT_FILEPATH` to a JSON file containing `activeDirectoryEndpoint`,
    `resourceManagerEndpoint` and optionally `tokenAudience`.

*   `fallthrough` If zone matches and no record can be generated, pass request to the next plugin.
    If **ZONES** is omitted, then fallthrough happens for all zones for which the plugin is
    authoritative.

*   `access`  specifies if the zone is `public` or `private`. Default is `public`.

*   `refresh` can be used to control how long between record retrievals from Azure DNS. It
    requires a duration string as a parameter to specify the duration between update cycles.
    Each update cycle may result in many Azure API calls depending on how many domains use this
    plugin and how many records are in each. Adjusting the update frequency may help reduce the
    potential of API throttling by Azure. If not provided the default refresh is 1 minute.

To serve zones from multiple subscriptions in one server block, use a separate
`azure` directive for each subscription. Each directive uses its own subscription,
credentials and environment for all of its zones. Repeat shared credentials in each
directive. The `refresh` and `fallthrough` settings apply to the whole server block.

## Examples

Use the system-assigned managed identity to read a public DNS zone.

~~~ txt
example.org {
    azure rg:example.org {
        subscription {$AZURE_SUBSCRIPTION_ID}
    }
}
~~~

Use a user-assigned managed identity to read a private DNS zone.

~~~ txt
example.org {
    azure rg:example.org {
        subscription {$AZURE_SUBSCRIPTION_ID}
        client {$AZURE_CLIENT_ID}
        access private
    }
}
~~~

Use a service principal to read two private zones. CoreDNS expands the environment
variables in the Corefile at configuration time.

~~~ txt
example.org example.private {
    azure rg:example.org rg:example.private {
        subscription {$AZURE_SUBSCRIPTION_ID}
        tenant {$AZURE_TENANT_ID}
        client {$AZURE_CLIENT_ID}
        secret {$AZURE_CLIENT_SECRET}
        access private
    }
}
~~~

## See Also

The [Azure DNS Overview](https://docs.microsoft.com/en-us/azure/dns/dns-overview).
