// node stills.mjs 1.0 2.8 ...  -> out/stills/t<sec>.png (one bundle, one browser)
import { bundle } from "@remotion/bundler";
import { renderStill, selectComposition, openBrowser } from "@remotion/renderer";
import path from "node:path";
import fs from "node:fs";
const times = process.argv.slice(2).map(Number);
const serveUrl = await bundle({ entryPoint: path.resolve("src/index.ts") });
const browser = await openBrowser("chrome");
const comp = await selectComposition({ serveUrl, id: "Edit", puppeteerInstance: browser });
fs.mkdirSync("out/stills", { recursive: true });
for (const t of times) {
  const frame = Math.min(comp.durationInFrames - 1, Math.round(t * comp.fps));
  await renderStill({ composition: comp, serveUrl, frame, output: `out/stills/t${t}.png`, puppeteerInstance: browser, scale: 0.5 });
  console.log("still", t);
}
await browser.close({ silent: true }).catch(() => {});
