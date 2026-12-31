# Editing the desktop catalog

The bundled snapshot is the input for local builds. To edit the included JSON with Python 3.10+ and check a replacement, run these commands from the project root.

```sh
mkdir -p dist
python3 server/scripts/catalog.py unpack dist/catalog
python3 server/scripts/catalog.py pack dist/catalog --output dist/candidate.zip
```

Use fresh paths each time. Edit the extracted `catalog.json` and matching `actions/*.json` before packing. The packer preserves the application order and computes a new manifest digest. Compare uncompressed entries when comparing ZIPs. Compression can differ.

Keep names, tool labels, field help and translations in sync. Do not include credentials or deployment secrets. To test a candidate, replace `server/internal/connectors/catalog/connector_catalog.zip` in your working copy and run `make test`. Review generated data under the [third-party terms](THIRD_PARTY_NOTICES.md). Changes to a local listing cannot grant access to a remote service.

## Connector icons

Update [the artwork](apps/desktop/src/features/connectors/connector-artwork.webp) and [its coordinates](apps/desktop/src/features/connectors/icon-atlas.json) together. Each catalog ID needs its own provider artwork, available offline. Use the provider's mark from the [catalog or vendor site](THIRD_PARTY_NOTICES.md#connector-artwork). Keep existing IDs for saved accounts. Do not generate initials or assign icons by category.

Each cell contains the top-left pixel coordinates `[x, y]` of a 48 × 48 tile, optionally followed by the dark variant's coordinates. Tiles have a one-pixel gutter. When importing from OpenConnector, match `service` to the local ID and read `iconSpritePosition` from the same snapshot as both images. Positions can change between snapshots.

After `make build`, run `cd apps && node scripts/test.mjs desktop connectors-native connectors-catalog`. The native test checks every catalog ID against the built sheet. Review any duplicate tiles before recording related services in [the shared marks fixture](apps/desktop/tests/fixtures/connector-shared-marks.json). Check changed icons in both themes.
