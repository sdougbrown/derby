# Poo contract source

- Repo: https://github.com/sdougbrown/poo
- Commit: `9f157d7f7c4b214e117349e24c4ba83bcd2358a3`
- Status: unreleased branch `feat/schema-flat-defs`, refresh on release
- Go version (from `go.mod`): `1.26.8`

SHA-256:

```text
e729eabe17bca2ad4c43766afac3c38631f20912a1a2e80cd25bc059be233c46  poo-protocol-v1.schema.json
0520cd2cb47c3a11e90817361c61514741a3037eaa40d784a49a37d09a352c15  conformance.ndjson
6b3562aed8f75f09e9f9f0f2388a6794007ce0bb0ef5b322b899ec1b820a21c0  intents.umpire.json
```

Refresh from the Derby root:

```sh
scripts/refresh-poo-contract.sh <poo-dir> 9f157d7f7c4b214e117349e24c4ba83bcd2358a3
scripts/regen-derby-wire.sh
```
