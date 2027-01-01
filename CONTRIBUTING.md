# Contributing to seadex-scout

The [shared rules](https://github.com/cplieger/.github/blob/main/CONTRIBUTING.md) for commits, releases, synced files and checks apply here.

## Scope

- A built-in notifier, a chat or webhook output, a web findings page and a direct push to a download client are out of scope. The daemon exports findings and faults as series on `/metrics`, with shipped alert rules.
- A matching change is judged first by the false findings it adds. A mapping rule must hold for every title the sources describe. Code never special-cases one show, and an operator corrects a single title with an override.

## Rules

- Metric names, labels and alert names are a public contract. Change them together with `alerts/promql.yaml`, `alerts/promql_test.yaml`, `alerts/logql.yaml`, `shippedAlerts` in `alerts_test.go` and [Monitoring and alerts](docs/monitoring.md). A log line that `alerts/logql.yaml` reads is part of it too, and `TestLogRules` says when the two no longer fit. Every other log line is diagnostic and may change in any release.
- A new setting is a field of its section in `internal/settings`, with its default in `New`, its limits in its type or in the section's check, and a row in `docs/configuration.md`. What a save of it brings about is worked out in `internal/settings/follows.go`. A secret is never a field: it is named in `Secrets` of the section with the fields it is for, and gets a name in `internal/settings/secrets.go`.

## The web client

The web UI is `internal/webui`, a client of the API and nothing else. The client is `web/` at the repository root: its TypeScript sources and tests are in `web/src/`, and `web/` itself holds the configs, the two page shells (`index.html`, `login.html`), the brand mark under `brand/` and `theme-color.gen.json`. `go generate ./internal/webui/...` writes the page files (`pages.gen.ts`, `pages.corpus.gen.json`) into `web/` from `webui.Pages`, then compiles the client with webbundle into `internal/webui/dist/`, which the binary embeds. That directory is build output: only its `.gitignore` is committed, so a clone that never ran the bundle still builds, and its pages answer 503 `ui_unbuilt`. Run these from `web/`:

```sh
npm ci
npx playwright install --with-deps chromium firefox webkit   # once, before the first npm test
npm run typecheck
npm run typecheck:tests
npm run lint:eslint
npm run lint:prettier
npm run lint:knip
npm run lint:web
npm test
npm run e2e
```

The tests run in headless Chromium through Vitest Browser Mode. A file named `*.node.test.ts` runs in Node instead, and `*.touch.test.ts` and `*.pointer.test.ts` each get a browser page of their own. `npm run e2e` runs the Playwright specs in `web/e2e/` in Chromium, Firefox and WebKit, against the real binary built with the `seadex_scout_e2e` tag, which serves the bundle, fakes every upstream in-process and adds test-only routes to start a pass and advance its clock. Then, from the repository root, run `go generate ./internal/webui/...` and `go test ./internal/webui/... .`. A checkout that never ran the bundle skips `TestE2EEmptyPageOverTheEmbeddedBundle` under the `seadex_scout_e2e` tag; the image build runs it right after `go generate` with `SEADEX_SCOUT_REQUIRE_BUNDLE=1`, which turns a missing bundle into a failure.

The `noui` build tag compiles the API with no UI: `/`, `/sign-in` and every other path off `/api/` answer 404 `not_found`, while every API route and the Torznab feed answer as in a UI build. Every API test must pass in it, so run `go test -tags noui ./...` beside `go test ./...`.

- `web/src/api/` is generated from the product table by `go generate ./internal/wirespec/...`, run from the repository root. Never edit it by hand. The same command writes `docs/openapi.json` and the pages `docs/api-reference.md` and `docs/api-reference.html`. What the calls have in common stands in `internal/wirespec/gen/overview.md`, in the few forms of Markdown that the generator takes.
- The client composes `@cplieger/ui` elements and writes no look of its own. `src/css/01-app.css` holds only the seed block. No CSS, TypeScript or HTML source holds a colour literal.
- `@cplieger/ui/eslint`'s recommended rules check every module for a class, glyph, inline style, stylesheet or custom element outside the design language. A value the source does not spell is read once rendered: every browser test ends with `@cplieger/ui/testing`'s `checkDOM` over the page and each element the test attached, through `src/test-support/check-dom-setup.ts`. `no-custom-ui.node.test.ts` reads `app.css` and its slice with `checkCSS` and `checkSeeds`, `no-custom-ui.test.ts` reads `index.html` and `login.html` with `checkDOM`, and `built-sheet.style.test.ts` reads v3's rules in the built sheet with `checkCSS`. A module never calls `import.meta.glob`, which esbuild does not implement. Stylelint, html-validate and `TestNoColourLiteral` check the stylesheet, the pages and the colours.
- After moving the `@cplieger/ui` pin, refresh the class list the Go test reads with `UPDATE_GOLDEN=1 npx vitest --run --project node no-custom-ui.node.test.ts`.
- `web/brand/mark.svg` is the brand mark, one shape in `currentColor`; the bundle draws every icon PNG and the manifest from it and `configAt`. `npm run system:sync` writes `web/theme-color.gen.json`, the browser bar and manifest colours, from the seeds in `src/css/01-app.css`: run it after changing a seed and commit both, since `npm run lint:web` fails on a stale file.
- `src/app.css`, the bundle's one style entry, imports the system stylesheet and then v3's slices under `src/css/`, in order. The build fails when an import or a `url()` names a missing file.
