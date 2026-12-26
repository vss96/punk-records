# Run punkd on Kubernetes

The Helm chart runs `punkd` with your own PostgreSQL, or with one it starts for you. It needs Kubernetes 1.25 or newer and Helm 3.8 or newer.

Releases from v0.4.0 on publish the chart as `oci://ghcr.io/vss96/charts/punk-records`, with the same version number as `punkd`. For an unreleased version, clone the repository and use `./charts/punk-records` in its place.

## Try it

This runs `punkd` and PostgreSQL with a persistent volume. `localhash` only matches shared words, so use it for a trial and not for facts you want to keep.

```bash
export PUNK_API_KEY="$(openssl rand -hex 32)"
helm install punk-records oci://ghcr.io/vss96/charts/punk-records \
  --set auth.apiKey="$PUNK_API_KEY" \
  --set postgresql.enabled=true \
  --set postgresql.password="$(openssl rand -hex 16)" \
  --set embedding.provider=localhash \
  --wait
helm test punk-records
```

Then reach it from your machine, and [model your org](model-your-org.md):

```bash
kubectl port-forward svc/punk-records 8080:8080
```

## Run it for a team

Put the secrets in a Kubernetes Secret, so that they stay out of your values and out of Helm's release history. Create it with your usual tool, such as External Secrets or Sealed Secrets, or by hand:

```bash
kubectl create secret generic punk-records-secrets \
  --from-literal=api-key="$(openssl rand -hex 32)" \
  --from-literal=database-url='postgres://punk:...@db.internal:5432/punk?sslmode=require' \
  --from-literal=embedding-api-key='sk-...'
```

```yaml
# values.yaml
auth:
  existingSecret:
    name: punk-records-secrets
database:
  existingSecret:
    name: punk-records-secrets
embedding:
  provider: openai
  existingSecret:
    name: punk-records-secrets
ingress:
  enabled: true
  className: nginx
  host: punk.example.com
  tlsSecretName: punk-example-com-tls
```

```bash
helm install punk-records oci://ghcr.io/vss96/charts/punk-records -f values.yaml --wait
```

- **API key**: this is `punkd`'s own key, which opens everything. [Give each team its own](run-punkd.md#give-each-team-a-key).
- **Database**: PostgreSQL with the `pgvector` extension. `punkd` creates the extension and its tables when it starts, so its user needs permission to. Connect directly or through a pooler in session mode, because migrations hold a session lock.
- **Embeddings**: [choose a provider](embeddings.md) before you store much, since changing it hides older facts. For Ollama, set `embedding.provider=ollama` and `embedding.baseURL` to your server. The chart doesn't install Ollama.
- **TLS**: `punkd` serves plain HTTP, so terminate TLS at the Ingress. For the Gateway API, use `httpRoute` instead.
- **Timeouts**: `/mcp` holds responses open. If your Ingress controller cuts agents off, raise its read timeout.

If `punkd` never becomes ready and logs `"addr":"127.0.0.1:8080"`, the API key in your Secret is blank. It then refuses to listen on the network, rather than let everyone in.

After you change a Secret you created yourself, restart `punkd` to pick it up: `kubectl rollout restart deployment/punk-records`.

[`values.yaml`](../charts/punk-records/values.yaml) describes every setting. Use `extraEnv` for a [variable](run-punkd.md#configuration) that has no setting of its own.

## Replicas

Keep `replicaCount` at 1 if agents connect to `/mcp` directly. Each MCP session lives in the memory of one pod, and a request that reaches another pod fails. `punk-mcp`, `punk`, and the REST API work with any number of replicas.

## The bundled PostgreSQL

`postgresql.enabled=true` runs a single pod, with no backups or failover. It suits a trial or a small team that backs it up:

```bash
kubectl exec punk-records-postgresql-0 -- pg_dump -U punkrecords punkrecords > punk-records.sql
```

- `helm uninstall` keeps its volume. To delete the facts too, delete the claim `data-punk-records-postgresql-0`.
- Its size and storage class can't be changed by `helm upgrade`, which fails if you try. To grow it, resize the claim itself if your storage class allows that, and leave `postgresql.storage.size` as it was.
- The password only takes effect when the volume is created. If you install again on a kept volume, use the old password.

## Upgrade

Upgrade `punkd` before `punk` and `punk-mcp`, and read [the changelog](../CHANGELOG.md) first. Migrations run when the new pod starts, and the old one serves until the new one is ready.

```bash
helm upgrade punk-records oci://ghcr.io/vss96/charts/punk-records -f values.yaml --wait
```

`helm rollback` also restores the secrets that were in your values. If you replaced a leaked `auth.apiKey` there, a rollback brings the leaked one back. A Secret you created yourself is left as it is.
