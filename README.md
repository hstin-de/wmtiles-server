# wmtiles-server

Builds weather data files in the [wmtiles](https://github.com/hstin-de/wmtiles)
format from open data of the national weather services.

The repository has three programs:

| program | what it does | data directory |
|---|---|---|
| `.` (wmserver) | downloads model runs and links them into one worldwide forecast archive | `./data` |
| `./radar` | rain radar of Europe and the USA with a two hour nowcast | `./data-radar` |
| `./places` | builds the terrain height and time zone of every place once | `./data-places` |

Clients read the files with the wmtiles reader. They open `latest.json` in an
archive directory and then the `.wmt` file it names.

## Requirements

- Go 1.27
- a C compiler, eccodes and hdf5
- fftw3f with its threads library, for the radar

On Debian: `libeccodes-dev libhdf5-dev libfftw3-dev pkg-config`.

## Run

```sh
go run .           # weather models
go run ./radar     # radar
go run ./places    # places file, once
```

There are no flags. Configuration is code:

- `main.go`: the models, their order and their variables
- `radar/main.go`: the radar archives and regions
- `internal/sched/sched.go` and `internal/radar/run.go`: data directories and timing

KNMI needs an API key. Copy `.env.example` to `.env` next to the binary and
fill it in.

`PARALLEL_RUNS` in the environment or in `.env` sets how many runs are
ingested at the same time, 4 when it is unset. Set it lower where memory is
short. Even a single ICON run grew past 20 GB of memory; with Go's
`GOMEMLIMIT=14GiB` it stayed at 15 GB. `GOMEMLIMIT` has to be set in the
environment of the program: `.env` is read too late for it.

## Test

```sh
go test -short ./...
```

## Docs

- [docs/archive.md](docs/archive.md): how the forecast archive is built
- [docs/models.md](docs/models.md): the models and how to add one
- [docs/radar.md](docs/radar.md): the radar server and its nowcast
- [docs/places.md](docs/places.md): the places file

## License

[MIT](LICENSE). The data belongs to its providers and comes with their terms.
