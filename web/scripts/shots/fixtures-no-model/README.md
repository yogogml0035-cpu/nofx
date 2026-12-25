# No-model fixture overlay

`models.json` here answers `GET /api/models` with zero usable rows: one model is
disabled, the rest are enabled without credentials. It is an overlay, not a full
fixture set. A probe serves this file for `/api/models` and every other fixture
from `../fixtures/`. `capture.mjs --mock` takes a single directory, so pass it
`../fixtures` and let the probe install the overlay with `context.route`.
