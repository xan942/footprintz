# footprintz

Generative art from your digital footprint. Live at **https://footprintz.fyi**.

Click **Generate** and the page reads what your browser and connection reveal (screen, time zone, language, WebRTC, IP addresses, network, DNS resolver and more), turns it into a seed, and grows an ASCII flower from it. Beside the flower, a report explains in plain language what any website, advertisers and attackers can see. Nothing is saved; see [privacy.html](site/privacy.html).

Two small apps are served from the same site, each in its own repository:

- **Pachinko** at https://footprintz.fyi/pachinko/ ([xan942/pachinko](https://github.com/xan942/pachinko)), with a global top-10 scoreboard
- **Weather** at https://footprintz.fyi/weather/ ([xan942/weather](https://github.com/xan942/weather)), a barebones forecast page

## How it is built

| Part | Folder | What it is |
|---|---|---|
| Website | `site/` | Plain HTML, CSS and JavaScript; no framework or build step. The flower is drawn as ASCII or pixels on a canvas |
| Infrastructure | `infra/` | OpenTofu for AWS (S3 and CloudFront with WAF and security headers, Route 53, an EC2 origin, Lambda, DynamoDB, the GitHub deploy roles) and Cloudflare DNS |
| Data API | `api/` | Go on AWS Lambda behind `/api/*`: the Pachinko scoreboard (`/api/scores`) and the weather proxy to Open-Meteo (`/api/weather`) |
| Signals API | `signals/` | Go on the EC2 origin behind `/signals/*`: network name and kind, location guess, TLS details, DNS resolver detection |
| Server config | `deploy/` | nginx, systemd and journald files for the origin |
| Docs | `docs/` | Threat model and privacy notes |

A push to `main` that changes `site/` deploys it through GitHub Actions (`.github/workflows/deploy.yml`), which signs in to AWS with a short-lived OIDC token; no AWS keys are stored.

## Running it locally

```bash
# serve the website on http://127.0.0.1:8000
python3 -m http.server 8000 --bind 127.0.0.1 --directory site
# run the Go tests (no AWS account or network needed)
go test -C api ./...
go test -C signals ./...
```

The server-side lines of the report need the live site; locally the page shows the browser-side signals.
