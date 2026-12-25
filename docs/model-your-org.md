# Model your org

Agents can only store facts in teams, units, and functions that exist, so create the hierarchy first. Every call is an upsert keyed by slug, so re-running is safe.

## With a manifest (recommended)

Define your org in YAML or JSON (see [`examples/org.yaml`](../examples/org.yaml)) and apply it:

```bash
punk org apply -f examples/org.yaml
punk org show --company acme
```

To inspect an existing org as YAML (ready to check into git), run `punk org show --company acme --format yaml`.

## Over HTTP

```bash
punk_api() { curl -sS -X POST "http://localhost:8080/api/v1/companies$1" -H "Authorization: Bearer $PUNK_API_KEY" -H 'Content-Type: application/json' -d "$2"; echo; }
punk_api ""                 '{"slug":"acme","name":"Acme Corp"}'
punk_api /acme/units        '{"slug":"payments","name":"Payments"}'
punk_api /acme/teams        '{"unit_slug":"payments","slug":"checkout","name":"Checkout"}'
punk_api /acme/functions    '{"slug":"engineering","name":"Engineering"}'
```

## Move a team

To move a team to another unit, update its parent unit in `org.yaml` (or upsert it with the new `unit_slug`). Its team facts move with it, and from then on it sees the new unit's facts instead of the old one's.

## Check the result

Use `punk org show`, `GET /api/v1/companies/acme/org`, or the `get_org_hierarchy` MCP tool.

Next, [connect your agents](connect-agents.md), or [seed some facts](cli.md#import-and-export) for them to find.
