// Opens hop over the window. Written by "hop init herdr-app", which replaces
// it when run again. Draws nothing itself: hop runs in a terminal of its own,
// and its dialog or tab closes when hop does.
import { View, div } from "gpui-kit";
import { appHome, checking, closeOverlay, exec, focused, hc, notify, openOverlay, panes, props, run, terminals } from "herdr";

const HOP = "{hop}";
const PLACE = "{place}"; // dialog or tab

export default class Hop extends View {
  init(_props, cx) {
    if (checking()) return;
    const self = props()?.overlay;
    const from = focused()?.terminal ?? "";
    cx.spawn(async (cx) => {
      try {
        // The key again closes it: the dialog, or the tab when that is shown.
        const open = terminals().find((t) => t.labels?.hop === PLACE && t.state === "live" && (PLACE === "dialog" || t.address === from));
        if (open) {
          await hc(["kill", open.address]);
          return;
        }
        const r = await exec(HOP, ["herdr", "start", "{action}", "--home", appHome(), "--from", from, "--place", PLACE]);
        if (r.code !== 0) throw new Error(r.stderr.trim() || "hop did not start");
        const terminal = r.stdout.trim();
        if (PLACE === "tab") {
          for (let i = 0; i < 40 && !terminals().some((t) => t.address === terminal); i++) await cx.sleep(50);
          run("terminal.keep", { terminal, place: "tab" });
          for (let i = 0; i < 40; i++) {
            const pane = panes().find((p) => p.terminal === terminal);
            if (pane) {
              run("tab.rename", { id: pane.tab, name: "hop" });
              break;
            }
            await cx.sleep(50);
          }
          return;
        }
        openOverlay({
          kind: "dialog",
          modal: true,
          width: 0.92,
          height: 0.9,
          layout: { type: "block", content: { terminal } },
        });
      } catch (e) {
        notify({ title: "hop", body: String(e?.message ?? e), level: "error" });
      } finally {
        if (self) closeOverlay(self);
      }
    });
  }

  render() {
    return div();
  }
}
