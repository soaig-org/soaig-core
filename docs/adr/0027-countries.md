# 0027. Find the country of a client in a file of the gateway

## Context

A plugin has to know the country of the clients, for each request. A service on the Internet would be slow, would learn the address of every client and could be down. A database of addresses is a file of a few megabytes, but most of them come with conditions: GeoLite2 asks each user to delete the old versions within 30 days and restricts who it can be given to, DB-IP Lite asks for a link on the pages that use it. Those who run a gateway would inherit them without having read them.

## Decision

- The image of the gateway holds the database [user-country](https://github.com/sapics/ip-location-db). It is dedicated to the public domain (PDDL) and has no condition. Its publisher finds the same country as GeoLite2 for 97.49% of the IPv4 addresses, as measured on 14 June 2026.
- The build takes the version of the day, without a fixed checksum. The publisher replaces the file each day and keeps no older one. The tests of the image look up addresses in it.
- `SOAIG_GEOIP_DATABASE` names another file in the MaxMind DB format, the one that the publishers above use. The gateway looks at it every minute and applies its changes without restart.
- A package of the plugin `geoip` holds its own database, `country.mmdb`. The gateway takes the file of `SOAIG_GEOIP_DATABASE`, else the one of the installed package, else the one of its image. The reader stays in the gateway, for the other plugins and to share the memory between the workers.
- The reader of this format is a module of the gateway, in Lua. It is short, needs no library in C and never reads outside of the file.
- The reader keeps the place of each start of an IPv4 address, on 16 bits, in a table of 256 KB. There is no cache by address: it would be slower when the addresses vary, as they do during an attack.
- The file is kept outside of the memory of Lua. As a text of Lua, its size let each worker keep about 10 MB of garbage more before it cleaned its memory. A replaced file is freed at once.
- The SDK has `soaig.request.country()`, so that any plugin can use the country, and not only `geoip`.
- A gateway does not start when it cannot read its database. Otherwise it would let in the countries that it has to refuse.

## Consequences

- The image is 8 MB larger, 4 MB once compressed. The workers share the database that they start with. After a change of the file, each of them has its own copy.
- The database of an image gets older until the next version of Soaig. Those who need better install a newer version of the plugin, or provide the file. A version of the plugin never changes: a newer database needs a new version.
- The build of the image needs this download. If the publisher stops, another file in the same format takes its place, with one line to change.
- Two builds of the same commit do not hold the same database. The gateway writes the date of the one that it loads in its logs.
