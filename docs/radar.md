# Radar

`go run ./radar` keeps rain radar archives of Europe and the USA with a two
hour nowcast. They are renewed whenever a provider publishes a composite,
about every five minutes.

```text
composite  ->  fills laid in, single clutter cells removed  ->  written and linked
           ->  nowcast, 24 frames of 5 minutes               ->  written and linked
```

## Run

Needs fftw3f and fftw3f_threads in addition to the model server's libraries.
The archives are rewritten every few seconds, so `./data-radar` should be a
tmpfs. The Go memory limit defaults to 1.5 GiB unless `GOMEMLIMIT` is set.

## Archives

| archive | region | source | cells |
|---|---|---|---|
| `europe` | Germany | DWD HX | 250 m |
| `europe` | Europe | EUMETNET OPERA, filled with the Italian composite | 1 km |
| `usa` | Contiguous States, Alaska, Caribbean | NOAA MRMS | 0.01° |
| `usa` | Hawaii, Guam | NOAA MRMS | 0.005° |

Regions answer in the order of `radar/main.go`. Germany comes before Europe
and blends into it over a rim of 30 km.

Each archive holds every 5 minutes from two hours before the newest composite
to two hours after it:

| series | unit |
|---|---|
| `reflectivity` | dBZ in steps of 0.5. No value: no radar. 0: no echo |
| `motion_u`, `motion_v` | km/h to the east and north, on a 16 km grid |

`latest.json` names the file and, per region, the time of the newest
observation. Later frames are forecast. An old archive stays for five
minutes after a new one replaced it.

## Nowcast

`internal/radar/nowcast` works on plain rasters and knows nothing about radar.
It uses the last 24 composites (two hours).

1. Split off what stands still, such as melting layer rings around a radar.
2. Estimate motion with dense Lucas-Kanade optical flow, once for single cells
   and once for whole systems. The forecast moves from the first to the
   second over the first hour.
3. Let small structures fade faster than large ones (S-PROG, eight scales,
   autoregressive per scale).
4. Add growth and decay seen over the last 40 minutes along the motion.
5. Give the field back the values of the newest composite by rank and cap it
   at the recent local peaks.

Rain that forms during the two hours is not in the forecast.

## Benchmark

`go run ./radar/bench` compares the nowcast with DWD's own nowcast against
what was observed, every five minutes. It keeps its data in `./data-bench`
and shows the results at <http://127.0.0.1:8470>.

Replays of archived composites run as tests:

```sh
RADAR_WN=/path/to/wn go test ./internal/radar/bench -run '^TestArchive$' -v -timeout 30m
RADAR_SKILL=dwd go test ./internal/radar -run TestSkill -v -timeout 30m
```

`radar/reference/forecast.py` writes pySTEPS forecasts for the same starts,
which `TestArchive` reads with `RADAR_REFERENCE=<dir>`:

```sh
pip install -r radar/reference/requirements.txt
python radar/reference/forecast.py <dir of composite_wn_*.tar.zst> <out dir> [method ...]
```

## Composite archive

DWD keeps its composites for two days. `radar/archive` is a container that
fetches every new HX and WN composite, packs it losslessly with zstd and
copies it with rsync to `COPY_TO`:

```sh
docker build -t dwd-radar-archive radar/archive
docker run -d --restart unless-stopped \
  -v /srv/dwd-radar/archive:/archive -v /srv/dwd-radar/ssh:/ssh:ro \
  -e COPY_TO=user@host:path dwd-radar-archive
```

Unpack with `zstd -d --long=27`.

## Adding a region

Add an entry to an archive in `radar/main.go`. A new provider needs a reader
in `internal/radar/source` that returns the composite of a time as dBZ on its
own grid.
