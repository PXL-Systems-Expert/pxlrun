# pxlrun

`pxlrun` runs a load test and registers it at a run service: a start before the load tool starts, a beat every 5 minutes while it runs, and a stop with the summary when it ends. It works with Locust, Gatling, k6 and other tools.

## Install

Download the binary for your system from the latest release, or build it with Go 1.27:

```bash
go build -o pxlrun .
```

## Use

Set your personal token in the environment, never on the command line:

```bash
export PXL_RUN_TOKEN=rt_...          # PowerShell: $env:PXL_RUN_TOKEN = "rt_..."
```

Or keep it in a `.env` file that Git ignores, as a line `PXL_RUN_TOKEN=rt_...`, and give `-env-file .env`. `pxlrun` reads only `PXL_RUN_TOKEN` and `PXL_RUN_URL` from that file, and a value in that file wins over the environment.

Each course has its own token: keep it in the `.env` of that course's repository, so a token of another course left in your shell does not register the run in that course. At the start of every run `pxlrun` says which course your token belongs to.

`pxlrun` keeps the token to itself: the load tool and its scripts do not get `PXL_RUN_TOKEN` in their environment. The token goes only over https: `PXL_RUN_URL`, which you rarely need, must start with `https://` (plain `http://` only to `localhost`), and `pxlrun` follows no redirect.

