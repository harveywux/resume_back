# HiHired job schedules

The public worker fetches active Greenhouse and Lever boards at 00:00, 06:00,
12:00 and 18:00 UTC. It uses only the public job tables. A separate worker
matches saved profiles at 12:30 UTC and removes jobs closed for over two months
unless a user has tracked or dismissed them. It has no network access. Both
timers catch up after downtime. A profile save also queues a refresh in the API.
Matching requires neither an AI provider nor a mail service.

## Install on the single-VM deployment

Run the following as root from this folder on the VM. The database and app
owner are both named `hihired`. Local PostgreSQL connections use peer auth.
The account running the public worker needs execute access to the deployed
binary and no access to the web app's secrets. Apply the schema before
launching the new backend. The board seed preserves existing pause decisions.

```sh
id -u hihired-jobs >/dev/null 2>&1 || useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin hihired-jobs
runuser -u postgres -- psql -X -1 -v ON_ERROR_STOP=1 -d hihired < worker-role.sql
runuser -u hihired -- psql -X -1 -v ON_ERROR_STOP=1 -d hihired < ../../../database/migrations/000033_create_keyword_match_latest.up.sql
runuser -u hihired -- psql -X -1 -v ON_ERROR_STOP=1 -d hihired < boards.sql
install -m 0644 hihired-jobs-*.service hihired-jobs-*.timer /etc/systemd/system/
install -d -m 0755 /etc/systemd/system/hihired.service.d
install -m 0644 keyword-jobs.conf /etc/systemd/system/hihired.service.d/
systemctl daemon-reload
```

Deploy a backend with both job commands, restart the API and check its health.
Run each job once in sequence before enabling the timers.

```sh
runuser -u hihired-jobs -- test -x /opt/hihired/backend/hihired-api
systemctl start hihired-jobs-sync.service
systemctl start hihired-jobs-match.service
systemctl enable --now hihired-jobs-sync.timer hihired-jobs-match.timer
systemctl list-timers --all 'hihired-jobs-*'
journalctl -u hihired-jobs-sync -u hihired-jobs-match -n 30 --no-pager
```

To pause scheduled runs, disable both timers with `systemctl disable --now
hihired-jobs-sync.timer hihired-jobs-match.timer`. Before rolling back to a
binary without the job commands, wait for any running workers to finish,
remove the `keyword-jobs.conf` drop-in, reload systemd and restart the API.
Existing matches and job listings can remain in PostgreSQL.

For offline development set `ENABLE_KEYWORD_JOB_MATCHING=true` and leave
`KEYWORD_MATCH_DAILY_TIMER` unset. The API matches on save and every 24 hours
while running. The sync command refuses to run with `LOCAL_OFFLINE=true`.
