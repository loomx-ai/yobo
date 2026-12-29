# Editing the desktop catalog

The bundled snapshot is the input for local builds. To edit the included JSON with Python 3.10+ and check a replacement, run these commands from the project root.

```sh
mkdir -p dist
python3 server/scripts/catalog.py unpack dist/catalog
python3 server/scripts/catalog.py pack dist/catalog --output dist/candidate.zip
```

Use fresh paths each time. Edit the extracted `catalog.json` and matching `actions/*.json` before packing. The packer preserves the application order and computes a new manifest digest. Compare uncompressed entries when comparing ZIPs. Compression can differ.

Keep names, tool labels, field help and translations in sync. Do not include credentials or deployment secrets. To test a candidate, replace `server/internal/connectors/catalog/connector_catalog.zip` in your working copy and run `make test`. Review generated data under the [third-party terms](THIRD_PARTY_NOTICES.md). Changes to a local listing cannot grant access to a remote service.