Then put `pxlrun` in front of your load tool, with `--` between them. The examples below show the flags; the run lengths are those of Systems Expert. PXL Relay has its own limits: see [PXL Relay](#pxl-relay).

Locust, a soak test of 2 hours, with the token from `.env` and the same CSV prefix for both:

```bash
pxlrun -env-file .env -label soak-2h -kind soak -tool locust -csv out/soak -- \
  locust -f locustfile.py --headless -u 50 -r 5 -t 2h --host https://your-gateway \
         --csv out/soak --csv-full-history
```

Gatling, with the gatling-live-stats fork (see below):

```bash
pxlrun -label breakpoint-1 -kind breakpoint -tool gatling -- mvn gatling:test
```

k6, with the same CSV file for both:

```bash
pxlrun -label breakpoint-2 -kind breakpoint -tool k6 -k6-csv out/breakpoint-2.csv -- \
  k6 run --out csv=out/breakpoint-2.csv script.js
```

Another tool, which writes a JSON summary with `rps`, `p50`, `p95`, `p99`, `error_rate` and optionally `load`:

```bash
pxlrun -label custom -kind other -tool other -summary out/summary.json -- ./my-tool
```

| Flag | Meaning |
| --- | --- |
| `-label` | the name of the run: 1 to 64 of `A-Z a-z 0-9 . _ : -` |
| `-kind` | the kind of run, see [Kinds](#kinds) |
| `-tool` | `locust`, `gatling`, `k6` or `other` |
| `-csv` | Locust: the prefix you also pass to `locust --csv` |
| `-k6-csv` | k6: the file you also pass to `k6 run --out csv=` |
| `-summary` | other tools: the JSON file with the summary |
| `-env-file` | a `.env` file to read `PXL_RUN_TOKEN` and `PXL_RUN_URL` from; a value in that file wins over the environment |
| `-commit` | the git commit of the system under test; by default `git rev-parse HEAD` in the current directory |
| `-gatling-live` | Gatling: where the fork writes its live statistics; by default a temporary file |
| `-beat` | the time between beats, 5 minutes by default |
| `-stop-grace` | after Ctrl-C, how long the tool gets to finish its report, 60 seconds by default |

## Kinds

The first six are the load test types of the [k6 docs](https://grafana.com/docs/k6/latest/testing-guides/test-types/). Start with a smoke test: if your script does not work, all other results are worthless.

| Kind | The run |
| --- | --- |
| `smoke` | a first short run: do your system and your test script work |
| `average` | the normal load |
| `stress` | a load above the normal load |
| `spike` | a sudden, short peak, and the recovery after it |
| `soak` | hours at a steady load |
| `breakpoint` | raise the load until the system stops meeting its targets: the limit |
| `compare` | the runs before and after a change, at the same load |
| `continuous` | the continuous synthetic traffic |
| `limit` | the older name of `breakpoint`, still accepted |
| `other` | any other run |

`pxlrun -h` lists them too.

## Checks before the start

`pxlrun` refuses to start a run that would end without numbers or a summary:

- an unknown kind, a label or a commit the service refuses
- `-csv` and `locust --csv`, or `-k6-csv` and `k6 --out csv=`, that differ; or a `locust` or `k6` command without that flag
- Locust without `--csv-full-history` for `-kind breakpoint`, `soak` or `compare`, and with it for `-kind continuous`, where that history grows without end

When the command is a script, a Makefile or a container, `pxlrun` cannot see the tool's flags and does not check them.

It warns, and still runs, when the commit is taken from `git rev-parse HEAD` and the working tree has changes that are not committed, and at the stop of a soak run shorter than 2 hours.

## The run ID

The load tool gets the run ID in the environment variable `RUN_ID`. Send it as the header `X-Run-Id` on every request, so the run shows up in your own traces and logs. Both examples in `examples/` do that.

## Where the numbers come from

The numbers come from the load tool itself:

| Tool | Beat | Stop |
| --- | --- | --- |
| Locust | the last `Aggregated` row of `<prefix>_stats_history.csv`, which Locust writes every second (the master writes it when Locust runs distributed) | the `Aggregated` row of `<prefix>_stats.csv` |
| Gatling with the fork | the last period of the live statistics file | the totals of the live statistics file |
| k6 | the requests of the last 10 seconds in the CSV file | all requests in the CSV file |
| Other | no numbers: the beat only says the run is alive | the `-summary` file |

Without `--csv-full-history`, the percentiles in Locust's history are those of the whole run so far, not of the last seconds.

## Gatling

Open-source Gatling 3.12 and later gives no percentiles during a run. The fork [gatling-live-stats](https://github.com/PXL-Systems-Expert/gatling-live-stats) writes them to a file. Keep official Gatling and replace only `gatling-core`; `examples/gatling/pom.xml` shows how.

GitHub Packages needs a token even for public packages: a server with id `gatling-live-stats` in `~/.m2/settings.xml`, with your GitHub username and a personal access token (classic) with the scope `read:packages`.

## k6

pxlrun reads the CSV output of k6 while k6 writes it: `http_reqs`, `http_req_duration`, `http_req_failed` and `vus`.

- every timestamp format of `K6_CSV_TIME_FORMAT` works
- a gzipped file (`--out csv=file.gz`) does not work, because pxlrun cannot read it during the run
- the file grows with every request, about 1.6 KB per request (4.8 MB for 3000 requests), so keep enough disk space for a long soak

`examples/k6/script.js` shows the header.

## PXL Relay

PXL Relay (AUT2) uses the same `pxlrun` with a ceiling for its project: at most 20 requests/s and 65 minutes per run (see [The ceiling](#the-ceiling)). So the 2-hour soak above is a Systems Expert example; in PXL Relay a run that is still going after 65 minutes is stopped.

The scripts in `examples/` show only how to wire a load tool to `pxlrun`: the CSV files, the run ID in `X-Run-Id`, the fork for Gatling. They all send `GET /healthz`, and the k6 and Locust examples use a closed model: a fixed number of virtual users who each wait for their answer before the next request. PXL Relay requires an open model, which sends at a set rate whether answers come back or not, against the endpoints of your own system. That load test is yours to write; there is no given one.

You may adapt `pxlrun`, for example to read another tool's numbers. For PXL Relay an adapted build is still `pxlrun` only when it keeps doing what makes a run count:

- it registers every run at the start, sends the beats and sends the stop with the summary, as this version does
- it applies both limits of the ceiling the service sends, and stops the load tool with every process it started
- it sends `X-Run-Ceiling: 1` only when it does that

The service keeps the maximum duration itself as well: a PXL Relay run without a stop 70 minutes after its start (65 plus 5 minutes for the stop) counts as aborted, whatever its beats.

## The ceiling

A project can have a ceiling: a maximum send rate and a maximum duration per run (PXL Relay: 20 requests/s and 65 minutes). The service sends the ceiling of your project when the run starts, and `pxlrun` prints it. It keeps a run from tripping the brake of your AWS account. `pxlrun` stops the load tool, with every process the tool started, at once:

- when the send rate is above the maximum for 30 seconds in a row: 6 readings, 5 seconds apart, as the tool measures it (Locust over its last 10 seconds, k6 over the last 10 seconds of the CSV file, Gatling over the last 5 seconds of the fork's live statistics); noise around the maximum or a short peak does not stop it
- when the run reaches the maximum duration
- when the project has a maximum rate and `pxlrun` gets no send rate from the tool for 60 seconds, at the start or later: Locust needs `--csv` with the same prefix as `-csv`, k6 `--out csv=` with the same file as `-k6-csv`, Gatling the gatling-live-stats fork; official Gatling gives no rate during a run, so it is stopped after 60 seconds

The rate counts the requests that ended (a response, an error or a timeout) per second. After a stop by the ceiling, `pxlrun` registers the stop with the summary the tool wrote so far and the reason, and exits with code 3. A project with a maximum rate does not take `-tool other`, which gives no numbers during a run.

On macOS and Linux the tool then runs in a process group of its own and gets no keyboard input; `pxlrun` passes your Ctrl-C on to it. On Windows the tool runs in a job object, and when `pxlrun` ends, what is left of the tool ends too.

`pxlrun` tells the service that it applies the ceiling, in the header `X-Run-Ceiling`. The service refuses to start a run of a project with a ceiling without it: update to 0.5.0 or later.

## When a run does not count

The service marks a run as aborted when no beat arrives for 15 minutes, and, in a project with a maximum duration, when it has no stop 5 minutes after that duration. `pxlrun` sends no stop when the load tool leaves no summary, so such a run also ends as aborted. Keep the reports and artifacts of every run.

When the service does not answer, answers with HTTP 5xx or with HTTP 429 (too many calls at once), `pxlrun` tries the call again up to 5 times, after 3, 6, 12, 24 and 48 seconds, or later when the answer carries Retry-After (at most 60 seconds). Other errors, such as HTTP 401 for a wrong token, are not retried.

Since 0.4.0 `pxlrun` calls the service through CloudFront, with the token in the header `X-Run-Token`. That is the run service's own CloudFront, run by the lecturer, not one in your AWS account. Versions before 0.4.0 no longer reach the service: update.
