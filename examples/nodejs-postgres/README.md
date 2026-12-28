# Notes: Express and PostgreSQL

`GET /notes` lists the last 50 notes and `POST /notes` adds one. The table is made on the first start.

```sh
dcloud project create notes
dcloud init --project notes --port 3000 --upload
dcloud import postgresql --yes --wait
```

Add the database's address to the `notes` service in the `dcloud.yaml` that `init` wrote:

```yaml
    variables:
      DATABASE_URL: "{{ postgres.DATABASE_URL }}"
```

Then deploy, and open it to the internet:

```sh
dcloud deploy --wait
dcloud endpoint add notes public_http --port 3000
```

Health check path: `/healthz`. What each part does: [Node.js hosting](https://dispralabs.com/cloud/hosting/nodejs).
