# Screenshot fixtures

Synthetic JSON responses for `npm --prefix web run shots -- --mock scripts/shots/fixtures`.

All names, balances, prices, keys, and IDs are fake. They exist only to render
screenshots; they are not accounts, credentials, or market data. The shapes follow
`web/src/types` and `web/src/lib/api` at the T01 base commit.

Fixture files are raw backend response bodies. The app's HTTP client adds the
`{ success, data }` envelope itself.

`models.json` carries the `api_protocol` / `usable` pair of `GET /api/models`.
OpenAI and the long-named DeepSeek row are `usable: true`; Claude and T01 Synthetic
Model are enabled without a key, so `usable: false`. `supported-models.json`
mirrors `GET /api/supported-models`, including each provider's `default_api_protocol`.
`../fixtures-no-model/` holds a `models.json` where every row is unusable; a probe
overlays it on this directory for the no-model state.

`traders.json` contains one stopped trader (`is_running: false`). `system-config.json` (named to avoid the repo-wide `config.json` ignore rule)
reports `initialized: true`, so the mock cannot render the first-run `/setup` page;
capture that page against a real backend before registration.

`competition.json` lists the `traders.json` trader plus three `T20 Synthetic *` competitors,
deliberately unsorted so the Competition page's own ranking is visible; the matching
`equity-history-batch.json` series feed its comparison chart.
