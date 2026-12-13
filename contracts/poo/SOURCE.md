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
ab5506d94898bcc15f7c6c120f692b63d29e445a76a50ae7db73ef9d423bf37b  state/ask-answered.json
8e72163fdf49e2012773310c231c147e46127d07877451f1cd2a1890eb87fb7a  state/ask-raised.json
db77db74b18e19487a1ef5d89bde363086c1c945f4a24220d36a10ac56a91984  state/broken-model.json
1adbea1dd128cff6d152928b3be5c65d67729575a67504100ae7d14c88058c5a  state/budget-model.json
9772c84b94163fed5b996160358c136303cb4fe59c3e82cec12d8f4f38a649e9  state/cancelled-run.json
9ea5f76565235cc8855f39da22db0bff7dda00f9048979eac5daa49bc773c367  state/feed-value-replaced.json
d91734be3ab8a7b8ff78cc7e55a0e3afd35a0a15fa0a11666f1207480422371d  state/full-usage.json
a33c14305786dffcc05b58fb7d993543edd1fdb4685b3b6d1f36c1914dcb0c01  state/jobs-out-of-order.json
de2bacc7a9554765d85f076c1811df3cf8cb3408a3487a132f5a8eed4629856b  state/minimal.json
fe33499b35b4cb44c3bc38b792e90859a118d68114644739bab684af6e49134e  state/restarting-feed.json
da0fee8747f756ecd04704c44989fed32f545f33d2970ca5a86a3cc11a388bf9  state/settling-run.json
b2e5c71d697579a3fc6925f8242b50223cf7676d62a1266897ab145668684061  state/summary-without-catalog.json
aa791a6fcbc4c464ad90f4fdb6dad87a479fdf336aa53b63f59fb693a2cb96d6  state/summary.json
d5334299a0688777bbb9371cd285deaa8317df88812bacdd45e030405219635f  state/toggle-model.json
```

Refresh from the Derby root:

```sh
scripts/refresh-poo-contract.sh <poo-dir> f4dad5992ea40935e56274ac45957e655248a235
scripts/regen-derby-wire.sh
```

Verify the pinned inputs and Go-derived intent parity with `scripts/refresh-poo-contract.sh --check`.
