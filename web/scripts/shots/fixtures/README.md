# Screenshot fixtures

Synthetic JSON responses for `npm --prefix web run shots -- --mock scripts/shots/fixtures`.

All names, balances, prices, keys, and IDs are fake. They exist only to render
screenshots; they are not accounts, credentials, or market data. The shapes follow
`web/src/types` and `web/src/lib/api`.

Fixture files are raw backend response bodies. The app's HTTP client adds the
`{ success, data }` envelope itself.

`models.json` carries the `api_protocol` / `usable` pair of `GET /api/models`.
OpenAI and the long-named DeepSeek row are `usable: true`; Claude and T01 Synthetic
Model are enabled without a key, so `usable: false`. `supported-models.json`
mirrors `GET /api/supported-models`, including each provider's `default_api_protocol`.
`../fixtures-no-model/` holds a `models.json` where every row is unusable; a probe
overlays it on this directory for the no-model state.

`traders.json` contains one stopped trader (`is_running: false`). `system-config.json` (named to avoid the repo-wide `config.json` ignore rule)
reports `initialized: true`, so in mock mode `/setup` redirects to `/login`.
For first-run `/setup` and `/register` screens use `--mock scripts/shots/fixtures-uninitialized --config-state uninitialized`
(`../fixtures-uninitialized/system-config.json` reports `initialized: false`).

`equity-history-batch.json` feeds the `/workspace` overview comparison chart.
Retired pre-UHTA mock routes (`market/*`, `agent/tickers.json`, `ai-usage.json`,
`competition.json`, `top-traders.json`, `statistics.json`) have been removed.
