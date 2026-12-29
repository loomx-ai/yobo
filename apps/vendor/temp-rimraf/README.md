# temp cleanup adapter

`electron-builder` installs `electron-winstaller`, whose `temp@0.9.4` dependency
still uses `rimraf@2` and its deprecated `glob`/`inflight` dependencies.
The scoped override in `apps/package.json` replaces only this use of rimraf
with Node's `fs.rm`/`fs.rmSync`, preserving `temp`'s callback API and retry count.
It accepts literal paths; it is not a general rimraf implementation.

`apps/desktop/tests/unit/packaging-dependencies.test.cjs` exercises both cleanup paths
through the installed `temp` package. Remove this adapter and its override
when the upstream Windows installer no longer depends on `temp@0.9.4`.
