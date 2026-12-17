# Agenthof hub

A place to install **governed, signed agents you don't have to trust.**

Each agent in the hub is described by a signed card. You do not have to trust
the agent itself, because:

- the card **pins the exact program bytes** (sha256); your engine refuses to
  launch anything else;
- it is **contained** by your own Agenthof engine, not by anything the agent
  says about itself;
- the grants it requests (models, tools, and so on) are **disclosed** in its
  card before anything runs;
- you **consent** explicitly by enrolling it with `agenthof enroll`;
- its runs are **audited** in your engine's ledger.

The ledger is limited evidence of what happened, not proof against a
determined attacker, and containment is only as strong as the runtime you
configure. See the engine's documentation for the honest limits.

## Install

Enroll an agent from a tagged release (`--name` and `--role` are required):

    agenthof enroll https://raw.githubusercontent.com/agenthof/hub/<tag>/agents/<name>/card.json --name <name> --role <role>

Pin a tag rather than a branch so the card you review is the card you enroll.

The card pins the exact program bytes (sha256) your engine will launch. To get
bytes that match the pinned hash, build the agent on the pinned Go toolchain
with `scripts/build.sh <agent> <os> <arch> <out>`, then point the spawn
supervisor's `images` entry at that binary.

On Linux the spawn supervisor's podman tier runs the agent as a digest-pinned
OCI image instead of a host binary. A card that supports this carries an
`artifact` pinning the image digest, alongside its host-program hashes. Build
that image reproducibly with `scripts/build-image.sh <agent>` (requires podman
4.9.3, the pinned builder; it prints `localhost/<agent>@sha256:<digest>`), load
it locally, and map the supervisor's `images` entry to `localhost/<agent>`. Or,
when the card also carries a `registry` reference (the pull form, e.g.
`ghcr.io/agenthof/<agent>@sha256:...`), pull that published image by digest with
`scripts/pull-images.sh` and map the entry to the `ghcr.io/...` reference
instead. Either way the engine itself never downloads the image (the tier runs
`--pull=never`); you build or pull it, as the operator step. The digest is what
is enforced: the gateway admits the agent only if the running image's digest set
contains one the card pinned.

## Model names

An agent declares a *logical* model name, not a specific provider model. You
map that name to a real model in your own gateway catalog, so you choose what
the agent runs on and what it costs.

## Curator key

Cards in this repo are signed by the hub curator. The curator public key (safe to publish):

- public key: `k2troapQ5SHzGpMeckKzHBUNcI517qZmiX/bw9Bl05o=`
- kid: `f07e492a38568409cbcb459b1feac8b70e08eec00149ac1981b4f9c053412404`

To trust cards signed by this curator, add this to your gateway.yaml:

```yaml
trusted_signers:
  - {kid: f07e492a38568409cbcb459b1feac8b70e08eec00149ac1981b4f9c053412404, key: k2troapQ5SHzGpMeckKzHBUNcI517qZmiX/bw9Bl05o=}
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Licensed under Apache-2.0.
