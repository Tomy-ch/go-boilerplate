import { resolve } from "node:path";

const eventTypes = [
  "session.compaction.started",
  "session.archived",
  "session.deleted",
];

export async function registerClosedLoop(ctx, directory, runLocal) {
  const controller = new AbortController();
  const record = async (sessionID, event, reason = "") => {
    try {
      await runLocal(directory, ".agents/closed-loop/marks.sh", ["--hook", event, "opencode"], {
        env: { ...process.env, GBP_OPENCODE_SESSION_ID: sessionID, GBP_OPENCODE_COMPACTION_REASON: reason },
      });
    } catch (error) {
      console.warn(`[go-boilerplate] 作業記録 ${event} に失敗: ${error.code ?? "unknown"}`);
    }
  };

  await ctx.session.hook("prompt", async ({ sessionID }) => {
    const session = await ctx.session.get({ sessionID }).catch(() => undefined);
    if (!session || session.parentID) return;
    await record(sessionID, "session-start");
  });

  void (async () => {
    try {
      for await (const event of ctx.event.subscribe({ types: eventTypes, signal: controller.signal })) {
        if (event.location?.directory !== resolve(ctx.location.directory)) continue;
        const { sessionID, reason } = event.data;
        if (event.type === "session.compaction.started") {
          if (reason === "manual") {
            await record(sessionID, "pre-compact", reason);
          }
        } else {
          await record(sessionID, "session-end");
        }
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        console.warn(`[go-boilerplate] 作業記録イベントの購読に失敗: ${error.code ?? "unknown"}`);
      }
    }
  })();
  return () => controller.abort();
}
