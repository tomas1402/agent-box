# E2e library

Design of a catalog of e2e journeys (`viajes`) per repo, which the clock ([clock.md](clock.md)) uses to
decide which tests a work item (WI) has to run before it can go out as a PR.

File names, JSON keys, values and error codes keep their original Spanish names.

**Implementation status**

| Part | Status |
|---|---|
| Format of `e2e/catalogo.json` and `e2e/propuestas/<wi>.json` (catalog and proposals) | In the code (`boxd/internal/reloj/catalogo.go`) |
| Matching criteria against the catalog (`Matchear`) and pinning journeys in the state (`PinCatalogo`) | In the code and tested, **not exposed in the CLI**: `box create` reads neither the catalog nor the WI's criteria |
| Running proposals and pinned journeys inside `publish` | In the code (`aplicarViajes`) |
| Allowed runners, fresh and green evidence, Playwright and jest report | In the code |
| `browse` mode (the operator's real browser over MCP) | Design. No integration with any browser tool |
| `boxd viaje listar --wi <id>` (list journeys) and the `--catalogo` option | Not implemented |
| Generated `e2e-index.json` with all the catalogs | Not implemented |

## Why a catalog

A browser tool with MCP (a server plus a browser extension, with the operator's sessions and logins) lets the
agent browse, but it is not a test catalog: it does not pick journeys from the acceptance criteria, does not
version them and does not block a `publish`. Also, mounting a real browser's profile inside the box is the
opposite of the clock's credential cut: the agent would inherit every open session. A site allowlist limits
where the tab navigates, not what that page's JavaScript calls afterwards.

## Two modes, one catalog

| Mode | Where it runs | When | What `publish` checks |
|---|---|---|---|
| `headless` | Playwright (or another allowed runner) in the box, against the local app, with fixtures | Always. It is the unattended gate | Exit 0 and the artifact rewritten in that run |
| `browse` | The operator's real browser; the box only speaks MCP | The journey needs a real session | Design: video or HAR of that run. If the browser asks for human intervention, the WI stays `esperando-persona` (waiting for a person): neither green nor red |

In the code, `Matchear` pins only `headless` journeys; a criterion only a `browse` journey covers is left as
`esperando` (waiting), and one nobody covers is left as a gap.

## Where the files live

One per repo, committed:

```
<repo>/e2e/catalogo.json
<repo>/e2e/propuestas/<wi>.json
<repo>/e2e/evidencia/<viaje>/journey.json
```

There is no central repo or database where they are gathered. A WI is tested against the catalog of the repo
the worktree is in. If the path crosses two apps, the journey lives in the WI's repo and the command hits the
other app by URL.

## The file

`e2e/catalogo.json` has a `viajes` list. Fields the code reads: `id`, `ac` (ids of the acceptance criteria it
demonstrates), `modo` (`headless` or `browse`), `cmd` (what `publish` runs), `artefacto` (path of the
evidence, relative to the worktree) and, in proposals, `reemplaza` (replaces: id of the journey it substitutes).

```json
{
  "viajes": [
    {
      "id": "user-without-permission-cannot-edit",
      "ac": ["AC1"],
      "modo": "headless",
      "cmd": "npx playwright test e2e/user-without-permission-cannot-edit.spec.ts",
      "artefacto": "e2e/evidencia/user-without-permission-cannot-edit/journey.json"
    }
  ]
}
```

An `npx playwright ...` journey leaves its Playwright JSON report in `artefacto` (the clock adds
`--reporter=json`; the spec is not touched).

## What gets pinned and what can be added

Design of `box create` (the function exists, the CLI does not call it yet):

- Criterion already covered: that journey's `cmd` is copied to the host state as a hard gate (`viaje:<id>`).
  The agent can edit the spec, but `publish` runs the copy: it cannot be swapped for `exit 0`.
- Criterion without a journey: a gap remains. `publish` does not go green until a proposal covers it and has
  run in that same pass (`ac_sin_viaje`).
- Journey the WI has to change: the old one still runs. The proposal carries `reemplaza` with the id. The old
  one may fail only if the new one passed and covers the same criteria.

A proposal (written by the agent in `e2e/propuestas/<wi>.json`) counts only if all four hold, and the code
already checks this in `publish`:

1. The `cmd` starts with an allowed runner: `npx playwright`, `npx jest`, `npm run e2e`, `npm run test:e2e`
   or `dotnet test`. Commands with `exit 0` or `touch` are rejected (`viaje_cmd`).
2. It ran during this `publish` and returned zero (`propuesta_roja` otherwise).
3. The artifact was rewritten in that run and is green: a Playwright report without failed, flaky or skipped
   tests; a jest report without failed, pending or `todo` ones; or an own journey file with every step
   `ok: true`. A `touch` is not enough.
4. It is in the worktree's catalog (`catalogo_sin_propuesta`): the PR brings it in, not a separate process.
   The catalog diff in the PR is the record of what changed.

## Browse mode: pending design

A `browse` journey waiting for human intervention does not expire on its own: `publish` will answer
`esperando-persona` and will not open the PR. The code already distinguishes that result, but there is no
integration with any browser tool. The box would be an MCP client of a server running where the logins are,
with an allowlist for that app's dev origin, and without mounting the browser's profile or cookies.
