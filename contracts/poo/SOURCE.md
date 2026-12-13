# Poo contract source

- Repo: https://github.com/sdougbrown/poo
- Commit: `f4dad5992ea40935e56274ac45957e655248a235`
- Tag: `v0.27.0`
- Go version (from `go.mod`): `1.26.8`

SHA-256:

```text
960d951585883e08dd712ba0085db830f62c1e09a4c4a91b1013235f1bf66cc4  poo-protocol-v1.schema.json
27ac9f9e724ac80580c1541ffdd21b87b8454de7e54c2590257fa82cbeea3628  conformance.ndjson
6b3562aed8f75f09e9f9f0f2388a6794007ce0bb0ef5b322b899ec1b820a21c0  intents.umpire.json
```

Refresh from the Derby root:

```sh
scripts/refresh-poo-contract.sh <poo-dir> f4dad5992ea40935e56274ac45957e655248a235
scripts/regen-derby-wire.sh
```
