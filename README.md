# gozcutelemetri

Metrics and access-log statistics for your servers, in one small program with a web panel.

An agent on each server reads the requests that Caddy, nginx or Gin log, and measures the host and its
Docker containers. It sends the results to one server, which stores them in a single SQLite file and
shows them. gozcutelemetri watches and explains; it never blocks traffic and never changes anything on
a monitored server.

**Status: early.** Metrics, the list of failed requests and alerts with fixed limits work. Attack detection
beyond that, which is the goal of the project, is not part of this version.

## What it shows

- **Status:** every server with CPU, memory, fullest disk, requests per second, share of 5xx answers and
  p95 response time. Servers with a problem come first. Data that was lost or is late is shown there too.
- **Metrics:** the same values over 1 hour to 30 days, 4xx and 5xx answers, network, load, and CPU and
  memory of each container. Missing data is a gap, not a zero.
- **Errors:** which clients got 4xx and 5xx answers, and for which URLs. Choose a client to see its URLs, or
  a URL to see its clients.
- **Alerts:** a request to your webhook when a client gets many 401 or 429 answers, when many requests fail
  with 5xx, when a disk is almost full, or when a server stops sending data. Off until you set an address.

## Requirements

- Agent: Linux with cgroup v2 for container metrics, and Docker as the container engine.
- Server: Linux, or a container.
- The image is built for x86-64 (`amd64`) and ARM (`arm64`).

## Quick start with Docker Compose

This runs the server and an agent on the same host.

```sh
git clone https://github.com/spartaskai/gozcutelemetri.git
cd gozcutelemetri/deploy
docker compose pull
docker compose run --rm server set-password
docker compose run --rm server add-server -name web-1
```

The last command prints a key and a fingerprint. Write the key to `deploy/agent.key` and the fingerprint
to `server.fingerprint` in `deploy/agent.yaml`. Then start both:

```sh
docker compose up -d
```

The panel is on <http://127.0.0.1:8470>. From another computer, use an SSH tunnel:

```sh
ssh -L 8470:127.0.0.1:8470 you@your-server
```

To update, run `docker compose pull` and `docker compose up -d`. To stay on one version, write for example
`GOZCUTELEMETRI_VERSION=0.3.0` to `deploy/.env`.

### Access logs

Enable the logs you have in `deploy/agent.yaml`, and mount their directories in `deploy/compose.yaml`.

**Caddy** writes no access log until a site asks for it. The default JSON format is what the agent reads:

```
example.com {
	log {
		output file /var/log/caddy/access.log {
			roll_size 20MiB
			roll_keep 5
		}
	}
}
```

The two `roll_` lines limit the disk space of the log. The agent needs only the lines it has not read
yet, so a few old files are enough.

If another proxy stands in front of Caddy, add it to `trusted_proxies` in Caddy's global options. Otherwise
every client has the address of that proxy.

**nginx** works with its predefined `combined` format, which has no response times and no host names. To
get them, add a format and use `format: json` in `agent.yaml`:

```nginx
log_format gozcutelemetri escape=json
  '{"time":"$time_iso8601","status":$status,"bytes":$body_bytes_sent,"duration":$request_time,'
  '"client":"$remote_addr","method":"$request_method","host":"$host","uri":"$request_uri"}';
access_log /var/log/nginx/metrics.log gozcutelemetri;
```

Without the second line of the format, errors are counted but have no client and no URL.

**Gin**, the Go web framework, writes its requests to the output of its container, so no log file and no
mount is needed. Name the container in `agent.yaml`:

```yaml
logs:
  - name: api
    type: gin
    container: myapp-api-1 # see "docker ps"
```

The agent finds the container again after an update. It passes over the other lines of the program. The
container must use the log driver `json-file`, which is Docker's default. Requests that a web server in front answers itself are not in
this log, and neither are host names. The client addresses are right only if the program trusts the proxies
in front of it (`SetTrustedProxies`).

By default the agent starts at the end of an existing log. It follows rotation by renaming (Caddy,
logrotate) and by `copytruncate`, and catches up with rotated and gzip-compressed logs after a stop.

### Alerts

Enter the address in `deploy/server.yaml`:

```yaml
alerts:
  webhook:
    url: https://example.com/hooks/alerts
    header: X-Webhook-Token # the header in which the receiver expects the token
    token_file: /etc/gozcutelemetri/webhook.token
```

