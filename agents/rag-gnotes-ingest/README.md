# rag-gnotes-ingest

An agent that indexes meeting notes from a Drive tool into the governed memory
store. It makes no chat call: it reads notes through the Drive tool, embeds
them through the embeddings model, and writes them to the memory tool.

## What it does

On each run the agent indexes every note the Drive tool returns (an empty,
match-all search); the run input is ignored. It reads each note and takes the
meeting date from the note's header: either a legacy first line
`Meeting notes - YYYY-MM-DD`, or a `Mon D, YYYY` date (as Gemini writes it) on
its own line near the top. A note whose date does not parse is indexed undated.
It splits the
body into chunks, one per paragraph (a paragraph that is too long is split at
sentence boundaries), and embeds each chunk through the logical embeddings
model `embed`. It then stores each chunk in the `memory` tool's collection
`notes` with the id `<documentId>#<chunkIndex>` and the metadata `source`,
`chunk_index`, and `date`.

The result is `indexed N chunks (M undated, K skipped)`, where N is the number
of chunks stored, M is the number of those chunks whose note had no parseable
date, and K is the number of NOTES skipped. A note is skipped when it could not
be read, or when it is empty or has no indexable content. The skipped note's id
and the reason go to the agent's stderr, and a note that could not be read still
leaves a failed read in the run ledger. A cancelled run, an embedding or store
failure, or a run in which no note could be indexed at all fails instead.
Re-running overwrites the same ids, so repeated runs do not duplicate chunks.

## Operator setup

Define these in your gateway configuration:

- A tool resource named `memory`, an MCP tool server, whose `read_only_tools`
  does not include `memory_upsert`.
- A tool resource named `drive` that exposes `search` and `readGoogleDoc`.
- An embeddings model named `embed`.

Because `memory_upsert` writes to your store, the agent holds a read-write tool
grant. A run is therefore confirmed before it proceeds: it warns that it writes
to your store and that this cannot be undone. To pre-consent and run it
non-interactively, pass `--approve <role>/<workflow>` naming the pick (the role
and workflow you gave this agent in your gateway configuration); a pick that is
not approved is asked about on a terminal, or refused when there is none.

## Enroll

```
agenthof enroll https://raw.githubusercontent.com/agenthof/hub/<tag>/agents/rag-gnotes-ingest/card.json ...
```

Replace `<tag>` with a release tag of this repository, and see
`agenthof enroll --help` for the remaining arguments.

## Limits

- The card requests no chat model and the agent makes no chat call, so it
  reaches no chat door. The model gateway is default-deny at the door: an
  agent reaches a class of model only by naming a model of that class, and
  this agent names only an embedding model.
- The Drive search is expected to return one hit per line as
  `<documentId> <title>`, the shape the reference Drive tool returns. A Drive
  server that returns a different shape may not be parsed, and a hit that
  cannot be read as a document is skipped and counted.
- There is no delete. If a note is shortened or removed, its old chunks remain
  in the store and can still surface in later retrieval.

The program is started by the engine's supervisor with `-socket <path>` and is
not meant to be run by hand.
