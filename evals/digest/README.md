# Review digest replay

Runs the decision rules of `internal/digest` ([design](../../docs/design-review-digest.md))
over the reviews of a Quipu database, as if the digest had run once a day, and
prints aggregate numbers: JSON on stdout, a short summary on stderr. It calls no
model and changes nothing; no memory text, ids or project names are printed.

```sh
go run ./evals/digest/cmd/digest-replay -db /path/to/copy/quipu.db > report.json
```

Run it on a copy, not on the database of a running instance. The file is opened
read-only. If the copy has a `-wal` file beside it, SQLite reads it too and may
create a `-shm` file.

| Flag | Default | Meaning |
|---|---|---|
| `-expire-days` | 30 | how long an item waits for a person; 0 = forever |
| `-at` | 03:00 | daily run time (UTC) |
| `-since` | first review | earlier items always stay with a person |
| `-dedupe`, `-conflict` | 0.92, 0.85 | vector thresholds; keyword mode uses 0.8 and 0.5 |
| `-assume-signals` | off | what-if for reviews without `signals` |
| `-keyword-only` | off | ignore stored vectors |

## Reading the report

- `first_run`, `first_run_automatic_share`: the verdict at the first run after
  each item was created. `later_runs`: held items that a later run closed
  (mostly by expiry).
- `queue`: items waiting for a person after each daily run, with and without
  expiry. Items a person really decided leave the queue when they did.
- `agreement`: the first verdict against reviews a person approved or rejected.

Reviews written before structured signals existed all go to a person
(`unsignalled`). `-assume-signals` guesses `suggested_pinned` and `conflict` from
the reason text and treats the rest as signalled, except imports. Its numbers
are an upper bound on automation, not what the digest would do.

## What a replay cannot measure

- **Quality.** Whether accepted memories are useful or correct, and whether
  rejected duplicates really were duplicates, needs a judged run. Agreement
  with past decisions is only a weak proxy.
- **Behaviour.** People would decide differently with a digest in front of them,
  and extraction would see the accepted memories.

The historical state is approximate:

- Memories are rebuilt from version history. Purged memories and their reviews
  are gone, and expired source excerpts can no longer be scanned for poisoning.
- Vectors exist only for memories that became active, so a rejected item is
  compared by keywords while an approved one may be compared by vectors. This
  biases `agreement`; compare with `-keyword-only`. A neighbour without a
  vector is compared by keywords. Vectors held in Qdrant are not read.
- Neighbours are all active memories of the project, not the top results of a
  search.