Leave out `header` and `token_file` if the receiver needs no token. Otherwise write the token to
`deploy/webhook.token`, let the user of the container read it, and enable the lines for it in
`deploy/compose.yaml`. Files from version 0.2.0 or earlier do not have these lines yet; copy them from the
current [compose.yaml](deploy/compose.yaml).

```sh
sudo chown 65532 webhook.token && sudo chmod 400 webhook.token
```

Then send a test alert, and restart the server when it has arrived:

```sh
docker compose run --rm server test-alert
docker compose up -d --force-recreate server
```

The limits are under `rules` in the [settings](#settings). They are starting values: programs that ask again
and again after a session has ended can also reach 20 answers with 401. The rule for clients needs their
addresses, so it does nothing for logs with `client_ip: false`.

An alert is a `POST` with JSON like this:

```json
{
  "id": "EXAMPLEKQ5V7N2H4J6M3PRSTUV",
  "rule": "client_errors",
  "server": "web-1",
  "at": "2026-03-01T12:14:00Z",
  "summary": "198.51.100.7 got 34 errors (401, 429) on web-1",
  "details": "198.51.100.7: 34 errors from 2026-03-01 12:01 UTC to 2026-03-01 12:14 UTC\n  429: 24\n  401: 10\n  POST example.com/login: 34",
  "clients": [
    {
      "address": "198.51.100.7",
      "log": "caddy",
      "requests": 34,
      "first": "2026-03-01T12:01:10Z",
      "last": "2026-03-01T12:13:52Z",
      "statuses": [{ "status": 429, "requests": 24 }, { "status": 401, "requests": 10 }],
      "urls": [{ "method": "POST", "host": "example.com", "path": "/login", "requests": 34 }]
    }
  ],
  "clients_total": 1
}
```

The first six fields are always there. `rule` is `client_errors`, `server_errors` (with `failures`, which has
the fields of a client except `address`), `disk_percent` (`disk`, `used_percent`), `no_data` (`last_seen`) or
`test`. Paths and host names come from the clients; treat them as untrusted text.

- One event is one alert. Errors and disks must be fine for an hour before the same trouble is reported
  again. Clients that begin within 10 minutes after an alert about clients come together in the next one.
- Any answer except 2xx is a failure. The alert is sent again after 1 to 15 minutes, for up to 24 hours, and
  the panel shows that alerts are waiting; the reason is in the log of the server. Redirects are not followed.
- The header `Idempotency-Key` holds the `id`. An alert can arrive twice when the connection breaks.

If the receiver runs on a monitored server, it cannot report that this server is down.

### More servers

1. Publish port 8471 of the server on an address that the other servers can reach. It accepts only
   agents with a key.
2. Run `add-server -name <name>` for each of them.
3. Start the `agent` service there, with `server.url` set to `https://<address>:8471`.

`add-server -name <name> -replace-key` replaces a lost key; the old one stops working at once.

### Panel behind a web server

Set `panel.access: https_proxy` in `server.yaml` and forward to port 8470. The web server must add HTTPS
and `X-Forwarded-For`, which limits sign-in attempts per client. Caddy does both by itself:

```
panel.example.com {
	reverse_proxy 127.0.0.1:8470
}
```

nginx, inside a `server` block with your certificate:

```nginx
location / {
	proxy_pass http://127.0.0.1:8470;
	proxy_set_header Host $host;
	proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
}
```

Alternatively, give the panel its own certificate with `panel.cert_file` and `panel.key_file`.

## Settings

Every setting with its default. Only the ones marked as required have to be in the file.

```yaml
# agent.yaml
server:
  url: https://127.0.0.1:8471                     # required
  key_file: /etc/gozcutelemetri/agent.key         # required
  fingerprint: ""      # certificate of the server; empty: it must be trusted by the system
spool:                 # batches that wait for the server
  dir: /var/lib/gozcutelemetri/spool
  max_size_mb: 256
logs: []               # each with name, type (caddy, nginx, gin), path (gin: container), and optionally:
                       #   format: combined or json (nginx only)
                       #   from_start: true to read an existing log from its beginning
                       #   client_ip: false to leave out the addresses of clients that got an error
host:
  enabled: true
  interval: 10s
  proc_path: /proc
  disks:               # any path on the disk, and the name to show
    - name: /
      path: /
containers:
  enabled: false
  interval: 10s
  cgroup_path: /sys/fs/cgroup
  docker_path: /var/lib/docker/containers # also for logs of type gin
```

```yaml
# server.yaml
data_dir: /var/lib/gozcutelemetri
ingest:                # where agents connect, always with TLS
  listen: 127.0.0.1:8471
  cert_file: ""        # empty: the server creates its own certificate
  key_file: ""
panel:
  listen: 127.0.0.1:8470
  access: loopback     # or https_proxy, or container
  cert_file: ""
  key_file: ""
retention:
  minute_days: 30      # one-minute values
  hour_days: 365       # one-hour values
  error_days: 30       # clients and URLs of failed requests
  max_size_mb: 1024    # the oldest data is deleted first; the last 24 hours always stay
alerts:
  webhook:
    url: ""            # empty: no alerts
    header: ""         # sent with the token in token_file
    token_file: ""
  rules:               # a count or percentage of 0 switches a rule off, and so does no_data: 0s
    client_errors:     # answers to one client
      statuses: [401, 429]
      count: 20
      within: 10m      # a multiple of 10m
    server_errors:     # 5xx answers of one server
      count: 10
      within: 5m
    disk_percent: 90
    no_data: 5m
```

## Data and privacy

- **Stored:** counts per minute and hour. For requests answered with 4xx or 5xx also client address, method,
  host and path, counted per 10 minutes and deleted after `error_days`.
- **Not sent:** query strings and user agents, and addresses and paths of requests without an error. With
  `client_ip: false` no client address leaves the monitored server.
- **Alerts:** with a webhook, the server sends the names of your servers, and addresses and URLs of clients
  that reached a limit, to that address. Alerts and their addresses are deleted after delivery or 24 hours,
  and an hour after the event is over.
- **Containers:** names come from Docker's description files, which also hold the environment variables of
  the containers. The agent uses only the name. It does not use the Docker socket. It reads the output of
  the containers named under `logs` only, and sends nothing but the requests in it.
- **Access to the host:** in the Compose file, the agent runs as root without capabilities except
  `DAC_READ_SEARCH`, which allows reading files of other users. It sees only the mounted paths, read-only.

## Delivery

The agent writes every batch to disk before it sends it, and deletes it after the server has stored it.
The server stores a batch and its number in one transaction, so a repeated batch is counted once. Stopping
or killing either side loses no requests and counts none twice, as long as the logs are still there.

When the queue on the agent is full, log readers wait and measurements are dropped. The panel shows both.
Records older than `minute_days` or more than 10 minutes in the future are refused and counted.

## Limits

- Network traffic is read from the interfaces of the IPv4 default route.
- Podman, containerd without Docker, and rootless Docker are not supported.
- p50 and p95 are estimates from a histogram with fixed steps from 1 ms to 10 s.
- Errors are listed for up to 100 combinations of URL and status per client, and 1,000 per server, in 10
  minutes. What is over these limits is counted under "Other URLs" and "Other clients".
- In the output of a container, every line that begins with `[GIN] ` counts as a request. A program that
  prints texts of its clients with line breaks lets them write such lines.
- Alerts count the errors per client in blocks of 10 minutes, so up to 10 minutes more than `within` can be
  included. An attack from many addresses that each stay below the limit is not reported, and neither are
  errors that arrive later than `within`, for example after the agent was stopped.
- One password for the panel, without a second factor.

## Development

Go 1.26 and Node.js 22.18 or later.

```sh
(cd web && npm ci && npm run build)          # the panel becomes part of the program
go build ./cmd/gozcutelemetri

go test ./...
go test -count=1 -tags acceptance ./test     # Linux; kills both sides while logs rotate, 2 minutes
(cd web && npm run lint && npm test)
```

`docker build -t ghcr.io/spartaskai/gozcutelemetri .` builds the image that the Compose file uses. A tag
such as `v0.1.0` makes GitHub test and publish it.

The host metrics, the queue's lock and log rotation by renaming can be tested on Linux only.

## License

[MIT](LICENSE). The licenses of the libraries in the image are in `/usr/share/licenses/gozcutelemetri`.
