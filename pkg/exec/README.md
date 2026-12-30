# exec

Provides a thin wrapper around external process execution so callers depend on an interface instead of `os/exec` directly.

## Wraps

- `os/exec.CommandContext`

## Notes

- Uses `os` / `os/exec`, so depguard's `reject_dangerous_os` is relaxed for this package (`!**/pkg/exec/**.go`).
- Must NOT be imported from the domain / usecase layers (enforced by depguard); process execution belongs to outer layers.
- Inject `Runner` to test; production wires `OS{}`. A generated mock lives under `mock/`.
- When the context can be canceled, the command runs in its own process group, and the whole group is killed when the context ends or `Output` returns an error. Descendants that moved to another group are not killed. The caller must turn Ctrl-C into a cancellation, because the terminal no longer delivers it to the command.
- With such a context, `Output` waits at most 5 seconds for the standard output to close once the command has ended or been killed. If a descendant still holds it, `Output` returns an error.
- With a context that is never canceled, such as `context.Background()`, the command stays in the caller's group and none of the above applies.
- Unix only: it uses process groups.
