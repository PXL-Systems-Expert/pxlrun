"""A small example for registered runs.

Run it through the launcher, with the same CSV prefix for pxlrun and Locust:

    pxlrun -label smoke -kind other -tool locust -csv out/smoke -- \
        locust -f locustfile.py --headless -u 20 -r 5 -t 30s --host https://your-gateway \
               --csv out/smoke --csv-full-history

With --csv, Locust writes out/smoke_stats_history.csv every second (pxlrun reads the live numbers
from it) and out/smoke_stats.csv (the summary at the end). With --csv-full-history the percentiles
in the history are those of the last seconds, not of the whole run so far. Keep the files: a run
without its reports does not count.
"""

import os

from locust import HttpUser, between, task

RUN_ID = os.environ.get("RUN_ID", "not-registered")


class Visitor(HttpUser):
    wait_time = between(0.5, 1.5)

    def on_start(self):
        # Every request carries the run ID, so the run shows up in your own traces and logs.
        self.client.headers["X-Run-Id"] = RUN_ID

    @task
    def health(self):
        self.client.get("/healthz")
