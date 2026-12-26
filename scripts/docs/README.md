# scripts/docs

Generators of documentation and help output.

|Script|Description|Invoked By|
|---|---|---|
|`portal/gen-portal-docs.ts`|Copy source docs to portal `guides/` based on `manifest.yaml`|`make gen-docs`|
|`portal/gen-docs-json.ts`|Generate `docs.json` navigation for the static portal index|`make gen-docs`|
|`portal/gen-static-index.ts`|Generate the static portal index from `docs.json`|`make gen-portal-build`|
|`make-help/`|Parse `.makefiles/*.mk` and display target descriptions|`make help`|
