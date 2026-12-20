# Models

In the order of `main.go`, which is the order in which they answer.

| model | provider | area | runs (UTC) | reaches |
|---|---|---|---|---|
| HARMONIE-AROME Netherlands | KNMI | Netherlands | every 3 h | 60 h |
| ICON-CH1 | MeteoSwiss | Switzerland, Liechtenstein | every 3 h | 33 h, 45 h at 03 |
| ICON-CH2 | MeteoSwiss | Switzerland, Liechtenstein | every 6 h | 120 h |
| ICON-2I | ItaliaMeteo | Italy, San Marino, Vatican | 00, 12 | 72 h |
| AROME France HD | Météo-France | France, Monaco, Andorra | every 3 h | 51 h |
| AROME France | Météo-France | France, Monaco, Andorra | every 3 h | 51 h |
| HARMONIE-AROME DINI | DMI | Denmark | every 3 h | 60 h |
| ICON-D2 | DWD | grid | every 3 h | 48 h |
| ICON-EU | DWD | grid | every 3 h | 120 h, 51 h in between |
| ARPEGE Europe | Météo-France | grid | every 6 h | 102 h |
| ICON global | DWD | world | every 6 h | 180 h, 120 h at 06 and 18 |
| IFS 0.25° | ECMWF | world | every 6 h | 360 h, 144 h at 06 and 18 |
| AIFS 0.25° | ECMWF | world | every 6 h | 360 h |
| ARPEGE World | Météo-France | world | every 6 h | 102 h |
| GFS 0.25° | NOAA | world | every 6 h | 384 h |
| ICON-EU-EPS | DWD | grid | every 6 h | 120 h |
| IFS ENS 0.25° | ECMWF | world | every 6 h | 360 h |
| GEFS 0.5° | NOAA | world | every 6 h | 384 h |

"grid" means the model answers wherever its grid has values. The three
ensembles only provide `precipitation_probability`.

## Adding a model

Add an entry to `models` in `main.go`:

```go
{
	Name:   "ICON-D2",
	Source: source.DWD("icon-d2"),
	Delay:  45 * time.Minute,
	Runs: []model.Run{
		model.At(0, 3, 6, 9, 12, 15, 18, 21).Hourly(48),
	},
	Vars: map[model.Series]model.Input{
		temperature: vars.Kelvin("T_2M"),
	},
},
```

- `Delay`: how long after its start time a run begins to appear.
- `Runs`: start hours and steps. `Hourly(78).Then(3, 120)` is hourly to 78 h,
  then every 3 h to 120 h.
- `Area: area.Countries("NLD")`: the model answers only there and hands over
  within 40 km of the border. Without it the model answers on its whole grid.
- Every model writes out all its variables. There are no shared helpers in
  `main.go`.

A new provider needs a fetcher in `internal/source` that returns the GRIB
messages of one step. Sources on unstructured or projected grids also
implement `NativeSource`.
