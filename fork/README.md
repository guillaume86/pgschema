# The merp fork of pgschema

This branch (`merp`) is a lean fork of upstream [pgplex/pgschema](https://github.com/pgplex/pgschema):
upstream at a release tag plus a short patch series on top. It replaces `pgproj`, the earlier
41k-line fork of pgschema 1.9 that was never rebased. The goal is to stay easy to sync: every
upstream release is a `git rebase` away.

## Consumer

The only consumer is merp (`merp/` in the merp workspace). Its client
(`merp/src/lib/Pgschema/PgschemaClient.cs`) runs two verbs, `plan` and `apply`, on one schema, with the
desired state derived from its module declarations as a `.pgmodel` document. That model holds
tables, columns, PK/FK/UNIQUE/CHECK constraints, indexes, views and the kernel's own PL/pgSQL functions only. Everything else pgschema does
stays upstream's and is not exercised by merp.

## Patches

| # | Patch | New files | Upstream files hooked |
|---|---|---|---|
| 1 | **Model source.** `plan --file x.pgmodel` and `apply --file x.pgmodel` read the desired state from a `.pgmodel` (upstream's IR as JSON) and hand it straight to the differ. A SQL `--file` boots an embedded Postgres to materialize the desired state on every call; a `.pgmodel` starts nothing. The provider is selected by the file extension; there is no new flag. | `internal/model/` (document reader, the third `DesiredStateProvider`, tests), `cmd/plan/model.go` (`generatePlanFromIR`), `ir/model_normalize.go` (exports the inspector's normalization) | `cmd/plan/plan.go` only (7 added lines, none modified) |
| 2 | **CI off.** Every workflow's `on:` block is `workflow_dispatch` only: nothing runs on push, pull request, schedule or release, each workflow still runs by hand. | none | `.github/workflows/ci-test.yml`, `.github/workflows/docker-latest.yml`, `.github/workflows/release.yml` |
| 3 | **Renames** (merp#898, reworked by merp#1868; the merp issues call it patch 2, the CI-off patch took that number here first). The `.pgmodel`'s `refactor` block lists `{op: "rename", kind: table\|column\|constraint\|index, from, to}` entries; `plan` and `apply` decide them on the committed inspection, in the block's order: old present and new absent, the entry applies; old absent, nothing; both present, the plan fails (exit 1, `refused: rename <kind> <from> to <to>: both exist. Nothing was planned.`). A rename is run by the server in the plan's session and read back, never rewritten by the engine: when an entry applies, one session on the target (patch 8's one-connection pool) runs `BEGIN` as a statement, each applying entry's `ALTER TABLE … RENAME TO \| RENAME COLUMN \| RENAME CONSTRAINT` or `ALTER INDEX … RENAME TO` in order, then the inspector, whose IR is the current state the differ, `TextBearing` and `AuthorText` read (a CHECK, an index predicate, a view, a foreign key or the index behind a renamed key as the server rewrote them); the materialization, when due, runs in the same session (patch 8); `ROLLBACK` ends it on every path, so the target is as committed after every plan, and the renamed tables are locked only while the catalogue is read back. `BEGIN` and the renames run on the pinned connection, so a lost one fails them instead of renaming outside the transaction, and the plan fails when the backend or its transaction changed before the rollback. The plan's first steps are the same statements; the source fingerprint is the committed catalogue's. A plan between two documents renames nothing (patch 4). No cascade (a constraint or index not listed is diffed as the model says), no inference. The plan JSON gains `"refactor": [{op, kind, from, to, applied}]`, one per entry. On `testdata/model/modules.pgmodel` (43 tables, PostgreSQL 18), a converged plan takes about 75 ms and a plan with one rename about 145 ms (the session and its second inspection). | `internal/refactor/` (entries, validation, the refusals, the statements, tests), `cmd/plan/refactor.go` (the session), `internal/model/refactor_integration_test.go` | `internal/plan/plan.go` (one field, `Plan.Refactor`); the patch 1 files `internal/model/` (typed `Document.Refactor`, `Provider.Refactor`) and `cmd/plan/model.go` (the call) |
| 4 | **Migrate plan** (merp#899; the merp issues call it patch 3). `plan --source a.pgmodel --file b.pgmodel` reads the current state from a document instead of the database (the second plan of a merp migration: expand model to full model): no connection flag is required, the target major version comes from the source's `metadata.database_version`, the plan has no `source_fingerprint` (it is never handed to `apply`), and a plan between two documents renames nothing: a target `refactor` entry whose old object the source holds is refused (exit 1, `refused: rename <kind> <from> to <to>: a plan between two documents renames nothing. Nothing was planned.`), an absent one is inert. `--in-transaction`, on either form of `plan`, plans every step in the form that runs inside one caller-owned transaction: the differ's canonical statements (plain `CREATE INDEX`, `ADD CONSTRAINT`, `SET NOT NULL`), no `CONCURRENTLY`, no wait directive, `internal/plan/rewrite.go` never consulted, one execution group; the database-backed plan keeps its fingerprint. Both flags need a `.pgmodel` `--file` (a SQL `--file` is refused). `apply` is unchanged. | `internal/plan/transaction.go` (`NewPlanInTransaction`), `cmd/plan/migrate.go` (flags, pre-run check, source reader, plan switch), `internal/model/migrate_integration_test.go` | `cmd/plan/plan.go` (`PreRunE` wrapped, one `init` line, two `PlanConfig` fields set in `runPlan`); the patch 1 file `cmd/plan/model.go` (`generatePlanFromIR` takes the current state from `Source` or the database) |
| 5 | **Column storage** (merp#1028). A column's `storage` (`plain`, `external`, `extended`, `main`) is a field of the IR, so a `.pgmodel` column carries it (case-insensitive at load, any other word refused naming the column) and a SQL `--file`'s `ALTER COLUMN … SET STORAGE` is read by inspection. Inspection reports a storage only where it differs from the column type's default (`pg_attribute.attstorage` against `pg_type.typstorage`), so a database that never set one reads as before, and keeps that default in `TypeStorage` (not serialized). The differ plans `ALTER TABLE … ALTER COLUMN … SET STORAGE <S>` after the CREATE TABLE or ADD COLUMN that makes a column with a storage, on an existing column whose storage differs, and again after an `ALTER COLUMN TYPE` (which resets the storage to the new type's default); a storage the model drops resets the column to its type's default. A storage naming the type's default is the default, on either side. When the current state is a document (`--source`), it carries no `TypeStorage`: the default of a common built-in type is known (`ir.TypeDefaultStorage`, arrays included), and a reset of any other type is `SET STORAGE DEFAULT` (PostgreSQL 16+). The model is the truth, as for every other column fact: a desired state that names no storage resets a storage set by hand to the type's default. `dump` writes the storage too, as the same `ALTER COLUMN … SET STORAGE` after the table, since it renders the diff from an empty state. | `ir/column_storage.go` (the field's words, the inspection query), `internal/diff/column_storage.go` (equality, the statements) and its test, `internal/model/storage.go` (load check), `internal/model/storage_integration_test.go`, `testdata/diff/create_table/alter_column_storage/` | `ir/ir.go` (two fields of `Column`), `ir/inspector.go` (the call in `BuildIR`, after the concurrent groups), `internal/diff/column.go` (one check in `columnsEqual`, one append in `generateColumnSQL`), `internal/diff/table.go` (one call after CREATE TABLE, one after the ADD COLUMNs); the patch 1 file `internal/model/model.go` (the call in `DesiredState`) |
| 6 | **Step facts** (merp#974). Every step of the in-transaction plan (patch 4) carries `facts`, what its statement does as the differ knew it, so merp never reads the step's SQL: `{op, schema, table, column?, rewrites?, constraint?}`. `op` is `add_column`, `alter_type`, `set_not_null`, `add_constraint` or `create_index`; any other statement has no `facts`. `rewrites` is true on an `ALTER COLUMN … TYPE` and on a column added with a default PostgreSQL evaluates per row (`gen_random_uuid`, `uuid_generate_v4`, `random`, `clock_timestamp`, `timeofday`, `nextval`). `constraint` is the shape a step adds over existing rows, `{name?, kind, columns, check?, max_length?, nulls_not_distinct?, where?, expression?, references?}`: `kind` is `not_null` (no name, the model names none), `check`, `unique` (a UNIQUE constraint or a unique index, `op` telling them apart), `primary_key`, `foreign_key`, `exclusion` or `index`; `columns` in the constraint's order; a CHECK's `check` is its predicate without the keyword, and `max_length` is `n` when that predicate is exactly `char_length(<its one column>) <= n`; a unique index's `where` is its partial predicate, and an index over expressions says `expression` with no `columns`; a foreign key's `references` is `{schema, table, columns}`. A column change emits one statement per clause from one diff, so its `SET NOT NULL` and `TYPE` statements are told apart by the clause the differ wrote, inside the engine. The upstream (online) plan carries no `facts`, so upstream's plan goldens are unchanged. | `internal/plan/facts.go` (the types and `stepFacts`), `internal/plan/facts_test.go` | `internal/plan/plan.go` (one field, `Step.Facts`); the patch 4 file `internal/plan/transaction.go` (the call in `groupInOneTransaction`) |
| 8 | **Desired state materialized in the session** (merp#1850, the rulings S1-S4 and S8 of merp#1847; it replaces patch 7, merp#1846, which rendered the differing views alone and was never merged). A `.pgmodel` states every object without free text as the inspector prints it, so its IR is diffed as it is; a view's definition is free text, which the server renders in its own form (`pg_get_viewdef` drops a qualifier, casts a literal, spells `BETWEEN`, `IN` and `LIKE` out), so a hand-written SELECT never equals the target's text. A plan against the database (`plan` and `apply` with a `.pgmodel` `--file`) materializes when the target holds a view the document names too (`model.TextBearing`, the free-text kinds: views today), and only then; a plan from two documents (`--source`) never does. It opens one connection (`SetMaxOpenConns(1)`, `SetMaxIdleConns(1)`, no `database/sql` transaction, which would hold that connection away from the inspector's concurrent groups), the session the plan's renames share: when patch 3 renamed, the materialization runs in that session, inside the transaction its `BEGIN` statement opened, before the rollback. It runs the document's plan from an empty state (`diff.GenerateMigrationForTarget` from an empty IR) statement by statement with the search_path `pg_temp, <schema>, public`, so the whole desired state, never a chosen subset, is created as the session's temporary tables, sequences, indexes, views and types, a name the document does not hold resolving as on the target; resets the search_path, inspects the session's `pg_temp_N` with the inspector (managed schema `<schema>`), remaps it to `<schema>` with upstream's `normalizeSchemaNames` (`cmd/plan/plan.go`), strips `<schema>.` from each view's definition as upstream's `normalizeView` does on the target, so a reference to a relation the document does not hold (a foreign table, merp#1860), which the session prints qualified, renders as the target renders it, and diffs that IR. Closing the connection drops it all. A view whose rendering differs from the target's gets the document's text back (`model.AuthorText`), so a plan's `CREATE OR REPLACE VIEW` carries the author's text and the rendering is read for the comparison alone. A materialized view or a default privilege in the desired state is refused by name: neither can be a temporary object. A function the document declares lands in `pg_temp`, where an unqualified call does not find it; merp declares its kernel's own (`merp_narrow_int4`, `merp_narrow_int8`, merp#2249, and `merp_narrow_numeric`, merp#2239), which it calls schema-qualified from DML alone and never from a view, a CHECK or an index, so none is called from the materialized state. The invariant fact (`TestDocumentIrEqualsInspectedIr`): for every `.pgmodel` under `testdata/` (`testdata/model/kernel.pgmodel` holds those functions), the IR inspected from `pg_temp` equals the document's on every object without free text, a view by its name, an integer column's precision (implied by its type, never read by the differ) as its type. On `testdata/model/modules.pgmodel` (43 tables, PostgreSQL 18), a converged plan takes about 55 ms without materialization and 235 ms with it. | `internal/model/materialize.go` (`TextBearing`, `Materialize`, `AuthorText`), `cmd/plan/materialize.go` (the connection, the remap, the view strip), `internal/model/materialize_integration_test.go`, `internal/model/view_integration_test.go`, `testdata/model/` (merp's derived documents, one with views, one with the kernel's functions) | `ir/inspector.go` (`validateSchemaExists`), `ir/queries/queries.sql` and the sqlc-generated `queries.sql.go` (`GetSchema`; `GetTablesForSchema`, whose temp tables report `LOCAL TEMPORARY` and are read by `relkind`), one line each letting the session's own temp schema through; the patch 1 file `cmd/plan/model.go` (one call in `generatePlanFromIR`'s database branch) |
| 9 | **The object that failed** (merp#2374). When Postgres refuses a statement of patch 8's materialization, the plan names the object as fields: with `--output-json`, the target the plan would have gone to (a file, or `stdout`) holds `{"failure": {"stage": "materialize", "kind", "name", "sqlstate", "message"}}` instead, where `kind` is the plan steps' own `type` of the statement's diff (`view`, `table`, `table.column`, `table.constraint`, ...), `name` its `path` without `<schema>.`, `sqlstate` and `message` Postgres's code and message (`pgconn.PgError`). A caller tells it from a plan by the `failure` key and by the exit code, still 1; the human line on stderr is unchanged (`Error: materialize the desired state in pg_temp: <statement's first line>: ERROR: … (SQLSTATE …)`). The path is the plan's, not a JSON line on stderr, because the caller already reads that path and stderr stays upstream's prose. Any other failure, an error that is not Postgres's (a lost connection), a plan without `--output-json`, and `apply`, write nothing new. | `internal/model/failure.go` (`ObjectFailure`), `cmd/plan/failure.go` (the document, `writeFailure`), `internal/model/failure_integration_test.go` | `cmd/plan/plan.go` (1 added line in `runPlan`); the patch 8 file `internal/model/materialize.go` (the error of a refused statement) |

Every hook carries a `merp fork` comment: `git grep -n "merp fork"` lists them all.

```sh
pgschema plan  --host H --port P --db D --user U --schema merp --file app.pgmodel --output-json plan.json
pgschema apply --host H --port P --db D --user U --schema merp --file app.pgmodel --auto-approve
# patch 4: the second plan of a migration, two documents and no database; and the in-transaction form
pgschema plan  --schema merp --source expand.pgmodel --file full.pgmodel --in-transaction --output-json plan.json
pgschema plan  --host H --port P --db D --user U --schema merp --file expand.pgmodel --in-transaction --output-json plan.json
```

### Patch 1 hooks

`cmd/plan/plan.go`
- The `internal/model` import.
- `CreateDesiredStateProvider` returns `model.NewProvider` when `config.File` ends in `.pgmodel`
  (case-insensitive), before the target version probe, so no database is touched to build it.
- `GeneratePlan` hands a provider that already holds IR (`desiredIRSource`) to
  `generatePlanFromIR`.

`cmd/apply/apply.go` is untouched: `RunApply` passes `--file` through `PlanConfig.File` to
`CreateDesiredStateProvider` and `ApplyMigration` to `GeneratePlan`, so both hooks above serve it.
Upstream's `validateFileExtension` only refuses `.json` for `--file`, so a `.pgmodel` passes (and a
document must be named `*.pgmodel`, not `*.pgmodel.json`).

### The `.pgmodel` document (spec version 1.0)

```json
{ "specVersion": "1.0", "model": <ir.IR JSON>, "refactor": [], "config": { "schema": "...", "ignore": ... } }
```

- `specVersion` and `model` are required. Any `1.x` is accepted; another major is refused, naming
  the version this build supports.
- The envelope and `model` are decoded strictly: an unknown field is an error, so a misspelled key
  (`refactors`) cannot silently drop rename directives, and a document written for another IR shape
  fails at load instead of planning against a truncated state.
- `refactor` is absent or a list of `{op: "rename", kind, from, to}` (patch 3). Any other `op` or `kind`, an
  unqualified path, a rename that changes more than the last name, or an unknown entry field is refused at
  load. Paths are schema-qualified: `merp.t` (table, index), `merp.t.leaf` (column, constraint); a column or
  constraint path names its table as the block has renamed it so far. What a rename changes elsewhere (a
  CHECK, an index predicate, a view, a foreign key, the index behind a primary key or unique constraint) is
  read back from the server in the plan's session, never rewritten by the engine (patch 3).
- `config` is informational and never re-applied. Scope comes from `--schema`, as for `--file`;
  the model must declare that schema. Only that schema is planned.
- The model is assumed already filtered for ignores by its producer; a `.pgschemaignore` in the
  working directory still filters the current state, as upstream.
- The loaded schema goes through the inspector's normalization (`ir.NormalizeModel`), so it compares
  with an inspected current state and derived fields (`IsSerial`) are set.
- The source fingerprint is computed from the target as for `--file`, so `apply --plan` keeps its
  drift check for a plan made from a model.
- The target schema must exist: like `--file`, planning against a missing schema fails with
  "schema '<name>' does not exist in the database".

## Build for the four RIDs

`mise x go@1.24 -- fork/build-rids.sh` cross-builds `bin/<rid>/pgschema` (`.exe` for win-x64) for linux-x64, linux-arm64, osx-arm64 and win-x64. merp packs them: its `mise run pack` puts them under `runtimes/<rid>/native/` of `Merp.Pgschema`, the one package that holds the client too, so the fork packs nothing itself.

## Rebase procedure

```sh
git fetch upstream --tags
git switch merp
git rebase vX.Y.Z                      # the new upstream release tag
mise x go@1.24 -- go test ./...        # full suite (embedded Postgres; a few minutes)
```

Then run merp's gate against the rebased build. On each rebase also read what moved under the
patch:

```sh
git diff vOLD vNEW -- cmd/plan/plan.go internal/postgres/desired_state.go ir/ir.go
```

- `GeneratePlan` in `cmd/plan/plan.go`: `generatePlanFromIR` (`cmd/plan/model.go`) mirrors its
  current-state half (ignore config, inspection, fingerprint, target version, diff, plan). A step
  upstream adds there must be mirrored.
- `DesiredStateProvider` (`internal/postgres/desired_state.go`): `model.Provider` implements it; a
  new method needs a no-op there.
- The inspector's per-schema reads (`ir/queries/queries.sql`, `ir/inspector.go`): patch 8 inspects
  the session's `pg_temp_N`, which every read filtering `nspname = $1` lets through; a new or changed
  read that filters `pg_temp_%` out, or takes `information_schema.tables`' `table_type`, needs the
  patch 8 hook. `normalizeSchemaNames` (`cmd/plan/plan.go`) is the remap patch 8 calls.
- The IR shape (`ir/ir.go` JSON tags): the strict decode rejects documents that use a removed or
  renamed field; merp's deriver must follow the new shape.
- A new map field in the IR must be added to `fillMaps` (`internal/model/model.go`), which gives a
  model the non-nil maps the inspector always allocates.
- A new derived `json:"-"` field that the inspector sets outside `normalizeIR` is absent from a
  model IR (today `AllConstraintNames`, `PartitionParentColumns`, and since v1.13.2
  `Table.AllPartitionChildren`, `Constraint.BackingIndex` and `Index.AttachedPartitions`; `IsSerial`
  is set by normalization). Check whether the differ reads it from the desired side. The v1.13.2
  three are read from the desired side only for a partition hierarchy
  (`planPartitionIndexCreation`, `internal/diff/partition_index.go`), which a merp model never
  declares, and the serialized `Index.ParentIndex` carries the edge upstream keeps for an IR read
  from JSON.

## Rules

- New code goes in new files (a new package where it can). An upstream file gets at most a
  one-to-few-line hook: an import, a branch that selects the provider. Prefer added lines to
  modified ones. Each hook is marked `merp fork`.
- No refactors, renames, reformatting or comment edits in upstream files. No changes to upstream
  tests unless a hook forces one.
- Follow upstream's conventions in hook lines (package-level flag variables in `cmd/`); do not fix
  upstream style.
- One commit per logical step, hooks separate from new files where that helps a rebase.
- No upstream `.gitignore` edits: local worktrees under `.claude/worktrees/` stay untracked, and
  `bin/` is already covered by upstream's `pgschema` ignore pattern.
- Never push to a remote without being asked. `upstream` is fetch-only, enforced in each clone
  with `git remote set-url --push upstream DISABLE`.
