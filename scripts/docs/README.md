# scripts/docs

Generators of documentation and help output.

|Script|Description|Invoked By|
|---|---|---|
|`portal/`|Build the documentation portal from `docs/portal/manifest.yaml`: `guides` copies the source docs to `guides/`, `docs-json` writes the `docs.json` navigation, and `index` renders the static index from it|`make gen-docs` / `make gen-portal-build`|
|`make-help/`|Parse `.makefiles/*.mk` and display target descriptions|`make help`|
