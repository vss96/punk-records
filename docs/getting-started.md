# Getting started

Run Punk Records on your machine, load a small example org, and connect an agent. You need Git and Docker. [Go](https://go.dev/dl/) works instead of Docker for a quick trial.

## 1. Start punkd

```bash
git clone https://github.com/vss96/punk-records.git
cd punk-records
```

**With Docker (recommended).** This starts PostgreSQL, Ollama, and `punkd`, with no API keys. The first run downloads the images and an embedding model.

```bash
docker compose --profile ollama up -d
```

**Without Docker.** This keeps facts in memory until you stop it, and only matches shared words, not meaning. Leave it running and use a second terminal for the next steps.

```bash
EMBEDDING_PROVIDER=localhash go run ./cmd/punkd
```

Either way, `punkd` listens on `http://localhost:8080`.

## 2. Install the tools

You need the `punk` CLI and the `punk-mcp` adapter that agents use. On Linux or macOS, this puts the latest release in `~/.local/bin`:

```bash
repo=https://github.com/vss96/punk-records
tag=$(basename "$(curl -fsSLo /dev/null -w '%{url_effective}' $repo/releases/latest)")
name=punk-records_${tag}_$(uname -s | tr 'A-Z' 'a-z')_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/')
mkdir -p ~/.local/bin
curl -fsSL $repo/releases/download/$tag/$name.tar.gz | tar -xz -C ~/.local/bin --strip-components=1 $name/punk $name/punk-mcp
```

Each release lists its SHA-256 checksums in `checksums.txt`. On Windows, download the `.zip` from [Releases](https://github.com/vss96/punk-records/releases/latest). With Go, you can run `go install ./cmd/punk ./cmd/punk-mcp` in the checkout instead.

If your shell can't find `punk` afterwards, add `~/.local/bin` (or `$(go env GOPATH)/bin`) to your `PATH`.

## 3. Load the example org

Facts belong to a place in your org, so the org comes first. The example has one company, `acme`, with a few teams:

```bash
punk org apply -f examples/org.yaml
```

Tell `punk` who you are acting as, then import four example facts:

```bash
export PUNK_COMPANY=acme PUNK_TEAM=checkout PUNK_FUNCTION=engineering
punk import -f examples/facts.jsonl
punk doctor
```

Every line of `punk doctor` should say `[OK]`.

## 4. Search and store

```bash
punk search "how many pgxpool connections per pod"
```

```text
1. [team:checkout | score=0.511 sim=0.538] Checkout service requires pgxpool max 20 connections per pod
   id=3e0d5cc6-ffa9-44b1-a109-8de882c59f96 tags=postgres,checkout
   created=2026-12-25
```

Your scores and IDs will differ. The score is a little below the similarity because nobody has [verified](concepts.md#sources-and-verification) this fact yet.

Now store a fact of your own:

```bash
punk store "Checkout retries Stripe webhooks for 24 hours" --tags stripe,webhooks
```

It goes to your team, `checkout`. Search as another team and you won't find it, but you will find facts shared across the unit:

```bash
punk search "when are production deploys frozen" --team refunds
```

[Concepts](concepts.md) explains who sees what.

## 5. Connect an agent

Print the config for your client:

```bash
punk init --client claude   # or: cursor, vscode, codex, http
```

For Claude Code, run the command it prints. For the others, paste the output into the client's MCP config; [Connect agents](connect-agents.md) says where each one lives.

Then ask your agent something like "search punk records for our deploy freeze". It should answer from the fact you imported.

## Next steps

- [Run punkd for a team](run-punkd.md#run-it-for-a-team), with an API key and a real database
- [Model your own org](model-your-org.md)
- [Use the tools well](guide.md), and give your agents the [suggested instructions](guide.md#suggested-agent-instructions)
