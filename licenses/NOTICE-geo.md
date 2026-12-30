# HopAxis offline data

The optional source statistics and ingress filters use an offline index. The tables were reduced to IP range boundaries, country codes, province codes and autonomous system numbers. City names, coordinates, organisations and other source fields were removed. The original providers do not endorse this software.

- [IP Geolocation by DB-IP](https://db-ip.com). The geographic tables adapt [DB-IP IP to City Lite](https://db-ip.com/db/download/ip-to-city-lite) under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).
- Autonomous system ranges come from [IPtoASN](https://iptoasn.com/) under the [Open Data Commons PDDL 1.0](https://opendatacommons.org/licenses/pddl/1-0/).
- The route map uses public domain representative points from [Natural Earth](https://www.naturalearthdata.com/about/terms-of-use/), rounded to two decimal places. These approximate regions do not identify individual devices.
- The illustrative province map simplifies [Natural Earth 5.1.2](https://www.naturalearthdata.com/about/terms-of-use/) public domain divisions. It is for aggregate display only.

The source distribution includes input digests, processing steps and version information in internal/geodata/README.md.
