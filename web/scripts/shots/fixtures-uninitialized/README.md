# Screenshot fixtures: uninitialized deployment

Same fixture set and file names as `../fixtures/`, except `system-config.json`
reports `"initialized": false` (with `beta_mode: false` and `setup_token_required: false`).
Every JSON file maps 1-to-1 to `FIXTURE_ROUTES` in `../capture.mjs`.

Run with `--config-state uninitialized` so `capture.mjs` checks
`mockUninitializedExpected` and `uninitializedRequireSelectors` instead of
initialized expectations:

```sh
npm --prefix web run shots -- \
  --base-url http://127.0.0.1:19361 \
  --out ../scratch/t13/shots-uninitialized \
  --lang zh \
  --mock scripts/shots/fixtures-uninitialized \
  --config-state uninitialized \
  --pages setup,register \
  --email trader@example.test \
  --password fixture-only-not-a-secret
```

In this mode guest `/setup` renders `setup-form` at `/setup` and guest `/register`
renders the first-account form at `/register` without redirecting or showing
`registration-closed`.
