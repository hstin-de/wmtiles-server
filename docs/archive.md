# The forecast archive

`go run .` keeps one file, `data/global/<built>.wmt`, that answers every
place on Earth from the best model that covers it.

```text
providers (GRIB2)  ->  ingest: one run into hourly run files  ->  data/<model>/
                       link: run files into one archive        ->  data/global/<built>.wmt
                                                                   data/global/latest.json
```

## Order of the models

`models` in `main.go` is the whole archive. A reader asks the models in that
order and takes the first value it finds. National models come first with the
countries they are responsible for, then the others from fine to coarse.

Every run stores a weight per cell and hour next to its values. It is 1 where
the model answers alone and falls to 0 over 40 km around its area and over the
last 12 hours of the run. The model after it gets the rest, so models blend
instead of ending at an edge.

## Ingest

A run is due `Delay` after its start time. The server then waits for the
provider to publish the last step, at most until the next run is due plus 90
minutes. Four runs are ingested at the same time, or as many as `PARALLEL_RUNS`
says. A failed run is tried again every ten minutes.

Each run is brought to hourly values up to 16 days after its start:

| kind | between two steps |
|---|---|
| instant value | linear, or cubic with `Curve: model.Smooth` |
| sum | spread evenly over the hours |
| mean, maximum | held for the hours of the step |
| solar radiation | `Curve: model.Solar`, follows the sun |

A run is written as a head with the steps up to the next run and then one part
per 24 steps. Hours that the models before it already answer fully are not
fetched at all.

## Build

The archive is linked when no ingest has run for 90 seconds, or 20 minutes
after a run arrived. Linking decodes nothing: the run files are copied byte
for byte and only the catalog is new. It takes all files of the newest run of
every model and the head of the run before.

The archive is written first, then `latest.json`, then the old archive is
removed:

```json
{"file": "2026-12-10T191702Z.wmt", "built": "2026-12-10T19:17:02Z", "size": 9560000000,
 "first": "2026-12-09T15:00:00Z", "last": "2026-12-26T12:00:00Z"}
```

## Data directory

```text
data/icon-d2/2026-12-10T1200Z.head.wmt   older run, head only
data/icon-d2/2026-12-10T1500Z.head.wmt   newest run
data/icon-d2/2026-12-10T1500Z.001.wmt    its next 24 steps
data/global/2026-12-10T191702Z.wmt       the archive
data/global/latest.json                  points to the archive
data/global/published.json               the run files it was linked from
```

Directories of models that are no longer in `main.go` are removed at start.

## Adding a variable

Define the series once at the top of `main.go`:

```go
precipitation = model.Series{Name: "precipitation", Unit: "mm", Precision: 0.1, Stat: model.Sum}
```

Then add it to every model that has it, with the provider fields it comes from:

```go
precipitation: vars.Field("TOT_PREC"),
radiation:     vars.Sum("ASWDIR_S", "ASWDIFD_S"),
dewPoint:      vars.DewPoint(temperature, humidity),
```

| field | meaning |
|---|---|
| `Stat` | empty for a value at the hour, `Sum`, `Mean` or `Max` for the hour before |
| `Map` | also store it for maps, about 2.5 times the size |
| `Code` | the values are codes, never interpolated |
| `Static` | does not change over time, like the height of a cell |
| `Range` | bounds for the smooth curve |

Series are named as at Open-Meteo, and the derived ones use its formulas. A
model without a field leaves the line out and the next model answers there.
