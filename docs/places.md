# Places

`go run ./places` builds `data-places/places.wmt` once. It downloads the
Copernicus DEM tiles it does not have yet (26,475 tiles, 67 GB) into
`data-places/glo90` and the time zones of timezone-boundary-builder 2026f,
then takes about 17 minutes.

| series | content |
|---|---|
| `elevation` | terrain height in metres, rounded to 5 m, from the 90 m DEM. 0 over sea near land, no value over open sea |
| `timezone` | index into `timezones` in the file's metadata, an IANA name, at 0.0025° (280 m) |

A client reads both with `static("elevation", lat, lon)` and
`static("timezone", lat, lon)`. The file is about 6 GB.

## Attribution

Both notices are in the file's metadata under `attribution` and go wherever
the data is passed on:

- produced using Copernicus WorldDEM-90 © DLR e.V. 2010-2014 and © Airbus
  Defence and Space GmbH 2014-2018 provided under COPERNICUS by the European
  Union and ESA; all rights reserved
- time zones from timezone-boundary-builder 2026f, © OpenStreetMap
  contributors, ODbL 1.0
