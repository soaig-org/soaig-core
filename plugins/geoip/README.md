# geoip

Finds the country of each client from its address. It can allow some countries, deny others, and tell the country to your service and to your logs.

```yaml
plugins:
  - name: countries
    plugin: geoip
    route: shop
    config:
      allow: [FR, BE, CH]
      header_name: X-Country-Code
```

| Option | Effect |
| --- | --- |
| `allow` | Only these countries pass. The others get a 403 |
| `deny` | These countries are refused, even if `allow` lists them |
| `never` | These addresses pass, whatever their country: a partner in a country that you deny, your monitoring |
| `header_name` | Header that tells the country to the service. The client cannot forge it |

Without any option, the plugin refuses nobody. The country is always in the field `country` of what [`http-log`](../http-log) and [`fluent-bit`](../fluent-bit) send, and the page Fleet of the portal shows on a map how many requests came from each country in the last hour, refused by the plugin or not. A gateway that restarts forgets these counts. When [`waf`](../waf) or [`ban`](../ban) run on the same route, the page Security shows the attacks and the banned addresses by country too.

Countries are the two letters of ISO 3166: the United Kingdom is `GB`. `XX` stands for the addresses without a known country, such as the private ones. An `allow` list refuses them unless it holds `XX`: add it if your own probes or services call the route from a private network.

## Behind a load balancer

The gateway must know the real address of the client. Put the addresses of the load balancer in `SOAIG_TRUSTED_PROXIES`. Without it, every client has the address of the load balancer, whose country is most often `XX`.

## The database

The image of the gateway comes with [user-country](https://github.com/sapics/ip-location-db), as it was on the day when the image was built. It is in the public domain (PDDL). The gateway calls nobody to find a country.

Addresses move from one country to another. The package of this plugin in the marketplace holds a database too: once installed, the gateway uses it within a minute instead of the one of its image.

To choose the file yourself, give it to the gateway. It then ignores the two others:

```bash
curl -fsSL -o country.mmdb.new https://github.com/sapics/ip-location-db/releases/download/latest/user-country.mmdb
mv country.mmdb.new geoip/country.mmdb
docker run -v ./geoip:/etc/soaig/geoip:ro -e SOAIG_GEOIP_DATABASE=/etc/soaig/geoip/country.mmdb ...
```

Mount the folder rather than the file, and replace the file with `mv`. The gateway notices it within a minute, without restart. A file that it cannot read never replaces the previous one, but a gateway does not start without a valid file.

Any database in the MaxMind DB format with countries works, such as GeoLite2 Country, GeoIP2 Country, DB-IP or IPinfo. Read their licenses: Soaig does not distribute them.

## Limits

- The country of an address is a guess, and a VPN changes it. Do not rely on it alone to protect something.
- Countries only: no city, no region and no network operator.
- Every gateway has its own file.
