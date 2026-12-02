// Renders the bitmap fallbacks (Open Graph image, GitHub social preview, PNG
// favicons) from the SVG sources. Run on the build host:
//   cd site/tools && npm install && node render-png.mjs
// Outputs are committed to site/public/assets/ and .github/social-preview.png.
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { tmpdir } from "node:os";
import { fileURLToPath } from "node:url";
import { Resvg } from "@resvg/resvg-js";

const here = dirname(fileURLToPath(import.meta.url));
const repoRoot = join(here, "..", "..");
const assets = join(here, "..", "public", "assets");
const githubDir = join(repoRoot, ".github");

function render(svgPath, outPath, width, background) {
  const svg = readFileSync(svgPath, "utf8");
  const r = new Resvg(svg, {
    fitTo: { mode: "width", value: width },
    background,
    font: { loadSystemFonts: true, defaultFontFamily: "DejaVu Sans" },
  });
  mkdirSync(dirname(outPath), { recursive: true });
  writeFileSync(outPath, r.render().asPng());
  console.log("wrote", outPath);
}

render(join(here, "og.svg"), join(assets, "og.png"), 1200);
render(join(here, "social-preview.svg"), join(githubDir, "social-preview.png"), 1280);
// PNG favicons use the light palette (drop the dark-scheme media query).
const light = readFileSync(join(assets, "favicon.svg"), "utf8").replace(/@media[\s\S]*?\}\}/, "");
const tmpIcon = join(tmpdir(), "quipu-favicon-light.svg");
writeFileSync(tmpIcon, light);
render(tmpIcon, join(assets, "favicon-32.png"), 32);
// Apple touch icons are shown on an opaque tile.
const touch = light.replace('viewBox="0 0 32 32">', 'viewBox="-4 -4 40 40"><rect x="-4" y="-4" width="40" height="40" fill="#FFFFFF"/>');
const tmpTouch = join(tmpdir(), "quipu-touch-icon.svg");
writeFileSync(tmpTouch, touch);
render(tmpTouch, join(assets, "apple-touch-icon.png"), 180);
